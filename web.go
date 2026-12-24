package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/btop251/freehand_go/internal/harness"
	"github.com/btop251/freehand_go/internal/model"
)

//go:embed web.html
var view string
var page = template.Must(template.New("web").Funcs(template.FuncMap{"command": commandText}).Parse(view))

type job struct {
	stop    context.CancelFunc
	status  string
	stream  strings.Builder
	failure string
}
type webApp struct {
	options     options
	host, token string
	ctx         context.Context
	mu          sync.Mutex
	settingsMu  sync.Mutex
	jobs        map[string]*job
	wg          sync.WaitGroup
}

func serve(ctx context.Context, o options) error {
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", o.Port))
	if err != nil {
		return err
	}
	defer listener.Close()
	var b [32]byte
	if _, err = rand.Read(b[:]); err != nil {
		return err
	}
	app := &webApp{options: o, host: listener.Addr().String(), token: hex.EncodeToString(b[:]), ctx: ctx, jobs: make(map[string]*job)}
	server := http.Server{Handler: app, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: time.Minute, WriteTimeout: 30 * time.Second}
	fmt.Fprintf(os.Stderr, "本机地址（含访问凭据，请勿分享）\nhttp://%s/?access=%s\n", app.host, app.token)
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			_ = server.Shutdown(context.Background())
		case <-done:
		}
	}()
	err = server.Serve(listener)
	close(done)
	<-stopped
	if errors.Is(err, http.ErrServerClosed) {
		app.wg.Wait()
		return nil
	}
	return err
}

