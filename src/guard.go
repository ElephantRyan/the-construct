package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	pushRe          = regexp.MustCompile(`(?i)(^|[\s/\\])git(\.exe)?(\s.*)?\spush(\s|$)`)
	ghPRRe          = regexp.MustCompile(`(?i)(^|[\s/\\])gh(\.exe)?\s+pr\s+(create|merge|edit|comment|review|close|ready)\b`)
	constructOpRe   = regexp.MustCompile(`(?i)(^|[\s/\\])construct(\.exe)?\s+(ship|answer|lane\s+(new|close|start)|retire)\b`)
	writeHintRe     = regexp.MustCompile(`(?i)write|['"][wa]\+?['"]|rename|unlink|remove|shutil|rmtree|truncate|>|-i\b|set-content|add-content|out-file|new-item|copy-item|move-item|rename-item|\b(del|erase|copy|move|ren)\b`)
	nonAlnumRe      = regexp.MustCompile(`[^A-Za-z0-9]`)
	segmentSplitRe  = regexp.MustCompile(`[;&|\n]`)
	interpreterCmds = map[string]bool{"python": true, "python3": true, "py": true, "node": true, "ruby": true, "perl": true,
		"bash": true, "sh": true, "zsh": true, "php": true, "cmd": true, "powershell": true, "pwsh": true}
	gitMutations = map[string]bool{"commit": true, "checkout": true, "switch": true, "reset": true, "restore": true, "apply": true,
		"am": true, "merge": true, "rebase": true, "cherry-pick": true, "revert": true, "stash": true, "rm": true, "mv": true,
		"add": true, "clean": true, "push": true, "worktree": true, "pull": true}
	everyArgWriters = map[string]bool{"tee": true, "rm": true, "rmdir": true, "unlink": true, "touch": true, "truncate": true,
		"mkdir": true, "chmod": true, "chown": true, "shred": true, "mv": true}
	lastArgWriters = map[string]bool{"cp": true, "install": true, "ln": true, "rsync": true}
)

const guardPowerShell = "Construct guard: Construct sessions use Bash; the guards only parse POSIX shell"

func denyJSON(w io.Writer, reason string) {
	writeJSONOut(w, map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}})
}

type toolInput struct {
	Command      string `json:"command"`
	FilePath     string `json:"file_path"`
	NotebookPath string `json:"notebook_path"`
}

func preTool(role string, in HookInput, stdout io.Writer) int {
	var ti toolInput
	_ = json.Unmarshal(in.ToolInput, &ti)
	path := firstNonEmpty(ti.FilePath, ti.NotebookPath)
	var reason string
	if role == "operator" {
		reason = operatorPreTool(in.ToolName, ti.Command, path, in.Cwd)
	} else {
		lane := hookLane(in.Cwd)
		if lane == "" {
			return 0
		}
		reason = workerPreTool(lane, in.ToolName, ti.Command, path, in.Cwd)
	}
	if reason != "" {
		denyJSON(stdout, reason)
	}
	return 0
}

func workerPreTool(lane, tool, command, path, cwd string) string {
	switch tool {
	case "PowerShell":
		return guardPowerShell
	case "Bash":
		for _, seg := range segmentSplitRe.Split(command, -1) {
			seg = strings.TrimSpace(seg)
			switch {
			case pushRe.MatchString(seg):
				return "Construct guard: workers do not push; Operator ships with construct ship"
			case ghPRRe.MatchString(seg):
				return "Construct guard: workers do not create or change PRs; Operator ships with construct ship"
			case constructOpRe.MatchString(seg):
				return "Construct guard: that construct command is Operator's; ask instead (construct ask)"
			}
		}
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		l, err := loadLane(lane)
		if err != nil {
			return ""
		}
		p := normPath(path, cwd)
		pod := normPath(l.Pod, "")
		if within(p, pod) {
			return ""
		}
		for _, t := range tempDirs() {
			if within(p, normPath(t, "")) {
				return ""
			}
		}
		return fmt.Sprintf("Construct guard: workers write only inside their pod (%s) or the temp dir", l.Pod)
	}
	return ""
}

func operatorPreTool(tool, command, path, cwd string) string {
	if cwd == "" {
		cwd = normPath(homeDir(), "")
	}
	switch tool {
	case "PowerShell":
		return guardPowerShell
	case "Bash":
		return operatorShellBlock(command, cwd)
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return operatorWriteBlock(normPath(path, cwd), true)
	}
	return ""
}

