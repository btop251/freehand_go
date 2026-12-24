package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func (a Agent) transcript() string {
	return filepath.Join(a.Dir, "transcript.json")
}

// Bash 只能改这份快照。程序依旧持有提交前的历史，以便撤销无效修改。
func (a Agent) save(history []Message) ([]byte, error) {
	data, err := json.MarshalIndent(history, "", "  ")
	if err != nil {
		return nil, err
	}
	return data, atomicWrite(a.transcript(), data)
}

// nil 代表没有改动，空数组 [] 则是一次有效的全部清空。
func (a Agent) edits(before []byte) ([]Message, error) {
	if !a.Editable {
		return nil, nil
	}
	f, err := os.Open(a.transcript())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const maxBytes = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if bytes.Equal(before, raw) {
		return nil, nil
	}
	if len(raw) > maxBytes {
		return nil, fmt.Errorf("修改后的历史超过 1 MiB")
	}
	var history []Message
	if json.Unmarshal(raw, &history) != nil || history == nil {
		return nil, fmt.Errorf("历史必须是 JSON 消息数组")
	}
	if err := validate(history); err != nil {
		return nil, err
	}
	return history, nil
}

// 可编辑部分只允许 assistant 摘要，或一组工具调用和逐一匹配的结果。
func validate(history []Message) error {
	for i := 0; i < len(history); i++ {
		m := history[i]
		if m.Role != "assistant" || m.CallID != "" || (len(m.Calls) == 0 && m.Content == "") {
			return fmt.Errorf("第 %d 条应为助手消息，不能改写原始任务和系统提示", i+1)
		}
		if !validCalls(m.Calls) {
			return fmt.Errorf("第 %d 条的工具调用缺少标识或标识重复", i+1)
		}
		for _, call := range m.Calls {
			i++
			if i == len(history) || history[i].Role != "tool" ||
				history[i].CallID != call.ID || len(history[i].Calls) > 0 {
				return fmt.Errorf("工具调用缺少匹配的结果")
			}
		}
	}
	return nil
}

func validCalls(calls []ToolCall) bool {
	seen := make(map[string]bool)
	for _, c := range calls {
		if c.Type != "function" || c.ID == "" || seen[c.ID] || c.Function.Name == "" {
			return false
		}
		seen[c.ID] = true
	}
	return true
}
