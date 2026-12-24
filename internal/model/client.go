package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Message 同时用于 HTTP 请求和磁盘历史，方便对照两者的内容。
type Message struct {
	Role    string     `json:"role"`
	Content string     `json:"content"`
	Calls   []ToolCall `json:"tool_calls,omitempty"`
	CallID  string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

type Function struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Usage struct {
	Input   int `json:"prompt_tokens"`
	Output  int `json:"completion_tokens"`
	Details struct {
		Cached int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

type Reply struct {
	Message Message
	Usage   *Usage // 离线演示不虚构 token 用量。
}

type Model func(context.Context, []Message) (Reply, error)

type API struct {
	Base, Name, Key string
}

const DefaultDeepSeek = "workbuddy/deepseek-v4.1-flash"

func Open(ctx context.Context, provider, name string) (API, error) {
	return OpenConfigured(ctx, provider, name, "", "")
}

// OpenConfigured uses explicit connection settings when provided.
func OpenConfigured(ctx context.Context, provider, name, base, key string) (API, error) {
	switch provider {
	case "magpie":
		if name == "" {
			name = DefaultDeepSeek
		}
		api, ids, err := Catalog(ctx)
		if err != nil {
			return API{}, err
		}
		for _, id := range ids {
			if id == name {
				api.Name = name
				return api, nil
			}
		}
		return API{}, fmt.Errorf("Magpie 未提供 %q，请用 models 查看可用模型", name)
	case "openai":
		api := API{Base: base, Name: name, Key: key}
		if api.Base == "" {
			api.Base = os.Getenv("OPENAI_BASE_URL")
		}
		if api.Key == "" {
			api.Key = os.Getenv("OPENAI_API_KEY")
		}
		if api.Base == "" {
			api.Base = "https://api.openai.com/v1"
		}
		if api.Name == "" {
			api.Name = os.Getenv("OPENAI_MODEL")
		}
		u, err := url.Parse(api.Base)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
			(u.Scheme != "https" && !(u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"))) {
			return API{}, errors.New("OPENAI_BASE_URL 应为无凭据、查询参数或片段的 HTTPS 地址，仅回环地址可用 HTTP")
		}
		if api.Name == "" {
			return API{}, errors.New("请指定模型 ID 或设置 OPENAI_MODEL")
		}
		if api.Key == "" && !(net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost") {
			return API{}, errors.New("请在模型设置或 OPENAI_API_KEY 中提供 API Key")
		}
		return api, nil
	default:
		return API{}, errors.New("-provider 仅支持 magpie 或 openai")
	}
}

// 用 Magpie 自己报告的本机地址，避免依赖固定端口或读取上游账号配置。
func Catalog(ctx context.Context) (API, []string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "magpie", "status", "--json").Output()
	var status struct {
		Running bool
		URL     string
	}
	if err != nil || json.Unmarshal(raw, &status) != nil || !status.Running {
		return API{}, nil, errors.New("未发现运行中的 Magpie 网关，请先检查 magpie status")
	}
	u, err := url.Parse(status.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		!(net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost") {
		return API{}, nil, errors.New("Magpie 网关必须是本机回环地址")
	}
	// 本机网关用 magpie-<应用名> 归属用量，认证由 Magpie 管理。
	api := API{Base: u.Scheme + "://" + u.Host + "/v1", Key: "magpie-go-freehand"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api.Base+"/models", nil)
	if err != nil {
		return API{}, nil, err
	}
	res, err := api.send(req)
	if err != nil {
		return API{}, nil, fmt.Errorf("无法连接 Magpie 网关，%w", err)
	}
	defer res.Body.Close()
	var catalog struct{ Data []struct{ ID string } }
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&catalog) != nil {
		return API{}, nil, fmt.Errorf("无法读取 Magpie 模型列表 (%s)", res.Status)
	}
	var ids []string
	for _, m := range catalog.Data {
		ids = append(ids, m.ID)
	}
	return api, ids, nil
}

// Models fetches a compatible service's catalog without returning error bodies.
func (api API) Models(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(api.Base, "/")+"/models", nil)
	if err != nil {
		return nil, errors.New("无法创建模型列表请求")
	}
	res, err := api.send(req)
	if err != nil {
		return nil, errors.New("无法连接模型接口")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("模型列表请求失败 (%s)", res.Status)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&body); err != nil {
		return nil, errors.New("模型列表格式无效")
	}
	ids := make([]string, 0, len(body.Data))
	for _, item := range body.Data {
		if item.ID != "" && len(item.ID) <= 256 && len(ids) < 1000 {
			ids = append(ids, item.ID)
		}
	}
	return ids, nil
}

var tools = json.RawMessage(`[{
  "type": "function",
  "function": {
    "name": "bash",
    "description": "在 /work 中执行一条 Bash 命令，返回退出码和合并的标准输出、标准错误。",
    "parameters": {
      "type": "object",
      "properties": {
        "command": {"type": "string"},
        "timeout_s": {"type": "integer", "minimum": 1, "maximum": 60}
      },
      "required": ["command", "timeout_s"],
      "additionalProperties": false
    }
  }
}]`)

var ErrRejected = errors.New("接口拒绝请求")

func (api API) send(req *http.Request) (*http.Response, error) {
	if api.Key != "" {
		req.Header.Set("Authorization", "Bearer "+api.Key)
	}
	// 不跟随跳转，避免将任务和认证信息转发给其他服务。
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return client.Do(req)
}
