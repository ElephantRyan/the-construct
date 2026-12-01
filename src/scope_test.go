package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoScopedConventions(t *testing.T) {
	root := isolate(t)
	makeRepo(t, root, "api")
	makeRepo(t, root, "web")
	asHuman(t)
	wantErr(t, runCmd("propose", "convention", "x", "--repo", "nope"), "unknown repo")
	must(t, runCmd("propose", "convention", "Branch off dev", "--repo", "api"))
	must(t, runCmd("approve", lastProposal(t).ID))
	must(t, runCmd("propose", "convention", "Name abstractions", "--for", "worker", "--repo", "api"))
	must(t, runCmd("approve", lastProposal(t).ID))
	must(t, runCmd("propose", "convention", "Use metric units"))
	must(t, runCmd("approve", lastProposal(t).ID))
	data, _ := os.ReadFile(conventionsPath())
	if !strings.Contains(string(data), "## everyone @ api\n- Branch off dev") || !strings.Contains(string(data), "## worker @ api\n- Name abstractions") {
		t.Fatalf("conventions:\n%s", data)
	}
	if got := conventionLines("worker", "api"); strings.Join(got, "|") != "- Branch off dev|- Name abstractions|- Use metric units" {
		t.Fatalf("api worker %v", got)
	}
	if got := conventionLines("worker", "web"); strings.Join(got, "|") != "- Use metric units" {
		t.Fatalf("web worker %v", got)
	}
	if got := conventionLines("operator", allRepos); strings.Join(got, "|") != "- Branch off dev (in api only)|- Use metric units" {
		t.Fatalf("operator %v", got)
	}
	p, err := workerPrompt("web")
	must(t, err)
	if strings.Contains(p, "Branch off dev") {
		t.Fatal("api convention leaked into a web worker's prompt")
	}
}

func TestRepoScopedStandards(t *testing.T) {
	root := isolate(t)
	makeRepo(t, root, "api")
	asHuman(t)
	writeFile(t, standardsPath(), sampleStandards)
	must(t, runCmd("promote", "--title", "Tenancy", "--rule", "Scope every query", "--authority", "may-rule", "--repo", "api"))
	s := findStandard("OS-3")
	if s == nil || s.Repo != "api" || s.Authority != "may-rule" {
		t.Fatalf("standard %+v", s)
	}
	must(t, checkOperatorCitation("OS-3", "api"))
	wantErr(t, checkOperatorCitation("OS-3", "web"), "applies only to api")
	wantErr(t, checkOperatorCitation("OS-3", ""), "applies only to api")
	must(t, checkOperatorCitation("OS-1", "web"))
	// an Operator answer for a lane in another repo can't cite it
	must(t, writeRecord("lanes", "w1", Lane{Name: "w1", Repo: "web", State: "active", Created: nowStamp()}))
	asWorker(t, "w1")
	must(t, runCmd("ask", "Scope it?"))
	asOperator(t)
	wantErr(t, runCmd("answer", "q-1", "yes", "--cite", "OS-3"), "applies only to api")
}

func TestSetupAddScopedAndCheck(t *testing.T) {
	root := isolate(t)
	work := fixtureWorkplace(t, root)
	api := filepath.Join(work, "api")
	b, err := newBatch(scanSetup([]string{work}))
	must(t, err)
	asHuman(t)
	add := func(argv ...string) error { return runCmd(append([]string{"setup", "add"}, argv...)...) }
	wantErr(t, add("convention", "Use pnpm", "--repo", "api", "--from", "scan", "--why", "x"), "unknown repo")
	must(t, add("setting", "repo.api", api, "--from", "scan", "--why", "x"))
	must(t, add("convention", "Use pnpm", "--repo", "api", "--from", filepath.Join(api, "CLAUDE.md")+":2", "--why", "x", "--check"))
	ps, _ := batchProposals(b.ID)
	if len(ps) != 1 {
		t.Fatalf("--check must not record: %d items", len(ps))
	}
	must(t, add("convention", "Use pnpm", "--repo", "api", "--from", filepath.Join(api, "CLAUDE.md")+":2", "--why", "x"))
	must(t, add("standard", "--title", "T", "--rule", "R", "--repo", "api", "--from", filepath.Join(api, "CONTRIBUTING.md"), "--why", "x"))
	must(t, runCmd("setup", "apply"))
	if got := conventionLines("worker", "api"); len(got) != 1 {
		t.Fatalf("api lines %v", got)
	}
	if s := findStandard("OS-10"); s == nil || s.Repo != "api" || s.Authority != "propose" {
		t.Fatalf("standard %+v", s)
	}
}
