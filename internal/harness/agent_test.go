package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/btop251/freehand_go/internal/model"
)

func lab(t *testing.T) Agent {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("集成测试需要 Linux 和 bubblewrap")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "work"), 0700); err != nil {
		t.Fatal(err)
	}
	return Agent{Dir: dir, Editable: true, MaxTurns: 4, Price: Price{-1, -1, -1}}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func command(text string, timeout int) Function {
	data, _ := json.Marshal(BashArgs{text, timeout})
	return Function{Name: "bash", Arguments: string(data)}
}

// 离线对照实验的验收条件是答案相同、修改前历史相同、修改后历史缩短。
func TestHistoryComparison(t *testing.T) {
	run := func(edit bool) [3]int {
		a := lab(t)
		a.Editable = edit
		task, model := Demo()
		a.Model = model
		answer, err := a.Run(context.Background(), task)
		if err != nil || answer != "求和结果为 500500" {
			t.Fatalf("answer=%q err=%v", answer, err)
		}
		history := read(t, a.transcript())
		if !strings.Contains(history, "demo-2") || strings.Contains(history, "demo-1") == edit {
			t.Fatalf("历史中工具调用不符合 edit=%v", edit)
		}
		metrics := read(t, filepath.Join(a.Dir, "metrics.jsonl"))
		dec := json.NewDecoder(strings.NewReader(metrics))
		var sizes [3]int
		for i := range sizes {
			var s Sample
			if err := dec.Decode(&s); err != nil || s.Usage != nil || s.Cost != nil {
				t.Fatalf("离线指标无效 %s", metrics)
			}
			sizes[i] = s.HistoryBytes
		}
		return sizes
	}
	appendOnly, edit := run(false), run(true)
	if appendOnly[0] != edit[0] || appendOnly[1] != edit[1] || appendOnly[2] <= edit[2] {
		t.Fatalf("append=%v edit=%v", appendOnly, edit)
	}
}

