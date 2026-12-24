package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// 只模拟模型决策。第 3 轮必须从真实工具结果中读取答案。
func Demo() (string, Model) {
	commands := []string{
		"seq 1 1000 | tee numbers.txt",
		`if test -w /transcript.json; then
  echo '[{"role":"assistant","content":"已将 1 到 1000 存入 numbers.txt。"}]' > /transcript.json
fi
awk '{s+=$1} END {print s}' numbers.txt`,
	}
	step := 0
	return "列出 1 到 1000 并保存到 numbers.txt，然后从该文件求和。", func(_ context.Context, messages []Message) (Reply, error) {
		last := messages[len(messages)-1]
		if step > 0 && !strings.HasPrefix(last.Content, "exit=0\n") {
			return Reply{}, fmt.Errorf("演示命令失败 %s", last.Content)
		}
		if step == len(commands) {
			result, _, _ := strings.Cut(strings.TrimPrefix(last.Content, "exit=0\n"), "\n")
			return Reply{Message: Message{Role: "assistant", Content: "求和结果为 " + result}}, nil
		}
		args, _ := json.Marshal(BashArgs{Command: commands[step], Timeout: 5})
		step++
		call := ToolCall{ID: fmt.Sprintf("demo-%d", step), Type: "function", Function: Function{Name: "bash", Arguments: string(args)}}
		return Reply{Message: Message{Role: "assistant", Calls: []ToolCall{call}}}, nil
	}
}
