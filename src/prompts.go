package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed agents/*.md defaults/*.md
var embedded embed.FS

var builtinRoles = []string{"operator", "worker", "setup", "smith", "security", "standards", "review-pr", "ci"}

// nonReviewerRoles can never be used as lane reviewers.
var nonReviewerRoles = map[string]bool{"operator": true, "worker": true, "setup": true, "review-pr": true, "ci": true}

func isBuiltinRole(name string) bool {
	for _, r := range builtinRoles {
		if r == name {
			return true
		}
	}
	return false
}

func addedRolesDir() string { return homePath("agents") }

// allRoles lists built-in roles that ship a prompt plus roles added by approved proposals.
func allRoles() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range builtinRoles {
		if _, err := embedded.ReadFile("agents/" + r + ".md"); err == nil || r == "operator" || r == "worker" {
			seen[r] = true
			out = append(out, r)
		}
	}
	entries, _ := os.ReadDir(addedRolesDir())
	var added []string
	for _, e := range entries {
		if n := strings.TrimSuffix(e.Name(), ".md"); strings.HasSuffix(e.Name(), ".md") && !seen[n] {
			added = append(added, n)
		}
	}
	sort.Strings(added)
	return append(out, added...)
}

func isLaneReviewer(role string) bool {
	if nonReviewerRoles[role] {
		return false
	}
	for _, r := range allRoles() {
		if r == role {
			return true
		}
	}
	return false
}

// rolePrompt returns the raw prompt for a role: embedded for built-ins, $CONSTRUCT_HOME/agents for added roles.
func rolePrompt(role string) (string, error) {
	if isBuiltinRole(role) {
		b, err := embedded.ReadFile("agents/" + role + ".md")
		if err != nil {
			return "", fmt.Errorf("no built-in prompt for %s", role)
		}
		return string(b), nil
	}
	b, err := os.ReadFile(filepath.Join(addedRolesDir(), role+".md"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("unknown role %q", role)
	}
	return string(b), err
}

func roleFrontmatterModel(role string) string {
	text, err := rolePrompt(role)
	if err != nil {
		return ""
	}
	meta, _ := splitFrontmatter(text)
	return meta["model"]
}

func defaultTemplate(name string) string {
	b, _ := embedded.ReadFile("defaults/" + name)
	return string(b)
}

func templateVars(role string) map[string]string {
	vars := map[string]string{"user": cfgUser(), "domain_note": loadConfig().DomainNote, "knowledge": cfgKnowledge()}
	if hs := cfgHouseStyle(); hs != "" {
		vars["house_style"] = "House style: follow " + slashPath(hs) + "; cite sections as `house-style §n`."
	}
	if ws := loadConfig().OperatorWrites; len(ws) > 0 {
		vars["operator_writes"] = strings.Join(ws, ", ")
	}
	if pf := cfgPRFormat(); pf != "" {
		vars["pr_format"] = slashPath(pf)
	}
	vars["skills"] = skillsLine(role)
	return vars
}

// renderRole renders a role's prompt and appends the conventions block.
func renderRole(role string) (string, error) {
	text, err := rolePrompt(role)
	if err != nil {
		return "", err
	}
	_, body := splitFrontmatter(text)
	out := strings.TrimRight(renderTemplate(body, templateVars(role)), "\n")
	return out + conventionsBlock(role), nil
}

// writePromptFile stores a rendered prompt for --append-system-prompt-file.
func writePromptFile(name, text string) (string, error) {
	p := statePath("prompts", name+".md")
	return p, atomicWrite(p, []byte(text))
}
