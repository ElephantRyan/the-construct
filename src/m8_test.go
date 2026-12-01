package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lastProposal(t *testing.T) *Proposal {
	t.Helper()
	ps, err := listRecords[Proposal]("proposals")
	must(t, err)
	if len(ps) == 0 {
		t.Fatal("no proposals")
	}
	return &ps[len(ps)-1]
}

func TestSettingProposals(t *testing.T) {
	root := isolate(t)
	asOperator(t)
	wantErr(t, runCmd("propose", "setting", "branch_format", "x"), "needs {lane} or {ticket}")
	wantErr(t, runCmd("propose", "setting", "nope", "x"), "unknown setting")
	must(t, runCmd("propose", "setting", "branch_format", "{prefix}/{ticket}", "--why", "team convention"))
	p := lastProposal(t)
	if p.State != "pending" || p.By != "operator" || p.Key != "branch_format" {
		t.Fatalf("p = %+v", p)
	}
	wantErr(t, runCmd("approve", p.ID), "pass --relayed")
	must(t, runCmd("approve", p.ID, "--relayed", "yes"))
	resetConfigCache()
	if loadConfig().BranchFormat != "{prefix}/{ticket}" {
		t.Fatal("config not updated")
	}
	p, _ = loadProposal(p.ID)
	if p.State != "applied" || p.DecidedBy != "human" || p.Relayed != "yes" {
		t.Fatalf("p = %+v", p)
	}
	wantErr(t, runCmd("propose", "setting", "checks.nope", `{"checks":[{"name":"a","run":"b"}]}`), "unknown repo")
	makeRepo(t, root, "api")
	wantErr(t, runCmd("propose", "setting", "checks.api", `{"checks":[]}`), "at least one check")
	wantErr(t, runCmd("propose", "setting", "checks.api", `{"checks":[{"name":"a","run":"b"},{"name":"a","run":"c"}]}`), "duplicate")
	must(t, runCmd("propose", "setting", "checks.api", `{"setup":["true"],"checks":[{"name":"lint","run":"make lint"}]}`))
	asHuman(t)
	must(t, runCmd("reject", lastProposal(t).ID))
	if lastProposal(t).State != "rejected" {
		t.Fatal("not rejected")
	}
	asWorker(t, "l1")
	wantErr(t, runCmd("propose", "setting", "user", "x"), "not for workers")
}

func TestRepoAndPodsSettings(t *testing.T) {
	root := isolate(t)
	asHuman(t)
	clone := makeRepo(t, root, "api")
	gitRun(t, root, "init", "-b", "main", filepath.Join(root, "noorigin"))
	wantErr(t, runCmd("propose", "setting", "repo.web", filepath.Join(root, "noorigin")), "no origin")
	wantErr(t, runCmd("propose", "setting", "repo.Bad_Name", clone), "must match")
	must(t, runCmd("propose", "setting", "repo.api2", clone))
	must(t, runCmd("approve", lastProposal(t).ID))
	if p, err := repoPath("api2"); err != nil || !pathEq(normPath(p, ""), normPath(clone, "")) {
		t.Fatalf("repo.api2 = %s %v", p, err)
	}
	must(t, runCmd("propose", "setting", "pods", "3"))
	must(t, runCmd("approve", lastProposal(t).ID))
	if len(slots()) != 3 {
		t.Fatalf("slots = %d", len(slots()))
	}
	wantErr(t, runCmd("propose", "setting", "pods", "40"), "1 to 16")
}

func TestConventions(t *testing.T) {
	isolate(t)
	asHuman(t)
	wantErr(t, runCmd("propose", "convention", "x", "--for", "nobody"), "unknown role")
	must(t, runCmd("propose", "convention", "Use metric units"))
	must(t, runCmd("approve", lastProposal(t).ID))
	must(t, runCmd("propose", "convention", "Flag missing tests", "--for", "reviewers"))
	must(t, runCmd("approve", lastProposal(t).ID))
	must(t, runCmd("propose", "convention", "Prefer small commits", "--for", "worker,operator"))
	must(t, runCmd("approve", lastProposal(t).ID))
	must(t, runCmd("propose", "convention", "Second everyone rule"))
	must(t, runCmd("approve", lastProposal(t).ID))
	data, _ := os.ReadFile(conventionsPath())
	if !strings.Contains(string(data), "## everyone\n- Use metric units\n- Second everyone rule\n") {
		t.Fatalf("conventions file:\n%s", data)
	}
	if got := conventionLines("ci", ""); strings.Join(got, "|") != "- Use metric units|- Second everyone rule" {
		t.Fatalf("ci lines %v", got)
	}
	if got := conventionLines("smith", ""); len(got) != 3 || got[2] != "- Flag missing tests" {
		t.Fatalf("smith lines %v", got)
	}
	if got := conventionLines("worker", ""); len(got) != 3 || got[2] != "- Prefer small commits" {
		t.Fatalf("worker lines %v", got)
	}
}

func writeSkill(t *testing.T, dir, name, desc, body string) string {
	t.Helper()
	writeFile(t, filepath.Join(dir, "SKILL.md"), "---\nname: "+name+"\ndescription: "+desc+"\n---\n"+body)
	return dir
}

