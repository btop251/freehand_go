package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func New(root, provider, modelID, memory, workspace string) (Session, error) {
	s := Session{Provider: provider, ModelID: modelID, Memory: memory, Turns: []Turn{}}
	if memory != "edit" && memory != "append" {
		return s, errors.New("无效的历史策略")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return s, err
	}
	fi, err := os.Lstat(root)
	if err != nil || !fi.IsDir() {
		return s, errors.New("会话根路径必须为普通目录")
	}
	dir, err := os.MkdirTemp(root, memory+"-")
	if err != nil {
		return s, err
	}
	s.ID = filepath.Base(dir)
	ready := false
	defer func() {
		if !ready {
			os.RemoveAll(dir)
		}
	}()
	work := filepath.Join(dir, "work")
	// Protect custom --home locations inside another checkout as well.
	if err = os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0600); err != nil {
		return s, err
	}
	if workspace != "" {
		src, err := filepath.Abs(workspace)
		if err != nil {
			return s, err
		}
		s.Workspace, err = filepath.EvalSymlinks(src)
		if err != nil {
			return s, err
		}
		storage, err := filepath.Abs(root)
		if err != nil {
			return s, err
		}
		storage, err = filepath.EvalSymlinks(storage)
		if err != nil {
			return s, err
		}
		if storage == s.Workspace {
			return s, errors.New("不能将会话存储目录本身作为项目导入")
		}
		home, _ := os.UserHomeDir()
		home, _ = filepath.EvalSymlinks(home)
		if s.Workspace == "/" || s.Workspace == home {
			return s, errors.New("请选择具体项目，不能导入整个根目录或用户家目录")
		}
		rules, err := readRules(s.Workspace, storage)
		if err != nil {
			return s, err
		}
		base := filepath.Join(dir, "base")
		if err = copyTree(s.Workspace, base, rules); err != nil {
			return s, err
		}
		if err = copyTree(base, work, nil); err != nil {
			return s, err
		}
		if raw, err := os.ReadFile(filepath.Join(base, "AGENTS.md")); err == nil {
			if len(raw) > 64<<10 {
				return s, errors.New("AGENTS.md 超过 64 KiB")
			}
			s.Instructions = string(raw)
		}
	} else if err = os.Mkdir(work, 0700); err != nil {
		return s, err
	}
	if err = s.save(dir); err != nil {
		return s, err
	}
	ready = true
	return s, nil
}

// Snapshots never follow links. Work is always a private copy, never the source.
func copyTree(src, dst string, rules *importRules) error {
	importing := rules != nil
	left := int64(256 << 20)
	count := 0
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." && !d.IsDir() {
			return fmt.Errorf("需要目录 %s", src)
		}
		if importing && rel != "." && rules.skip(path, rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		dest := filepath.Join(dst, rel)
		count++
		if count > 20000 {
			return errors.New("工作区超过 20000 个条目")
		}
		if d.IsDir() {
			return os.Mkdir(dest, 0700)
		}
		if !d.Type().IsRegular() {
			if !importing && d.Type()&os.ModeSymlink != 0 {
				link, err := os.Readlink(path)
				if err != nil {
					return err
				}
				return os.Symlink(link, dest)
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > left {
			return errors.New("工作区超过 256 MiB")
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|info.Mode().Perm()&0100)
		if err != nil {
			in.Close()
			return err
		}
		n, err := io.Copy(out, io.LimitReader(in, left+1))
		closeErr := out.Close()
		inErr := in.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if inErr != nil {
			return inErr
		}
		left -= n
		if left < 0 {
			return errors.New("工作区超过 256 MiB")
		}
		return nil
	})
}

// Store one undo/redo point including both the model view and the private files.
func checkpoint(dir, name string) error {
	tmp, err := os.MkdirTemp(dir, ".checkpoint-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return err
	}
	if err = atomicWrite(filepath.Join(tmp, "state.json"), data); err != nil {
		return err
	}
	if err = copyTree(filepath.Join(dir, "work"), filepath.Join(tmp, "work"), nil); err != nil {
		return err
	}
	target := filepath.Join(dir, name)
	if _, err = os.Stat(target); err == nil {
		stack := filepath.Join(dir, name+"-history")
		if err = os.MkdirAll(stack, 0700); err != nil {
			return err
		}
		if err = os.Rename(target, filepath.Join(stack, fmt.Sprintf("%020d", time.Now().UnixNano()))); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(tmp, target)
}

func Rewind(dir string, redo bool) error {
	f, err := lock(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	from, to := "undo", "redo"
	if redo {
		from, to = to, from
	}
	src := filepath.Join(dir, from)
	raw, err := os.ReadFile(filepath.Join(src, "state.json"))
	if err != nil {
		return errors.New("没有可用的恢复点")
	}
	if err = checkpoint(dir, to); err != nil {
		return err
	}
	work := filepath.Join(dir, "work")
	old := filepath.Join(src, "previous")
	if err = os.Rename(work, old); err != nil {
		return err
	}
	if err = os.Rename(filepath.Join(src, "work"), work); err != nil {
		os.Rename(old, work)
		return err
	}
	if err = atomicWrite(filepath.Join(dir, "state.json"), raw); err != nil {
		os.Rename(work, filepath.Join(src, "work"))
		os.Rename(old, work)
		return err
	}
	s, err := Load(dir)
	if err != nil {
		return err
	}
	if err = s.save(dir); err != nil {
		return err
	}
	if err = os.RemoveAll(src); err != nil {
		return err
	}
	stack := filepath.Join(dir, from+"-history")
	items, err := os.ReadDir(stack)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var names []string
	for _, item := range items {
		if item.IsDir() && !strings.HasPrefix(item.Name(), ".") {
			names = append(names, item.Name())
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return os.Rename(filepath.Join(stack, names[len(names)-1]), src)
}

func Diff(ctx context.Context, dir string, w io.Writer) error {
	f, err := lock(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = os.Stat(filepath.Join(dir, "base")); err != nil {
		return errors.New("只有通过 --workspace 创建的会话才有原始项目快照")
	}
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-index", "--binary", "--no-ext-diff", "--no-textconv", "--no-color", "--", "base", "work")
	cmd.Dir = dir
	cmd.Stdout = w
	cmd.Stderr = os.Stderr
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_DIR=/dev/null"}
	err = cmd.Run()
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
		return nil
	}
	return err
}
