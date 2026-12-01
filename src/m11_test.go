package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickReposAndFreshStandards(t *testing.T) {
	if got, _ := pickRepos("1,3", 3); len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("1,3 = %v", got)
	}
	if got, _ := pickRepos("all", 2); len(got) != 2 {
		t.Fatalf("all = %v", got)
	}
	if got, _ := pickRepos("", 2); got != nil {
		t.Fatalf("blank = %v", got)
	}
	if _, err := pickRepos("4", 3); err == nil {
		t.Fatal("out of range accepted")
	}
	if got, _ := pickRepos("2, 2,1", 3); len(got) != 2 {
		t.Fatalf("duplicates = %v", got)
	}
	fs := freshStandards()
	if len(parseStandards(fs)) != 0 || !strings.Contains(fs, "# Default standards") || !strings.Contains(fs, "# Learned standards") || !strings.Contains(fs, "# Operator Standards") {
		t.Fatalf("fresh = %q", fs)
	}
}

// fixtureWorkplace builds a root with two clones and the kinds of files setup looks for.
func fixtureWorkplace(t *testing.T, root string) string {
	t.Helper()
	work := filepath.Join(root, "work")
	must(t, os.MkdirAll(work, 0o755))
	api := makeRepo(t, work, "api")
	// the fixture should look like a fresh machine: no seed clone, nothing registered yet
	must(t, os.RemoveAll(filepath.Join(work, "api-seed")))
	must(t, os.Remove(reposConfPath()))
	writeFile(t, filepath.Join(api, "CLAUDE.md"), "# API\n- Use pnpm, not npm\n")
	writeFile(t, filepath.Join(api, "src", "CLAUDE.md"), "nested\n")
	writeFile(t, filepath.Join(api, ".github", "workflows", "ci.yml"), "jobs:\n  lint:\n    run: make lint\n")
	writeFile(t, filepath.Join(api, ".github", "pull_request_template.md"), "## What\n## Why\n")
	writeFile(t, filepath.Join(api, "Makefile"), "lint:\n\ttrue\n")
	writeFile(t, filepath.Join(api, "CONTRIBUTING.md"), "Write tests.\n")
	writeFile(t, filepath.Join(api, "docs", "adr", "0001-x.md"), "ADR\n")
	writeFile(t, filepath.Join(api, "docs", "style-guide.md"), "style\n")
	writeFile(t, filepath.Join(api, ".claude", "agents", "perf-reviewer.md"), "Review for performance.\n")
	writeFile(t, filepath.Join(api, ".env"), "SECRET=1\n")
	writeFile(t, filepath.Join(api, "config", "secrets.yaml"), "k: v\n")
	writeFile(t, filepath.Join(api, "deploy.pem"), "key\n")
	gitRun(t, work, "init", "-b", "main", filepath.Join(work, "scratch"))
	writeFile(t, filepath.Join(homeDir(), ".claude.json"), `{"mcpServers":{"jira":{"command":"x","env":{"TOKEN":"sekrit"}}},"projects":{"p":{"mcpServers":{"linear":{}}}}}`)
	writeSkill(t, filepath.Join(userSkillsDir(), "style-guide"), "style-guide", "coding standard", "rules")
	return work
}

func TestSetupScan(t *testing.T) {
	root := isolate(t)
	work := fixtureWorkplace(t, root)
	inv := scanSetup([]string{work})
	kinds := map[string][]Find{}
	for _, f := range inv.Finds {
		kinds[f.Kind] = append(kinds[f.Kind], f)
		if strings.Contains(f.Path, ".env") || strings.Contains(f.Path, "secrets.yaml") || strings.HasSuffix(f.Path, ".pem") {
			t.Errorf("secret recorded: %s", f.Path)
		}
	}
	for _, k := range []string{"repo", "agent-instructions", "contributing", "ci", "task-runner", "pr-template", "decision-records", "skill", "claude-agent", "git-history", "identity", "mcp"} {
		if len(kinds[k]) == 0 {
			t.Errorf("no %s finds", k)
		}
	}
	if len(kinds["agent-instructions"]) < 2 {
		t.Errorf("nested CLAUDE.md missing: %+v", kinds["agent-instructions"])
	}
	offered := 0
	for _, r := range kinds["repo"] {
		if r.Data["offer"] == true {
			offered++
		} else if r.Repo != "scratch" {
			t.Errorf("%s should be offered", r.Repo)
		}
	}
	if offered != 1 || len(kinds["repo"]) != 2 {
		t.Fatalf("repos %+v", kinds["repo"])
	}
	mcp := kinds["mcp"][0].Data["servers"].([]string)
	if strings.Join(mcp, ",") != "jira,linear" {
		t.Fatalf("mcp %v", mcp)
	}
	data, _ := jsonString(inv)
	if strings.Contains(data, "sekrit") {
		t.Fatal("MCP secrets leaked into the inventory")
	}
}

