package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/btop251/freehand_go/internal/harness"
	"github.com/btop251/freehand_go/internal/model"
)

func TestConfigAndFlags(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	file := filepath.Join(root, "custom.json")
	if err := os.WriteFile(file, []byte(`{"memory":"append","max_turns":5,"retries":0,"stream":false,"model":"saved","price":{"input":3.5}}`), 0600); err != nil {
		t.Fatal(err)
	}
	o, err := parse([]string{"--max-turns", "7", "-p", "--config", "--config", file})
	if err != nil || o.MaxTurns != 7 || o.Task != "--config" || o.Memory != "append" || o.Model != "saved" || o.Stream || o.Retries != 0 || o.Price.Input != 3.5 || o.Price.Output != -1 {
		t.Fatal(o, err)
	}
	if err = os.WriteFile(file, []byte(`{"unknown":42}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--config", file}, {"--retry", "-p", "x"}, {"-p", " "}, {"-c", "--resume", "foo"}, {"--input-price", "NaN"}, {"--workspace", ".", "-c"}, {"--retries", "-1"}} {
		if _, err = parse(args); err == nil {
			t.Errorf("应拒绝 %v", args)
		}
	}
}

func TestDefaultProviderAndMagpieOverride(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("OPENAI_MODEL", "test-model")
	o, err := parse([]string{"--home", root, "-p", "hello"})
	if err != nil || o.Provider != "openai" {
		t.Fatalf("default provider = %q, error = %v", o.Provider, err)
	}
	s, err := o.session()
	if err != nil || s.Provider != "openai" || s.ModelID != "test-model" {
		t.Fatalf("session = %+v, error = %v", s, err)
	}
	o, err = parse([]string{"--home", root, "--provider", "magpie", "-p", "hello"})
	if err != nil {
		t.Fatal(err)
	}
	s, err = o.session()
	if err != nil || s.Provider != "magpie" || s.ModelID != model.DefaultDeepSeek {
		t.Fatalf("session = %+v, error = %v", s, err)
	}
}

func TestEndToEndOptions(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []harness.Message
			Model    string
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.Header.Get("Authorization") != "Bearer unit-test" || body.Model != "test" {
			t.Error("模型请求无效")
		}
		if body.Messages[len(body.Messages)-1].Content == "第二问" && (len(body.Messages) != 4 || body.Messages[1].Content != "第一问" || body.Messages[2].Content != "<script>demo</script>") {
			t.Error("未正确恢复会话")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"<script>demo</script>"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	t.Setenv("OPENAI_API_KEY", "unit-test")
	t.Setenv("OPENAI_MODEL", "test")
	t.Setenv("OPENAI_BASE_URL", server.URL)
	for _, args := range [][]string{{"--provider", "openai", "-live", "第一问"}, {"-c", "-p", "第二问"}} {
		o, err := parse(append([]string{"--home", root}, args...))
		if err != nil {
			t.Fatal(err)
		}
		var events []string
		id, err := o.execute(context.Background(), o.Task, func(e harness.Event) { events = append(events, e.Type) })
		if err != nil || strings.Join(events, ",") != "session,start,metrics,final" {
			t.Fatal(id, events, err)
		}
	}
	all, err := harness.List(root)
	if err != nil || len(all) != 1 || all[0].Count != 2 {
		t.Fatal(all, err)
	}
	for _, ext := range []string{"html", "json"} {
		path := filepath.Join(root, "test."+ext)
		o, err := parse([]string{"sessions", "--home", root, "export", all[0].ID, "-o", path})
		if err != nil {
			t.Fatal(err)
		}
		if err = run(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte("第一问")) || bytes.Contains(data, []byte("<script>")) || bytes.Contains(data, []byte("unit-test")) {
			t.Fatal("导出结果错误", err)
		}
		if err = run(context.Background(), o); err == nil {
			t.Fatal("不应覆盖已有导出")
		}
	}
}

func testWeb(t *testing.T) *webApp {
	t.Helper()
	return &webApp{options: options{Root: t.TempDir(), config: defaults()}, ctx: context.Background(), host: "127.0.0.1:9001", token: "test-token", jobs: map[string]*job{}}
}
func request(a *webApp, method, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+a.host+path, strings.NewReader(form.Encode()))
	r.AddCookie(&http.Cookie{Name: "freehand", Value: a.token})
	r.Header.Set("Origin", "http://"+a.host)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}
func TestWebAccessAndDemo(t *testing.T) {
	a := testWeb(t)
	for _, path := range []string{"http://example.invalid/?access=test-token", "http://" + a.host + "/"} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 403 {
			t.Fatal("错误开放访问")
		}
	}
	w := request(a, "GET", "/?access=test-token", nil)
	if w.Code != 303 || len(w.Result().Cookies()) != 1 || !w.Result().Cookies()[0].HttpOnly {
		t.Error("本机认证失败")
	}
	if request(a, "POST", "/run", nil).Code != 403 || request(a, "GET", "/?id=../bad", nil).Code != 400 {
		t.Fatal("未拒绝错误请求")
	}
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("需要 bwrap")
	}
	w = request(a, "POST", "/demo", url.Values{"csrf": {a.token}})
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body)
	}
	a.wg.Wait()
	path := strings.Split(w.Header().Get("Location"), "#")[0]
	w = request(a, "GET", path, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "求和结果为 500500") || strings.Contains(w.Body.String(), "停止任务") {
		t.Fatal("演示未正常结束")
	}
	w = request(a, "GET", "/files"+path[1:], nil)
	files, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil || len(files.File) != 1 || files.File[0].Name != "numbers.txt" {
		t.Fatal("工作区归档错误", err)
	}
}
func TestWebStop(t *testing.T) {
	a := testWeb(t)
	a.options.Provider = "openai"
	a.options.Model = "local"
	started := make(chan struct{})
	finish := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-finish }))
	defer server.Close()
	defer close(finish)
	t.Setenv("OPENAI_API_KEY", "unit-test")
	t.Setenv("OPENAI_BASE_URL", server.URL)
	w := request(a, "POST", "/run", url.Values{"csrf": {a.token}, "task": {"hello"}, "model": {"local"}})
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("任务未开始")
	}
	u, _ := url.Parse(w.Header().Get("Location"))
	id := u.Query().Get("id")
	w = request(a, "GET", u.RequestURI(), nil)
	if !strings.Contains(w.Body.String(), "http-equiv=\"refresh\"") || !strings.Contains(w.Body.String(), "停止任务") {
		t.Fatal("缺少任务状态")
	}
	if request(a, "POST", "/stop", url.Values{"csrf": {a.token}, "id": {id}}).Code != 303 {
		t.Error("取消请求失败")
	}
	done := make(chan struct{})
	go func() { a.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("未取消请求")
	}
	w = request(a, "GET", u.RequestURI(), nil)
	if !strings.Contains(w.Body.String(), "任务已停止") || !strings.Contains(w.Body.String(), "继续任务") {
		t.Fatal("取消后无法继续")
	}
}

// Use a child process so SIGINT follows the real main → chat signal path.
func TestInteractiveInterrupt(t *testing.T) {
	if os.Getenv("FREEHAND_TEST_CHAT_CHILD") == "1" {
		os.Args = []string{"go_freehand", "chat", "--provider", "openai", "--home", os.Getenv("FREEHAND_TEST_ROOT")}
		main()
		return
	}
	root := t.TempDir()
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []harness.Message }
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("bad request")
			return
		}
		if body.Messages[len(body.Messages)-1].Content == "first" {
			close(started)
			<-release
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"still-alive"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInteractiveInterrupt$")
	child.Env = append(os.Environ(), "FREEHAND_TEST_CHAT_CHILD=1", "FREEHAND_TEST_ROOT="+root, "XDG_CONFIG_HOME="+root, "OPENAI_BASE_URL="+server.URL, "OPENAI_MODEL=test", "OPENAI_API_KEY=unit-test")
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	child.Stdout = &out
	child.Stderr = &out
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(stdin, "first")
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("first request never arrived")
	}
	if err = child.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(stdin, "second\n/status\n/exit")
	stdin.Close()
	if err = child.Wait(); err != nil || !strings.Contains(out.String(), "已取消本次任务") || strings.Count(out.String(), "still-alive") != 1 {
		t.Fatalf("%v: %s", err, out.String())
	}
	list, err := harness.List(root)
	if err != nil || len(list) != 1 || list[0].Count != 2 || list[0].Pending {
		t.Fatal(list, err)
	}
}

func TestGatewayOfflineThenRetry(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	o := options{config: defaults(), Root: root}
	o.Provider = "magpie"
	ctx := context.Background()
	emit := func(harness.Event) {}
	id, err := o.execute(ctx, "保存任务", emit)
	if err == nil {
		t.Fatal("缺少网关时应报错")
	}
	s, err := harness.Inspect(root, id)
	if err != nil || !s.Pending() || s.Turns[0].Task != "保存任务" {
		t.Fatal(s, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"workbuddy/deepseek-v4.1-flash"}]}`)
			return
		}
		var body struct{ Messages []harness.Message }
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 || body.Messages[1].Content != "保存任务" {
			t.Error("重试时任务丢失或重复")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	if err = os.WriteFile(filepath.Join(root, "magpie"), []byte("#!/bin/sh\necho '{\"running\":true,\"url\":\""+server.URL+"\"}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	o.Resume = id
	if _, err = o.execute(ctx, "", emit); err != nil {
		t.Fatal(err)
	}
	s, err = harness.Inspect(root, id)
	if err != nil || s.Pending() || len(s.Turns) != 1 {
		t.Fatal(s, err)
	}
}

func TestExportOmitsToolOutputByDefault(t *testing.T) {
	a := testWeb(t)
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("需要 bwrap")
	}
	w := request(a, "POST", "/demo", url.Values{"csrf": {a.token}})
	a.wg.Wait()
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	id := u.Query().Get("id")
	web := request(a, "GET", "/export?id="+id, nil)
	if web.Code != 200 || !strings.Contains(web.Body.String(), "500500") || strings.Contains(web.Body.String(), "awk ") {
		t.Fatal("unexpected web export")
	}
	for _, full := range []bool{false, true} {
		dst := filepath.Join(t.TempDir(), "export.json")
		args := []string{"sessions", "--home", a.options.Root}
		if full {
			args = append(args, "--with-tools")
		}
		o, err := parse(append(args, "export", id, "-o", dst))
		if err != nil {
			t.Fatal(err)
		}
		if err = run(context.Background(), o); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(dst)
		if err != nil || bytes.Contains(data, []byte("awk ")) != full || !bytes.Contains(data, []byte("500500")) {
			t.Fatal("wrong detail level", err)
		}
	}
}
