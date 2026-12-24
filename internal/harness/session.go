package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Turn is one user request, including all model/tool exchanges needed for it.
// Only History in the current turn is exposed to the sandbox for editing.
type Turn struct {
	Task     string    `json:"task"`
	History  []Message `json:"history"`
	Done     bool      `json:"done"`
	Fallback []Message `json:"fallback,omitempty"`
	Feedback string    `json:"feedback,omitempty"`
}

type Session struct {
	ID            string    `json:"id"`
	Provider      string    `json:"provider"`
	ModelID       string    `json:"model"`
	BaseURL       string    `json:"api_base,omitempty"`
	Memory        string    `json:"memory"`
	Workspace     string    `json:"workspace,omitempty"`
	Instructions  string    `json:"instructions,omitempty"`
	Updated       time.Time `json:"updated"`
	Turns         []Turn    `json:"turns"`
	CompactBefore int       `json:"compact_before,omitempty"`
}

func (s Session) Pending() bool { return len(s.Turns) > 0 && !s.Turns[len(s.Turns)-1].Done }

// ForExport keeps host paths, instructions and recovery data private. Only
// include the command history if explicitly requested. The record is read-only.
func (s Session) ForExport(withTools bool) Session {
	out := Session{ID: s.ID, Provider: s.Provider, ModelID: s.ModelID, Memory: s.Memory, Updated: s.Updated, Turns: make([]Turn, len(s.Turns))}
	for i, t := range s.Turns {
		history := []Message{}
		if withTools {
			history = t.History
		} else if t.Done && len(t.History) > 0 {
			last := t.History[len(t.History)-1]
			if last.Role == "assistant" && len(last.Calls) == 0 {
				history = []Message{last}
			}
		}
		out.Turns[i] = Turn{Task: t.Task, History: history, Done: t.Done}
	}
	return out
}
func (s Session) Title() string {
	if len(s.Turns) == 0 {
		return "新会话"
	}
	title := []rune(strings.Join(strings.Fields(s.Turns[0].Task), " "))
	if len(title) > 48 {
		return string(title[:48]) + "…"
	}
	return string(title)
}
func (s Session) messages() []Message {
	sys := prompt
	if s.Instructions != "" {
		sys += "\n用户指定项目的 AGENTS.md\n" + s.Instructions
	}
	msgs := []Message{{Role: "system", Content: sys}}
	for i, t := range s.Turns {
		if !t.Done && i != len(s.Turns)-1 {
			continue
		}
		msgs = append(msgs, Message{Role: "user", Content: t.Task})
		if i < s.CompactBefore && t.Done && len(t.History) > 0 {
			msgs = append(msgs, t.History[len(t.History)-1])
		} else {
			msgs = append(msgs, t.History...)
		}
		if i == len(s.Turns)-1 && t.Feedback != "" && len(t.History) > 0 {
			msgs[len(msgs)-1].Content += "\n[运行时] " + t.Feedback
		}
	}
	return msgs
}

// Keep private state separate from the editable transcript. Atomic replacement
// allows readers to inspect the last completed checkpoint during a live run.
func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".save-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func (s *Session) persist(dir string) error {
	s.Updated = time.Now()
	// Keep the index and message bodies in a single atomic write. Older
	// readers ignore the extra key, newer lists can stop at the first field.
	data, err := json.Marshal(struct {
		Index Summary `json:"index"`
		*Session
	}{s.summary(), s})
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, "state.json"), data)
}
func (s *Session) save(dir string) error {
	if err := s.persist(dir); err != nil {
		return err
	}
	h := []Message{}
	if len(s.Turns) > 0 {
		h = s.Turns[len(s.Turns)-1].History
	}
	_, err := (Agent{Dir: dir}).save(h)
	return err
}

// flock is released by the kernel even after a process crash.
func lock(dir string) (*os.File, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("会话正在使用中，%w", err)
	}
	return f, nil
}

var validID = regexp.MustCompile(`^(edit|append)-[0-9]+$`)