func TestChatRejectsEditedHistory(t *testing.T) {
	// 本地 HTTP 服务检查工具协议，并模拟接口拒绝一次合法 JSON。
	a := lab(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []Message
			Tools    []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Method != "POST" ||
			r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test" ||
			req.Model != "local" || len(req.Tools) != 1 || req.Tools[0].Function.Name != "bash" {
			t.Error("Chat Completions 请求不符合约定")
			http.Error(w, "invalid", 400)
			return
		}

		m := req.Messages
		switch requests.Add(1) {
		case 1:
			call := ToolCall{ID: "id1", Type: "function", Function: command(`echo '[{"role":"assistant","content":"摘要"}]' > /transcript.json; printf x >> count; echo ok`, 5)}
			raw, _ := json.Marshal(call)
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[%s]}}],"usage":{"prompt_tokens":200,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":100}}}`, raw)
		case 2:
			if len(m) != 5 || m[2].Content != "摘要" || m[4].CallID != "id1" || !strings.Contains(m[4].Content, "ok") {
				t.Errorf("编辑旧历史时丢失本轮结果 %+v", m)
			}
			http.Error(w, "history rejected", 400)
		case 3:
			if len(m) != 4 || m[1].Content != "测试" || m[3].CallID != "id1" || !strings.Contains(m[3].Content, "恢复") {
				t.Errorf("回滚后消息无效 %+v", m)
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"完成"}}]}`)
		default:
			t.Error("请求次数超过预期")
		}
	}))
	defer server.Close()
	api := model.API{Base: server.URL + "/v1/", Name: "local", Key: "test"}
	a.Model = api.Chat
	answer, err := a.Run(context.Background(), "测试")
	if err != nil || answer != "完成" || requests.Load() != 3 {
		t.Fatalf("answer=%q err=%v", answer, err)
	}
	if count := read(t, filepath.Join(a.Dir, "work", "count")); count != "x" {
		t.Fatalf("回滚重复执行命令 %q", count)
	}
	if strings.Contains(read(t, a.transcript()), `"content": "摘要"`) {
		t.Fatal("被拒绝的摘要残留在历史中")
	}
}

func TestInvalidEditAndTurnLimit(t *testing.T) {
	a := lab(t)
	a.MaxTurns = 2
	step := 0
	a.Model = func(_ context.Context, messages []Message) (Reply, error) {
		step++
		cmd := "echo broken > /transcript.json; echo first"
		if step == 2 {
			if len(messages) != 4 || !strings.Contains(messages[3].Content, "已忽略") {
				t.Fatalf("坏 JSON 未回退 %+v", messages)
			}
			cmd = "echo second"
		}
		call := ToolCall{ID: fmt.Sprint(step), Type: "function", Function: command(cmd, 5)}
		return Reply{Message: Message{Role: "assistant", Calls: []ToolCall{call}}}, nil
	}
	_, err := a.Run(context.Background(), "测试")
	if err == nil || !strings.Contains(err.Error(), "上限") || step != 2 {
		t.Fatalf("未按上限退出 %v", err)
	}
	var history []Message
	if json.Unmarshal([]byte(read(t, a.transcript())), &history) != nil ||
		len(history) != 4 || validate(history) != nil || !strings.Contains(history[3].Content, "second") {
		t.Fatalf("退出后没有保存完整记录 %+v", history)
	}
}

func TestEmptyHistoryEdit(t *testing.T) {
	a := Agent{Dir: t.TempDir(), Editable: true}
	before, err := a.save([]Message{{Role: "assistant", Content: "旧摘要"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.edits(before); err != nil || got != nil {
		t.Fatal("没有修改时应保留原历史")
	}
	for _, content := range []string{"[]", "null"} {
		if err := os.WriteFile(a.transcript(), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := a.edits(before)
		if content == "[]" && (err != nil || got == nil || len(got) != 0) {
			t.Fatal("空数组代表主动清空历史")
		}
		if content == "null" && err == nil {
			t.Fatal("不应接受 null")
		}
	}
}

func TestHistoryRules(t *testing.T) {
	call := ToolCall{ID: "x", Type: "function", Function: command("true", 5)}
	msg := Message{Role: "assistant", Calls: []ToolCall{call}}
	result := Message{Role: "tool", CallID: "x", Content: "ok"}
	for _, bad := range [][]Message{
		{{Role: "system", Content: "改写系统提示"}}, {{Role: "user", Content: "改写任务"}},
		{msg}, {result}, {msg, {Role: "tool", CallID: "y"}}, {msg, result, result},
		{{Role: "assistant", Calls: []ToolCall{call, call}}, result, result},
	} {
		if validate(bad) == nil {
			t.Errorf("错误接受了 %+v", bad)
		}
	}
	if err := validate([]Message{msg, result, {Role: "assistant", Content: "总结"}}); err != nil {
		t.Fatal(err)
	}
}

func TestBashBoundaries(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "local-test-marker")
	a := lab(t)
	a.Editable = false
	if _, err := a.save([]Message{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command string
		timeout int
		want    string
	}{
		{`test -z "$OPENAI_API_KEY" && test ! -w /transcript.json && test ! -e /home && pwd`, 5, "exit=0\n/work"},
		{`test ! -e /etc/passwd && awk 'BEGIN { print 42 }'`, 5, "exit=0\n42"},
		{`printf '%010000d' 0`, 5, "[输出已截断]"},
		{"echo err >&2; exit 7", 5, "exit=7\nerr"},
		{"true", 61, "工具参数错误"},
		{"sleep 5", 1, "超时"},
	} {
		got, err := a.bash(context.Background(), command(tc.command, tc.timeout))
		if err != nil || !strings.Contains(got, tc.want) || len(got) > 8300 {
			t.Errorf("%s got=%.100q err=%v", tc.command, got, err)
		}
	}
}

func TestEstimate(t *testing.T) {
	u := &Usage{Input: 1_000_000, Output: 500_000}
	u.Details.Cached = 250_000
	p := Price{2, 1, 10}
	if cost := p.estimate(u); cost == nil || *cost != 6.75 {
		t.Fatalf("应只对未缓存输入按普通价格计费，得到 %v", cost)
	}
	p.Cached = -1
	if p.estimate(u) != nil || p.estimate(nil) != nil {
		t.Fatal("缺少计价信息时应省略金额")
	}
}
