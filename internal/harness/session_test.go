package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tool(id, cmd string) Reply {
	return Reply{Message: Message{Role: "assistant", Calls: []ToolCall{{ID: id, Type: "function", Function: command(cmd, 20)}}}}
}
func answer(text string) Reply { return Reply{Message: Message{Role: "assistant", Content: text}} }

func TestResumeAcrossBoundaries(t *testing.T) {
	a := lab(t)
	a.MaxTurns = 1
	ctx := context.Background()
	a.Model = func(context.Context, []Message) (Reply, error) {
		return tool("write", `printf x >> count; echo '[{"role":"assistant","content":"压缩"}]' > /transcript.json`), nil
	}
	if _, err := a.Run(ctx, "first"); err == nil {
		t.Fatal("应触发轮数限制")
	}
	s, err := Load(a.Dir)
	if err != nil || !s.Pending() || len(s.Turns[0].Fallback) != 2 {
		t.Fatal(s, err)
	}
	a.Model = func(_ context.Context, m []Message) (Reply, error) {
		if m[1].Content != "first" || m[2].Content != "压缩" {
			t.Fatal(m)
		}
		return answer("one"), nil
	}
	if _, err = a.Run(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if err = Compact(a.Dir); err != nil {
		t.Fatal(err)
	}
	a.MaxTurns = 2
	a.Model = func(_ context.Context, m []Message) (Reply, error) {
		if m[1].Content != "first" || m[2].Content != "one" || m[3].Content != "second" {
			t.Fatal("旧任务未压缩", m)
		}
		if len(m) == 4 {
			return tool("append", "printf y >> count"), nil
		}
		return answer("two"), nil
	}
	if _, err = a.Run(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(a.Dir, "work", "count")
	if read(t, file) != "xy" {
		t.Fatal("命令重复执行")
	}
	for _, redo := range []bool{false, true} {
		if err = Rewind(a.Dir, redo); err != nil {
			t.Fatal(err)
		}
		s, err = Load(a.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if (!redo && (len(s.Turns) != 1 || read(t, file) != "x")) || (redo && (len(s.Turns) != 2 || read(t, file) != "xy")) {
			t.Fatal("文件和对话未同步恢复")
		}
	}
	var totals Totals
	if err = totals.Add(a.Dir); err != nil || totals.Requests != 4 || totals.WithUsage != 0 {
		t.Fatal(totals, err)
	}
	if journal := read(t, filepath.Join(a.Dir, "journal.jsonl")); strings.Count(journal, `"type":"command"`) != 2 || !strings.Contains(journal, `"type":"edit"`) {
		t.Fatal("事件记录缺失")
	}
}

func TestInterruptedCommandIsNotReplayed(t *testing.T) {
	a := lab(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	marker := filepath.Join(a.Dir, "work", "started")
	a.Model = func(context.Context, []Message) (Reply, error) {
		return tool("id", "printf x >> started; sleep 12"), nil
	}
	done := make(chan error, 1)
	go func() { _, err := a.Run(ctx, "first"); done <- err }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("未开始命令")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := a.Run(ctx, "second"); err == nil || !strings.Contains(err.Error(), "使用中") {
		t.Fatal("并发写入未拒绝", err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("取消没有结束命令")
	}
	a.Model = func(_ context.Context, m []Message) (Reply, error) {
		if !strings.Contains(m[len(m)-1].Content, "完成情况未知") {
			t.Fatal("恢复缺少中断提示")
		}
		return answer("done"), nil
	}
	if _, err := a.Run(context.Background(), ""); err != nil || read(t, marker) != "x" {
		t.Fatal(err)
	}
}
func TestLongOutputSpool(t *testing.T) {
	a := lab(t)
	if _, err := a.save([]Message{}); err != nil {
		t.Fatal(err)
	}
	text, err := a.bash(context.Background(), command("seq 1 10000", 5))
	if err != nil {
		t.Fatal(err)
	}
	_, name, ok := strings.Cut(text, "[输出已截断] ")
	if !ok || !strings.HasPrefix(name, "/outputs/") {
		t.Fatal("缺少输出文件地址")
	}
	got, err := a.bash(context.Background(), command(fmt.Sprintf("test ! -w %s && tail -1 %s", name, name), 5))
	if err != nil || got != "exit=0\n10000\n" {
		t.Fatal(got, err)
	}
}
func TestWorkspaceCopyAndDiff(t *testing.T) {
	root, project := t.TempDir(), t.TempDir()
	for _, name := range []string{"a.go", "AGENTS.md", ".env", ".env.local", "private.key", ".git/config", ".freehand/session"} {
		path := filepath.Join(project, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("before\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".env", filepath.Join(project, "link")); err != nil {
		t.Fatal(err)
	}
	s, err := New(root, "magpie", "test", "edit", project)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := Dir(root, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Join(dir, "work"))
	if err != nil || len(files) != 2 || s.Instructions != "before\n" {
		t.Fatal(files, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "work", "a.go"), []byte("after\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(project, "a.go")) != "before\n" {
		t.Fatal("原始项目被改动")
	}
	if _, err = exec.LookPath("git"); err != nil {
		t.Skip("git 不可用")
	}
	var patch strings.Builder
	if err = Diff(context.Background(), dir, &patch); err != nil || !strings.Contains(patch.String(), "+after") {
		t.Fatal(patch.String(), err)
	}
	cmd := exec.Command("git", "apply", "--check", "-p2")
	cmd.Dir = project
	cmd.Stdin = strings.NewReader(patch.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("补丁无效 %s %v", out, err)
	}
}
