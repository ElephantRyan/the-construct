package main

import (
	"regexp"
	"strings"
)

var templateVar = regexp.MustCompile(`\{\{(\w+)\}\}`)

// splitFrontmatter separates a leading ---/--- block of key: value lines from the body.
func splitFrontmatter(text string) (map[string]string, string) {
	text = normalizeNewlines(text)
	meta := map[string]string{}
	if !strings.HasPrefix(text, "---\n") {
		return meta, text
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return meta, text
	}
	block := text[4 : 4+end]
	body := text[4+end+4:]
	body = strings.TrimPrefix(body, "\n")
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok {
			meta[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return meta, body
}

// renderTemplate substitutes {{var}}; a line using an empty variable is dropped, and so is one blank line that would double up.
func renderTemplate(body string, vars map[string]string) string {
	lines := strings.Split(normalizeNewlines(body), "\n")
	var out []string
	dropped := false
	for _, line := range lines {
		empty := false
		rendered := templateVar.ReplaceAllStringFunc(line, func(m string) string {
			v := vars[m[2:len(m)-2]]
			if v == "" {
				empty = true
			}
			return v
		})
		if empty {
			dropped = true
			continue
		}
		if dropped && strings.TrimSpace(rendered) == "" && len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			dropped = false
			continue
		}
		dropped = false
		out = append(out, rendered)
	}
	return strings.Join(out, "\n")
}
