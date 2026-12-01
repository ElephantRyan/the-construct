package main

import (
	"os"
	"strings"
)

func conventionsPath() string { return homePath("operator", "conventions.md") }

// allRepos asks conventionLines for every repo's scoped lines, labeled; Operator works across repos.
const allRepos = "*"

// conventionSection parses "## role" or "## role @ repo".
func conventionSection(heading string) (role, repo string) {
	role, repo, _ = strings.Cut(heading, "@")
	return strings.TrimSpace(role), strings.TrimSpace(repo)
}

// conventionLines returns the "-" lines that apply to a role working in repo (§15).
func conventionLines(role, repo string) []string {
	data, err := os.ReadFile(conventionsPath())
	if err != nil {
		return nil
	}
	reviewer := role != "operator" && role != "worker" && role != "ci" && role != "setup"
	secRole, secRepo := "", ""
	var out []string
	for _, line := range splitLines(string(data)) {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "## ") {
			secRole, secRepo = conventionSection(t[3:])
			continue
		}
		if !strings.HasPrefix(t, "- ") {
			continue
		}
		if !(secRole == "everyone" || (secRole == "reviewers" && reviewer) || secRole == role) {
			continue
		}
		switch {
		case secRepo == "":
			out = append(out, t)
		case repo == allRepos:
			out = append(out, t+" (in "+secRepo+" only)")
		case secRepo == repo:
			out = append(out, t)
		}
	}
	return out
}

func conventionsBlock(role, repo string) string {
	lines := conventionLines(role, repo)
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
