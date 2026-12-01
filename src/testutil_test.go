package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var stubBinDir string

// TestMain builds the claude/gh stub once, unless this process is a helper child.
func TestMain(m *testing.M) {
	if os.Getenv("CONSTRUCT_HOOK_HELPER") == "" && os.Getenv("CONSTRUCT_LOCK_HELPER") == "" {
		dir, err := os.MkdirTemp("", "construct-stub-")
		if err != nil {
			panic(err)
		}
		exe := ""
		if runtime.GOOS == "windows" {
			exe = ".exe"
		}
		out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "claude"+exe), "./testdata/stub").CombinedOutput()
		if err != nil {
			panic(string(out))
		}
		if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "construct"+exe), ".").CombinedOutput(); err != nil {
			panic(string(out))
		}
		data, _ := os.ReadFile(filepath.Join(dir, "claude"+exe))
		_ = os.WriteFile(filepath.Join(dir, "gh"+exe), data, 0o755)
		stubBinDir = dir
		code := m.Run()
		os.RemoveAll(dir)
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// useStubs puts the stub claude/gh first on PATH and returns the dir where calls are recorded.
func useStubs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("STUB_DIR", dir)
	t.Setenv("PATH", stubBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CONSTRUCT_CLAUDE", "")
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	t.Setenv("CONSTRUCT_BIN", filepath.Join(stubBinDir, "construct"+exe))
	return dir
}

type stubCall struct {
	Name  string            `json:"name"`
	Key   string            `json:"key"`
	Args  []string          `json:"args"`
	Cwd   string            `json:"cwd"`
	Stdin string            `json:"stdin"`
	Env   map[string]string `json:"env"`
}

func stubCalls(t *testing.T, dir string) []stubCall {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(dir, "calls.jsonl"))
	var out []stubCall
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var c stubCall
		must(t, json.Unmarshal([]byte(line), &c))
		out = append(out, c)
	}
	return out
}

// isolate points every home-ish variable at fresh temp dirs and clears process caches.
func isolate(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	home := filepath.Join(root, "home")
	ch := filepath.Join(root, "construct")
	must(t, os.MkdirAll(home, 0o755))
	gitcfg := filepath.Join(root, "gitconfig")
	must(t, os.WriteFile(gitcfg, []byte("[user]\n\tname = Test Person\n\temail = t@example.com\n[init]\n\tdefaultBranch = main\n"), 0o644))
	for k, v := range map[string]string{
		"HOME": home, "USERPROFILE": home, "CONSTRUCT_HOME": ch, "USER": "tester", "USERNAME": "tester",
		"GIT_CONFIG_GLOBAL": gitcfg, "GIT_CONFIG_NOSYSTEM": "1", "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"),
		"CONSTRUCT_LANE": "", "CONSTRUCT_ROLE": "", "CONSTRUCT_USER": "", "CONSTRUCT_BRANCH_PREFIX": "",
		"CONSTRUCT_BRANCH_FORMAT": "", "CONSTRUCT_HOUSE_STYLE": "", "CONSTRUCT_HEADROOM": "0",
		"CONSTRUCT_WORKSPACE_MD": "", "CONSTRUCT_PODS_DIR": "", "CONSTRUCT_POLL": "",
	} {
		t.Setenv(k, v)
	}
	resetConfigCache()
	t.Cleanup(resetConfigCache)
	return root
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("expected error containing %q, got %q", substr, err.Error())
	}
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(content), 0o644))
}
