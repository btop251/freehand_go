package harness

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

type Skill struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description" yaml:"description"`
	Path        string `json:"path" yaml:"-"`
}

var skillName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Skills finds instructions in the explicitly imported project copy.
// Only metadata is sent to the model until it chooses to read the file.
func Skills(work string) ([]Skill, error) {
	var skills []Skill
	for _, root := range []string{".agents/skills", ".freehand/skills"} {
		dir := filepath.Join(work, root)
		for _, parent := range []string{filepath.Join(work, strings.Split(root, "/")[0]), dir} {
			fi, err := os.Lstat(parent)
			if os.IsNotExist(err) {
				break
			}
			if err != nil {
				return nil, err
			}
			if !fi.IsDir() {
				return nil, fmt.Errorf("技能路径不是目录: %s", root)
			}
		}
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !e.IsDir() || !skillName.MatchString(e.Name()) {
				continue
			}
			file := filepath.Join(dir, e.Name(), "SKILL.md")
			info, err := os.Lstat(file)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() || info.Size() > 256<<10 {
				continue
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
			if !bytes.HasPrefix(data, []byte("---\n")) {
				continue
			}
			front, _, ok := bytes.Cut(data[4:], []byte("\n---\n"))
			if !ok || len(front) > 16<<10 {
				continue
			}
			var s Skill
			if yaml.Unmarshal(front, &s) != nil || s.Name != e.Name() || len(s.Name) > 64 || s.Description == "" || len(s.Description) > 1024 {
				continue
			}
			s.Description = strings.Join(strings.Fields(s.Description), " ")
			s.Path = "/work/" + filepath.ToSlash(filepath.Join(root, e.Name(), "SKILL.md"))
			skills = append(skills, s)
			if len(skills) > 128 {
				return nil, fmt.Errorf("项目技能超过 128 个")
			}
		}
	}
	return skills, nil
}
