package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/btop251/freehand_go/internal/harness"
)

type config struct {
	Provider string        `json:"provider"`
	Model    string        `json:"model"`
	BaseURL  string        `json:"api_base,omitempty"`
	Memory   string        `json:"memory"`
	MaxTurns int           `json:"max_turns"`
	Stream   bool          `json:"stream"`
	Retries  int           `json:"retries"`
	Timeout  int           `json:"timeout_s"`
	Price    harness.Price `json:"price"`
}
type options struct {
	config
	connection                                     connection
	Root, Workspace, Resume, Task, Output, Command string
	Live, JSON, Continue, Retry, List, WithTools   bool
	Port                                           int
	Args                                           []string
}

func defaults() config {
	return config{Provider: "openai", Memory: "edit", MaxTurns: 32, Stream: true, Retries: 2, Timeout: 120, Price: harness.Price{Input: -1, Cached: -1, Output: -1}}
}

func loadConfig(path string, required bool) (config, error) {
	c := defaults()
	if path == "" && !required {
		return c, nil
	}
	f, err := os.Open(path)
	if os.IsNotExist(err) && !required {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err = dec.Decode(&c); err != nil {
		return c, fmt.Errorf("配置 %s，%w", path, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return c, errors.New("配置中只允许一个 JSON 对象")
	}
	return c, nil
}

func parse(args []string) (options, error) {
	var o options
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		o.Command = args[0]
		args = args[1:]
	}
	o.config = defaults()
	var path string
	if dir, err := os.UserConfigDir(); err == nil {
		path = filepath.Join(dir, "go-freehand", "config.json")
	}
	var err error
	flags := flag.NewFlagSet("go_freehand", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprint(flags.Output(), `Go Freehand · Linux
  go_freehand                         离线演示
  go_freehand chat                    与真实模型交互，/help 查看命令
  go_freehand -p '任务'               单次任务，-p - 从标准输入读取
  go_freehand -c -p '追问'            继续最近会话
  go_freehand --resume ID --retry     恢复中断的任务
  go_freehand web                     在本机浏览器使用
  go_freehand sessions [show|export|diff|undo|redo|compact|fork] [ID]
  go_freehand models | skills | doctor | stats | check | acp

所有选项放在命令后、位置参数前。chat、web 提交任务、check 和 -p 会使用真实模型。
`)
		flags.PrintDefaults()
	}
	flags.StringVar(&path, "config", path, "指定 JSON 配置文件")
	flags.StringVar(&o.Root, "home", ".freehand", "会话存储目录")
	flags.StringVar(&o.Workspace, "workspace", "", "新会话导入本地项目副本")
	flags.BoolVar(&o.Live, "live", false, "启用真实模型，保留旧用法")
	flags.StringVar(&o.Task, "p", "", "真实模型任务")
	flags.StringVar(&o.Provider, "provider", o.Provider, "magpie 或 openai")
	flags.StringVar(&o.Model, "model", o.Model, "模型 ID，默认读取 OPENAI_MODEL；Magpie 使用其默认模型")
	flags.StringVar(&o.BaseURL, "api-base", o.BaseURL, "兼容接口地址，OPENAI_BASE_URL 优先")
	flags.StringVar(&o.Memory, "memory", o.Memory, "edit 或 append")
	flags.IntVar(&o.MaxTurns, "max-turns", o.MaxTurns, "单次任务最大模型轮数")
	flags.IntVar(&o.Retries, "retries", o.Retries, "瞬时请求错误最多重试次数")
	flags.IntVar(&o.Timeout, "timeout", o.Timeout, "每轮模型请求总超时秒数")
	flags.BoolVar(&o.Stream, "stream", o.Stream, "启用模型流式响应")
	flags.StringVar(&o.Resume, "resume", "", "指定会话 ID")
	flags.BoolVar(&o.Continue, "continue", false, "继续最近的真实会话")
	flags.BoolVar(&o.Continue, "c", false, "等同 --continue")
	flags.BoolVar(&o.Retry, "retry", false, "继续中断的任务")
	flags.BoolVar(&o.List, "list", false, "列出会话")
	flags.BoolVar(&o.JSON, "json", false, "任务输出 JSONL，会话列表与用量输出 JSON")
	flags.BoolVar(&o.WithTools, "with-tools", false, "导出时包含中间消息、命令和工具输出")
	flags.StringVar(&o.Output, "o", "", "导出文件路径，默认输出到终端")
	flags.IntVar(&o.Port, "port", 0, "Web 本地监听端口，默认自动分配")
	flags.Float64Var(&o.Price.Input, "input-price", o.Price.Input, "每百万输入 token 的美元价格")
	flags.Float64Var(&o.Price.Cached, "cached-price", o.Price.Cached, "每百万缓存输入 token 的美元价格")
	flags.Float64Var(&o.Price.Output, "output-price", o.Price.Output, "每百万输出 token 的美元价格")
	if err = flags.Parse(args); err != nil {
		return o, err
	}
	// Let flag parse actual arguments (including values like -p "--config").
	// Then load the user's defaults and replay explicit options over them.
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	o.config, err = loadConfig(path, set["config"])
	if err != nil {
		return o, err
	}
	o.connection, err = readConnection()
	if err != nil {
		return o, err
	}
	if !set["config"] && o.connection.Provider != "" {
		o.Provider, o.Model, o.BaseURL = o.connection.Provider, o.connection.Model, o.connection.BaseURL
	}
	configuredProvider := o.Provider
	if err = flags.Parse(args); err != nil {
		return o, err
	}
	if o.Provider != configuredProvider && !set["model"] {
		o.Model = ""
	}
	o.Args = flags.Args()
	if o.List {
		o.Command = "sessions"
	}
	if o.Memory != "edit" && o.Memory != "append" || o.MaxTurns < 1 || o.Timeout < 1 || o.Timeout > 86400 || o.Retries < 0 || o.Retries > 10 || o.Port < 0 || o.Port > 65535 {
		return o, errors.New("参数无效，检查 memory、max-turns、timeout、retries 和 port")
	}
	if o.Provider != "magpie" && o.Provider != "openai" {
		return o, errors.New("provider 应为 magpie 或 openai")
	}
	for _, p := range []float64{o.Price.Input, o.Price.Cached, o.Price.Output} {
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 && p != -1 {
			return o, errors.New("价格必须非负，-1 表示未知")
		}
	}
	if o.Continue && o.Resume != "" || o.Workspace != "" && (o.Resume != "" || o.Continue || o.Retry) {
		return o, errors.New("--workspace 仅适用于新会话，--resume 和 -c 只能选一个")
	}
	o.Root, err = filepath.Abs(o.Root)
	if err != nil {
		return o, err
	}
	if fi, e := os.Lstat(o.Root); e == nil && !fi.IsDir() {
		return o, errors.New("会话根路径必须为普通目录")
	}
	if o.Command == "" || o.Command == "chat" {
		if len(o.Args) > 0 {
			if !o.Live || o.Task != "" {
				return o, errors.New("请用 -p '任务' 或 -live '任务'")
			}
			o.Task = strings.Join(o.Args, " ")
		}
		if o.Task == "-" {
			b, e := io.ReadAll(io.LimitReader(os.Stdin, (1<<20)+1))
			if e != nil {
				return o, e
			}
			o.Task = string(b)
		}
		o.Task = strings.TrimSpace(o.Task)
		if (set["p"] && o.Task == "") || len(o.Task) > 1<<20 || o.Task != "" && o.Retry {
			return o, errors.New("任务不能为空、超过 1 MiB 或与 --retry 同时使用")
		}
		if o.Continue || o.Retry && o.Resume == "" {
			o.Resume, err = harness.Latest(o.Root)
			if err != nil {
				return o, err
			}
		}
		if o.Resume != "" && !set["model"] {
			o.Model = ""
		}
		if o.Resume != "" && set["provider"] {
			s, err := harness.Inspect(o.Root, o.Resume)
			if err != nil {
				return o, err
			}
			if s.Provider != o.Provider {
				return o, errors.New("已有会话保留原服务商，请新建会话切换 provider")
			}
		}
	}
	return o, nil
}
