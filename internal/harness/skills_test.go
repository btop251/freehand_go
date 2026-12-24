package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectSkillsDiscoveryAndModelContext(t *testing.T) {
	src := t.TempDir()
	writeFixture(t, src, ".agents/skills/hello/SKILL.md", "---\nname: hello\ndescription: |\n  A friendly skill\n  with a second line.\n---\n\nSECRET BODY")
	writeFixture(t, src, ".agents/skills/invalid/SKILL.md", "---\nname: wrong\ndescription: invalid\n---\n")
	root := t.TempDir()
	s, err := New(root, "magpie", "test", "edit", src)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, s.ID)
	items, err := Skills(filepath.Join(dir, "work"))
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	if items[0].Name != "hello" || items[0].Path != "/work/.agents/skills/hello/SKILL.md" || items[0].Description != "A friendly skill with a second line." {
		t.Fatal(items)
	}
	a := Agent{Dir: dir, ModelID: "test", MaxTurns: 1, Model: func(_ context.Context, m []Message) (Reply, error) {
		if !strings.Contains(m[0].Content, items[0].Path) || !strings.Contains(m[0].Content, items[0].Description) || strings.Contains(m[0].Content, "SECRET BODY") {
			t.Fatal("skill metadata not isolated", m[0].Content)
		}
		return answer("done"), nil
	}}
	if _, err = a.Run(context.Background(), "use skill"); err != nil {
		t.Fatal(err)
	}
}

func TestProjectSkillsRejectSymlink(t *testing.T) {
	work := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(work, ".agents")); err != nil {
		t.Fatal(err)
	}
	if _, err := Skills(work); err == nil {
		t.Fatal("symlink should not be followed")
	}
}
