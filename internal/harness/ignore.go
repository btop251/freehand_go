package harness

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// These names are always omitted from imports, regardless of project rules.
func excluded(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case ".git", ".freehand", ".freehandignore", "node_modules", ".venv", ".ssh", ".aws",
		".gnupg", ".kube", ".docker", ".config", ".codex", ".idea", ".vscode", ".netrc",
		".npmrc", ".pypirc", ".git-credentials", ".env", "id_rsa", "id_dsa", "id_ecdsa",
		"id_ed25519", "credentials.json", "connection.json", "secrets.json", "config.local.json", "go_freehand", "freehand_go":
		return true
	}
	switch filepath.Ext(name) {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".kdbx", ".log", ".jsonl":
		return true
	}
	return strings.HasPrefix(name, ".env.") || strings.HasPrefix(name, ".connection-") || strings.HasSuffix(name, ".local.json") || strings.HasSuffix(name, ".local.md")
}

type importRules struct {
	storage  string
	patterns []string
}

// Rules without a slash match basenames at any depth. Others match paths
// relative to the imported root. A match on a directory prunes its subtree.
func readRules(src, storage string) (*importRules, error) {
	rules := &importRules{storage: storage}
	path := filepath.Join(src, ".freehandignore")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return rules, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, errors.New(".freehandignore 必须是 64 KiB 以内的普通文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	for line := 1; scan.Scan(); line++ {
		p := strings.TrimSpace(scan.Text())
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		p = strings.TrimSuffix(p, "/")
		if _, err := filepath.Match(p, ""); err != nil || !filepath.IsLocal(p) || filepath.Clean(p) != p || strings.HasPrefix(p, "!") || strings.Contains(p, "**") {
			return nil, fmt.Errorf(".freehandignore 第 %d 行规则无效，请使用相对路径和简单通配符", line)
		}
		rules.patterns = append(rules.patterns, p)
	}
	return rules, scan.Err()
}

func (r *importRules) skip(path, rel string) bool {
	name := filepath.Base(path)
	if path == r.storage || excluded(name) {
		return true
	}
	for _, pattern := range r.patterns {
		match := name
		if strings.Contains(pattern, "/") {
			match = rel
		}
		if yes, _ := filepath.Match(pattern, match); yes {
			return true
		}
	}
	return false
}
