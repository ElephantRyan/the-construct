package main

import (
	"bufio"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func init() {
	register("lane start", "lane start <lane> [--prompt \"…\"] [--attachable]   O/H", cmdLaneStart)
	register("lane stop", "lane stop <lane>   O/H", cmdLaneStop)
	register("lane run", "lane run <lane> [\"prompt\"]   O/H", cmdLaneRun)
	register("lane work", "lane work <lane> [\"prompt\"] [--takeover]   H", cmdLaneWork)
	register("operator", "operator [--model m] [args…]   H (also the `operator` command)", cmdOperator)
}

// constructBin is the absolute path hooks and allow rules point at.
func constructBin() string {
	if v := os.Getenv("CONSTRUCT_BIN"); v != "" {
		return v
	}
	p, err := os.Executable()
	if err != nil {
		return "construct"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

var cmdShimExe = regexp.MustCompile(`(?i)"?%~?dp0%?\\?([^"%\r\n]+\.exe)"?`)

// claudeBin resolves the claude executable; on Windows an npm .cmd shim is unwrapped to the real exe so arguments aren't mangled by cmd.exe.
func claudeBin() (string, error) {
	if v := os.Getenv("CONSTRUCT_CLAUDE"); v != "" {
		return v, nil
	}
	p, err := exec.LookPath("claude")
	if err != nil {
		return "", errors.New("claude is not on PATH; install Claude Code first")
	}
	ext := strings.ToLower(filepath.Ext(p))
	if runtime.GOOS == "windows" && (ext == ".cmd" || ext == ".bat") {
		if data, err := os.ReadFile(p); err == nil {
			if m := cmdShimExe.FindStringSubmatch(string(data)); m != nil {
				exe := filepath.Join(filepath.Dir(p), strings.TrimPrefix(m[1], `\`))
				if fileExists(exe) {
					return exe, nil
				}
			}
		}
	}
	return p, nil
}

func hookCommand(args ...string) string {
	return `"` + slashPath(constructBin()) + `" ` + strings.Join(args, " ")
}

func hookEntry(args ...string) map[string]any {
	return map[string]any{"type": "command", "command": hookCommand(args...)}
}

const guardMatcher = "Bash|PowerShell|Edit|Write|MultiEdit|NotebookEdit"

// pathWithBin prepends the binary's dir to PATH.
func pathWithBin() string {
	return filepath.Dir(constructBin()) + string(os.PathListSeparator) + os.Getenv("PATH")
}

// writeWorkerSettings writes state/settings/<lane>.json; withWait=false drops the rewake waiter (used by lane run).
func writeWorkerSettings(lane string, withWait bool) (string, error) {
	env := map[string]string{"CONSTRUCT_LANE": lane, "CONSTRUCT_HOME": constructHome(), "PATH": pathWithBin()}
	for k, v := range headroomEnv() {
		env[k] = v
	}
	stop := []any{hookEntry("hook", "stop")}
	if withWait {
		w := hookEntry("hook", "wait")
		w["asyncRewake"], w["timeout"] = true, 28800
		stop = append(stop, w)
	}
	settings := map[string]any{
		"env": env,
		"permissions": map[string]any{"allow": []string{
			"Bash(construct:*)", "Bash(" + slashPath(constructBin()) + ":*)", "Bash(git:*)"}},
		"hooks": map[string]any{
			"SessionStart":     []any{map[string]any{"hooks": []any{hookEntry("hook", "session-start")}}},
			"UserPromptSubmit": []any{map[string]any{"hooks": []any{hookEntry("hook", "prompt")}}},
			"PreToolUse":       []any{map[string]any{"matcher": guardMatcher, "hooks": []any{hookEntry("hook", "pre-tool")}}},
			"PostToolUse":      []any{map[string]any{"matcher": "*", "hooks": []any{hookEntry("hook", "post-tool")}}},
			"Stop":             []any{map[string]any{"hooks": stop}},
		},
	}
	p := statePath("settings", lane+".json")
	return p, writeJSONFile(p, settings)
}

func writeOperatorSettings() (string, error) {
	env := map[string]string{"CONSTRUCT_HOME": constructHome(), "CONSTRUCT_ROLE": "operator", "PATH": pathWithBin()}
	for k, v := range headroomEnv() {
		env[k] = v
	}
	wait := hookEntry("hook", "operator-wait")
	wait["asyncRewake"], wait["timeout"] = true, 28800
	perms := map[string]any{"allow": []string{"Bash(construct:*)", "Bash(" + slashPath(constructBin()) + ":*)",
		"Bash(claude agents:*)", "Bash(claude logs:*)"}}
	if ws := cfgOperatorWrites(); len(ws) > 0 {
		var slashed []string
		for _, w := range ws {
			slashed = append(slashed, slashPath(w))
		}
		perms["additionalDirectories"] = slashed
	}
	settings := map[string]any{
		"env":         env,
		"permissions": perms,
		"hooks": map[string]any{
			"PreToolUse": []any{map[string]any{"matcher": guardMatcher, "hooks": []any{hookEntry("hook", "pre-tool", "--role", "operator")}}},
			"Stop":       []any{map[string]any{"hooks": []any{wait}}},
		},
	}
	p := statePath("settings", "operator.json")
	return p, writeJSONFile(p, settings)
}

// sessionEnv strips CONSTRUCT_LANE and CONSTRUCT_ROLE, then sets the right ones plus Headroom.
func sessionEnv(set map[string]string) []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		ku := strings.ToUpper(k)
		if ku == "CONSTRUCT_LANE" || ku == "CONSTRUCT_ROLE" {
			continue
		}
		if _, ok := set[k]; ok {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range headroomEnv() {
		set[k] = v
	}
	for k, v := range set {
		out = append(out, k+"="+v)
	}
	return out
}

var headroomChecked, headroomOK bool

// headroomEnv returns proxy vars when Headroom is enabled and healthy; a dead proxy never breaks sessions.
func headroomEnv() map[string]string {
	if !cfgHeadroom() {
		return nil
	}
	if !headroomChecked {
		headroomChecked = true
		headroomOK = ensureHeadroom()
	}
	if !headroomOK {
		return nil
	}
	return map[string]string{"ANTHROPIC_BASE_URL": cfgHeadroomURL(), "ENABLE_TOOL_SEARCH": "true"}
}

func headroomHealthy() bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(strings.TrimRight(cfgHeadroomURL(), "/") + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func ensureHeadroom() bool {
	if headroomHealthy() {
		return true
	}
	port := "8787"
	if u, err := url.Parse(cfgHeadroomURL()); err == nil && u.Port() != "" {
		port = u.Port()
	}
	cmd := exec.Command("headroom", "proxy", "--port", port)
	setDetached(cmd)
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
		for i := 0; i < 20; i++ {
			time.Sleep(500 * time.Millisecond)
			if headroomHealthy() {
				return true
			}
		}
	}
	fmt.Fprintln(os.Stderr, "construct: warning: Headroom is enabled but not responding; running sessions direct")
	return false
}

func kickoffPrompt(l *Lane) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the worker for Construct lane %q.", l.Name)
	if l.Ticket != "" {
		fmt.Fprintf(&b, " Ticket: %s. Read it, its parent and its links with your issue-tracker tools.", l.Ticket)
	}
	if l.Goal != "" {
		fmt.Fprintf(&b, " Goal: %s.", l.Goal)
	}
	if rc, ok := loadConfig().Checks[l.Repo]; ok && len(rc.Checks) > 0 {
		var names []string
		for _, c := range rc.Checks {
			names = append(names, c.Name)
		}
		fmt.Fprintf(&b, " Approved checks for this repo: %s. Run them with construct ci run \"<name>\".", strings.Join(names, ", "))
	}
	b.WriteString(" Follow your Construct worker instructions. Begin.")
	return b.String()
}

const resumePrompt = "Continue your lane. Handle any new Construct items first."

// workerPrompt renders worker.md for a repo plus the workspace context.
func workerPrompt(repo string) (string, error) {
	p, err := renderRole("worker", repo)
	if err != nil {
		return "", err
	}
	if ws := cfgWorkspaceMD(); ws != "" {
		if data, err := os.ReadFile(ws); err == nil {
			p += "\n\n# Workspace context (injected; your pod lives outside the workspace)\n\n" + normalizeNewlines(string(data))
		}
	}
	return p, nil
}

func laneForLaunch(name string) (*Lane, error) {
	l, err := loadLane(name)
	if err != nil {
		return nil, err
	}
	if l.isReview() {
		return nil, fmt.Errorf("%s is a review job; it has no worker", name)
	}
	if l.PodState != "leased" {
		return nil, fmt.Errorf("%s has no leased pod (pod is %s)", name, firstNonEmpty(l.PodState, "none"))
	}
	return l, nil
}

// workerArgs builds the claude arguments shared by every worker launch.
func workerArgs(l *Lane, settings string) ([]string, error) {
	prompt, err := workerPrompt(l.Repo)
	if err != nil {
		return nil, err
	}
	pf, err := writePromptFile("worker-"+l.Name, prompt)
	if err != nil {
		return nil, err
	}
	args := []string{"--name", "lane:" + l.Name, "--settings", settings, "--append-system-prompt-file", pf}
	if m, _ := resolveModel("worker", l.Model); m != "" {
		args = append(args, "--model", m)
	}
	return args, nil
}

func logsPath(name string) string { return statePath("logs", name) }

func cmdLaneStart(a Args) error {
	if err := refuseInWorker("lane start"); err != nil {
		return err
	}
	l, err := laneForLaunch(a.Arg(0))
	if err != nil {
		return err
	}
	if l.PID > 0 && pidAlive(l.PID) {
		return fmt.Errorf("%s already has a running worker (pid %d); construct lane stop %s first", l.Name, l.PID, l.Name)
	}
	if l.Session == "" {
		l.Session = sessionFromLog(l.Name)
	}
	prepPod(l)
	bin, err := claudeBin()
	if err != nil {
		return err
	}
	settings, err := writeWorkerSettings(l.Name, true)
	if err != nil {
		return err
	}
	args, err := workerArgs(l, settings)
	if err != nil {
		return err
	}
	prompt := a.Get("prompt")
	if prompt == "" {
		prompt = kickoffPrompt(l)
		if l.Session != "" {
			prompt = resumePrompt
		}
	}
	env := sessionEnv(map[string]string{"CONSTRUCT_LANE": l.Name, "CONSTRUCT_HOME": constructHome(), "PATH": pathWithBin()})
	mode, pid, session := "headless", 0, l.Session
	if a.Bool("attachable") {
		full := append([]string{"--bg", "--permission-mode", workerPermissionMode()}, args...)
		full = append(full, prompt)
		cmd := exec.Command(bin, full...)
		cmd.Dir, cmd.Env = l.Pod, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("claude --bg failed (attachable needs a trusted pod and --bg support): %s", strings.TrimSpace(string(out)))
		}
		id := regexp.MustCompile(`\b[0-9a-f]{8}\b`).FindString(string(out))
		if id == "" {
			return fmt.Errorf("couldn't find the session id in claude --bg output: %s", strings.TrimSpace(string(out)))
		}
		mode, session = "bg", id
	} else {
		full := append([]string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", workerPermissionMode()}, args...)
		if l.Session != "" {
			full = append(full, "--resume", l.Session)
		}
		pid, err = startDetached(bin, full, env, l.Pod, prompt, logsPath(l.Name+".jsonl"))
		if err != nil {
			return err
		}
	}
	err = withLock(func() error {
		if err := mutateLane(l.Name, func(x *Lane) error {
			x.PID, x.Mode, x.Session = pid, mode, session
			x.note("worker started (" + mode + ")")
			return nil
		}); err != nil {
			return err
		}
		return appendEvent("lane.start", map[string]any{"lane": l.Name, "mode": mode})
	})
	if err != nil {
		return err
	}
	if mode == "bg" {
		fmt.Printf("Started %s in the background (session %s); attach with: claude attach %s\n", l.Name, session, session)
	} else {
		fmt.Printf("Started %s headless (pid %d); follow with: construct tail %s --follow\n", l.Name, pid, l.Name)
	}
	return nil
}

// startDetached launches a process that outlives us, with stdin from a file and output appended to a log.
func startDetached(bin string, args, env []string, dir, stdin, logFile string) (int, error) {
	if err := os.MkdirAll(filepath.Dir(logFile), 0o755); err != nil {
		return 0, err
	}
	in, err := os.CreateTemp(statePath(), "stdin-*.txt")
	if err != nil {
		return 0, err
	}
	in.WriteString(stdin)
	in.Seek(0, 0)
	defer func() { in.Close(); os.Remove(in.Name()) }()
	out, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, out
	setDetached(cmd)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func cmdLaneStop(a Args) error {
	if err := refuseInWorker("lane stop"); err != nil {
		return err
	}
	l, err := loadLane(a.Arg(0))
	if err != nil {
		return err
	}
	stopWorker(l)
	return mutateLane(l.Name, func(x *Lane) error {
		if x.Session == "" {
			x.Session = sessionFromLog(x.Name)
		}
		x.PID, x.Mode = 0, ""
		x.note("worker stopped")
		fmt.Printf("Stopped %s\n", x.Name)
		return nil
	})
}

func cmdLaneRun(a Args) error {
	if err := refuseInWorker("lane run"); err != nil {
		return err
	}
	l, err := laneForLaunch(a.Arg(0))
	if err != nil {
		return err
	}
	if busy := workerBusy(l); busy != "" {
		return fmt.Errorf("%s has a running worker (%s); construct lane stop %s first", l.Name, busy, l.Name)
	}
	prepPod(l)
	bin, err := claudeBin()
	if err != nil {
		return err
	}
	settings, err := writeWorkerSettings(l.Name, false)
	if err != nil {
		return err
	}
	args, err := workerArgs(l, settings)
	if err != nil {
		return err
	}
	if l.Session == "" {
		l.Session = sessionFromLog(l.Name)
	}
	prompt := firstNonEmpty(a.Arg(1), resumePrompt)
	full := append([]string{"-p", "--output-format", "json", "--permission-mode", workerPermissionMode()}, args...)
	if l.Session != "" {
		full = append(full, "--resume", l.Session)
	}
	cmd := exec.Command(bin, full...)
	cmd.Dir = l.Pod
	cmd.Env = sessionEnv(map[string]string{"CONSTRUCT_LANE": l.Name, "CONSTRUCT_HOME": constructHome(), "PATH": pathWithBin()})
	cmd.Stdin = strings.NewReader(prompt)
	out, runErr := cmd.CombinedOutput()
	f, err := os.OpenFile(logsPath(l.Name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		f.Write(append(out, '\n'))
		f.Close()
	}
	fmt.Println(strings.TrimSpace(string(out)))
	_ = appendEvent("lane.turn", map[string]any{"lane": l.Name})
	return runErr
}

func cmdLaneWork(a Args) error {
	if err := requireHuman("lane work"); err != nil {
		return err
	}
	l, err := laneForLaunch(a.Arg(0))
	if err != nil {
		return err
	}
	if err := claimForWork(l, a.Bool("takeover")); err != nil {
		return err
	}
	prepPod(l)
	bin, err := claudeBin()
	if err != nil {
		return err
	}
	settings, err := writeWorkerSettings(l.Name, false)
	if err != nil {
		return err
	}
	args, err := workerArgs(l, settings)
	if err != nil {
		return err
	}
	if s := firstNonEmpty(l.Session, sessionFromLog(l.Name)); s != "" {
		args = append(args, "--resume", s)
	}
	if p := a.Arg(1); p != "" {
		args = append(args, p)
	}
	env := sessionEnv(map[string]string{"CONSTRUCT_LANE": l.Name, "CONSTRUCT_HOME": constructHome(), "PATH": pathWithBin()})
	return handoff(bin, append([]string{bin}, args...), env, l.Pod)
}

// workerBusy names the session already driving the lane, or "" if none is.
func workerBusy(l *Lane) string {
	switch {
	case l.PID > 0 && pidAlive(l.PID):
		return fmt.Sprintf("headless worker, pid %d", l.PID)
	case l.Mode == "bg" && l.Session != "":
		return "background session " + l.Session
	}
	return ""
}

// claimForWork keeps two sessions from resuming one lane: it refuses while a worker runs, or with takeover stops it first.
func claimForWork(l *Lane, takeover bool) error {
	busy := workerBusy(l)
	if busy == "" {
		return nil
	}
	if !takeover {
		return fmt.Errorf("%s has a running worker (%s); take it over with construct lane work %s --takeover", l.Name, busy, l.Name)
	}
	stopWorker(l)
	if l.PID > 0 && pidAlive(l.PID) {
		return fmt.Errorf("couldn't stop %s's worker (pid %d); stop it with construct lane stop %s and try again", l.Name, l.PID, l.Name)
	}
	return mutateLane(l.Name, func(x *Lane) error {
		x.Session = firstNonEmpty(x.Session, sessionFromLog(x.Name))
		x.PID, x.Mode = 0, ""
		x.note("worker stopped for takeover")
		l.Session = x.Session
		return nil
	})
}

// operatorPrompt is operator.md, the conventions block, policy.md, then standards.md.
func operatorPrompt() (string, error) {
	p, err := renderRole("operator", allRepos)
	if err != nil {
		return "", err
	}
	for _, f := range []string{homePath("operator", "policy.md"), standardsPath()} {
		if data, err := os.ReadFile(f); err == nil {
			p += "\n\n" + strings.TrimSpace(normalizeNewlines(string(data)))
		}
	}
	return p, nil
}

func stdinIsTTY() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func cmdOperator(a Args) error {
	if err := requireHuman("operator"); err != nil {
		return err
	}
	if !configExists() && stdinIsTTY() {
		if err := firstRunOffer(); err != nil {
			return err
		}
	}
	bin, err := claudeBin()
	if err != nil {
		return err
	}
	settings, err := writeOperatorSettings()
	if err != nil {
		return err
	}
	prompt, err := operatorPrompt()
	if err != nil {
		return err
	}
	pf, err := writePromptFile("operator", prompt)
	if err != nil {
		return err
	}
	args := []string{bin, "--name", "operator", "--settings", settings, "--append-system-prompt-file", pf}
	if m, _ := resolveModel("operator", a.Get("model")); m != "" {
		args = append(args, "--model", m)
	}
	args = append(args, a.Pos...)
	args = append(args, a.Rest...)
	if err := moveCursorToEnd(); err != nil {
		return err
	}
	if err := os.MkdirAll(constructHome(), 0o755); err != nil {
		return err
	}
	env := sessionEnv(map[string]string{"CONSTRUCT_ROLE": "operator", "CONSTRUCT_HOME": constructHome(), "PATH": pathWithBin()})
	return handoff(bin, args, env, constructHome())
}

// firstRunOffer is replaced by the setup flow in milestone 11.
var firstRunOffer = func() error { return nil }

// prepPod runs the repo's approved setup steps in the pod; a failure is a warning.
func prepPod(l *Lane) {
	rc, ok := loadConfig().Checks[l.Repo]
	if !ok || len(rc.Setup) == 0 {
		return
	}
	clone, _ := repoPath(l.Repo)
	sh, err := posixShell()
	if err != nil {
		fmt.Fprintln(os.Stderr, "construct: warning:", err)
		return
	}
	logf, err := os.OpenFile(logsPath(l.Name+"-setup.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		_ = os.MkdirAll(logsPath(""), 0o755)
		logf, err = os.OpenFile(logsPath(l.Name+"-setup.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
	}
	defer logf.Close()
	w := bufio.NewWriter(logf)
	defer w.Flush()
	for _, step := range rc.Setup {
		s := expandCheck(step, clone)
		fmt.Fprintf(w, "[%s] $ %s\n", nowStamp(), s)
		cmd := exec.Command(sh, "-c", s)
		cmd.Dir = l.Pod
		out, err := cmd.CombinedOutput()
		w.Write(out)
		if err != nil {
			fmt.Fprintf(w, "FAILED: %v\n", err)
			fmt.Fprintf(os.Stderr, "construct: warning: setup step failed in %s (see logs/%s-setup.log): %s\n", l.Name, l.Name, s)
		}
	}
}

// expandCheck replaces {clone} and {base} in a check or setup line.
func expandCheck(s, clone string) string {
	return strings.NewReplacer("{clone}", slashPath(clone), "{base}", "origin/"+defaultBranch(clone)).Replace(s)
}
