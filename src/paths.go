package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var gitBashPath = regexp.MustCompile(`^/([a-zA-Z])(/|$)`)

// expandPath expands ~, $HOME, ${HOME}, $CONSTRUCT_HOME and (Windows) %USERPROFILE% at the start of p.
func expandPath(p string) string {
	home := homeDir()
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		return filepath.Join(home, p[2:])
	}
	for _, v := range []string{"${HOME}", "$HOME"} {
		if p == v || strings.HasPrefix(p, v+"/") || strings.HasPrefix(p, v+`\`) {
			return home + p[len(v):]
		}
	}
	if strings.HasPrefix(p, "$CONSTRUCT_HOME") {
		return constructHome() + p[len("$CONSTRUCT_HOME"):]
	}
	if runtime.GOOS == "windows" && len(p) >= len("%USERPROFILE%") && strings.EqualFold(p[:len("%USERPROFILE%")], "%USERPROFILE%") {
		return home + p[len("%USERPROFILE%"):]
	}
	return p
}

// normPath turns any accepted spelling of a path into a clean absolute path with symlinks resolved where it exists.
func normPath(p, cwd string) string {
	if p == "" {
		return ""
	}
	p = expandPath(p)
	if runtime.GOOS == "windows" {
		if m := gitBashPath.FindStringSubmatch(p); m != nil {
			p = strings.ToUpper(m[1]) + `:\` + p[len(m[0]):]
		}
		p = strings.ReplaceAll(p, "/", `\`)
	}
	if !filepath.IsAbs(p) {
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		p = filepath.Join(cwd, p)
	}
	return resolveExisting(filepath.Clean(p))
}

// resolveExisting resolves symlinks in the longest existing prefix of p and re-appends the rest.
func resolveExisting(p string) string {
	rest := ""
	cur := p
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			if rest == "" {
				return r
			}
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		if rest == "" {
			rest = filepath.Base(cur)
		} else {
			rest = filepath.Join(filepath.Base(cur), rest)
		}
		cur = parent
	}
}

func pathEq(a, b string) bool {
	if pathsCaseInsensitive {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// within reports whether child equals parent or sits beneath it; both must already be normalized.
func within(child, parent string) bool {
	if child == "" || parent == "" {
		return false
	}
	if pathEq(child, parent) {
		return true
	}
	prefix := parent
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if len(child) <= len(prefix) {
		return false
	}
	return pathEq(child[:len(prefix)], prefix)
}

// slashPath is the form written into settings files and hook commands.
func slashPath(p string) string { return filepath.ToSlash(p) }

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// splitLines splits on LF and drops a trailing CR, so CRLF files parse like LF ones.
func splitLines(s string) []string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

func normalizeNewlines(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
