package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/btop251/freehand_go/internal/harness"
)

func sessions(ctx context.Context, o options) (result error) {
	if len(o.Args) == 0 || o.Args[0] == "list" {
		all, err := harness.List(o.Root)
		if err != nil {
			return err
		}
		if o.JSON {
			return json.NewEncoder(os.Stdout).Encode(all)
		}
		if len(all) == 0 {
			fmt.Println("暂无会话")
		}
		for _, s := range all {
			status := s.Provider
			if s.Pending {
				status += " · 待继续"
			}
			fmt.Printf("%-18s %s  %-12s  %s\n", s.ID, s.Updated.Local().Format("01-02 15:04"), status, clean(s.Title))
		}
		return nil
	}
	if len(o.Args) < 2 {
		return errors.New("用法 sessions show|export|diff|undo|redo|compact|fork ID")
	}
	action, id := o.Args[0], o.Args[1]
	if len(o.Args) == 4 && o.Args[2] == "-o" {
		o.Output = o.Args[3]
	} else if len(o.Args) != 2 {
		return errors.New("额外参数，请检查 sessions 命令")
	}
	dir, err := harness.Dir(o.Root, id)
	if err != nil {
		return err
	}
	s, err := harness.Inspect(o.Root, id)
	if err != nil {
		return err
	}
	switch action {
	case "fork":
		fork, err := harness.Fork(o.Root, id)
		if err != nil {
			return err
		}
		fmt.Println(fork.ID)
		return nil
	case "undo", "redo":
		if s.Provider == "legacy" {
			return errors.New("旧会话只读")
		}
		return harness.Rewind(dir, action == "redo")
	case "compact":
		return harness.Compact(dir)
	case "show", "export", "diff":
	default:
		return fmt.Errorf("未知会话命令 %s", action)
	}
	w := os.Stdout
	if o.Output != "" {
		w, err = os.OpenFile(o.Output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer func() {
			result = errors.Join(result, w.Close())
			if result != nil {
				os.Remove(o.Output)
			}
		}()
	}
	switch {
	case action == "diff":
		return harness.Diff(ctx, dir, w)
	case o.JSON || strings.HasSuffix(o.Output, ".json"):
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(s.ForExport(o.WithTools || action == "show"))
	case action == "export":
		return exportHTML(w, s.ForExport(o.WithTools))
	default:
		fmt.Fprintln(w, clean(s.ID+" · "+s.ModelID))
		for _, t := range s.Turns {
			fmt.Fprintln(w, "\n你 ›", clean(t.Task))
			for _, m := range t.History {
				for _, c := range m.Calls {
					fmt.Fprintln(w, "$", clean(commandText(c.Function.Arguments)))
				}
				if m.Content != "" {
					fmt.Fprintln(w, m.Role, "›", clean(m.Content))
				}
			}
		}
		return nil
	}
}
func commandText(raw string) string {
	var b harness.BashArgs
	if json.Unmarshal([]byte(raw), &b) == nil {
		return b.Command
	}
	return raw
}

var exportTemplate = template.Must(template.New("export").Funcs(template.FuncMap{"command": commandText}).Parse(`<!doctype html>
<html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Title}} · Go Freehand</title>
<style>body{font:16px/1.65 system-ui;color:#202c2d;max-width:820px;margin:5% auto;padding:1rem}small{color:#506864}h2,p,pre{white-space:pre-wrap;overflow-wrap:anywhere}pre{background:#edf4f0;padding:1rem;border-radius:8px}h2{border-top:1px solid #dee9df;padding-top:1.4rem;font-size:1.1rem}</style>
<small>GO FREEHAND · {{.ID}} · {{.ModelID}} · {{.Updated.Format "2006-01-02 15:04"}}</small>
{{range .Turns}}<h2>{{.Task}}</h2>{{range .History}}{{range .Calls}}<pre>$ {{command .Function.Arguments}}</pre>{{end}}{{if eq .Role "tool"}}<pre>{{.Content}}</pre>{{else}}<p>{{.Content}}</p>{{end}}{{end}}{{if not .Done}}<small>任务未完成</small>{{end}}{{end}}</html>`))

func exportHTML(w io.Writer, s harness.Session) error { return exportTemplate.Execute(w, s) }
func stats(o options) error {
	var total harness.Totals
	if o.Resume != "" {
		dir, err := harness.Dir(o.Root, o.Resume)
		if err != nil {
			return err
		}
		if err = total.Add(dir); err != nil {
			return err
		}
	} else {
		all, err := harness.List(o.Root)
		if err != nil {
			return err
		}
		for _, s := range all {
			if err = total.Add(filepath.Join(o.Root, s.ID)); err != nil {
				return err
			}
		}
	}
	if o.JSON {
		return json.NewEncoder(os.Stdout).Encode(total)
	}
	fmt.Println(total.String())
	return nil
}
