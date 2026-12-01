package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTokenizer(t *testing.T) {
	segs := tokenizeShell("echo 'a;b' \"c d\" > out.txt 2>&1 && cat <<EOF > /tmp/x\nconfig.json stuff\nEOF\nls -la")
	got := []string{}
	for _, s := range segs {
		got = append(got, strings.Join(s, " "))
	}
	want := []string{"echo a;b c d > out.txt", "cat > /tmp/x", "ls -la"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("segs = %q", got)
	}
	segs = tokenizeShell("cat <<< 'config.json' >| f 2> err &> both")
	if strings.Join(segs[0], " ") != "cat > f > err > both" {
		t.Fatalf("segs = %q", segs)
	}
}

func operatorShell(t *testing.T, cmd string) string {
	t.Helper()
	return operatorShellBlock(cmd, normPath(constructHome(), ""))
}

func TestOperatorShellGuard(t *testing.T) {
	root := isolate(t)
	must(t, os.MkdirAll(constructHome(), 0o755))
	repo := filepath.Join(root, "somerepo")
	gitRun(t, root, "init", "-b", "main", repo)
	mem := memoryDir()
	tmp := filepath.ToSlash(filepath.Join(os.TempDir(), "x"))
	allowed := []string{
		"construct status",
		"cat config.json",
		"echo hi > " + tmp,
		"echo hi >> notes/log.md",
		"git -C " + repo + " log",
		"cat <<EOF > " + tmp + "\nconfig.json\nEOF",
		`python3 -c "print(open('state/lanes/a.json').read())"`,
		"echo x >> " + filepath.ToSlash(filepath.Join(mem, "a.md")),
		"python3 <<EOF\nopen('" + filepath.ToSlash(filepath.Join(mem, "a.md")) + "', 'w').write('x')\nEOF",
	}
	for _, c := range allowed {
		if r := operatorShell(t, c); r != "" {
			t.Errorf("should allow %q: %s", c, r)
		}
	}
	other := filepath.ToSlash(filepath.Join(claudeConfigDir(), "projects", "x", "memory", "a.md"))
	denied := map[string]string{
		"echo x > config.json":                                    "rules",
		"sed -i s/a/b/ operator/standards.md":                     "rules",
		"cp /tmp/w.md agents/worker.md":                           "rules",
		"echo x >> " + other:                                      "Claude Code",
		"tee $HOME/.claude/settings.json":                         "Claude Code",
		"echo x > fields/pods/pod-1/app.php":                      "pods hold",
		"echo x > " + filepath.ToSlash(repo) + "/README.md":       "git repo",
		"git -C pod commit -m x":                                  "with git",
		"cd /tmp && git push":                                     "with git",
		"python3 <<EOF\nopen('config.json','w').write('{}')\nEOF": "looks like it writes",
	}
	for c, want := range denied {
		r := operatorShell(t, c)
		if !strings.Contains(r, want) {
			t.Errorf("%q: want %q in %q", c, want, r)
		}
	}
	if runtime.GOOS == "windows" {
		for c, want := range map[string]string{
			"cmd /c del config.json":                    "looks like it writes",
			`powershell -c "Set-Content config.json x"`: "looks like it writes",
			"GIT.exe commit -m x":                       "with git",
		} {
			if r := operatorShell(t, c); !strings.Contains(r, want) {
				t.Errorf("%q: want %q in %q", c, want, r)
			}
		}
	}
}

func TestOperatorWriteGuard(t *testing.T) {
	root := isolate(t)
	mem := memoryDir()
	if r := operatorWriteBlock(filepath.Join(mem, "x.md"), true); r != "" {
		t.Fatalf("memory denied: %s", r)
	}
	if r := operatorWriteBlock(filepath.Join(claudeConfigDir(), "settings.json"), true); !strings.Contains(r, "Claude Code") {
		t.Fatalf("settings allowed: %q", r)
	}
	if r := operatorWriteBlock(filepath.Join(constructHome(), "state", "lanes", "a.json"), true); !strings.Contains(r, "rules") {
		t.Fatalf("state: %q", r)
	}
	if r := operatorWriteBlock(filepath.Join(homeDir(), "notes.md"), true); r != "" {
		t.Fatalf("home note denied: %s", r)
	}
	notes := filepath.Join(root, "notes")
	must(t, os.MkdirAll(notes, 0o755))
	outside := normPath(filepath.Join(notes, "a.md"), "")
	if inTemp(outside) {
		t.Skip("test temp dir is the system temp dir, so 'outside home' can't be exercised here")
	}
	if r := operatorWriteBlock(outside, true); !strings.Contains(r, "writes only inside") {
		t.Fatalf("outside: %q", r)
	}
}