func jsonString(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func TestSetupItemsAndApply(t *testing.T) {
	root := isolate(t)
	work := fixtureWorkplace(t, root)
	api := filepath.Join(work, "api")
	b, err := newBatch(scanSetup([]string{work}))
	must(t, err)
	asHuman(t)
	add := func(argv ...string) error { return runCmd(append([]string{"setup", "add"}, argv...)...) }
	wantErr(t, add("setting", "pods", "3"), "needs --from")
	wantErr(t, add("setting", "pods", "3", "--from", filepath.Join(root, "elsewhere.md"), "--why", "x"), "doesn't exist")
	writeFile(t, filepath.Join(root, "outside.md"), "x")
	wantErr(t, add("setting", "pods", "3", "--from", filepath.Join(root, "outside.md"), "--why", "x"), "outside the scanned")
	wantErr(t, add("setting", "checks.api", `{"checks":[{"name":"lint","run":"make lint"}]}`, "--from", "scan", "--why", "x"), "unknown repo")
	must(t, add("setting", "repo.api", api, "--from", "scan", "--why", "the main repo"))
	must(t, add("setting", "checks.api", `{"checks":[{"name":"lint","run":"make lint","mirrors":"lint"}]}`, "--from", filepath.Join(api, ".github", "workflows", "ci.yml")+":2", "--why", "mirrors CI"))
	must(t, add("setting", "pods", "2", "--from", "scan", "--why", "small"))
	must(t, add("setting", "pods", "2", "--from", "scan", "--why", "dup"))
	must(t, add("convention", "Use pnpm, not npm", "--for", "worker", "--from", filepath.Join(api, "CLAUDE.md")+":2", "--why", "stated"))
	must(t, add("standard", "--title", "Tests with changes", "--rule", "Write tests.", "--from", filepath.Join(api, "CONTRIBUTING.md"), "--why", "documented"))
	wantErr(t, add("role", "smith", "--file", filepath.Join(api, ".claude", "agents", "perf-reviewer.md"), "--from", filepath.Join(api, ".claude", "agents", "perf-reviewer.md"), "--why", "x"), "built-in")
	must(t, add("role", "perf", "--file", filepath.Join(api, ".claude", "agents", "perf-reviewer.md"), "--from", filepath.Join(api, ".claude", "agents", "perf-reviewer.md"), "--why", "reviews"))
	must(t, add("skill", "style-guide", "--for", "worker", "--from", filepath.Join(userSkillsDir(), "style-guide", "SKILL.md"), "--why", "style"))
	must(t, add("setting", "pr_format", filepath.Join(api, ".github", "pull_request_template.md"), "--from", "scan", "--why", "template"))
	must(t, add("setting", "user", "Sam", "--from", "scan", "--why", "git"))
	must(t, add("setting", "user", "Samantha", "--from", "scan", "--why", "os"))
	ps, _ := batchProposals(b.ID)
	if len(ps) != 10 {
		t.Fatalf("items = %d", len(ps))
	}
	for _, p := range ps {
		if p.Kind == "standard" && strings.Contains(describeProposal(&p), "may-rule") {
			t.Fatal("standards from setup must be propose")
		}
	}
	if _, err := os.Stat(configPath()); err == nil {
		t.Fatal("nothing should be applied before setup apply")
	}
	asWorker(t, "x")
	wantErr(t, runCmd("setup", "apply"), "human only")
	asOperator(t)
	wantErr(t, runCmd("setup", "apply"), "pass --relayed")
	t.Setenv("CONSTRUCT_ROLE", "setup")
	wantErr(t, runCmd("setup", "apply"), "human only")
	asHuman(t)
	wantErr(t, runCmd("setup", "apply"), "conflicting items for user")
	var samantha string
	for _, p := range ps {
		if p.Key == "user" && p.Value == "Samantha" {
			samantha = p.ID
		}
	}
	must(t, runCmd("setup", "apply", "--except", samantha))
	resetConfigCache()
	c := loadConfig()
	if c.User != "Sam" || c.Checks["api"].Checks[0].Name != "lint" || strings.Join(c.Skills["worker"], ",") != "style-guide" || c.PRFormat == "" {
		t.Fatalf("config = %+v", c)
	}
	if _, err := repoPath("api"); err != nil || len(slots()) != 2 {
		t.Fatalf("repos/pods: %v %d", err, len(slots()))
	}
	if got := conventionLines("worker", ""); len(got) != 1 || got[0] != "- Use pnpm, not npm" {
		t.Fatalf("conventions %v", got)
	}
	if s := findStandard("OS-10"); s == nil || s.Authority != "propose" || s.Title != "Tests with changes" {
		t.Fatalf("standard %+v", s)
	}
	if !fileExists(homePath("operator", "policy.md")) || !isLaneReviewer("perf") {
		t.Fatal("policy or role missing")
	}
	if left, _ := openBatch(); left != nil {
		t.Fatal("batch should close when nothing is pending")
	}
}

func TestSetupApplyKeepsFailuresPending(t *testing.T) {
	root := isolate(t)
	work := fixtureWorkplace(t, root)
	b, err := newBatch(scanSetup([]string{work}))
	must(t, err)
	asHuman(t)
	notes := filepath.Join(work, "notes")
	must(t, os.MkdirAll(notes, 0o755))
	must(t, runCmd("setup", "add", "setting", "writable.add", notes, "--from", "scan", "--why", "notes"))
	must(t, runCmd("setup", "add", "setting", "pods", "1", "--from", "scan", "--why", "one"))
	must(t, os.RemoveAll(notes))
	must(t, runCmd("setup", "apply"))
	ps, _ := batchProposals(b.ID)
	states := map[string]string{}
	for _, p := range ps {
		states[p.Key] = p.State
	}
	if states["writable.add"] != "pending" || states["pods"] != "applied" {
		t.Fatalf("states %v", states)
	}
	if left, _ := openBatch(); left == nil {
		t.Fatal("batch should stay open while items are pending")
	}
	// a new plan drops the old one's pending items
	_, err = newBatch(scanSetup([]string{work}))
	must(t, err)
	p, _ := loadProposal(ps[0].ID)
	if p.State != "rejected" || p.DecidedBy != "setup" {
		t.Fatalf("old item %+v", p)
	}
}

func TestWizard(t *testing.T) {
	root := isolate(t)
	work := fixtureWorkplace(t, root)
	answers := strings.Join([]string{
		"Sam", "sam", "", // you
		"all", "", // repos, no manual entries
		"2",    // pods
		"", "", // models
		"n",                    // fresh standards
		"y",                    // skill suggestion
		"n", "n", "y", "", "n", // sources: house style no, knowledge no, pr format yes (default path), workspace no
		"n", "", // writable, domain note
		"y", // apply
	}, "\n") + "\n"
	var out bytes.Buffer
	asHuman(t)
	must(t, runWizard(strings.NewReader(answers), &out, []string{work}))
	resetConfigCache()
	c := loadConfig()
	// Headroom's answer depends on whether it's installed here, so it isn't asserted
	if c.User != "Sam" || c.BranchPrefix != "sam" || c.PRFormat == "" || c.Headroom == nil {
		t.Fatalf("config %+v\n%s", c, out.String())
	}
	if _, err := repoPath("api"); err != nil || len(slots()) != 2 {
		t.Fatalf("repo/pods: %v\n%s", err, out.String())
	}
	if len(loadStandards()) != 0 {
		t.Fatal("fresh standards should have no rules")
	}
}

func TestViewsSmoke(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	asWorker(t, "l1")
	must(t, runCmd("ask", "Which way?", "--option", "A"))
	asHuman(t)
	must(t, runCmd("decide", "Shared rule"))
	for _, argv := range [][]string{{"status"}, {"status", "--all", "--json"}, {"show", "l1"}, {"ledger"}, {"log"}, {"lane", "ls"}, {"proposals"}, {"standards"}, {"gaps"}, {"skills"}, {"models"}, {"writable"}, {"ci", "checks"}, {"conventions"}} {
		if err := runCmd(argv...); err != nil {
			t.Errorf("%v: %v", argv, err)
		}
	}
}