func (a *webApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	if r.Host != a.host {
		http.Error(w, "仅允许本机访问", 403)
		return
	}
	if r.Method == "GET" && r.URL.Query().Get("access") == a.token {
		http.SetCookie(w, &http.Cookie{Name: "freehand", Value: a.token, HttpOnly: true, SameSite: http.SameSiteStrictMode, Path: "/"})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	cookie, err := r.Cookie("freehand")
	if err != nil || cookie.Value != a.token {
		http.Error(w, "请从终端提供的本机地址打开 Freehand。", 403)
		return
	}
	switch r.Method {
	case "GET":
		err = a.render(w, r)
	case "POST":
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		if r.Header.Get("Origin") != "http://"+a.host || r.ParseForm() != nil || r.PostForm.Get("csrf") != a.token {
			http.Error(w, "来源校验失败", 403)
			return
		}
		err = a.post(w, r)
	default:
		http.Error(w, "不支持的方法", 405)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
	}
}

type webView struct {
	Tick                                  int64
	Token, Status, Stream, Failure, Draft string
	Sessions                              []harness.Summary
	Current                               harness.Session
	Totals                                harness.Totals
	ReadOnly, Running, Undo, Redo         bool
}

func (a *webApp) render(w http.ResponseWriter, r *http.Request) error {
	if r.URL.Path == "/settings" {
		notice := ""
		if r.URL.Query().Get("saved") == "1" {
			notice = "模型设置已保存。"
		}
		return a.showSettings(w, notice, "", nil)
	}
	id := r.URL.Query().Get("id")
	v := webView{Token: a.token, Tick: time.Now().UnixNano()}
	if id != "" {
		// Sample the job first, so its final write cannot be missed on refresh.
		a.mu.Lock()
		if j := a.jobs[id]; j != nil {
			v.Running = j.stop != nil
			v.Stream = j.stream.String()
			v.Status = j.status
			v.Failure = j.failure
		}
		a.mu.Unlock()
		s, err := harness.Inspect(a.options.Root, id)
		if err != nil {
			return err
		}
		if r.URL.Path == "/export" {
			w.Header().Set("Content-Disposition", `attachment; filename="`+s.ID+`.html"`)
			return exportHTML(w, s.ForExport(false))
		}
		if r.URL.Path == "/files" {
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="`+s.ID+`-work.zip"`)
			return harness.Archive(filepath.Join(a.options.Root, id), w)
		}
		v.Current = s
		v.ReadOnly = s.Provider == "legacy" || s.Provider == "demo"
		dir := filepath.Join(a.options.Root, id)
		if err = v.Totals.Add(dir); err != nil {
			return err
		}
		_, err = os.Stat(filepath.Join(dir, "undo"))
		v.Undo = err == nil
		_, err = os.Stat(filepath.Join(dir, "redo"))
		v.Redo = err == nil
	} else {
		o := a.currentOptions()
		v.Current = harness.Session{Provider: o.Provider, Memory: o.Memory, ModelID: o.Model, Workspace: o.Workspace}
		if o.Workspace != "" {
			v.Current.Workspace = filepath.Base(o.Workspace)
		}
		if o.Model == "" && o.Provider == "magpie" {
			v.Current.ModelID = model.DefaultDeepSeek
		}
		if o.Model == "" && o.Provider == "openai" {
			v.Current.ModelID = os.Getenv("OPENAI_MODEL")
		}
		switch r.URL.Query().Get("example") {
		case "go":
			v.Draft = "写一个只用标准库的 Go 程序，统计每个单词的出现次数。补上测试并运行。"
		case "data":
			v.Draft = "用 Bash 找出 1 到 1000 的质数，保存为 primes.txt，并汇报总数和总和。"
		case "project":
			v.Draft = "查看工作区文件并总结目录结构，列出可运行的测试和命令。"
		}
	}
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return nil
	}
	var err error
	v.Sessions, err = harness.List(a.options.Root)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return page.Execute(w, v)
}
func (a *webApp) post(w http.ResponseWriter, r *http.Request) error {
	if r.URL.Path == "/settings" {
		return a.saveSettings(w, r)
	}
	if r.URL.Path == "/settings/models" {
		return a.listSettingsModels(w, r)
	}
	id := r.PostForm.Get("id")
	o := a.currentOptions()
	o.Resume = id
	dir := ""
	if id != "" {
		var err error
		dir, err = harness.Dir(o.Root, id)
		if err != nil {
			return err
		}
	}
	switch r.URL.Path {
	case "/stop":
		a.mu.Lock()
		if j := a.jobs[id]; j != nil && j.stop != nil {
			j.stop()
		}
		a.mu.Unlock()
	case "/fork":
		if id == "" {
			return errors.New("请选择会话")
		}
		fork, err := harness.Fork(o.Root, id)
		if err != nil {
			return err
		}
		id = fork.ID
	case "/undo", "/redo", "/compact":
		if dir == "" {
			return errors.New("请选择会话")
		}
		var err error
		if r.URL.Path == "/compact" {
			err = harness.Compact(dir)
		} else {
			err = harness.Rewind(dir, r.URL.Path == "/redo")
		}
		if err != nil {
			return err
		}
		a.mu.Lock()
		delete(a.jobs, id)
		a.mu.Unlock()
	case "/run", "/retry", "/demo":
		text := strings.TrimSpace(r.PostForm.Get("task"))
		if r.URL.Path == "/demo" {
			o.Provider = "demo"
			o.Model = "offline"
			o.Workspace = ""
			o.Resume = ""
		} else {
			if r.URL.Path == "/retry" {
				if id == "" {
					return errors.New("请指定会话")
				}
				text = ""
			} else if text == "" || len(text) > 1<<20 {
				return errors.New("请输入不超过 1 MiB 的任务")
			}
			o.Model = strings.TrimSpace(r.PostForm.Get("model"))
		}
		s, err := o.session()
		if err != nil {
			return err
		}
		id = s.ID
		a.mu.Lock()
		if j := a.jobs[id]; j != nil && j.stop != nil {
			a.mu.Unlock()
			return errors.New("此会话已有任务运行中")
		}
		ctx, cancel := context.WithCancel(a.ctx)
		j := &job{stop: cancel, status: "准备运行"}
		a.jobs[id] = j
		a.wg.Add(1)
		a.mu.Unlock()
		go func() {
			defer a.wg.Done()
			defer cancel()
			err := o.start(ctx, s, text, func(e harness.Event) {
				a.mu.Lock()
				defer a.mu.Unlock()
				switch e.Type {
				case "start", "output":
					j.status = "等待模型响应"
					j.stream.Reset()
				case "command":
					j.status = "$ " + e.Text
					j.stream.Reset()
				case "retry":
					j.status = e.Text
				case "delta":
					j.status = "正在生成"
					j.stream.WriteString(e.Text)
				}
			})
			a.mu.Lock()
			defer a.mu.Unlock()
			j.stop = nil
			j.stream.Reset()
			j.status = ""
			if err != nil {
				j.failure = err.Error()
				if errors.Is(err, context.Canceled) {
					j.failure = "任务已停止，会话和已有文件已保留。"
				}
			}
		}()
	default:
		http.NotFound(w, r)
		return nil
	}
	http.Redirect(w, r, "/?id="+id+"#latest", http.StatusSeeOther)
	return nil
}
