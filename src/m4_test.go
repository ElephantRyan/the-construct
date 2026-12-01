package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestHelperHook runs runHook in a child process when CONSTRUCT_HOOK_HELPER names the event.
func TestHelperHook(t *testing.T) {
	ev := os.Getenv("CONSTRUCT_HOOK_HELPER")
	if ev == "" {
		return
	}
	in, _ := os.ReadFile(os.Getenv("CONSTRUCT_HOOK_INPUT"))
	os.Exit(runHook(ev, os.Getenv("CONSTRUCT_HOOK_ROLE"), in, os.Stdout, os.Stderr))
}

type hookProc struct {
	cmd            *exec.Cmd
	stdout, stderr *bytes.Buffer
	done           chan int
}

func startHook(t *testing.T, event string, input string, env ...string) *hookProc {
	t.Helper()
	inFile := t.TempDir() + "/in.json"
	writeFile(t, inFile, input)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHook$")
	cmd.Env = append(os.Environ(), append([]string{"CONSTRUCT_HOOK_HELPER=" + event, "CONSTRUCT_HOOK_INPUT=" + inFile, "CONSTRUCT_POLL=50ms"}, env...)...)
	p := &hookProc{cmd: cmd, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, done: make(chan int, 1)}
	cmd.Stdout, cmd.Stderr = p.stdout, p.stderr
	must(t, cmd.Start())
	go func() {
		err := cmd.Wait()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		p.done <- code
	}()
	return p
}

func (p *hookProc) wait(t *testing.T, timeout time.Duration) int {
	t.Helper()
	select {
	case c := <-p.done:
		return c
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		t.Fatalf("hook did not exit in %v; stderr: %s", timeout, p.stderr)
		return -1
	}
}

func hookOut(t *testing.T, event, lane, input string) (string, int) {
	t.Helper()
	t.Setenv("CONSTRUCT_LANE", lane)
	var out, errb bytes.Buffer
	code := runHook(event, "", []byte(input), &out, &errb)
	return out.String(), code
}

func TestInjectAnswerExactlyOnce(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	asWorker(t, "l1")
	must(t, runCmd("ask", "Which?"))
	asOperator(t)
	must(t, runCmd("answer", "q-1", "That one", "--relayed", "that one"))
	out, _ := hookOut(t, "post-tool", "l1", `{}`)
	var v struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	must(t, json.Unmarshal([]byte(out), &v))
	ctx := v.HookSpecificOutput.AdditionalContext
	if v.HookSpecificOutput.HookEventName != "PostToolUse" || !strings.HasPrefix(ctx, "# Construct: new items for lane l1") ||
		!strings.Contains(ctx, "## Answer to q-1 (by Test via Operator)\nQ: Which?\nA: That one") {
		t.Fatalf("out = %s", out)
	}
	if again, _ := hookOut(t, "post-tool", "l1", `{}`); again != "" {
		t.Fatalf("second inject = %s", again)
	}
}

func TestSessionStartBriefingAndCwdLookup(t *testing.T) {
	root := isolate(t)
	makeRepo(t, root, "api")
	asHuman(t)
	must(t, runCmd("fields", "init", "--count", "1"))
	must(t, runCmd("lane", "new", "l1", "--repo", "api", "--goal", "Fix it"))
	l, _ := loadLane("l1")
	input, _ := json.Marshal(map[string]string{"cwd": l.Pod + "/app"})
	out, _ := hookOut(t, "session-start", "", string(input))
	if !strings.Contains(out, "SessionStart") || !strings.Contains(out, "# Construct lane l1") || !strings.Contains(out, "Goal: Fix it") {
		t.Fatalf("out = %s", out)
	}
	if out, _ := hookOut(t, "session-start", "", `{"cwd":"`+strings.ReplaceAll(root, `\`, `\\`)+`"}`); out != "" {
		t.Fatalf("no lane should be silent: %s", out)
	}
}

func TestStopGate(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	asHuman(t)
	must(t, runCmd("decide", "Use UTC"))
	out, code := hookOut(t, "stop", "l1", `{}`)
	if code != 0 || !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "## Decision d-1: Use UTC") {
		t.Fatalf("first stop = %d %s", code, out)
	}
	out, _ = hookOut(t, "stop", "l1", `{}`)
	if !strings.Contains(out, "You have unacknowledged Construct decisions: d-1") {
		t.Fatalf("second stop = %s", out)
	}
	if out, _ := hookOut(t, "stop", "l1", `{"stop_hook_active":true}`); out != "" {
		t.Fatalf("stop_hook_active should not block: %s", out)
	}
	asWorker(t, "l1")
	must(t, runCmd("ack", "d-1", "--impact", "none"))
	if out, _ := hookOut(t, "stop", "l1", `{}`); out != "" {
		t.Fatalf("acked stop = %s", out)
	}
}

func TestWaitRewake(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	first := startHook(t, "wait", `{}`, "CONSTRUCT_LANE=l1")
	time.Sleep(300 * time.Millisecond)
	second := startHook(t, "wait", `{}`, "CONSTRUCT_LANE=l1")
	if code := first.wait(t, 5*time.Second); code != 0 {
		t.Fatalf("replaced waiter exited %d", code)
	}
	asHuman(t)
	must(t, runCmd("tell", "l1", "rename the flag"))
	if code := second.wait(t, 5*time.Second); code != 2 || !strings.Contains(second.stderr.String(), "## Message m-1 from operator\nrename the flag") {
		t.Fatalf("second = %d %s", code, second.stderr)
	}
}

func TestOperatorWait(t *testing.T) {
	isolate(t)
	seedLane(t, "l1")
	must(t, moveCursorToEnd())
	p := startHook(t, "operator-wait", `{}`)
	time.Sleep(300 * time.Millisecond)
	must(t, appendEvent("message.new", map[string]any{"id": "m-9"}))
	time.Sleep(300 * time.Millisecond)
	select {
	case c := <-p.done:
		t.Fatalf("woke on a non-wake event: %d %s", c, p.stderr)
	default:
	}
	asWorker(t, "l1")
	must(t, runCmd("ask", "Q?"))
	if code := p.wait(t, 5*time.Second); code != 2 || !strings.Contains(p.stderr.String(), `"event":"question.ask"`) ||
		!strings.Contains(p.stderr.String(), "Run construct status and act per your playbook.") {
		t.Fatalf("operator-wait = %d %s", code, p.stderr)
	}
}

func TestReapDeadWorker(t *testing.T) {
	isolate(t)
	cmd := exec.Command("git", "--version")
	must(t, cmd.Run())
	dead := cmd.Process.Pid
	l := Lane{Name: "l1", Repo: "r", State: "active", PID: dead, Created: nowStamp()}
	must(t, writeRecord("lanes", "l1", l))
	must(t, moveCursorToEnd())
	p := startHook(t, "operator-wait", `{}`)
	if code := p.wait(t, 5*time.Second); code != 2 || !strings.Contains(p.stderr.String(), "lane.stalled") {
		t.Fatalf("operator-wait = %d %s", code, p.stderr)
	}
	got, _ := loadLane("l1")
	if got.PID != 0 || got.Log[len(got.Log)-1].Text != "worker process exited" {
		t.Fatalf("lane = %+v", got)
	}
}
