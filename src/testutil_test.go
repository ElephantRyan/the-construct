package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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