func TestSkillsScanAndSuggest(t *testing.T) {
	isolate(t)
	writeSkill(t, filepath.Join(userSkillsDir(), "style-guide"), "style-guide", "Our coding standard", "Read the rules.")
	writeSkill(t, filepath.Join(userSkillsDir(), "pr-helper"), "pr-helper", "pull-request review helper", "Run gh pr diff then git checkout the branch.")
	writeSkill(t, filepath.Join(userSkillsDir(), "shipper"), "shipper", "wrapping up a ticket", "Then git push and gh pr create.")
	writeSkill(t, filepath.Join(constructSkillsDir(), "style-guide"), "style-guide", "duplicate", "x")
	ss := scanSkills()
	if len(ss) != 3 {
		t.Fatalf("skills %+v", ss)
	}
	byName := installedSkills()
	if byName["style-guide"].Description != "Our coding standard" {
		t.Fatal("first location should win")
	}
	if strings.Join(byName["pr-helper"].Needs, ",") != "branch,gh" {
		t.Fatalf("needs %v", byName["pr-helper"].Needs)
	}
	roles, held := suggestRoles(byName["style-guide"])
	if strings.Join(roles, ",") != "worker,standards" || held != "" {
		t.Fatalf("style roles %v %q", roles, held)
	}
	roles, held = suggestRoles(byName["pr-helper"])
	if strings.Join(roles, ",") != "review-pr" || held != "not for smith, standards: can't run branch, gh" {
		t.Fatalf("pr roles %v %q", roles, held)
	}
	if roles, held = suggestRoles(byName["shipper"]); len(roles) != 0 || !strings.Contains(held, "publishes") {
		t.Fatalf("shipper %v %q", roles, held)
	}
	if got := parseRoles("worker, nobody ,smith"); strings.Join(got, ",") != "worker,smith" {
		t.Fatalf("parseRoles %v", got)
	}
	must(t, saveConfig(&Config{Skills: map[string][]string{"worker": {"style-guide", "/missing"}}}))
	if got := skillsLine("worker"); got != "Skills to use where they apply (invoke with the Skill tool): /style-guide, /missing." {
		t.Fatalf("skills line %q", got)
	}
	if skillsLine("smith") != "" {
		t.Fatal("no skills → empty line")
	}
}

func TestSkillProposal(t *testing.T) {
	root := isolate(t)
	asHuman(t)
	src := writeSkill(t, filepath.Join(root, "src", "lint-fix"), "lint-fix", "Fix lint", "Do it.")
	writeFile(t, filepath.Join(src, "scripts", "fix.py"), "print(1)\n")
	wantErr(t, runCmd("propose", "skill", "Lint", "--file", src), "must match")
	wantErr(t, runCmd("propose", "skill", "other", "--file", src), "frontmatter name")
	must(t, runCmd("propose", "skill", "lint-fix", "--file", src, "--for", "worker"))
	p := lastProposal(t)
	if p.Before != "new" || strings.Join(p.Scripts, ",") != "scripts/fix.py" || !fileExists(filepath.Join(p.Value, "SKILL.md")) {
		t.Fatalf("p = %+v", p)
	}
	// the draft is a snapshot: later edits to the source don't change what gets installed
	writeFile(t, filepath.Join(src, "SKILL.md"), "---\nname: lint-fix\ndescription: changed\n---\nchanged")
	must(t, runCmd("approve", p.ID))
	installed := installedSkills()["lint-fix"]
	if installed.Description != "Fix lint" || strings.Join(loadConfig().Skills["worker"], ",") != "lint-fix" {
		t.Fatalf("installed %+v skills %v", installed, loadConfig().Skills)
	}
	must(t, runCmd("propose", "skill", "lint-fix", "--file", src))
	p = lastProposal(t)
	if p.Before != "update" {
		t.Fatalf("before %s", p.Before)
	}
	must(t, runCmd("approve", p.ID))
	backups, _ := os.ReadDir(statePath("skill-backups"))
	if len(backups) != 1 || !strings.HasPrefix(backups[0].Name(), "lint-fix-") {
		t.Fatalf("backups %v", backups)
	}
	wantErr(t, runCmd("propose", "skill", "lint-fix", "--file", src), "identical")
	must(t, runCmd("propose", "skill", "lint-fix", "--file", writeSkill(t, filepath.Join(root, "v3"), "lint-fix", "v3", "v3")))
	draft := lastProposal(t).Value
	must(t, runCmd("reject", lastProposal(t).ID))
	if fileExists(draft) {
		t.Fatal("rejected draft should be deleted")
	}
}

func TestRoleProposal(t *testing.T) {
	root := isolate(t)
	asHuman(t)
	f := filepath.Join(root, "perf.md")
	writeFile(t, f, "---\nmodel: haiku\n---\nYou review for performance.\n")
	wantErr(t, runCmd("propose", "role", "smith", "--file", f), "built-in")
	must(t, runCmd("propose", "role", "perf", "--file", f))
	must(t, runCmd("approve", lastProposal(t).ID))
	if !isLaneReviewer("perf") || isLaneReviewer("ci") || isLaneReviewer("setup") {
		t.Fatal("reviewer roles")
	}
	if m, src := resolveModel("perf", ""); m != "haiku" || src != "agents/perf.md" {
		t.Fatalf("model %s %s", m, src)
	}
	p, err := renderRole("perf", "")
	must(t, err)
	if !strings.Contains(p, "You review for performance.") {
		t.Fatalf("prompt %q", p)
	}
}
