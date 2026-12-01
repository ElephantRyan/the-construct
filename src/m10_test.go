package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellQuoteAndSummary(t *testing.T) {
	if got := shellQuote("it's; rm -rf /"); got != `'it'\''s; rm -rf /'` {
		t.Fatalf("shellQuote = %s", got)
	}
	rc := RepoChecks{Setup: []string{"true"}, Checks: []Check{{Name: "lint", Run: "make lint"}}}
	if got := checksSummary(rc); got != "1 checks (lint) + 1 pod setup step(s)" {
		t.Fatalf("summary = %s", got)
	}
	for _, bad := range []string{`{"checks":[]}`, `{"checks":[{"name":"a"}]}`, `{"checks":[{"name":"a","run":"x\ny"}]}`, `{"checks":[{"name":"a","run":"b"}],"extra":1}`, `nope`} {
		if _, err := parseRepoChecks(bad); err == nil {
			t.Errorf("%s should be invalid", bad)
		}
	}
}

func TestParseCIResult(t *testing.T) {
	cases := map[string][2]string{
		"Result: pass — 3 checks green":        {"pass", "3 checks green"},
		"**Result:** FAIL - lint broke":        {"fail", "lint broke"},
		"Result: fail — a\nmore\nResult: pass": {"pass", "all checks passed"},
		"- result: `fail`":                     {"fail", "checks failed"},
		"nothing":                              {"error", "no Result: line in the CI report"},
	}
	for in, want := range cases {
		s, sum := parseCIResult(in)
		if s != want[0] || sum != want[1] {
			t.Errorf("parseCIResult(%q) = %s, %q; want %v", in, s, sum, want)
		}
	}
}

func approveChecks(t *testing.T, repo, js string) {
	t.Helper()
	asHuman(t)
	must(t, runCmd("propose", "setting", "checks."+repo, js))
	must(t, runCmd("approve", lastProposal(t).ID))
}

func TestCIRun(t *testing.T) {
	_, l := startableLane(t)
	approveChecks(t, "api", `{"setup":["echo setup > setup-ran.txt"],"checks":[{"name":"touch","run":"touch"},{"name":"bad","run":"exit 3"}]}`)
	asWorker(t, "l1")
	t.Chdir(l.Pod)
	must(t, runCmd("ci", "run", "touch", "--", "it's; touch pwned"))
	if !fileExists(filepath.Join(l.Pod, "it's; touch pwned")) || fileExists(filepath.Join(l.Pod, "pwned")) {
		t.Fatal("extra args must be quoted so they can't add commands")
	}
	err := runCmd("ci", "run", "bad")
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 3 {
		t.Fatalf("exit code not propagated: %v", err)
	}
	wantErr(t, runCmd("ci", "run", "nope"), "no check")
	asHuman(t)
	must(t, runCmd("ci", "run", "touch", "--lane", "l1", "--", "second"))
	if !fileExists(filepath.Join(l.Pod, "second")) {
		t.Fatal("--lane run")
	}
	prepPod(l)
	if !fileExists(filepath.Join(l.Pod, "setup-ran.txt")) {
		t.Fatal("setup steps should run in the pod")
	}
}

func TestCIJobAndShipGate(t *testing.T) {
	_, l := startableLane(t)
	stub := useStubs(t)
	approveChecks(t, "api", `{"checks":[{"name":"lint","run":"true","mirrors":"ci/lint"}]}`)
	lane, _ := loadLane("l1")
	if p := ciShipProblem(lane); !strings.Contains(p, "never ran") {
		t.Fatalf("gate = %q", p)
	}
	writeFile(t, filepath.Join(stub, "claude-ci-lane-l1.out"), "lint: ok\nResult: pass — lint clean\n")
	must(t, runCmd("ci", "l1", "--wait"))
	lane, _ = loadLane("l1")
	if lane.CI == nil || lane.CI.State != "pass" || lane.CI.Summary != "lint clean" || !fileExists(lane.CI.File) {
		t.Fatalf("ci = %+v", lane.CI)
	}
	if p := ciShipProblem(lane); p != "" {
		t.Fatalf("gate after pass = %q", p)
	}
	var ciCall stubCall
	for _, c := range stubCalls(t, stub) {
		if c.Key == "claude-ci-lane-l1" {
			ciCall = c
		}
	}
	if !strings.Contains(ciCall.Stdin, "- lint: true (mirrors ci/lint)") || !strings.Contains(strings.Join(ciCall.Args, " "), "Bash(construct ci run:*)") {
		t.Fatalf("ci call = %+v", ciCall)
	}
	writeFile(t, filepath.Join(l.Pod, "new.txt"), "x\n")
	gitRun(t, l.Pod, "add", ".")
	gitRun(t, l.Pod, "commit", "-m", "more")
	lane, _ = loadLane("l1")
	if p := ciShipProblem(lane); !strings.Contains(p, "different HEAD") {
		t.Fatalf("gate after new commit = %q", p)
	}
	evs, _ := readEvents()
	found := false
	for _, e := range evs {
		found = found || e.Event == "ci.done"
	}
	if !found {
		t.Fatal("no ci.done event")
	}
}

