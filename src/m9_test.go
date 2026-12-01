package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestParseVerdict(t *testing.T) {
	cases := map[string]string{
		"blah\nVerdict: approve with nits — small things":      "approve with nits — small things",
		"**Verdict:** request changes\nmore":                   "request changes",
		"Verdict: approve\n...\n## Verdict\n\nrequest changes": "request changes",
		"no marker here":                       "unknown",
		"Verdict:   \n\n  approve  ":           "approve",
		"verdict: " + strings.Repeat("x", 150): strings.Repeat("x", 99) + "…",
	}
	for in, want := range cases {
		if got := parseVerdict(in); got != want {
			t.Errorf("parseVerdict(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRemoteMatchingAndJobNames(t *testing.T) {
	for _, r := range []string{"https://github.com/Acme/API.git", "git@github.com:acme/api.git", "ssh://git@github.com/acme/api", "https://github.com/acme/api/"} {
		if !remoteMatches(r, "acme", "api") {
			t.Errorf("%s should match acme/api", r)
		}
	}
	if remoteMatches("https://github.com/acme/api-v2.git", "acme", "api") || remoteMatches("https://gitlab.com/acme/api", "acme", "api") {
		t.Fatal("false match")
	}
	if got := prJobName("My_Repo.js", "42"); got != "pr-my-repo-js-42" {
		t.Fatalf("job name %q", got)
	}
	if !isLaneReviewer("smith") || !isLaneReviewer("security") || isLaneReviewer("review-pr") || isLaneReviewer("worker") || isLaneReviewer("nope") {
		t.Fatal("isLaneReviewer")
	}
}

func TestReviewPRToolsAndKickoff(t *testing.T) {
	isolate(t)
	dir := writeSkill(t, filepath.Join(userSkillsDir(), "pr-check"), "pr-check", "pull-request checks", "Run the script.")
	writeFile(t, filepath.Join(dir, "scripts", "check.py"), "print(1)\n")
	writeSkill(t, filepath.Join(userSkillsDir(), "second"), "second", "x", "y")
	must(t, saveConfig(&Config{Skills: map[string][]string{"review-pr": {"pr-check", "second"}}}))
	tools := reviewPRTools()
	want := "Bash(python3 " + slashPath(filepath.Join(dir, "scripts")) + "/:*)"
	if !strings.Contains(tools, want) || !strings.Contains(tools, "Bash(python3 ~/") || !strings.Contains(tools, "Bash(gh pr checks:*)") {
		t.Fatalf("tools = %s", tools)
	}
	k := reviewPRKickoff(prJob{URL: "u", Title: "T", Base: "main", Head: "abc"})
	if !strings.Contains(k, "Use /pr-check, /second where they apply.") || !strings.Contains(k, "End with `Verdict:") {
		t.Fatalf("kickoff = %s", k)
	}
}

func TestLaneReview(t *testing.T) {
	_, l := startableLane(t)
	stub := useStubs(t)
	writeFile(t, filepath.Join(l.Pod, "app", "y.go"), "package app\n")
	gitRun(t, l.Pod, "add", ".")
	gitRun(t, l.Pod, "commit", "-m", "work")
	writeFile(t, filepath.Join(stub, "claude-review-smith-l1.out"), "## Findings\n1. app/y.go:1 — nothing really\nVerdict: approve with nits — tidy up\n")
	wantErr(t, runCmd("review", "l1", "--with", "ci"), "isn't a lane reviewer")
	must(t, runCmd("review", "l1"))
	calls := stubCalls(t, stub)
	c := calls[len(calls)-1]
	joined := strings.Join(c.Args, " ")
	for _, want := range []string{"--permission-mode dontAsk", "Bash(git diff:*)", "--disallowedTools Edit,Write,NotebookEdit,MultiEdit,PowerShell", "--model claude-opus-5-5"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q: %s", want, joined)
		}
	}
	if !strings.Contains(c.Stdin, "Run exactly `git diff ") || !strings.Contains(c.Stdin, "app/y.go") {
		t.Fatalf("kickoff %q", c.Stdin)
	}
	got, _ := loadLane("l1")
	if !strings.Contains(got.Log[len(got.Log)-1].Text, "review (smith): approve with nits — tidy up") {
		t.Fatalf("log %+v", got.Log)
	}
	evs, _ := readEvents()
	if evs[len(evs)-1].Event != "lane.review" {
		t.Fatalf("event %s", evs[len(evs)-1].Event)
	}
	msgs, _ := listRecords[Message]("messages")
	if len(msgs) != 0 {
		t.Fatal("a review must never be forwarded automatically")
	}
}

func TestReviewPRJob(t *testing.T) {
	root := isolate(t)
	clone := makeRepo(t, root, "api")
	bare := filepath.Join(root, "api.git")
	// a PR head on the bare origin, and a GitHub URL rewritten to the local bare repo
	gitRun(t, clone, "checkout", "-b", "feature")
	writeFile(t, filepath.Join(clone, "feature.txt"), "f\n")
	gitRun(t, clone, "add", ".")
	gitRun(t, clone, "commit", "-m", "feature")
	head := gitRun(t, clone, "rev-parse", "HEAD")
	gitRun(t, clone, "push", "origin", "HEAD:refs/pull/7/head")
	gitRun(t, clone, "checkout", "main")
	gitRun(t, clone, "remote", "set-url", "origin", "https://github.com/acme/api.git")
	gitRun(t, root, "config", "--global", "url."+filepath.ToSlash(bare)+".insteadOf", "https://github.com/acme/api.git")

	asHuman(t)
	must(t, runCmd("fields", "init", "--count", "1"))
	stub := useStubs(t)
	writeFile(t, filepath.Join(stub, "gh-pr-view.out"), `{"title":"Add feature","baseRefName":"main","headRefOid":"`+head+`","url":"https://github.com/acme/api/pull/7"}`)
	writeFile(t, filepath.Join(stub, "claude-review-pr-pr-api-7.out"), "## Summary\nAdds a file.\nVerdict: approve — fine\n")
	wantErr(t, runCmd("review-pr", "https://gitlab.com/x/y/pull/1"), "needs a URL")
	must(t, runCmd("review-pr", "https://github.com/acme/api/pull/7", "--wait"))
	l, err := loadLane("pr-api-7")
	must(t, err)
	if l.State != "done" || l.PodState != "released" || !dirEmpty(l.Pod) || l.Kind != "review" {
		t.Fatalf("job = %+v", l)
	}
	if !strings.Contains(l.Log[len(l.Log)-1].Text, "review-pr verdict: approve — fine") {
		t.Fatalf("log %+v", l.Log)
	}
	var reviewCall *stubCall
	for _, c := range stubCalls(t, stub) {
		if c.Key == "claude-review-pr-pr-api-7" {
			c := c
			reviewCall = &c
		}
	}
	if reviewCall == nil || !strings.Contains(reviewCall.Stdin, head) {
		t.Fatalf("review call %+v", reviewCall)
	}
	for _, c := range stubCalls(t, stub) {
		if c.Name == "gh" && (strings.Contains(strings.Join(c.Args, " "), "comment") || strings.Contains(strings.Join(c.Args, " "), "review")) {
			t.Fatalf("review-pr must never post: %v", c.Args)
		}
	}
	// review jobs refuse worker launches and never receive decisions
	must(t, writeRecord("lanes", "pr-x-1", Lane{Name: "pr-x-1", Kind: "review", State: "active", PodState: "leased", Pod: root, Created: nowStamp()}))
	wantErr(t, runCmd("lane", "start", "pr-x-1"), "review job")
	must(t, runCmd("decide", "Everyone"))
	var d Decision
	must(t, readRecord("decisions", "d-1", &d))
	if d.delivery("pr-x-1") != nil {
		t.Fatal("review jobs never receive decisions")
	}
}
