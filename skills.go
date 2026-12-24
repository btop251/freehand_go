package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/btop251/freehand_go/internal/harness"
)

func listSkills(o options) error {
	work := o.Workspace
	if o.Resume != "" {
		dir, err := harness.Dir(o.Root, o.Resume)
		if err != nil {
			return err
		}
		work = filepath.Join(dir, "work")
	}
	if work == "" {
		work = "."
	}
	items, err := harness.Skills(work)
	if err != nil {
		return err
	}
	if o.JSON {
		return json.NewEncoder(os.Stdout).Encode(items)
	}
	if len(items) == 0 {
		fmt.Println("未发现项目技能")
		return nil
	}
	for _, s := range items {
		fmt.Printf("%s · %s\n  %s\n", clean(s.Name), clean(s.Description), clean(s.Path))
	}
	return nil
}
