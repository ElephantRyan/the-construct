package main

// The scenario harness (SPEC §27): each scenario drives the built construct binary end to end,
// one process per command or hook, with claude and gh stubbed.

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type scenario struct {
	t    *testing.T
	root string
	stub string
	bin  string
}

func newScenario(t *testing.T) *scenario {
	t.Helper()
	root := isolate(t)
	stub := useStubs(t)
	t.Setenv("CONSTRUCT_POLL", "50ms")
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	return &scenario{t: t, root: root, stub: stub, bin: filepath.Join(stubBinDir, "construct"+exe)}
}

// env builds the environment for one call; who is "human", "operator", "setup" or a lane name (worker).
func (s *scenario) env(who string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k != "CONSTRUCT_LANE" && k != "CONSTRUCT_ROLE" {
			env = append(env, kv)
		}
	}
	switch who {
	case "human":
	case "operator", "setup":
		env = append(env, "CONSTRUCT_ROLE="+who)
	default:
		env = append(env, "CONSTRUCT_LANE="+who)
	}
	return append(env, extra...)
}

type result struct {
	out, err string
	code     int
}

func (s *scenario) run(who string, args ...string) result {
	return s.runIn(who, "", "", args...)
}

func (s *scenario) runIn(who, dir, stdin string, args ...string) result {
	s.t.Helper()
	cmd := exec.Command(s.bin, args...)
	cmd.Env = s.env(who)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		s.t.Fatalf("running %v: %v", args, err)
	}
	return result{out.String(), errb.String(), code}
}

func (s *scenario) ok(who string, args ...string) string {
	s.t.Helper()
	r := s.run(who, args...)
	if r.code != 0 {
		s.t.Fatalf("construct %v (as %s) exited %d: %s%s", args, who, r.code, r.out, r.err)
	}
	return r.out
}

func (s *scenario) refused(who, want string, args ...string) {
	s.t.Helper()
	r := s.run(who, args...)
	if r.code == 0 || !strings.Contains(r.out+r.err, want) {
		s.t.Fatalf("construct %v (as %s): want refusal containing %q, got %d: %s%s", args, who, want, r.code, r.out, r.err)
	}
}

func (s *scenario) hook(who, event, input string) result {
	s.t.Helper()
	return s.runIn(who, "", input, "hook", event)
}

func (s *scenario) startHook(who, event string) (*exec.Cmd, *bytes.Buffer, chan int) {
	s.t.Helper()
	cmd := exec.Command(s.bin, "hook", event)
	cmd.Env = s.env(who)
	cmd.Stdin = strings.NewReader("{}")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		err := cmd.Wait()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		done <- code
	}()
	s.t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd, &errb, done
}

func waitCode(t *testing.T, done chan int, d time.Duration) int {
	t.Helper()
	select {
	case c := <-done:
		return c
	case <-time.After(d):
		t.Fatalf("process did not exit within %v", d)
		return -1
	}
}

func (s *scenario) lanes(n int) {
	s.t.Helper()
	makeRepo(s.t, s.root, "api")
	s.ok("human", "fields", "init", "--count", "2")
	s.ok("human", "lane", "new", "one", "--repo", "api", "--area", "app/models")
	if n > 1 {
		s.ok("human", "lane", "new", "two", "--repo", "api", "--area", "web/")
	}
}

func TestScenario01_PodsBusy(t *testing.T) {
	s := newScenario(t)
	s.lanes(2)
	s.refused("operator", "all 2 pods are busy", "lane", "new", "three", "--repo", "api")
}

func TestScenario02_DecisionRoutingAndAckGate(t *testing.T) {
	s := newScenario(t)
	s.lanes(2)
	s.ok("human", "decide", "Models are immutable", "--affects", "app/**")
	var d Decision
	must(t, readRecord("decisions", "d-1", &d))
	if d.delivery("one") == nil || d.delivery("two") != nil {
		t.Fatalf("deliveries %+v", d.Deliveries)
	}
	s.refused("one", "unacknowledged decisions d-1", "lane", "state", "in-review")
	r := s.hook("one", "stop", "{}")
	if !strings.Contains(r.out, `"decision":"block"`) {
		t.Fatalf("stop hook should block: %s", r.out)
	}
	s.refused("one", "needs --note", "ack", "d-1", "--impact", "rework")
	s.ok("one", "ack", "d-1", "--impact", "rework", "--note", "freeze the structs")
	s.ok("one", "lane", "state", "in-review")
}

