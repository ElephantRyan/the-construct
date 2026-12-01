package main

import (
	"os"
	"strings"
	"testing"
)

const sampleStandards = "# Operator Standards\npreamble\n# Default standards\n## OS-1 — First\nauthority: may-rule\nrule one\n## OS-2 — Second\nauthority: propose\nrule two\n"

func TestStandardsParsePromoteSet(t *testing.T) {
	isolate(t)
	ss := parseStandards(strings.ReplaceAll(sampleStandards, "\n", "\r\n"))
	if len(ss) != 2 || ss[0].ID != "OS-1" || ss[0].Authority != "may-rule" || ss[1].Section != "default" || ss[1].Title != "Second" {
		t.Fatalf("parsed %+v", ss)
	}
	text, id := appendStandard(sampleStandards, "Third", "rule three", "because", "propose", "")
	if id != "OS-3" || !strings.Contains(text, "# Learned standards\n\n## OS-3 — Third\nauthority: propose\n\nrule three\n\n**Why:** because") {
		t.Fatalf("appended %q", text)
	}
	ss = parseStandards(text)
	if ss[2].Section != "learned" {
		t.Fatalf("section %+v", ss[2])
	}
	text2, id := appendStandard(text, "Fourth", "r4", "", "escalate", "")
	if id != "OS-4" || strings.Count(text2, "# Learned standards") != 1 {
		t.Fatal("learned section duplicated")
	}
	set, err := setStandardAuthority(text2, "OS-2", "escalate")
	must(t, err)
	got := parseStandards(set)
	if got[1].Authority != "escalate" || got[0].Authority != "may-rule" || got[3].Authority != "escalate" || got[2].Authority != "propose" {
		t.Fatalf("set changed the wrong rule: %+v", got)
	}
}

func TestCitations(t *testing.T) {
	isolate(t)
	writeFile(t, standardsPath(), sampleStandards)
	style := homeDir() + "/style.md"
	writeFile(t, style, "# Style\n## 4 — Naming\nx\n")
	t.Setenv("CONSTRUCT_HOUSE_STYLE", style)
	must(t, writeRecord("decisions", "d-1", Decision{ID: "d-1", State: "active", Approved: true}))
	must(t, writeRecord("decisions", "d-2", Decision{ID: "d-2", State: "active"}))
	must(t, checkOperatorCitation("OS-1", ""))
	wantErr(t, checkOperatorCitation("OS-2", ""), "escalate to ")
	wantErr(t, checkOperatorCitation("OS-7", ""), "not in operator/standards.md")
	must(t, checkOperatorCitation("house-style §4", ""))
	must(t, checkOperatorCitation("house-style § 4", ""))
	wantErr(t, checkOperatorCitation("house-style §7", ""), "no §7")
	must(t, checkOperatorCitation("d-1", ""))
	wantErr(t, checkOperatorCitation("d-2", ""), "isn't approved")
	wantErr(t, checkOperatorCitation("d-3", ""), "no decision")
	must(t, checkOperatorCitation("main/STANDARDS.md §2", ""))
}

func TestResolveAuthor(t *testing.T) {
	isolate(t)
	writeFile(t, standardsPath(), sampleStandards)
	if a, err := resolveAuthor(false, "", "", "", false, ""); err != nil || a != "human" {
		t.Fatalf("human: %s %v", a, err)
	}
	_, err := resolveAuthor(false, "", "", "yes", true, "")
	wantErr(t, err, "only for Operator")
	if a, err := resolveAuthor(true, "", "", "yes please", true, ""); err != nil || a != "human" {
		t.Fatalf("relayed: %s %v", a, err)
	}
	_, err = resolveAuthor(true, "operator", "", "", false, "")
	wantErr(t, err, "needs --cite")
	if a, err := resolveAuthor(true, "", "OS-1", "", false, ""); err != nil || a != "operator" {
		t.Fatalf("cite: %s %v", a, err)
	}
}

func TestModelsResolution(t *testing.T) {
	isolate(t)
	if m, src := resolveModel("worker", ""); m != "" || src != "Claude Code default" {
		t.Fatalf("default: %s %s", m, src)
	}
	must(t, saveConfig(&Config{Models: map[string]string{"operator": "opus"}}))
	if m, src := resolveModel("worker", ""); m != "opus" || src != "Operator's model" {
		t.Fatalf("operator fallback: %s %s", m, src)
	}
	must(t, saveConfig(&Config{Models: map[string]string{"operator": "opus", "worker": "sonnet"}}))
	if m, _ := resolveModel("worker", ""); m != "sonnet" {
		t.Fatalf("config: %s", m)
	}
	if m, src := resolveModel("worker", "haiku"); m != "haiku" || src != "override" {
		t.Fatalf("override: %s", m)
	}
	for _, bad := range []string{"", "3", "claude opus"} {
		if validModel(bad) == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
	for _, good := range []string{"opus", "claude-opus-5-5"} {
		must(t, validModel(good))
	}
	asOperator(t)
	wantErr(t, runCmd("models", "set", "worker", "opus"), "human only")
	asHuman(t)
	wantErr(t, runCmd("models", "set", "worker", "2"), "menu pick")
	must(t, runCmd("models", "set", "worker", "opus"))
	must(t, runCmd("models", "unset", "worker"))
}

func TestGapsAndPromote(t *testing.T) {
	isolate(t)
	writeFile(t, standardsPath(), sampleStandards)
	seedLane(t, "l1")
	asWorker(t, "l1")
	must(t, runCmd("ask", "Tabs or spaces?"))
	asHuman(t)
	must(t, runCmd("answer", "q-1", "Spaces"))
	must(t, runCmd("decide", "All dates in UTC"))
	asOperator(t)
	must(t, runCmd("gaps", "add", "Nobody owns the deploy script", "--lane", "l1"))
	asWorker(t, "l1")
	wantErr(t, runCmd("gaps", "add", "x"), "not for workers")
	gs, err := policyGaps()
	must(t, err)
	if len(gs) != 3 {
		t.Fatalf("gaps = %+v", gs)
	}
	asOperator(t)
	wantErr(t, runCmd("promote", "q-1", "--title", "Spaces", "--rule", "Use spaces"), "human only")
	asHuman(t)
	must(t, runCmd("promote", "q-1", "--title", "Spaces", "--rule", "Indent with spaces"))
	must(t, runCmd("promote", "d-1", "--skip"))
	var q Question
	must(t, readRecord("questions", "q-1", &q))
	if q.Standard != "OS-3" {
		t.Fatalf("q standard %q", q.Standard)
	}
	gs, _ = policyGaps()
	if len(gs) != 1 || gs[0].ID != "g-1" {
		t.Fatalf("remaining gaps %+v", gs)
	}
	data, _ := os.ReadFile(standardsPath())
	if !strings.Contains(string(data), "## OS-3 — Spaces\nauthority: propose") {
		t.Fatalf("standards: %s", data)
	}
	must(t, runCmd("standards", "set", "OS-3", "may-rule"))
	if s := findStandard("OS-3"); s == nil || s.Authority != "may-rule" {
		t.Fatalf("set: %+v", s)
	}
}
