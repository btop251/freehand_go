package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/btop251/freehand_go/internal/harness"
	"github.com/btop251/freehand_go/internal/model"
)

const help = `/new 新会话    /list 会话列表    /resume ID 切换会话    /show 查看记录
/model [ID] 查询或切换模型    /status 用量    /retry 继续中断的任务
/compact 省略旧工具结果    /undo 撤销上次任务    /redo 重做
/fork 分叉当前会话
/skills 查看项目技能
/export 文件.html 或 文件.json    /exit 退出    Ctrl+C 取消当前任务`

func chat(ctx context.Context, o options) error {
	if o.JSON {
		return errors.New("交互模式不支持 --json，请使用 -p")
	}
	if o.Resume != "" {
		s, err := o.session()
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "恢复", s.ID, clean(s.Title()), clean(s.ModelID))
		if s.Pending() {
			fmt.Fprintln(os.Stderr, "输入 /retry 继续中断的任务")
		}
	}
	fmt.Fprintln(os.Stderr, "Go Freehand · /help 查看命令 · /exit 退出")
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		scan := bufio.NewScanner(os.Stdin)
		scan.Buffer(make([]byte, 4096), 1<<20)
		for scan.Scan() {
			select {
			case lines <- scan.Text():
			case <-ctx.Done():
				return
			}
		}
		scanErr <- scan.Err()
		close(lines)
	}()
	for {
		fmt.Fprint(os.Stderr, "\n› ")
		var text string
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-interrupts:
			fmt.Fprintln(os.Stderr, "输入 /exit 退出")
			continue
		case line, ok := <-lines:
			if !ok {
				return <-scanErr
			}
			text = strings.TrimSpace(line)
		}
		if text == "" {
			continue
		}
		if text == "/exit" || text == "/quit" {
			return nil
		}
		if strings.HasPrefix(text, "/") && text != "/retry" {
			if err := o.slash(ctx, text); err != nil {
				fmt.Fprintln(os.Stderr, clean(err.Error()))
			}
			continue
		}
		if text == "/retry" {
			if o.Resume == "" {
				fmt.Fprintln(os.Stderr, "请先 /resume ID")
				continue
			}
			text = ""
		}
		turn, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			select {
			case <-interrupts:
				cancel()
			case <-done:
			}
		}()
		id, err := o.execute(turn, text, console(false))
		close(done)
		cancel()
		if id != "" {
			o.Resume = id
		}
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "已取消本次任务，会话保留。")
		} else if err != nil {
			fmt.Fprintln(os.Stderr, clean(err.Error()))
		}
	}
}
func (o *options) slash(ctx context.Context, text string) error {
	name, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	switch name {
	case "/help":
		fmt.Fprintln(os.Stderr, help)
		return nil
	case "/new":
		o.Resume = ""
		return nil
	case "/fork", "/branch":
		if o.Resume == "" {
			return errors.New("尚未选择会话")
		}
		s, err := harness.Fork(o.Root, o.Resume)
		if err != nil {
			return err
		}
		o.Resume = s.ID
		fmt.Fprintln(os.Stderr, "已切换到分叉会话", s.ID)
		return nil
	case "/skills":
		return listSkills(*o)
	case "/list":
		return sessions(ctx, options{Root: o.Root})
	case "/resume":
		tmp := *o
		tmp.Resume = arg
		tmp.Model = ""
		if arg == "" {
			return errors.New("用法 /resume ID")
		}
		s, err := tmp.session()
		if err != nil {
			return err
		}
		o.Resume = arg
		o.Model = ""
		fmt.Fprintln(os.Stderr, s.ID, clean(s.Title()))
		return nil
	case "/model":
		provider, id := o.Provider, o.Model
		if o.Resume != "" {
			s, err := o.session()
			if err != nil {
				return err
			}
			provider, id = s.Provider, s.ModelID
		}
		if arg != "" {
			base, key, err := o.apiConnection()
			if provider != "openai" {
				base, key, err = "", "", nil
			}
			if err != nil {
				return err
			}
			api, err := model.OpenConfigured(ctx, provider, arg, base, key)
			if err != nil {
				return err
			}
			o.Model = api.Name
			id = o.Model
		}
		if id == "" && provider == "magpie" {
			id = model.DefaultDeepSeek
		}
		fmt.Fprintln(os.Stderr, clean(provider+" · "+id))
		return nil
	case "/status", "/show", "/export", "/undo", "/redo", "/compact":
		if o.Resume == "" {
			return errors.New("尚未选择会话")
		}
		if name == "/status" {
			fmt.Fprintln(os.Stderr, filepath.Join(o.Root, o.Resume))
			return stats(*o)
		}
		if name == "/export" && arg == "" {
			return errors.New("请指定导出路径")
		}
		return sessions(ctx, options{Root: o.Root, Args: []string{name[1:], o.Resume}, Output: arg})
	default:
		return errors.New("未知命令，/help 查看帮助")
	}
}
