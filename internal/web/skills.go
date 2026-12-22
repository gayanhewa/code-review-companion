package web

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type skill struct{ Name, Description string }

// skillsIn lists the skills configured under root/.claude/skills. For a repository that is
// the project's own skills; for the home directory it is the user's global ones.
func skillsIn(root string) []skill {
	paths, _ := filepath.Glob(filepath.Join(root, ".claude", "skills", "*", "SKILL.md"))
	var out []skill
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		s := skill{Name: filepath.Base(filepath.Dir(p))}
		lines := strings.Split(string(data), "\n")
		for i := 1; strings.TrimSpace(lines[0]) == "---" && i < len(lines) && strings.TrimSpace(lines[i]) != "---"; i++ {
			key, value, _ := strings.Cut(lines[i], ":")
			value = strings.TrimSpace(value)
			switch key {
			case "name":
				if value != "" {
					s.Name = value
				}
			case "description":
				// A folded or literal block puts the text on the following line.
				if len(value) < 3 && i+1 < len(lines) {
					value = strings.TrimSpace(lines[i+1])
				}
				s.Description = value
			}
		}
		out = append(out, s)
	}
	return out
}

func globalSkills() []skill {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return skillsIn(home)
}

func hasSkill(list []skill, name string) bool {
	return slices.ContainsFunc(list, func(s skill) bool { return s.Name == name })
}
