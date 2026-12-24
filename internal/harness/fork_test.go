package harness

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestForkAndMultipleUndoRedo(t *testing.T) {
	root := t.TempDir()
	s, err := New(root, "magpie", "test", "edit", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, s.ID)
	a := Agent{Dir: dir, ModelID: "test", MaxTurns: 2, Model: func(_ context.Context, messages []Message) (Reply, error) {
		return answer(messages[len(messages)-1].Content), nil
	}}
	path := filepath.Join(dir, "work", "file")
	for _, value := range []string{"one", "two", "three"} {
		if _, err = a.Run(context.Background(), value); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fork, err := Fork(root, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fork.ID == s.ID || len(fork.Turns) != 3 {
		t.Fatal(fork)
	}
	if err = os.WriteFile(filepath.Join(root, fork.ID, "work", "file"), []byte("fork"), 0600); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != "three" {
		t.Fatal("fork shares files with original")
	}
	for _, want := range []string{"two", "one"} {
		if err = Rewind(dir, false); err != nil {
			t.Fatal(err)
		}
		if read(t, path) != want {
			t.Fatalf("undo want %s", want)
		}
	}
	for _, want := range []string{"two", "three"} {
		if err = Rewind(dir, true); err != nil {
			t.Fatal(err)
		}
		if read(t, path) != want {
			t.Fatalf("redo want %s", want)
		}
	}
	if read(t, filepath.Join(root, fork.ID, "work", "file")) != "fork" {
		t.Fatal("original modified fork")
	}
}