func preToolOut(t *testing.T, role, tool string, input map[string]string, cwd string) string {
	t.Helper()
	ti, _ := json.Marshal(input)
	var out bytes.Buffer
	preTool(role, HookInput{ToolName: tool, ToolInput: ti, Cwd: cwd}, &out)
	return out.String()
}

func TestWorkerPreTool(t *testing.T) {
	root := isolate(t)
	pod := filepath.Join(root, "pod")
	must(t, os.MkdirAll(pod, 0o755))
	must(t, writeRecord("lanes", "l1", Lane{Name: "l1", Repo: "r", State: "active", Pod: pod, PodState: "leased", Created: nowStamp()}))
	t.Setenv("CONSTRUCT_LANE", "l1")
	for _, c := range []string{"git push origin HEAD", "cd x && git -C . push", "GIT.exe push", "gh pr create --fill", "construct ship l1", "/usr/bin/construct lane start l2"} {
		out := preToolOut(t, "", "Bash", map[string]string{"command": c}, pod)
		if !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, "Construct guard: ") {
			t.Errorf("%q not denied: %s", c, out)
		}
	}
	for _, c := range []string{"git status", "git log --oneline", "construct ask \"q\"", "gh pr view 3"} {
		if out := preToolOut(t, "", "Bash", map[string]string{"command": c}, pod); out != "" {
			t.Errorf("%q denied: %s", c, out)
		}
	}
	elsewhere := filepath.VolumeName(root) + string(filepath.Separator) + "construct-test-elsewhere.go"
	if out := preToolOut(t, "", "Edit", map[string]string{"file_path": elsewhere}, pod); !strings.Contains(out, "inside their pod") {
		t.Fatalf("edit outside: %s", out)
	}
	if out := preToolOut(t, "", "Write", map[string]string{"file_path": "a/b.go"}, pod); out != "" {
		t.Fatalf("edit inside: %s", out)
	}
	if out := preToolOut(t, "", "PowerShell", map[string]string{"command": "ls"}, pod); !strings.Contains(out, "use Bash") {
		t.Fatalf("powershell: %s", out)
	}
	var v map[string]map[string]string
	must(t, json.Unmarshal([]byte(preToolOut(t, "", "Bash", map[string]string{"command": "git push"}, pod)), &v))
	if v["hookSpecificOutput"]["hookEventName"] != "PreToolUse" {
		t.Fatalf("shape: %v", v)
	}
}

func TestWritable(t *testing.T) {
	root := isolate(t)
	asHuman(t)
	wantErr(t, runCmd("writable", "add", filepath.Join(root, "missing")), "doesn't exist")
	wantErr(t, runCmd("writable", "add", homeDir()), "too broad")
	if runtime.GOOS != "windows" {
		wantErr(t, runCmd("writable", "add", "/"), "too broad")
	}
	must(t, os.MkdirAll(constructHome(), 0o755))
	wantErr(t, runCmd("writable", "add", constructHome()), "overlaps")
	repo := filepath.Join(root, "r")
	gitRun(t, root, "init", repo)
	wantErr(t, runCmd("writable", "add", repo), "git repo")
	notes := filepath.Join(root, "notes")
	must(t, os.MkdirAll(notes, 0o755))
	asOperator(t)
	wantErr(t, runCmd("writable", "add", notes), "human only")
	asHuman(t)
	must(t, runCmd("writable", "add", notes))
	if len(loadConfig().OperatorWrites) != 1 {
		t.Fatal("not added")
	}
	must(t, runCmd("writable", "rm", notes))
	resetConfigCache()
	if len(loadConfig().OperatorWrites) != 0 {
		t.Fatal("not removed")
	}
}
