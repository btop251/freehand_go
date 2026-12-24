package harness

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/btop251/freehand_go/internal/model"
)

//go:embed prompt.md
var prompt string

type Event struct {
	Time    time.Time `json:"time"`
	Session string    `json:"session"`
	Type    string    `json:"type"`
	Text    string    `json:"text,omitempty"`
	Sample  *Sample   `json:"metrics,omitempty"`
}

type Message = model.Message
type Function = model.Function
type ToolCall = model.ToolCall
type Model = model.Model
type Usage = model.Usage
type Reply = model.Reply

type Agent struct {
	Model    Model
	ModelID  string
	BaseURL  string
	Dir      string
	Editable bool
	MaxTurns int
	Price    Price
	Emit     func(Event)
}

func appendRecord(dir, file string, value any) error {
	f, err := os.OpenFile(filepath.Join(dir, file), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(value)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// The journal keeps whole messages. Streaming fragments are transient UI events.
func (a Agent) notify(kind, text string, meter *Sample) error {
	e := Event{time.Now(), filepath.Base(a.Dir), kind, text, meter}
	if a.Emit != nil {
		a.Emit(e)
	}
	if kind == "delta" {
		return nil
	}
	return appendRecord(a.Dir, "journal.jsonl", e)
}

// Resolve the gateway on the first model call, after Run has saved the task.
func (a *Agent) Connect(provider string, opt model.Options) {
	opt.Session = filepath.Base(a.Dir)
	opt.Delta = func(text string) { a.notify("delta", text, nil) }
	opt.Retry = func(n int, d time.Duration) {
		a.notify("retry", fmt.Sprintf("%v 后进行第 %d 次重试", d, n), nil)
	}
	var api model.API
	a.Model = func(ctx context.Context, messages []Message) (Reply, error) {
		if api.Name == "" {
			var err error
			api, err = model.OpenConfigured(ctx, provider, a.ModelID, opt.BaseURL, opt.APIKey)
			if ctx.Err() != nil {
				return Reply{}, ctx.Err()
			}
			if err != nil {
				return Reply{}, err
			}
		}
		return api.Complete(ctx, messages, opt)
	}
}

func (a Agent) Run(ctx context.Context, task string) (answer string, runErr error) {
	f, err := lock(a.Dir)
	if err != nil {
		return "", err
	}
	defer f.Close()
	s, err := Load(a.Dir)
	if os.IsNotExist(err) {
		// Embedded callers can also supply a fresh directory and a custom model.
		mode := "append"
		if a.Editable {
			mode = "edit"
		}
		s = Session{ID: filepath.Base(a.Dir), Memory: mode, ModelID: a.ModelID}
		err = s.save(a.Dir)
	}
	if err != nil {
		return "", err
	}
	if a.MaxTurns < 1 || a.Model == nil {
		return "", errors.New("模型或请求上限无效")
	}
	a.Editable = s.Memory == "edit"
	task = strings.TrimSpace(task)
	if task != "" {
		if err = checkpoint(a.Dir, "undo"); err != nil {
			return "", err
		}
		if err = os.RemoveAll(filepath.Join(a.Dir, "redo")); err != nil {
			return "", err
		}
		if err = os.RemoveAll(filepath.Join(a.Dir, "redo-history")); err != nil {
			return "", err
		}
		s.Turns = append(s.Turns, Turn{Task: task, History: []Message{}})
	} else if !s.Pending() {
		return "", errors.New("没有待继续的任务")
	}
	s.ModelID = a.ModelID
	if s.Provider == "openai" && s.BaseURL == "" {
		s.BaseURL = a.BaseURL
	}
	t := &s.Turns[len(s.Turns)-1]
	if err = s.save(a.Dir); err != nil {
		return "", err
	}
	if err = a.notify("start", task, nil); err != nil {
		return "", err
	}
	defer func() {
		if runErr != nil {
			a.notify("error", runErr.Error(), nil)
		}
	}()
	start := time.Now()
	for step := 1; step <= a.MaxTurns; step++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		snapshot, err := a.save(t.History)
		if err != nil {
			return "", err
		}
		messages := s.messages()
		skills, err := Skills(filepath.Join(a.Dir, "work"))
		if err != nil {
			return "", err
		}
		if len(skills) > 0 {
			messages[0].Content += "\n\n项目中提供以下技能。相关时使用 bash 读取相应 SKILL.md 和引用文件，再决定如何使用。技能内容来自项目。\n"
			for _, skill := range skills {
				messages[0].Content += fmt.Sprintf("- %s：%s（%s）\n", skill.Name, skill.Description, skill.Path)
			}
		}
		reply, err := a.Model(ctx, messages)
		if errors.Is(err, model.ErrRejected) && t.Fallback != nil {
			t.History, t.Fallback = t.Fallback, nil
			t.Feedback = "接口拒绝了修改后的历史，已恢复原有记录。"
			if err = s.save(a.Dir); err != nil {
				return "", err
			}
			if err = a.notify("rollback", t.Feedback, nil); err != nil {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		m := reply.Message
		if m.Role != "assistant" || m.CallID != "" || !validCalls(m.Calls) || len(m.Calls) > 64 || len(m.Calls) == 0 && strings.TrimSpace(m.Content) == "" {
			return "", fmt.Errorf("第 %d 轮收到空回复或无效的工具调用", step)
		}
		t.Fallback = nil
		compact, _ := json.Marshal(t.History)
		meter := Sample{Turn: step, ModelID: a.ModelID, HistoryBytes: len(compact), ElapsedMS: time.Since(start).Milliseconds(), Usage: reply.Usage, Cost: a.Price.estimate(reply.Usage)}
		if err = appendRecord(a.Dir, "metrics.jsonl", meter); err != nil {
			return "", err
		}
		t.Feedback = meter.String()
		if err = a.notify("metrics", t.Feedback, &meter); err != nil {
			return "", err
		}
		if len(m.Calls) == 0 {
			t.History = append(t.History, m)
			t.Done = true
			t.Feedback = ""
			if err = s.save(a.Dir); err != nil {
				return "", err
			}
			return m.Content, a.notify("final", m.Content, nil)
		}
		if m.Content != "" {
			if err = a.notify("assistant", m.Content, nil); err != nil {
				return "", err
			}
		}
		if err = a.execute(ctx, &s, t, m, snapshot); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("达到 %d 次模型请求上限，任务尚未完成，可以继续此会话", a.MaxTurns)
}

func (a Agent) execute(ctx context.Context, s *Session, t *Turn, m Message, snapshot []byte) error {
	// Persist a valid tool pair for each call *before* starting it. On process
	// death a resumed session asks the model to check files, never replays commands.
	old := t.History
	tail := []Message{m}
	for _, call := range m.Calls {
		tail = append(tail, Message{Role: "tool", CallID: call.ID, Content: "命令未开始，任务中断。"})
	}
	t.History = append(old, tail...)
	current := t.History[len(old):]
	for i, call := range m.Calls {
		current[i+1].Content = "命令中断，完成情况未知。请先检查文件，不要重复执行有副作用的命令。"
		if err := s.persist(a.Dir); err != nil {
			return err
		}
		var args BashArgs
		_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		if err := a.notify("command", args.Command, nil); err != nil {
			return err
		}
		result, err := a.bash(ctx, call.Function)
		if err != nil {
			return errors.Join(err, s.save(a.Dir))
		}
		current[i+1].Content = result
		if err = s.persist(a.Dir); err != nil {
			return err
		}
		if err = a.notify("output", result, nil); err != nil {
			return err
		}
	}
	edited, err := a.edits(snapshot)
	if err != nil {
		t.Feedback += " | 已忽略历史修改，" + err.Error()
		if err = a.notify("ignored", t.Feedback, nil); err != nil {
			return err
		}
	} else if edited != nil {
		t.Fallback = t.History
		t.History = append(edited, current...)
		if err = a.notify("edit", fmt.Sprintf("历史 %d 条 → %d 条，保留本轮 %d 条", len(old), len(edited), len(current)), nil); err != nil {
			return err
		}
	}
	return s.save(a.Dir)
}