func Dir(root, id string) (string, error) {
	if !validID.MatchString(id) {
		return "", errors.New("无效的会话 ID")
	}
	path := filepath.Join(root, id)
	if fi, err := os.Lstat(path); err != nil || !fi.IsDir() {
		return "", errors.New("会话不存在")
	}
	return path, nil
}
func Load(dir string) (Session, error) {
	var s Session
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return s, err
	}
	if json.Unmarshal(data, &s) != nil || s.ID != filepath.Base(dir) || (s.Memory != "edit" && s.Memory != "append") {
		return s, errors.New("会话记录损坏")
	}
	for _, t := range s.Turns {
		if validate(t.History) != nil || validate(t.Fallback) != nil || t.Done && len(t.History) == 0 {
			return s, errors.New("会话消息不完整")
		}
	}
	return s, nil
}

// Legacy experiments lack the original task. Preserve their data as read-only.
func Inspect(root, id string) (Session, error) {
	dir, err := Dir(root, id)
	if err != nil {
		return Session{}, err
	}
	s, err := Load(dir)
	if !os.IsNotExist(err) {
		return s, err
	}
	path := filepath.Join(dir, "transcript.json")
	data, e := os.ReadFile(path)
	if e != nil {
		return s, e
	}
	var history []Message
	if json.Unmarshal(data, &history) != nil || validate(history) != nil {
		return s, errors.New("旧版记录不可读")
	}
	fi, e := os.Stat(path)
	if e != nil {
		return s, e
	}
	return Session{ID: id, Provider: "legacy", Memory: strings.Split(id, "-")[0], Updated: fi.ModTime(), Turns: []Turn{{Task: "早期实验 · 未保存原始任务", History: history, Done: true}}}, nil
}

type Summary struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Provider string    `json:"provider"`
	ModelID  string    `json:"model"`
	Updated  time.Time `json:"updated"`
	Pending  bool      `json:"pending"`
	Count    int       `json:"count"`
}

func (s Session) summary() Summary {
	return Summary{s.ID, s.Title(), s.Provider, s.ModelID, s.Updated, s.Pending(), len(s.Turns)}
}

func readSummary(root, id string) (Summary, error) {
	f, err := os.Open(filepath.Join(root, id, "state.json"))
	if err == nil {
		defer f.Close()
		dec := json.NewDecoder(io.LimitReader(f, 8192))
		first, _ := dec.Token()
		key, _ := dec.Token()
		var index Summary
		if first == json.Delim('{') && key == "index" && dec.Decode(&index) == nil && index.ID == id {
			return index, nil
		}
	}
	// Old sessions and the original transcripts have no inline index.
	s, err := Inspect(root, id)
	return s.summary(), err
}

func List(root string) ([]Summary, error) {
	items, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	out := []Summary{}
	for _, f := range items {
		if !f.IsDir() || !validID.MatchString(f.Name()) {
			continue
		}
		s, err := readSummary(root, f.Name())
		if err != nil {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out, nil
}
func Latest(root string) (string, error) {
	items, err := List(root)
	if err != nil {
		return "", err
	}
	for _, s := range items {
		if s.Provider != "demo" && s.Provider != "legacy" && s.Count > 0 {
			return s.ID, nil
		}
	}
	return "", errors.New("没有可恢复的真实模型会话")
}

// Fork creates an independent copy of the current state and work files.
func Fork(root, id string) (Session, error) {
	dir, err := Dir(root, id)
	if err != nil {
		return Session{}, err
	}
	f, err := lock(dir)
	if err != nil {
		return Session{}, err
	}
	defer f.Close()
	s, err := Load(dir)
	if err != nil {
		return Session{}, err
	}
	dst, err := os.MkdirTemp(root, s.Memory+"-")
	if err != nil {
		return Session{}, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(dst)
		}
	}()
	if err = os.WriteFile(filepath.Join(dst, ".gitignore"), []byte("*\n"), 0600); err != nil {
		return Session{}, err
	}
	for _, name := range []string{"work", "base", "outputs"} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return Session{}, err
		}
		if err = copyTree(path, filepath.Join(dst, name), nil); err != nil {
			return Session{}, err
		}
	}
	s.ID = filepath.Base(dst)
	if err = s.save(dst); err != nil {
		return Session{}, err
	}
	ok = true
	return s, nil
}

func Compact(dir string) error {
	f, err := lock(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	s, err := Load(dir)
	if err != nil {
		return err
	}
	s.CompactBefore = len(s.Turns)
	if s.Pending() {
		s.CompactBefore--
	}
	return s.persist(dir)
}