func TestScenario03_WorkerGuards(t *testing.T) {
	s := newScenario(t)
	s.lanes(1)
	l, _ := loadLane("one")
	outside := filepath.VolumeName(s.root) + string(filepath.Separator) + "construct-scenario-outside.go"
	cases := []map[string]any{
		{"tool_name": "Bash", "tool_input": map[string]string{"command": "git push origin HEAD"}},
		{"tool_name": "Bash", "tool_input": map[string]string{"command": "gh pr create --fill"}},
		{"tool_name": "Bash", "tool_input": map[string]string{"command": "construct ship one"}},
		{"tool_name": "Edit", "tool_input": map[string]string{"file_path": outside}},
	}
	for _, c := range cases {
		c["cwd"] = l.Pod
		in, _ := json.Marshal(c)
		r := s.hook("one", "pre-tool", string(in))
		var v struct {
			H struct {
				Event    string `json:"hookEventName"`
				Decision string `json:"permissionDecision"`
				Reason   string `json:"permissionDecisionReason"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(r.out), &v); err != nil || v.H.Event != "PreToolUse" || v.H.Decision != "deny" || !strings.HasPrefix(v.H.Reason, "Construct guard: ") {
			t.Errorf("%v: not denied: %q", c, r.out)
		}
	}
}

func TestScenario04_AskAnswerInjectOnce(t *testing.T) {
	s := newScenario(t)
	s.lanes(1)
	s.ok("one", "ask", "Which table?")
	if l, _ := loadLane("one"); l.State != "blocked" {
		t.Fatalf("state %s", l.State)
	}
	s.ok("human", "answer", "q-1", "The orders table")
	if l, _ := loadLane("one"); l.State != "active" {
		t.Fatalf("state %s", l.State)
	}
	r := s.hook("one", "post-tool", "{}")
	if strings.Count(r.out, "## Answer to q-1") != 1 || !strings.Contains(r.out, "The orders table") {
		t.Fatalf("first inject %q", r.out)
	}
	if r := s.hook("one", "post-tool", "{}"); r.out != "" {
		t.Fatalf("second inject %q", r.out)
	}
}

func TestScenario05_OperatorAuthority(t *testing.T) {
	s := newScenario(t)
	s.lanes(1)
	writeFile(t, standardsPath(), defaultTemplate("standards.md"))
	s.ok("one", "ask", "Rename the column?")
	s.refused("operator", "needs --cite", "answer", "q-1", "yes", "--by", "operator")
	s.refused("operator", `is "propose"`, "answer", "q-1", "yes", "--cite", "OS-2")
	s.ok("operator", "answer", "q-1", "yes", "--relayed", "sure, rename it")
	var q Question
	must(t, readRecord("questions", "q-1", &q))
	if q.AnsweredBy != "human" {
		t.Fatalf("answered by %s", q.AnsweredBy)
	}
}

func TestScenario06_ExileSweepReclaim(t *testing.T) {
	s := newScenario(t)
	s.lanes(1)
	l, _ := loadLane("one")
	writeFile(t, filepath.Join(l.Pod, "wip.txt"), "unsaved\n")
	out := s.ok("operator", "lane", "close", "one")
	if !strings.Contains(out, "EXILED") {
		t.Fatalf("close output %s", out)
	}
	if out := s.ok("operator", "sweep"); !strings.Contains(out, "one") || !strings.Contains(out, "uncommitted changes") {
		t.Fatalf("sweep %s", out)
	}
	s.refused("operator", "destroys the work", "reclaim", "one")
	if !fileExists(filepath.Join(l.Pod, "wip.txt")) {
		t.Fatal("work must survive a refused reclaim")
	}
}

func TestScenario07_ShipListsEveryGate(t *testing.T) {
	s := newScenario(t)
	s.lanes(1)
	l, _ := loadLane("one")
	writeFile(t, filepath.Join(l.Pod, "dirty.txt"), "x\n")
	s.ok("one", "ask", "Q?")
	s.ok("human", "decide", "For everyone")
	r := s.run("operator", "ship", "one")
	for _, want := range []string{"not in-review", "open questions", "unacknowledged decisions", "uncommitted changes", "no commits ahead"} {
		if r.code == 0 || !strings.Contains(r.err, want) {
			t.Errorf("ship error missing %q: %s", want, r.err)
		}
	}
}

func TestScenario08_WaitRewake(t *testing.T) {
	s := newScenario(t)
	s.lanes(1)
	_, _, first := s.startHook("one", "wait")
	time.Sleep(400 * time.Millisecond)
	_, errb, second := s.startHook("one", "wait")
	if code := waitCode(t, first, 5*time.Second); code != 0 {
		t.Fatalf("replaced waiter exited %d", code)
	}
	s.ok("human", "tell", "one", "use the new helper")
	if code := waitCode(t, second, 5*time.Second); code != 2 || !strings.Contains(errb.String(), "use the new helper") {
		t.Fatalf("waiter %d %s", code, errb.String())
	}
}

func TestScenario09_OperatorWait(t *testing.T) {
	s := newScenario(t)
	s.lanes(1)
	must(t, moveCursorToEnd())
	_, errb, done := s.startHook("operator", "operator-wait")
	time.Sleep(300 * time.Millisecond)
	s.ok("human", "tell", "one", "not a wake event")
	time.Sleep(300 * time.Millisecond)
	select {
	case c := <-done:
		t.Fatalf("woke on message.new: %d %s", c, errb)
	default:
	}
	s.ok("one", "ask", "Q?")
	if code := waitCode(t, done, 5*time.Second); code != 2 || !strings.Contains(errb.String(), "question.ask") {
		t.Fatalf("operator-wait %d %s", code, errb.String())
	}
	// a dead worker pid is reaped into lane.stalled
	dead := exec.Command("git", "--version")
	must(t, dead.Run())
	must(t, mutateLane("one", func(l *Lane) error { l.PID = dead.Process.Pid; return nil }))
	_, errb2, done2 := s.startHook("operator", "operator-wait")
	if code := waitCode(t, done2, 5*time.Second); code != 2 || !strings.Contains(errb2.String(), "lane.stalled") {
		t.Fatalf("reap %d %s", code, errb2.String())
	}
}

func TestScenario10_SettingProposal(t *testing.T) {
	s := newScenario(t)
	s.refused("operator", "needs {lane} or {ticket}", "propose", "setting", "branch_format", "x")
	out := s.ok("operator", "propose", "setting", "branch_format", "{prefix}/{ticket}", "--why", "team style")
	id := strings.Fields(strings.TrimPrefix(out, "Proposed "))[0]
	id = strings.TrimSuffix(id, ":")
	s.ok("human", "approve", id)
	resetConfigCache()
	if loadConfig().BranchFormat != "{prefix}/{ticket}" {
		t.Fatalf("config %+v", loadConfig())
	}
}

func TestScenario11_DayOne(t *testing.T) {
	s := newScenario(t)
	origins := filepath.Join(s.root, "origins")
	work := filepath.Join(s.root, "work")
	must(t, os.MkdirAll(origins, 0o755))
	must(t, os.MkdirAll(work, 0o755))
	makeRepo(t, origins, "api")
	makeRepo(t, origins, "web")
	must(t, os.Remove(reposConfPath()))
	gitRun(t, work, "clone", filepath.Join(origins, "api.git"), "api")
	gitRun(t, work, "clone", filepath.Join(origins, "web.git"), "web")
	apiClone := filepath.Join(work, "api")
	writeFile(t, filepath.Join(apiClone, "CLAUDE.md"), "# Rules\n- Use pnpm, not npm\n")
	writeFile(t, filepath.Join(apiClone, ".github", "workflows", "ci.yml"), "jobs:\n  lint:\n    steps:\n      - run: make lint\n")
	writeFile(t, filepath.Join(apiClone, ".github", "pull_request_template.md"), "## What\n## Why\n")
	if fileExists(configPath()) || fileExists(reposConfPath()) {
		t.Fatal("CONSTRUCT_HOME should start empty")
	}
	// the stubbed setup agent records items the way the real one would
	cmds := [][]string{
		{s.bin, "setup", "add", "setting", "repo.api", apiClone, "--from", "scan", "--why", "has CI and agent instructions"},
		{s.bin, "setup", "add", "setting", "repo.web", filepath.Join(work, "web"), "--from", "scan", "--why", "second repo"},
		{s.bin, "setup", "add", "setting", "pods", "2", "--from", "scan", "--why", "two repos"},
		{s.bin, "setup", "add", "setting", "checks.api", `{"checks":[{"name":"lint","run":"make lint","mirrors":"lint"}]}`, "--from", filepath.Join(apiClone, ".github", "workflows", "ci.yml") + ":4", "--why", "mirrors the lint job"},
		{s.bin, "setup", "add", "convention", "Use pnpm, not npm", "--for", "worker", "--from", filepath.Join(apiClone, "CLAUDE.md") + ":2", "--why", "stated in CLAUDE.md"},
		{s.bin, "setup", "add", "setting", "pr_format", filepath.Join(apiClone, ".github", "pull_request_template.md"), "--from", filepath.Join(apiClone, ".github", "pull_request_template.md"), "--why", "the repo's PR template"},
	}
	data, _ := json.Marshal(cmds)
	writeFile(t, filepath.Join(s.stub, "claude-setup.commands.json"), string(data))
	writeFile(t, filepath.Join(s.stub, "claude-setup.out"), "Found two repos with CI.\nResult: planned 6 items\n")
	r := s.runIn("human", work, "", "setup", "--agent", "--root", work)
	if r.code != 0 {
		t.Fatalf("setup --agent: %s%s", r.out, r.err)
	}
	for _, want := range []string{"repos:", "repo.api", "pods:", "checks:", "checks.api", "conventions:", "Use pnpm, not npm", "pr_format", "from: "} {
		if !strings.Contains(r.out, want) {
			t.Errorf("plan missing %q:\n%s", want, r.out)
		}
	}
	if fileExists(configPath()) || fileExists(reposConfPath()) {
		t.Fatal("nothing may be applied before setup apply")
	}
	var setupCall *stubCall
	for _, c := range stubCalls(t, s.stub) {
		if c.Key == "claude-setup" {
			c := c
			setupCall = &c
		}
	}
	if setupCall == nil || setupCall.Env["CONSTRUCT_ROLE"] != "setup" || !strings.Contains(setupCall.Stdin, `"kind": "ci"`) {
		t.Fatalf("setup agent call %+v", setupCall)
	}
	s.refused("setup", "human only", "setup", "apply")
	s.ok("human", "setup", "apply")
	resetConfigCache()
	if _, err := repoPath("api"); err != nil {
		t.Fatal("repos.conf not written")
	}
	if len(slots()) != 2 || loadConfig().Checks["api"].Checks[0].Name != "lint" || loadConfig().PRFormat == "" || len(conventionLines("worker", "")) != 1 {
		t.Fatalf("apply incomplete: slots=%d config=%+v", len(slots()), loadConfig())
	}
	if !fileExists(standardsPath()) || !fileExists(homePath("operator", "policy.md")) {
		t.Fatal("operator files not rendered")
	}
	s.ok("human", "operator")
	var opCall *stubCall
	for _, c := range stubCalls(t, s.stub) {
		if c.Key == "claude-operator" {
			c := c
			opCall = &c
		}
	}
	if opCall == nil {
		t.Fatal("operator never launched claude")
	}
	joined := strings.Join(opCall.Args, " ")
	if !strings.Contains(joined, "--name operator") || !strings.Contains(joined, "--settings") || opCall.Env["CONSTRUCT_ROLE"] != "operator" {
		t.Fatalf("operator call %s %v", joined, opCall.Env)
	}
	prompt, _ := os.ReadFile(opCall.Args[indexOf(opCall.Args, "--append-system-prompt-file")+1])
	for _, want := range []string{"You are Operator", "# Operator policy", "## OS-1 — "} {
		if !strings.Contains(string(prompt), want) {
			t.Errorf("operator prompt missing %q", want)
		}
	}
	if strings.Contains(string(prompt), "Use pnpm, not npm") {
		t.Error("worker convention leaked into Operator's prompt")
	}
}
