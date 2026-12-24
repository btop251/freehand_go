package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/btop251/freehand_go/internal/harness"
	"github.com/btop251/freehand_go/internal/model"
)

func main() {
	o, err := parse(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err == nil {
		sigs := []os.Signal{syscall.SIGTERM}
		if !o.interactive() {
			sigs = append(sigs, os.Interrupt)
		}
		ctx, stop := signal.NotifyContext(context.Background(), sigs...)
		err = run(ctx, o)
		stop()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误", clean(err.Error()))
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		os.Exit(1)
	}
}
func run(ctx context.Context, o options) error {
	switch o.Command {
	case "sessions":
		return sessions(ctx, o)
	case "stats":
		return stats(o)
	case "models":
		return models(ctx, o)
	case "skills":
		return listSkills(o)
	case "doctor":
		return doctor(o)
	case "check":
		o.Workspace, o.Resume = "", ""
		printEvent := console(o.JSON)
		toolOK, replyOK := false, false
		_, err := o.execute(ctx, "请用 bash 执行 printf 'freehand-ok'，只回复命令结果。", func(e harness.Event) {
			printEvent(e)
			if e.Type == "output" && strings.TrimSpace(e.Text) == "exit=0\nfreehand-ok" {
				toolOK = true
			}
			if e.Type == "final" && strings.TrimSpace(e.Text) == "freehand-ok" {
				replyOK = true
			}
		})
		if err == nil && (!toolOK || !replyOK) {
			return errors.New("连接检查未通过，未收到匹配的 Bash 输出和最终回答")
		}
		return err
	case "web":
		return serve(ctx, o)
	case "acp":
		return acp(ctx, o)
	case "chat", "":
		if o.interactive() {
			return chat(ctx, o)
		}
	case "demo":
		if o.Task != "" || o.Resume != "" || o.Retry {
			return errors.New("demo 只运行离线任务")
		}
	default:
		return fmt.Errorf("未知命令 %q，请用 --help 查看用法", o.Command)
	}
	if o.Task == "" && !o.Retry {
		o.Provider = "demo"
		o.Model = "offline"
	}
	_, err := o.execute(ctx, o.Task, console(o.JSON))
	return err
}

func (o options) session() (harness.Session, error) {
	if o.Resume != "" {
		s, err := harness.Inspect(o.Root, o.Resume)
		if err != nil {
			return s, err
		}
		if s.Provider == "legacy" || s.Provider == "demo" {
			return s, errors.New("旧实验与离线演示只能查看或导出")
		}
		if o.Model != "" {
			s.ModelID = o.Model
		}
		if s.Provider == "openai" && s.ModelID == "" {
			s.ModelID = os.Getenv("OPENAI_MODEL")
		}
		return s, nil
	}
	if o.Model == "" && o.Provider == "magpie" {
		o.Model = model.DefaultDeepSeek
	}
	if o.Model == "" && o.Provider == "openai" {
		o.Model = os.Getenv("OPENAI_MODEL")
	}
	return harness.New(o.Root, o.Provider, o.Model, o.Memory, o.Workspace)
}

func (o options) execute(ctx context.Context, task string, emit func(harness.Event)) (string, error) {
	s, err := o.session()
	if err != nil {
		return "", err
	}
	return s.ID, o.start(ctx, s, task, emit)
}

func (o options) start(ctx context.Context, s harness.Session, task string, emit func(harness.Event)) error {
	dir := filepath.Join(o.Root, s.ID)
	a := harness.Agent{Dir: dir, ModelID: s.ModelID, MaxTurns: o.MaxTurns, Price: o.Price, Emit: emit}
	var base, key string
	if s.Provider == "openai" {
		var err error
		base, key, err = o.apiConnection()
		if err != nil {
			return err
		}
		if s.BaseURL != "" && s.BaseURL != base {
			return errors.New("该会话使用不同的接口地址，请切回原地址或新建会话")
		}
		if s.BaseURL == "" && len(s.Turns) > 0 && o.connection.APIKey != "" && os.Getenv("OPENAI_API_KEY") == "" {
			return errors.New("旧会话未记录接口地址，请使用原环境变量配置或新建会话")
		}
		a.BaseURL = base
	}
	emit(harness.Event{Time: time.Now(), Session: s.ID, Type: "session", Text: fmt.Sprintf("%s · %s · %s", s.Provider, s.ModelID, s.ID)})
	if s.Provider == "demo" {
		task, a.Model = harness.Demo()
	} else {
		a.Connect(s.Provider, model.Options{Stream: o.Stream, Retries: o.Retries, Timeout: time.Duration(o.Timeout) * time.Second, BaseURL: base, APIKey: key})
	}
	_, err := a.Run(ctx, task)
	return err
}
func models(ctx context.Context, o options) error {
	var ids []string
	var err error
	if o.Provider == "magpie" {
		_, ids, err = model.Catalog(ctx)
	} else {
		base, key, e := o.apiConnection()
		if e != nil {
			return e
		}
		var api model.API
		api, err = model.OpenConfigured(ctx, "openai", "catalog", base, key)
		if err == nil {
			ids, err = api.Models(ctx)
		}
	}
	if err != nil {
		return err
	}
	for _, id := range ids {
		fmt.Println(clean(id))
	}
	return nil
}
func doctor(o options) error {
	var problem error
	for _, name := range []string{"bash", "bwrap", "git", "magpie"} {
		path, err := exec.LookPath(name)
		if err != nil {
			path = "未安装"
			if name == "bwrap" || name == "bash" || name == "magpie" && o.Provider == "magpie" {
				problem = err
			}
		}
		fmt.Printf("%-10s%s\n", name, path)
	}
	fmt.Println("会话目录 ", o.Root)
	if err := exec.Command("bwrap", "--unshare-all", "--die-with-parent", "--ro-bind", "/usr", "/usr", "--ro-bind", "/bin", "/bin", "--ro-bind", "/lib", "/lib", "--ro-bind-try", "/lib64", "/lib64", "/bin/bash", "-c", "true").Run(); err != nil {
		return fmt.Errorf("隔离环境不可用，%w", err)
	}
	fmt.Println("隔离测试  通过")
	return problem
}

// Terminal control sequences from prompts, generated text and Bash must not run.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || (r >= 32 && (r < 127 || r >= 160)) {
			return r
		}
		return -1
	}, s)
}
func console(asJSON bool) func(harness.Event) {
	streamed := false
	printed := false
	stdout, _ := os.Stdout.Stat()
	stderr, _ := os.Stderr.Stat()
	sameTerminal := stdout != nil && stderr != nil && stdout.Mode()&os.ModeCharDevice != 0 && os.SameFile(stdout, stderr)
	enc := json.NewEncoder(os.Stdout)
	return func(e harness.Event) {
		if asJSON {
			_ = enc.Encode(e)
			return
		}
		if e.Type == "delta" {
			if sameTerminal {
				fmt.Fprint(os.Stdout, clean(e.Text))
			} else if stderr != nil && stderr.Mode()&os.ModeCharDevice != 0 {
				fmt.Fprint(os.Stderr, clean(e.Text))
			} else {
				return
			}
			streamed = true
			printed = true
			return
		}
		if streamed {
			fmt.Fprintln(os.Stderr)
			streamed = false
		}
		switch e.Type {
		case "final":
			if !printed || !sameTerminal {
				fmt.Fprintln(os.Stdout, clean(e.Text))
			}
		case "assistant":
			if !printed {
				fmt.Fprintln(os.Stderr, clean(e.Text))
			}
			printed = false
		case "command":
			fmt.Fprintln(os.Stderr, "$", clean(e.Text))
		case "output":
			if !strings.HasPrefix(e.Text, "exit=0\n") {
				fmt.Fprintln(os.Stderr, clean(e.Text))
			}
		case "session", "metrics", "edit", "rollback", "ignored", "retry":
			fmt.Fprintln(os.Stderr, clean(e.Text))
		}
	}
}
func (o options) interactive() bool {
	return (o.Command == "chat" || o.Command == "" && (o.Live || o.Resume != "")) && o.Task == "" && !o.Retry
}
