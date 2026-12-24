package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixture(t *testing.T, root, name, value string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCustomImportExclusions(t *testing.T) {
	src := t.TempDir()
	store := filepath.Join(src, "runs")
	writeFixture(t, src, ".freehandignore", "# examples\n*.private\nteam/reports/\nAGENTS.md\n")
	writeFixture(t, src, "team/public.go", "package team")
	writeFixture(t, src, "reports/data.txt", "public")
	for _, name := range []string{"AGENTS.md", "team/reports/data.txt", "team/a.private", "a.private", "runs/old.txt", "auth.PEM", "nested/.env.local", "test.log", "secrets.json", ".docker/config.json", "nested/app.local.json", "other/.git-credentials"} {
		writeFixture(t, src, name, "must-stay-local")
	}
	s, err := New(store, "demo", "offline", "edit", src)
	if err != nil {
		t.Fatal(err)
	}
	if s.Instructions != "" {
		t.Fatal("excluded instructions reached the prompt")
	}
	for _, tree := range []string{"base", "work"} {
		path := filepath.Join(store, s.ID, tree)
		if read(t, filepath.Join(path, "reports/data.txt")) != "public" {
			t.Fatal("overbroad rule")
		}
		var files []string
		err := filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				rel, _ := filepath.Rel(path, p)
				files = append(files, rel)
			}
			return nil
		})
		if err != nil || strings.Join(files, ",") != "reports/data.txt,team/public.go" {
			t.Fatalf("unexpected import %v %v", files, err)
		}
	}
}

func TestInvalidImportRulesFailClosed(t *testing.T) {
	project, root := t.TempDir(), t.TempDir()
	for _, p := range []string{"../escape", "!secret", "*.txt\n[", "**/nested", "/abs"} {
		writeFixture(t, project, ".freehandignore", p)
		if _, err := New(root, "demo", "offline", "edit", project); err == nil {
			t.Fatalf("unexpectedly accepted %q", p)
		}
	}
	path := filepath.Join(project, ".freehandignore")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("rules", path); err != nil {
		t.Fatal(err)
	}
	if _, err := New(root, "demo", "offline", "edit", project); err == nil {
		t.Fatal("symlink accepted")
	}
	t.Setenv("HOME", t.TempDir())
	if _, err := New(root, "demo", "offline", "edit", os.Getenv("HOME")); err == nil {
		t.Fatal("should not import entire home")
	}
	dirs, err := os.ReadDir(root)
	if err != nil || len(dirs) != 0 {
		t.Fatal("failed imports should leave no snapshots")
	}
}

func TestSessionExportSeparation(t *testing.T) {
	s := Session{Workspace: "private-path", Instructions: "private-instructions", Turns: []Turn{
		{Task: "hello", History: []Message{tool("a", "private-command").Message, {Role: "tool", CallID: "a", Content: "private-output"}, answer("answer").Message}, Done: true, Feedback: "private-feedback", Fallback: []Message{answer("private-recovery").Message}},
		{Task: "interrupted", History: []Message{answer("private-intermediate").Message}},
	}}
	for _, full := range []bool{true, false} {
		data, err := json.Marshal(s.ForExport(full))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"hello", "answer", "interrupted"} {
			if !strings.Contains(string(data), want) {
				t.Fatalf("missing %q", want)
			}
		}
		for _, field := range []string{"private-path", "private-instructions", "private-recovery", "private-feedback"} {
			if strings.Contains(string(data), field) {
				t.Fatalf("leak of %q", field)
			}
		}
		if strings.Contains(string(data), "private-command") != full || strings.Contains(string(data), "private-output") != full || strings.Contains(string(data), "private-intermediate") != full {
			t.Fatal("wrong detail level")
		}
	}
	if len(s.Turns[0].History) != 3 || s.Turns[0].Feedback == "" {
		t.Fatal("export mutated original session")
	}
}

func TestSummaryCompatibility(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, "magpie", "local", "edit", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, s.ID)
	s.Turns = []Turn{{Task: "Example title", History: []Message{answer(strings.Repeat("x", 1<<20)).Message}}}
	if err = s.persist(dir); err != nil {
		t.Fatal(err)
	}
	index, err := readSummary(root, s.ID)
	if err != nil || index.Title != "Example title" || !index.Pending || index.Count != 1 {
		t.Fatal(index, err)
	}
	s.ID = "edit-103"
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, s.ID+"/state.json", string(data))
	writeFixture(t, root, "append-102/transcript.json", "[]")
	list, err := List(root)
	if err != nil || len(list) != 3 {
		t.Fatal(list, err)
	}
}

func BenchmarkSessionList(b *testing.B) {
	root := b.TempDir()
	for i := 0; i < 10; i++ {
		s, err := New(root, "magpie", "local", "edit", "")
		if err != nil {
			b.Fatal(err)
		}
		s.Turns = []Turn{{Task: fmt.Sprintf("task %d", i), History: []Message{answer(strings.Repeat("x", 1<<20)).Message}}}
		if err = s.persist(filepath.Join(root, s.ID)); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		items, err := List(root)
		if err != nil || len(items) != 10 {
			b.Fatal(err)
		}
	}
}
