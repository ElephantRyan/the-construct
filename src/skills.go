package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

func init() {
	register("skills", "skills   any", cmdSkills)
}

type Skill struct {
	Name        string
	Description string
	Dir         string
	Needs       []string
}

var skillNeeds = []struct {
	need string
	re   *regexp.Regexp
}{
	{"publish", regexp.MustCompile(`git push|gh pr (create|merge|edit|ready|comment|review)`)},
	{"branch", regexp.MustCompile(`git (checkout|switch)|gh pr checkout`)},
	{"gh", regexp.MustCompile(`\bgh (pr|api|repo|issue|run|auth)\b`)},
	{"tracker", regexp.MustCompile(`mcp__`)},
}

var roleCapabilities = map[string]map[string]bool{
	"worker":    {"gh": true, "tracker": true},
	"operator":  {"gh": true, "tracker": true},
	"review-pr": {"gh": true, "branch": true},
	"ci":        {"gh": true},
}

func userSkillsDir() string      { return filepath.Join(claudeConfigDir(), "skills") }
func constructSkillsDir() string { return homePath(".claude", "skills") }

// scanSkills reads ~/.claude/skills then $CONSTRUCT_HOME/.claude/skills; the first skill with a name wins.
func scanSkills() []Skill {
	seen := map[string]bool{}
	var out []Skill
	for _, root := range []string{userSkillsDir(), constructSkillsDir()} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			dir := filepath.Join(root, e.Name())
			data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
			if err != nil {
				continue
			}
			meta, body := splitFrontmatter(string(data))
			name := firstNonEmpty(meta["name"], e.Name())
			if seen[name] {
				continue
			}
			seen[name] = true
			s := Skill{Name: name, Description: meta["description"], Dir: dir}
			for _, n := range skillNeeds {
				if n.re.MatchString(body) {
					s.Needs = append(s.Needs, n.need)
				}
			}
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func installedSkills() map[string]Skill {
	m := map[string]Skill{}
	for _, s := range scanSkills() {
		m[s.Name] = s
	}
	return m
}

// missingCapabilities lists what a skill needs that a role can't do; publish is never granted.
func missingCapabilities(s Skill, role string) []string {
	var miss []string
	for _, n := range s.Needs {
		if n == "publish" || !roleCapabilities[role][n] {
			miss = append(miss, n)
		}
	}
	return miss
}

var suggestionRules = []struct {
	re    *regexp.Regexp
	roles []string
}{
	{regexp.MustCompile(`(?i)style|standard|convention|coding standard`), []string{"worker", "standards"}},
	{regexp.MustCompile(`(?i)review`), []string{"smith", "standards"}},
	{regexp.MustCompile(`(?i)pr-review|pull-request|pull request`), []string{"review-pr"}},
	{regexp.MustCompile(`(?i)design brief|before writing code|architecture walkthrough`), []string{"worker"}},
	{regexp.MustCompile(`(?i)run the tests|wrapping up a ticket`), []string{"worker"}},
	{regexp.MustCompile(`(?i)decompose|sub-task issues|plan lanes`), []string{"operator"}},
	{regexp.MustCompile(`(?i)post-mortem|retro`), []string{"operator"}},
}

// suggestRoles applies the keyword rules; roles that lack a needed capability are held back with a reason.
func suggestRoles(s Skill) (roles []string, held string) {
	text := s.Name + " " + s.Description
	seen := map[string]bool{}
	var cand []string
	for _, r := range suggestionRules {
		if r.re.MatchString(text) {
			for _, role := range r.roles {
				if !seen[role] {
					seen[role] = true
					cand = append(cand, role)
				}
			}
		}
	}
	for _, n := range s.Needs {
		if n == "publish" {
			return nil, "publishes (git push / PRs), so it gets no role"
		}
	}
	heldBy := map[string][]string{}
	var order []string
	for _, role := range cand {
		if miss := missingCapabilities(s, role); len(miss) > 0 {
			key := "can't run " + strings.Join(miss, ", ")
			if _, ok := heldBy[key]; !ok {
				order = append(order, key)
			}
			heldBy[key] = append(heldBy[key], role)
			continue
		}
		roles = append(roles, role)
	}
	var parts []string
	for _, k := range order {
		parts = append(parts, "not for "+strings.Join(heldBy[k], ", ")+": "+k)
	}
	return roles, strings.Join(parts, "; ")
}

// parseRoles splits a comma list and drops unknown roles.
func parseRoles(csv string) []string {
	var out []string
	for _, r := range strings.Split(csv, ",") {
		r = strings.TrimSpace(r)
		if r != "" && roleKnown(r) {
			out = append(out, r)
		}
	}
	return out
}

func cmdSkills(a Args) error {
	installed := installedSkills()
	assigned := loadConfig().Skills
	fmt.Println("Assignments:")
	any := false
	for _, role := range allRoles() {
		names := assigned[role]
		if len(names) == 0 {
			continue
		}
		any = true
		var notes []string
		for _, n := range names {
			s, ok := installed[n]
			switch {
			case !ok:
				notes = append(notes, n+" is MISSING")
			case len(missingCapabilities(s, role)) > 0:
				notes = append(notes, fmt.Sprintf("%s can't work for %s (needs %s)", n, role, strings.Join(missingCapabilities(s, role), ", ")))
			}
		}
		line := fmt.Sprintf("  %-10s %s", role, strings.Join(names, ", "))
		if len(notes) > 0 {
			line += "   ⚠ " + strings.Join(notes, "; ")
		}
		fmt.Println(line)
	}
	if !any {
		fmt.Println("  none")
	}
	fmt.Printf("Installed skills: %d (construct setup suggests roles for them)\n", len(installed))
	return nil
}