func TestCIReapDead(t *testing.T) {
	isolate(t)
	must(t, writeRecord("lanes", "l1", Lane{Name: "l1", State: "active", CI: &CIRun{State: "running", PID: 999999}, Created: nowStamp()}))
	reapDeadCI("l1")
	l, _ := loadLane("l1")
	if l.CI.State != "error" || !strings.Contains(l.CI.Summary, "exited without a result") {
		t.Fatalf("ci = %+v", l.CI)
	}
}

func TestCIDiscoveryReport(t *testing.T) {
	root := isolate(t)
	makeRepo(t, root, "api")
	asHuman(t)
	report := filepath.Join(root, "report.md")
	writeFile(t, report, "first\n```json\n{\"checks\":[{\"name\":\"old\",\"run\":\"x\"}]}\n```\nbetter:\n```json\n{\"setup\":[\"cp -r {clone}/vendor vendor\"],\"checks\":[{\"name\":\"lint\",\"run\":\"make lint\",\"mirrors\":\"ci/lint\"}]}\n```\n")
	must(t, runCmd("ci", "discover", "api", "--report", report))
	p := lastProposal(t)
	if p.Key != "checks.api" || p.By != "ci" || !strings.Contains(p.Value, `"lint"`) || !strings.HasPrefix(p.Why, "ci discovery; report: ") {
		t.Fatalf("p = %+v", p)
	}
	writeFile(t, report, "no block here")
	wantErr(t, runCmd("ci", "discover", "api", "--report", report), "no ```json block")
}

func TestShipListsEveryGate(t *testing.T) {
	_, l := startableLane(t)
	approveChecks(t, "api", `{"checks":[{"name":"lint","run":"true"}]}`)
	writeFile(t, filepath.Join(l.Pod, "dirty.txt"), "x\n")
	asWorker(t, "l1")
	must(t, runCmd("ask", "Q?"))
	asHuman(t)
	must(t, runCmd("decide", "Something for everyone"))
	err := runCmd("ship", "l1")
	for _, want := range []string{"not in-review", "open questions: q-1", "unacknowledged decisions: d-1", "uncommitted changes", "no commits ahead", "CI never ran"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ship error missing %q: %v", want, err)
		}
	}
}

func TestShipCreatesDraftPR(t *testing.T) {
	root, l := startableLane(t)
	stub := useStubs(t)
	writeFile(t, filepath.Join(l.Pod, "work.txt"), "x\n")
	gitRun(t, l.Pod, "add", ".")
	gitRun(t, l.Pod, "commit", "-m", "work")
	asWorker(t, "l1")
	must(t, runCmd("lane", "state", "in-review"))
	asHuman(t)
	writeFile(t, filepath.Join(stub, "gh-pr-create.out"), "Creating draft pull request\nhttps://github.com/acme/api/pull/9\n")
	body := filepath.Join(root, "body.md")
	writeFile(t, body, "## What\nExact body\n")
	must(t, runCmd("ship", "l1", "--body-file", body))
	got, _ := loadLane("l1")
	if got.PR != "https://github.com/acme/api/pull/9" {
		t.Fatalf("pr = %q", got.PR)
	}
	bare := filepath.Join(root, "api.git")
	if out := gitRun(t, bare, "branch", "--list", "tester/l1"); !strings.Contains(out, "tester/l1") {
		t.Fatal("branch not pushed")
	}
	var call stubCall
	for _, c := range stubCalls(t, stub) {
		if c.Key == "gh-pr-create" {
			call = c
		}
	}
	joined := strings.Join(call.Args, " ")
	if !strings.Contains(joined, "--draft") || !strings.Contains(joined, "--title ABC-1: Fix the bug") || !strings.Contains(joined, "--head tester/l1") {
		t.Fatalf("gh args %s", joined)
	}
	data, _ := os.ReadFile(findingsPath("l1-pr-body.md"))
	if string(data) != "## What\nExact body\n" {
		t.Fatalf("body %q", data)
	}
	// a second ship pushes an update without a new PR
	writeFile(t, filepath.Join(l.Pod, "more.txt"), "y\n")
	gitRun(t, l.Pod, "add", ".")
	gitRun(t, l.Pod, "commit", "-m", "more")
	must(t, runCmd("ship", "l1"))
	creates := 0
	for _, c := range stubCalls(t, stub) {
		if c.Key == "gh-pr-create" {
			creates++
		}
	}
	if creates != 1 {
		t.Fatalf("gh pr create ran %d times", creates)
	}
}
