package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestArgs(t *testing.T) {
	a := parseArgs([]string{"--area", "a,b", "pos1", "--area=c", "--yes", "--option", "A, then B", "pos2", "--k=v", "--", "--raw", "x"})
	if got := a.CSV("area"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("area = %v", got)
	}
	if got := a.All("option"); !reflect.DeepEqual(got, []string{"A, then B"}) {
		t.Fatalf("option = %v", got)
	}
	if !reflect.DeepEqual(a.Pos, []string{"pos1", "pos2"}) {
		t.Fatalf("pos = %v", a.Pos)
	}
	if !a.Bool("yes") || a.Get("k") != "v" {
		t.Fatalf("yes=%v k=%q", a.Bool("yes"), a.Get("k"))
	}
	if !reflect.DeepEqual(a.Rest, []string{"--raw", "x"}) {
		t.Fatalf("rest = %v", a.Rest)
	}
}

func TestIDsAndEvents(t *testing.T) {
	isolate(t)
	var ids []string
	must(t, withLock(func() error {
		for i := 0; i < 11; i++ {
			id, err := nextID("q")
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	}))
	if ids[0] != "q-1" || ids[10] != "q-11" {
		t.Fatalf("ids = %v", ids)
	}
	for _, id := range []string{"q-10", "q-2", "q-1"} {
		must(t, writeRecord("questions", id, map[string]string{"id": id}))
	}
	recs, err := listRecords[map[string]string]("questions")
	must(t, err)
	if recs[0]["id"] != "q-1" || recs[1]["id"] != "q-2" || recs[2]["id"] != "q-10" {
		t.Fatalf("order = %v", recs)
	}
	must(t, appendEvent("lane.new", map[string]any{"lane": "x"}))
	evs, err := readEvents()
	must(t, err)
	if len(evs) != 1 || evs[0].Event != "lane.new" || evs[0].Fields["lane"] != "x" || evs[0].At == "" {
		t.Fatalf("events = %+v", evs)
	}
	if !strings.HasPrefix(evs[0].Raw, `{"at":`) {
		t.Fatalf("raw = %s", evs[0].Raw)
	}
}

func TestConfigResolution(t *testing.T) {
	isolate(t)
	if got := cfgUser(); got != "Test" {
		t.Fatalf("user from git = %q", got)
	}
	if got := cfgBranchPrefix(); got != "tester" {
		t.Fatalf("prefix = %q", got)
	}
	must(t, saveConfig(&Config{User: "Cfg", BranchPrefix: "cp", HouseStyle: "~/style.md"}))
	resetConfigCache()
	if cfgUser() != "Cfg" || cfgBranchPrefix() != "cp" {
		t.Fatal("config should beat derived")
	}
	if got := cfgHouseStyle(); got != filepath.Join(homeDir(), "style.md") {
		t.Fatalf("house style = %q", got)
	}
	t.Setenv("CONSTRUCT_USER", "Env")
	t.Setenv("CONSTRUCT_BRANCH_PREFIX", "ep")
	t.Setenv("CONSTRUCT_HOUSE_STYLE", "/x/h.md")
	if cfgUser() != "Env" || cfgBranchPrefix() != "ep" || !strings.HasSuffix(filepath.ToSlash(cfgHouseStyle()), "/x/h.md") {
		t.Fatal("env should beat config")
	}
	t.Setenv("CONSTRUCT_HEADROOM", "1")
	if !cfgHeadroom() {
		t.Fatal("headroom env")
	}
	t.Setenv("CONSTRUCT_HEADROOM", "0")
	if cfgHeadroom() {
		t.Fatal("headroom env 0")
	}
	if got := laneBranch("fix-it", ""); got != "ep/fix-it" {
		t.Fatalf("branch = %q", got)
	}
	t.Setenv("CONSTRUCT_BRANCH_FORMAT", "{prefix}/{ticket}")
	if got := laneBranch("fix-it", ""); got != "ep/fix-it" {
		t.Fatalf("ticket fallback = %q", got)
	}
	if got := laneBranch("fix-it", "ABC-1"); got != "ep/ABC-1" {
		t.Fatalf("ticket = %q", got)
	}
	wantErr(t, validBranchFormat("{prefix}/x"), "needs {lane} or {ticket}")
}

func TestIdentity(t *testing.T) {
	isolate(t)
	t.Setenv("CONSTRUCT_USER", "Sam")
	for _, by := range []string{"", "human", "HUMAN", "sam", "Sam"} {
		if normalizeBy(by) != "human" {
			t.Fatalf("%q should normalize to human", by)
		}
	}
	if normalizeBy("operator") != "operator" {
		t.Fatal("operator stays operator")
	}
	if displayBy("human", false) != "Sam" || displayBy("human", true) != "Sam via Operator" {
		t.Fatal("display")
	}
}

func TestTemplates(t *testing.T) {
	meta, body := splitFrontmatter("---\r\nmodel: opus\r\n---\r\nHello {{user}}\r\n")
	if meta["model"] != "opus" || !strings.HasPrefix(body, "Hello") {
		t.Fatalf("meta=%v body=%q", meta, body)
	}
	got := renderTemplate("A {{user}}\n\nStyle: {{house_style}}\n\nB", map[string]string{"user": "Sam"})
	if got != "A Sam\n\nB" {
		t.Fatalf("render = %q", got)
	}
}

func TestPlatformPaths(t *testing.T) {
	isolate(t)
	home := homeDir()
	if got := normPath("~/x", ""); !pathEq(got, normPath(filepath.Join(home, "x"), "")) {
		t.Fatalf("tilde = %q", got)
	}
	if got := normPath("$HOME/x", ""); !pathEq(got, normPath(filepath.Join(home, "x"), "")) {
		t.Fatalf("$HOME = %q", got)
	}
	if runtime.GOOS == "windows" {
		a := normPath(`C:\Users\a\x`, "")
		for _, p := range []string{`c:/users/a/x`, `/c/Users/a/x`} {
			if !pathEq(normPath(p, ""), a) {
				t.Fatalf("%s != %s", normPath(p, ""), a)
			}
		}
		if got := normPath("%USERPROFILE%/y", ""); !pathEq(got, normPath(filepath.Join(home, "y"), "")) {
			t.Fatalf("userprofile = %q", got)
		}
		if within(`C:\pod-1`, `C:\pod`) || !within(`C:\pod\a`, `c:\POD`) || !within(`C:\x`, `C:\`) {
			t.Fatal("containment")
		}
	} else {
		if within("/pod-1", "/pod") || !within("/pod/a", "/pod") || !within("/x", "/") {
			t.Fatal("containment")
		}
	}
	if got := splitLines("a\r\nb\n"); !reflect.DeepEqual(got, []string{"a", "b", ""}) {
		t.Fatalf("crlf = %q", got)
	}
}

func TestAtomicWriteWhileOpen(t *testing.T) {
	isolate(t)
	p := filepath.Join(t.TempDir(), "f.json")
	must(t, atomicWrite(p, []byte("one")))
	f, err := os.Open(p)
	must(t, err)
	done := make(chan error, 1)
	go func() { done <- atomicWrite(p, []byte("two")) }()
	time.Sleep(50 * time.Millisecond)
	f.Close()
	must(t, <-done)
	b, _ := os.ReadFile(p)
	if string(b) != "two" {
		t.Fatalf("content = %q", b)
	}
}

// TestLockExcludesOtherProcess runs a helper process that holds the lock, then checks we wait for it.
func TestLockExcludesOtherProcess(t *testing.T) {
	if os.Getenv("CONSTRUCT_LOCK_HELPER") == "1" {
		_ = withLock(func() error {
			os.WriteFile(os.Getenv("CONSTRUCT_LOCK_SIGNAL"), []byte("held"), 0o644)
			time.Sleep(700 * time.Millisecond)
			return nil
		})
		return
	}
	isolate(t)
	sig := filepath.Join(t.TempDir(), "sig")
	cmd := exec.Command(os.Args[0], "-test.run=TestLockExcludesOtherProcess")
	cmd.Env = append(os.Environ(), "CONSTRUCT_LOCK_HELPER=1", "CONSTRUCT_LOCK_SIGNAL="+sig)
	must(t, cmd.Start())
	for i := 0; i < 200 && !fileExists(sig); i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if !fileExists(sig) {
		t.Fatal("helper never took the lock")
	}
	start := time.Now()
	must(t, withLock(func() error { return nil }))
	if waited := time.Since(start); waited < 300*time.Millisecond {
		t.Fatalf("lock not exclusive: waited only %v", waited)
	}
	cmd.Wait()
}

func TestLockReleasedWhenHolderDies(t *testing.T) {
	if os.Getenv("CONSTRUCT_LOCK_HELPER") == "die" {
		_ = withLock(func() error {
			os.WriteFile(os.Getenv("CONSTRUCT_LOCK_SIGNAL"), []byte("held"), 0o644)
			time.Sleep(time.Minute)
			return nil
		})
		return
	}
	isolate(t)
	sig := filepath.Join(t.TempDir(), "sig")
	cmd := exec.Command(os.Args[0], "-test.run=TestLockReleasedWhenHolderDies")
	cmd.Env = append(os.Environ(), "CONSTRUCT_LOCK_HELPER=die", "CONSTRUCT_LOCK_SIGNAL="+sig)
	must(t, cmd.Start())
	for i := 0; i < 200 && !fileExists(sig); i++ {
		time.Sleep(25 * time.Millisecond)
	}
	must(t, cmd.Process.Kill())
	cmd.Wait()
	var mu sync.Mutex
	got := false
	done := make(chan struct{})
	go func() {
		_ = withLock(func() error { mu.Lock(); got = true; mu.Unlock(); return nil })
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("lock still held after holder died")
	}
	if !got {
		t.Fatal("never ran")
	}
}

func TestPosixShellFound(t *testing.T) {
	sh, err := posixShell()
	must(t, err)
	out, err := exec.Command(sh, "-c", "echo hi").Output()
	must(t, err)
	if strings.TrimSpace(string(out)) != "hi" {
		t.Fatalf("sh output %q", out)
	}
}
