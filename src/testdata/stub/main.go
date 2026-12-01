// Command stub stands in for claude and gh in tests. It appends each call to $STUB_DIR/calls.jsonl,
// runs optional commands, prints canned output, and can linger or spawn a child to test process control.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	dir := os.Getenv("STUB_DIR")
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe")
	args := os.Args[1:]
	if os.Getenv("STUB_IS_CHILD") == "1" {
		time.Sleep(time.Hour)
		return
	}
	stdin := ""
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice == 0 {
		b, _ := io.ReadAll(os.Stdin)
		stdin = string(b)
	}
	cwd, _ := os.Getwd()
	key := name
	if name == "gh" && len(args) >= 2 {
		key = "gh-" + args[0] + "-" + args[1]
	}
	if name == "claude" {
		for i, a := range args {
			if a == "--append-system-prompt-file" && i+1 < len(args) {
				key = "claude-" + strings.TrimSuffix(filepath.Base(args[i+1]), ".md")
			}
		}
	}
	rec := map[string]any{"name": name, "key": key, "args": args, "cwd": cwd, "stdin": stdin, "env": map[string]string{
		"CONSTRUCT_LANE": os.Getenv("CONSTRUCT_LANE"), "CONSTRUCT_ROLE": os.Getenv("CONSTRUCT_ROLE"),
		"ANTHROPIC_BASE_URL": os.Getenv("ANTHROPIC_BASE_URL"), "CONSTRUCT_HOME": os.Getenv("CONSTRUCT_HOME")}}
	if dir != "" {
		b, _ := json.Marshal(rec)
		f, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			f.Write(append(b, '\n'))
			f.Close()
		}
	}
	// commands file: a JSON list of argv arrays to run first (e.g. construct setup add …)
	if data, err := os.ReadFile(filepath.Join(dir, key+".commands.json")); err == nil {
		var cmds [][]string
		if json.Unmarshal(data, &cmds) == nil {
			for _, c := range cmds {
				cmd := exec.Command(c[0], c[1:]...)
				cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
				_ = cmd.Run()
			}
		}
	}
	if os.Getenv("STUB_CHILD") == "1" && dir != "" {
		self, _ := os.Executable()
		child := exec.Command(self)
		child.Env = append(os.Environ(), "STUB_IS_CHILD=1")
		if child.Start() == nil {
			os.WriteFile(filepath.Join(dir, "child.pid"), []byte(strconv.Itoa(child.Process.Pid)), 0o644)
		}
	}
	code := 0
	if b, err := os.ReadFile(filepath.Join(dir, key+".code")); err == nil {
		code, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if out, err := os.ReadFile(filepath.Join(dir, key+".out")); err == nil {
		os.Stdout.Write(out)
	} else if name == "claude" {
		defaultClaude(args)
	}
	if s := os.Getenv("STUB_SLEEP"); s != "" {
		n, _ := strconv.Atoi(s)
		time.Sleep(time.Duration(n) * time.Second)
	}
	os.Exit(code)
}

func has(args []string, x string) bool {
	for _, a := range args {
		if a == x {
			return true
		}
	}
	return false
}

func defaultClaude(args []string) {
	switch {
	case has(args, "--bg"):
		fmt.Println("Started background session 1a2b3c4d. Attach with: claude attach 1a2b3c4d")
	case has(args, "stream-json"):
		fmt.Println(`{"type":"system","subtype":"init","session_id":"sess-123"}`)
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"Reading the ticket"},{"type":"tool_use","name":"Bash","input":{"command":"git status"}}]}}`)
		fmt.Println(`{"type":"result","subtype":"success","result":"done","session_id":"sess-123"}`)
	case has(args, "json"):
		fmt.Println(`{"type":"result","result":"ok","session_id":"sess-123"}`)
	default:
		fmt.Println("stub claude")
	}
}
