package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type BashArgs struct {
	Command string `json:"command"`
	Timeout int    `json:"timeout_s"`
}

// Keep a bounded preview and spool only long output. A running command cannot
// read its own spool file through the read-only /outputs mount.
const previewBytes = 8192
const outputLimit = 16 << 20

type outputBuffer struct {
	dir     string
	preview bytes.Buffer
	file    *os.File
	size    int
	err     error
}

func (b *outputBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.err != nil || b.size > outputLimit {
		return n, nil
	}
	if b.file == nil && b.size+n > previewBytes {
		b.file, b.err = os.CreateTemp(b.dir, "out-*.log")
		if b.err == nil {
			_, b.err = b.file.Write(b.preview.Bytes())
		}
	}
	if b.err == nil && b.file != nil {
		_, b.err = b.file.Write(p[:min(n, outputLimit-b.size)])
	}
	b.preview.Write(p[:min(n, previewBytes-b.preview.Len())])
	b.size += n
	return n, nil
}
func (b *outputBuffer) finish() (string, error) {
	text := strings.ToValidUTF8(b.preview.String(), "�")
	if b.file != nil {
		defer os.Remove(b.file.Name())
		if err := b.file.Close(); err != nil {
			return "", err
		}
		if b.err == nil {
			name := filepath.Base(b.file.Name())
			if err := os.Rename(b.file.Name(), filepath.Join(b.dir, "outputs", name)); err != nil {
				return "", err
			}
			text += "\n[输出已截断] /outputs/" + name
			if b.size > outputLimit {
				text += "（仅前 16 MiB）"
			}
		}
	}
	return text, b.err
}

func (a Agent) bash(ctx context.Context, call Function) (string, error) {
	var args BashArgs
	if call.Name != "bash" || json.Unmarshal([]byte(call.Arguments), &args) != nil || strings.TrimSpace(args.Command) == "" || strings.ContainsRune(args.Command, 0) || args.Timeout < 1 || args.Timeout > 60 {
		return "工具参数错误，bash 需要非空 command 和 1 到 60 的整数 timeout_s", nil
	}
	outputs := filepath.Join(a.Dir, "outputs")
	if err := os.MkdirAll(outputs, 0700); err != nil {
		return "", err
	}
	commandCtx, cancel := context.WithTimeout(ctx, time.Duration(args.Timeout)*time.Second)
	defer cancel()
	bind := "--ro-bind"
	if a.Editable {
		bind = "--bind"
	}
	cmd := exec.CommandContext(commandCtx, "bwrap",
		"--unshare-all", "--new-session", "--die-with-parent", "--cap-drop", "ALL",
		"--ro-bind", "/usr", "/usr", "--ro-bind", "/bin", "/bin",
		"--ro-bind", "/lib", "/lib", "--ro-bind-try", "/lib64", "/lib64",
		// Debian and Ubuntu route /usr/bin/awk through this single link.
		"--ro-bind-try", "/etc/alternatives/awk", "/etc/alternatives/awk",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
		"--bind", filepath.Join(a.Dir, "work"), "/work",
		"--ro-bind", outputs, "/outputs", bind, a.transcript(), "/transcript.json",
		"--chdir", "/work", "/bin/bash", "--noprofile", "--norc", "-c", args.Command)
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "HOME=/tmp", "LANG=C.UTF-8",
		"XDG_CONFIG_HOME=/tmp/config", "XDG_CACHE_HOME=/tmp/cache",
		"GOCACHE=/tmp/go-build", "GOPATH=/tmp/go", "GOTOOLCHAIN=local",
	}
	cmd.WaitDelay = time.Second
	out := outputBuffer{dir: a.Dir}
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text, writeErr := out.finish()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if writeErr != nil {
		return "", writeErr
	}
	if commandCtx.Err() == context.DeadlineExceeded {
		return fmt.Sprintf("超时，命令执行超过 %d 秒\n%s", args.Timeout, text), nil
	}
	if err != nil && cmd.ProcessState == nil {
		return "", fmt.Errorf("不能启动隔离环境，请检查 bubblewrap 安装情况，%w", err)
	}
	return fmt.Sprintf("exit=%d\n%s", cmd.ProcessState.ExitCode(), text), nil
}
