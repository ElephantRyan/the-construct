package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func startableLane(t *testing.T) (root string, l *Lane) {
	t.Helper()
	root = isolate(t)
	makeRepo(t, root, "api")
	asHuman(t)
	must(t, runCmd("fields", "init", "--count", "1"))
	must(t, runCmd("lane", "new", "l1", "--repo", "api", "--ticket", "ABC-1", "--goal", "Fix the bug"))
	l, _ = loadLane("l1")
	return root, l
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWorkerSettingsShape(t *testing.T) {
	isolate(t)
	t.Setenv("CONSTRUCT_BIN", "/opt/x/construct")
	p, err := writeWorkerSettings("l1", true)
	must(t, err)
	data, _ := os.ReadFile(p)
	s := string(data)
	for _, want := range []string{`"CONSTRUCT_LANE": "l1"`, `"Bash(construct:*)"`, `"Bash(/opt/x/construct:*)"`, `"Bash(git:*)"`,
		`"matcher": "Bash|PowerShell|Edit|Write|MultiEdit|NotebookEdit"`, `"command": "\"/opt/x/construct\" hook pre-tool"`,
		`"command": "\"/opt/x/construct\" hook wait"`, `"asyncRewake": true`, `"timeout": 28800`} {
		if !strings.Contains(s, want) {
			t.Errorf("worker settings missing %s", want)
		}
	}
	p, err = writeOperatorSettings()
	must(t, err)
	data, _ = os.ReadFile(p)
	if !strings.Contains(string(data), `hook pre-tool --role operator`) || !strings.Contains(string(data), `hook operator-wait`) ||
		!strings.Contains(string(data), `"CONSTRUCT_ROLE": "operator"`) {
		t.Fatalf("operator settings: %s", data)
	}
}

func TestLaneStartHeadlessAndResume(t *testing.T) {
	_, l := startableLane(t)
	stub := useStubs(t)
	t.Setenv("STUB_SLEEP", "30")
	must(t, runCmd("lane", "start", "l1"))
	got, _ := loadLane("l1")
	if got.PID == 0 || got.Mode != "headless" {
		t.Fatalf("lane = %+v", got)
	}
	t.Cleanup(func() { stopTree(got.PID) })
	waitFor(t, "stub call", func() bool { return len(stubCalls(t, stub)) > 0 })
	c := stubCalls(t, stub)[0]
	joined := strings.Join(c.Args, " ")
	for _, want := range []string{"-p", "--output-format stream-json", "--verbose", "--permission-mode auto", "--name lane:l1", "--append-system-prompt-file"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q: %s", want, joined)
		}
	}
	if !strings.Contains(c.Stdin, `You are the worker for Construct lane "l1". Ticket: ABC-1.`) || !strings.Contains(c.Stdin, "Goal: Fix the bug.") {
		t.Fatalf("kickoff = %q", c.Stdin)
	}
	if c.Env["CONSTRUCT_LANE"] != "l1" || !pathEq(normPath(c.Cwd, ""), normPath(l.Pod, "")) {
		t.Fatalf("env/cwd = %v %s", c.Env, c.Cwd)
	}
	wantErr(t, runCmd("lane", "start", "l1"), "already has a running worker")

	// the system prompt file holds the rendered worker prompt
	pf := c.Args[indexOf(c.Args, "--append-system-prompt-file")+1]
	prompt, _ := os.ReadFile(pf)
	if !strings.Contains(string(prompt), "You are a Construct worker") || strings.Contains(string(prompt), "{{") {
		t.Fatalf("prompt file: %s", prompt)
	}

	waitFor(t, "log lines", func() bool { return len(renderedTail(logsPath("l1.jsonl"), 10)) >= 3 })
	tail := strings.Join(renderedTail(logsPath("l1.jsonl"), 10), "\n")
	if !strings.Contains(tail, "● session started") || !strings.Contains(tail, "◆ Reading the ticket") || !strings.Contains(tail, "→ Bash git status") {
		t.Fatalf("tail = %s", tail)
	}

	must(t, runCmd("lane", "stop", "l1"))
	waitFor(t, "worker exit", func() bool { return !pidAlive(got.PID) })
	got, _ = loadLane("l1")
	if got.PID != 0 || got.Session != "sess-123" {
		t.Fatalf("after stop %+v", got)
	}
	t.Setenv("STUB_SLEEP", "")
	must(t, runCmd("lane", "start", "l1"))
	waitFor(t, "second call", func() bool { return len(stubCalls(t, stub)) >= 2 })
	c2 := stubCalls(t, stub)[1]
	if !strings.Contains(strings.Join(c2.Args, " "), "--resume sess-123") || c2.Stdin != resumePrompt {
		t.Fatalf("resume call = %+v", c2)
	}
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

func TestStopKillsChildProcesses(t *testing.T) {
	startableLane(t)
	stub := useStubs(t)
	t.Setenv("STUB_SLEEP", "60")
	t.Setenv("STUB_CHILD", "1")
	must(t, runCmd("lane", "start", "l1"))
	l, _ := loadLane("l1")
	childFile := filepath.Join(stub, "child.pid")
	waitFor(t, "child pid", func() bool { return fileExists(childFile) })
	b, _ := os.ReadFile(childFile)
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if !pidAlive(child) {
		t.Fatal("child should be alive")
	}
	must(t, runCmd("lane", "stop", "l1"))
	waitFor(t, "worker and child exit", func() bool { return !pidAlive(l.PID) && !pidAlive(child) })
}

func TestAttachableStart(t *testing.T) {
	startableLane(t)
	useStubs(t)
	must(t, runCmd("lane", "start", "l1", "--attachable"))
	l, _ := loadLane("l1")
	if l.Mode != "bg" || l.Session != "1a2b3c4d" {
		t.Fatalf("lane = %+v", l)
	}
}

func TestWorkRefusesRunningWorker(t *testing.T) {
	startableLane(t)
	stub := useStubs(t)
	t.Setenv("STUB_SLEEP", "30")
	must(t, runCmd("lane", "start", "l1"))
	l, _ := loadLane("l1")
	t.Cleanup(func() { stopTree(l.PID) })
	waitFor(t, "session in log", func() bool { return sessionFromLog("l1") != "" })

	wantErr(t, runCmd("lane", "work", "l1"), "lane work l1 --takeover")
	wantErr(t, runCmd("lane", "run", "l1"), "construct lane stop l1 first")
	if n := len(stubCalls(t, stub)); n != 1 {
		t.Fatalf("refusals must not launch claude; %d calls", n)
	}

	must(t, claimForWork(l, parseArgs([]string{"l1", "--takeover"}).Bool("takeover")))
	if pidAlive(l.PID) {
		t.Fatal("takeover should stop the worker")
	}
	got, _ := loadLane("l1")
	if got.PID != 0 || got.Mode != "" || got.Session != "sess-123" || l.Session != "sess-123" {
		t.Fatalf("after takeover %+v", got)
	}
	must(t, claimForWork(got, false))
}

func TestWorkRefusesBgSession(t *testing.T) {
	startableLane(t)
	useStubs(t)
	must(t, runCmd("lane", "start", "l1", "--attachable"))
	l, _ := loadLane("l1")
	wantErr(t, claimForWork(l, false), "background session 1a2b3c4d")
	must(t, runCmd("lane", "stop", "l1"))
	l, _ = loadLane("l1")
	if l.Mode != "" {
		t.Fatalf("stop should clear the mode: %+v", l)
	}
	must(t, claimForWork(l, false))
}

func TestTailRendering(t *testing.T) {
	isolate(t)
	if got := renderedTail(logsPath("none.jsonl"), 5); len(got) != 0 {
		t.Fatalf("no log should be empty: %v", got)
	}
	big := strings.Repeat(`{"type":"assistant","message":{"content":[{"type":"text","text":"x"}]}}`+"\n", 2000)
	writeFile(t, logsPath("l.jsonl"), big+`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"file_path":"a.go"}}]}}`+"\nnot json\n"+`{"partial":`)
	got := renderedTail(logsPath("l.jsonl"), 2)
	if strings.Join(got, "|") != "→ Edit a.go|! not json" {
		t.Fatalf("tail = %q", got)
	}
	lines, _ := readTailWindow(logsPath("l.jsonl"))
	if strings.HasPrefix(lines[0], `ype"`) || !strings.HasPrefix(lines[0], "{") {
		t.Fatalf("cut first line not skipped: %q", lines[0][:20])
	}
	if a, _ := latestActivity("l"); a != "! not json" {
		t.Fatalf("activity = %q", a)
	}
}

func TestOperatorPromptAndShim(t *testing.T) {
	isolate(t)
	writeFile(t, homePath("operator", "policy.md"), "# Operator policy\nmine\n")
	writeFile(t, standardsPath(), defaultTemplate("standards.md"))
	writeFile(t, conventionsPath(), "## everyone\n- Use metric units\n## operator\n- Batch questions\n## worker\n- Not for operator\n")
	p, err := operatorPrompt()
	must(t, err)
	for _, want := range []string{"You are Operator", "Test's conventions", "- Use metric units", "- Batch questions", "# Operator policy", "## OS-9 — "} {
		if !strings.Contains(p, want) {
			t.Errorf("operator prompt missing %q", want)
		}
	}
	if strings.Contains(p, "Not for operator") || strings.Contains(p, "{{") {
		t.Fatal("wrong conventions or unrendered vars")
	}
	for _, a := range []string{"operator", "/usr/local/bin/operator", `C:\bin\operator.exe`, "OPERATOR.EXE"} {
		if !argv0IsOperator(a) {
			t.Errorf("%s should dispatch to operator", a)
		}
	}
	if argv0IsOperator("construct") {
		t.Fatal("construct is not operator")
	}
}

func TestHeadroomEnv(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(200)
		}
	}))
	defer srv.Close()
	t.Setenv("CONSTRUCT_HEADROOM", "1")
	t.Setenv("CONSTRUCT_HEADROOM_URL", srv.URL)
	headroomChecked = false
	env := headroomEnv()
	if env["ANTHROPIC_BASE_URL"] != srv.URL || env["ENABLE_TOOL_SEARCH"] != "true" {
		t.Fatalf("env = %v", env)
	}
	t.Setenv("CONSTRUCT_HEADROOM", "0")
	if headroomEnv() != nil {
		t.Fatal("disabled headroom should give no env")
	}
	headroomChecked = false
	t.Cleanup(func() { headroomChecked = false })
}

func TestClaudeShimUnwrap(t *testing.T) {
	if os.PathSeparator != '\\' {
		t.Skip("Windows only")
	}
	isolate(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	writeFile(t, exe, "x")
	writeFile(t, filepath.Join(dir, "claude.cmd"), "@ECHO off\r\nSETLOCAL\r\n\"%dp0%\\node_modules\\@anthropic-ai\\claude-code\\bin\\claude.exe\"   %*\r\n")
	t.Setenv("PATH", dir)
	t.Setenv("CONSTRUCT_CLAUDE", "")
	got, err := claudeBin()
	must(t, err)
	if !pathEq(got, exe) {
		t.Fatalf("claudeBin = %s", got)
	}
}