func memoryDir() string {
	return filepath.Join(claudeConfigDir(), "projects", nonAlnumRe.ReplaceAllString(normPath(homeDir(), ""), "-"), "memory")
}

func protectedPaths() []string {
	h := normPath(constructHome(), "")
	return []string{filepath.Join(h, "operator"), filepath.Join(h, "agents"), filepath.Join(h, "config.json"),
		filepath.Join(h, "fields", "repos.conf"), filepath.Join(h, "state")}
}

// inGitRepo reports whether p or an ancestor holds a .git file or dir.
func inGitRepo(p string) bool {
	for cur := p; ; {
		if fileExists(filepath.Join(cur, ".git")) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func inTemp(p string) bool {
	for _, t := range tempDirs() {
		if within(p, normPath(t, "")) {
			return true
		}
	}
	return false
}

// operatorWriteBlock returns why Operator may not write p, or ""; editTool adds the final allow-list check.
func operatorWriteBlock(p string, editTool bool) string {
	mem := memoryDir()
	if within(p, mem) {
		return ""
	}
	if within(p, claudeConfigDir()) {
		return fmt.Sprintf("Construct guard: %s is in Claude Code's config dir (settings, skills, other projects' memory), which belongs to the human; propose the change instead", p)
	}
	if within(p, normPath(podsDir(), "")) {
		return "Construct guard: pods hold lane work; Operator never edits a pod. Send findings with construct tell"
	}
	for _, pp := range protectedPaths() {
		if within(p, pp) {
			return fmt.Sprintf("Construct guard: %s holds the Construct's rules and state; change them with construct commands (construct propose setting|convention|skill …)", p)
		}
	}
	for _, w := range cfgOperatorWrites() {
		if within(p, w) {
			if inGitRepo(p) {
				return fmt.Sprintf("Construct guard: %s is inside a git repo; code changes go through a lane", p)
			}
			return ""
		}
	}
	if inGitRepo(p) {
		return fmt.Sprintf("Construct guard: %s is inside a git repo; code changes go through a lane", p)
	}
	if editTool && !within(p, normPath(homeDir(), "")) && !inTemp(p) {
		return "Construct guard: Operator writes only inside home, the temp dir, its memory and the writable folders"
	}
	return ""
}

func cmdName(w string) string {
	b := w
	if i := strings.LastIndexAny(b, `/\`); i >= 0 {
		b = b[i+1:]
	}
	return strings.TrimSuffix(strings.ToLower(b), ".exe")
}

func isFlag(w string) bool { return strings.HasPrefix(w, "-") && w != "-" }

// stripPrefixes drops leading VAR=x, sudo, env and command words.
func stripPrefixes(words []string) []string {
	for len(words) > 0 {
		w := words[0]
		switch {
		case strings.Contains(w, "=") && !strings.HasPrefix(w, "=") && !strings.ContainsAny(strings.SplitN(w, "=", 2)[0], `/\ `):
			words = words[1:]
		case cmdName(w) == "sudo" || cmdName(w) == "env" || cmdName(w) == "command":
			words = words[1:]
		default:
			return words
		}
	}
	return words
}

// operatorShellBlock returns why Operator may not run command (a git mutation or a write outside its allowed folders), or "".
func operatorShellBlock(command, cwd string) string {
	for _, seg := range tokenizeShell(command) {
		var targets []string
		var args []string
		for i := 0; i < len(seg); i++ {
			if seg[i] == ">" || seg[i] == ">>" {
				if i+1 < len(seg) {
					targets = append(targets, seg[i+1])
					i++
				}
				continue
			}
			args = append(args, seg[i])
		}
		args = stripPrefixes(args)
		if len(args) > 0 {
			name := cmdName(args[0])
			rest := args[1:]
			switch {
			case name == "cd" && len(rest) > 0:
				cwd = normPath(rest[0], cwd)
			case name == "git":
				if sub := gitSubcommand(rest); gitMutations[sub] {
					return "Construct guard: Operator doesn't change code or branches with git; that's a lane's job"
				}
			case everyArgWriters[name]:
				targets = append(targets, nonFlags(rest)...)
			case lastArgWriters[name]:
				if nf := nonFlags(rest); len(nf) > 0 {
					targets = append(targets, nf[len(nf)-1])
				}
			case name == "sed" || name == "gsed" || name == "perl":
				if hasInPlace(rest) {
					targets = append(targets, nonFlags(rest)...)
				}
			case name == "dd":
				for _, r := range rest {
					if strings.HasPrefix(r, "of=") {
						targets = append(targets, r[3:])
					}
				}
			}
			if interpreterCmds[name] {
				if reason := interpreterBlock(command, cwd); reason != "" {
					return reason
				}
			}
		}
		for _, t := range targets {
			if reason := operatorWriteBlock(normPath(t, cwd), false); reason != "" {
				return reason
			}
		}
	}
	return ""
}

func gitSubcommand(rest []string) string {
	for i := 0; i < len(rest); i++ {
		w := rest[i]
		if w == "-C" || w == "-c" {
			i++
			continue
		}
		if isFlag(w) {
			continue
		}
		return strings.ToLower(w)
	}
	return ""
}

func nonFlags(ws []string) []string {
	var out []string
	for _, w := range ws {
		if !isFlag(w) {
			out = append(out, w)
		}
	}
	return out
}

func hasInPlace(ws []string) bool {
	for _, w := range ws {
		if w == "-i" || strings.HasPrefix(w, "-i") && !strings.HasPrefix(w, "--") || w == "--in-place" || strings.HasPrefix(w, "--in-place=") || w == "-pi" {
			return true
		}
	}
	return false
}

// pathForm is one spelling of a path; relative forms must start a word so "operator" doesn't match inside "MyOperatorTest".
type pathForm struct {
	text     string
	relative bool
}

// pathForms lists the spellings a command might use for p.
func pathForms(p, cwd string) []pathForm {
	forms := []pathForm{{p, false}, {filepath.ToSlash(p), false}}
	home := normPath(homeDir(), "")
	if within(p, home) && !pathEq(p, home) {
		rel := filepath.ToSlash(p[len(strings.TrimSuffix(home, string(filepath.Separator)))+1:])
		for _, pre := range []string{"~/", "$HOME/", "${HOME}/", "%USERPROFILE%/"} {
			forms = append(forms, pathForm{pre + rel, false})
		}
	}
	if within(p, cwd) && !pathEq(p, cwd) {
		rel := p[len(strings.TrimSuffix(cwd, string(filepath.Separator)))+1:]
		forms = append(forms, pathForm{rel, true}, pathForm{filepath.ToSlash(rel), true}, pathForm{"./" + filepath.ToSlash(rel), true})
	}
	if gb := gitBashForm(p); gb != "" {
		forms = append(forms, pathForm{gb, false})
	}
	return forms
}

func formRegexp(f pathForm) *regexp.Regexp {
	q := regexp.QuoteMeta(f.text)
	if pathsCaseInsensitive {
		q = "(?i)" + q
	}
	if f.relative {
		return regexp.MustCompile(`(^|[\s'"=(,:])` + q + `($|[\s'"/\\),;])`)
	}
	return regexp.MustCompile(q + `($|[\s'"/\\),;])`)
}

func gitBashForm(p string) string {
	if len(p) >= 3 && p[1] == ':' {
		return "/" + strings.ToLower(p[:1]) + filepath.ToSlash(p[2:])
	}
	return ""
}

func mentions(text string, forms []pathForm) bool {
	for _, f := range forms {
		if f.text != "" && formRegexp(f).MatchString(text) {
			return true
		}
	}
	return false
}

// removeForms deletes every spelling of a path, including anything beneath it.
func removeForms(text string, forms []pathForm) string {
	for _, f := range forms {
		if f.text == "" {
			continue
		}
		q := regexp.QuoteMeta(f.text) + `[^\s'"]*`
		if pathsCaseInsensitive {
			q = "(?i)" + q
		}
		text = regexp.MustCompile(q).ReplaceAllString(text, "")
	}
	return text
}

// interpreterBlock denies an interpreter command that looks like it writes and mentions a no-write path.
func interpreterBlock(command, cwd string) string {
	if !writeHintRe.MatchString(command) {
		return ""
	}
	nopaths := append(protectedPaths(), normPath(podsDir(), ""))
	for _, p := range nopaths {
		if mentions(command, pathForms(p, cwd)) {
			return fmt.Sprintf("Construct guard: this command looks like it writes to %s; use construct commands", p)
		}
	}
	// mentions of the Claude config dir are fine only when every one is inside Operator's memory dir
	rest := removeForms(command, pathForms(memoryDir(), cwd))
	if mentions(rest, pathForms(claudeConfigDir(), cwd)) {
		return fmt.Sprintf("Construct guard: this command looks like it writes to %s, which belongs to the human (Claude Code's config)", claudeConfigDir())
	}
	return ""
}
