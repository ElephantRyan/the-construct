package main

import (
	"os"
	"strings"
)

func conventionsPath() string { return homePath("operator", "conventions.md") }

// conventionLines returns the "-" lines that apply to a role (§15).
func conventionLines(role string) []string {
	data, err := os.ReadFile(conventionsPath())
	if err != nil {
		return nil
	}
	reviewer := role != "operator" && role != "worker" && role != "ci" && role != "setup"
	section := ""
	var out []string
	for _, line := range splitLines(string(data)) {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "## ") {
			section = strings.TrimSpace(t[3:])
			continue
		}
		if !strings.HasPrefix(t, "- ") {
			continue
		}
		if section == "everyone" || (section == "reviewers" && reviewer) || section == role {
			out = append(out, t)
		}
	}
	return out
}

func conventionsBlock(role string) string {
	lines := conventionLines(role)
	if len(lines) == 0 {
		return ""
	}
	u := cfgUser()
	return "\n\n## " + u + "'s conventions\nFollow these; " + u + " set them.\n" + strings.Join(lines, "\n")
}

// skillsLine is the {{skills}} value for a role.
func skillsLine(role string) string {
	names := loadConfig().Skills[role]
	if len(names) == 0 {
		return ""
	}
	var slashed []string
	for _, n := range names {
		slashed = append(slashed, "/"+strings.TrimPrefix(n, "/"))
	}
	return "Skills to use where they apply (invoke with the Skill tool): " + strings.Join(slashed, ", ") + "."
}
