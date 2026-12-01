package main

import (
	"strings"
	"testing"
)

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pat, path string
		want      bool
	}{
		{"src/api", "src/api", true},
		{"src/api", "src/api/a.go", true},
		{"src/api/", "src/api/a.go", true},
		{"src/api", "src/apiX/a.go", false},
		{"./src/api", "src/api/x", true},
		{"**/*handler*.go", "handler_test.go", true},
		{"**/*handler*.go", "a/b/my_handler.go", true},
		{"src/*.go", "src/a.go", true},
		{"src/*.go", "src/x/a.go", false},
		{"src/?.go", "src/a.go", true},
		{"app/**", "app/x/y.php", true},
		{"app/**", "other/x", false},
	}
	for _, c := range cases {
		if got := globMatch(c.pat, c.path); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", c.pat, c.path, got, c.want)
		}
	}
}

func TestGlobsOverlap(t *testing.T) {
	if !globsOverlap("app/**", "app/models") || !globsOverlap("**/x", "anything/at/all") || globsOverlap("app/**", "web/**") {
		t.Fatal("overlap")
	}
}

func TestRoute(t *testing.T) {
	lanes := []Lane{
		{Name: "a", State: "active", Areas: []string{"app/models"}},
		{Name: "b", State: "active", Areas: []string{"web/"}},
		{Name: "c", State: "done", Areas: []string{"app/"}},
		{Name: "r", State: "active", Kind: "review"},
		{Name: "src", State: "active", Areas: []string{"app/x"}},
	}
	d := &Decision{Affects: []string{"app/**"}, FromLane: "src"}
	got := route(d, lanes, nil, map[string][]string{"b": {"app/thing.go"}})
	if strings.Join(got, ",") != "a,b" {
		t.Fatalf("routed %v", got)
	}
	if !strings.Contains(d.delivery("b").Reason, "changed file app/thing.go matches app/**") {
		t.Fatalf("reason %q", d.delivery("b").Reason)
	}
	if !strings.Contains(d.delivery("a").Reason, "lane area app/models overlaps app/**") {
		t.Fatalf("reason %q", d.delivery("a").Reason)
	}
	if again := route(d, lanes, nil, nil); len(again) != 0 {
		t.Fatalf("routing twice delivered %v", again)
	}
	un := &Decision{FromLane: "a"}
	if got := route(un, lanes, nil, nil); strings.Join(got, ",") != "b,src" {
		t.Fatalf("unscoped %v", got)
	}
	ex := &Decision{Affects: []string{"web/**"}}
	if got := route(ex, lanes, []string{"a"}, nil); strings.Join(got, ",") != "a" || ex.delivery("a").Reason != "explicitly addressed" {
		t.Fatalf("explicit %v", got)
	}
}

func seedLane(t *testing.T, name string) {
	t.Helper()
	must(t, writeRecord("lanes", name, Lane{Name: name, Repo: "r", State: "active", Created: nowStamp()}))
}

func asWorker(t *testing.T, lane string) {
	t.Setenv("CONSTRUCT_LANE", lane)
	t.Setenv("CONSTRUCT_ROLE", "")
}

func asOperator(t *testing.T) {
	t.Setenv("CONSTRUCT_LANE", "")
	t.Setenv("CONSTRUCT_ROLE", "operator")
}

func asHuman(t *testing.T) {
	t.Setenv("CONSTRUCT_LANE", "")
	t.Setenv("CONSTRUCT_ROLE", "")
}

func runCmd(argv ...string) error {
	name, rest := argv[0], argv[1:]
	if len(rest) > 0 {
		if c, ok := commands[name+" "+rest[0]]; ok {
			return c.run(parseArgs(rest[1:]))
		}
	}
	return commands[name].run(parseArgs(rest))
}

func TestAskAnswerFlow(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	asWorker(t, "l1")
	must(t, runCmd("ask", "Which table?", "--option", "A, then B", "--option", "C"))
	l, _ := loadLane("l1")
	if l.State != "blocked" {
		t.Fatalf("state %s", l.State)
	}
	wantErr(t, runCmd("answer", "q-1", "A"), "not for workers")
	asOperator(t)
	wantErr(t, runCmd("answer", "q-1", "A", "--by", "operator"), "needs --cite")
	must(t, runCmd("answer", "q-1", "A", "--relayed", "use A"))
	var q Question
	must(t, readRecord("questions", "q-1", &q))
	if q.AnsweredBy != "human" || q.Relayed != "use A" || len(q.Options) != 2 || q.Options[0] != "A, then B" {
		t.Fatalf("q = %+v", q)
	}
	l, _ = loadLane("l1")
	if l.State != "active" {
		t.Fatalf("state %s", l.State)
	}
	wantErr(t, runCmd("answer", "q-1", "B", "--relayed", "x"), "already answered")
}

func TestDecideAckGate(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	l, _ := loadLane("l1")
	l.Areas = []string{"app/x"}
	must(t, saveLane(l))
	seedLane(t, "l2")
	asHuman(t)
	must(t, runCmd("decide", "Use UTC", "--affects", "app/**"))
	var d Decision
	must(t, readRecord("decisions", "d-1", &d))
	if !d.Approved || d.Scope != "cross" || d.delivery("l1") == nil || d.delivery("l2") != nil {
		t.Fatalf("d = %+v", d)
	}
	asWorker(t, "l1")
	wantErr(t, runCmd("lane", "state", "in-review"), "unacknowledged decisions d-1")
	wantErr(t, runCmd("ack", "d-1", "--impact", "rework"), "needs --note")
	must(t, runCmd("ack", "d-1", "--impact", "none"))
	wantErr(t, runCmd("ack", "d-1", "--impact", "none"), "already acked")
	must(t, runCmd("lane", "state", "in-review"))
	asWorker(t, "l2")
	wantErr(t, runCmd("ack", "d-1", "--impact", "none"), "wasn't delivered")
	must(t, runCmd("decide", "Local thing"))
	d = Decision{}
	must(t, readRecord("decisions", "d-2", &d))
	if d.Scope != "lane" || !d.Approved || len(d.Deliveries) != 0 {
		t.Fatalf("local d = %+v", d)
	}
}

func TestOperatorDecisionAwaitsApproval(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	writeFile(t, standardsPath(), "# Default standards\n## OS-1 — Small calls\nauthority: may-rule\nrule\n")
	asOperator(t)
	must(t, runCmd("decide", "Pick X", "--cite", "OS-1"))
	var d Decision
	must(t, readRecord("decisions", "d-1", &d))
	if d.Approved || d.By != "operator" {
		t.Fatalf("d = %+v", d)
	}
	wantErr(t, runCmd("approve", "d-1"), "pass --relayed")
	must(t, runCmd("approve", "d-1", "--relayed", "yes"))
	must(t, readRecord("decisions", "d-1", &d))
	if !d.Approved {
		t.Fatal("not approved")
	}
}

func TestTellAndNote(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	asHuman(t)
	must(t, runCmd("tell", "l1", "please rename"))
	var m Message
	must(t, readRecord("messages", "m-1", &m))
	if m.From != "operator" || m.Text != "please rename" {
		t.Fatalf("m = %+v", m)
	}
	asWorker(t, "l1")
	wantErr(t, runCmd("tell", "l1", "x"), "not for workers")
	must(t, runCmd("note", "did a thing"))
	l, _ := loadLane("l1")
	if l.Log[len(l.Log)-1].Text != "did a thing" {
		t.Fatalf("log %+v", l.Log)
	}
}
