package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

type Find struct {
	Kind   string         `json:"kind"`
	Repo   string         `json:"repo,omitempty"`
	Path   string         `json:"path,omitempty"`
	Size   int64          `json:"size,omitempty"`
	SHA256 string         `json:"sha256,omitempty"`
	Data   map[string]any `json:"data,omitempty"`
}

type Inventory struct {
	Roots         []string `json:"roots"`
	UserLocations []string `json:"user_locations"`
	Finds         []Find   `json:"finds"`
	Notes         []string `json:"notes,omitempty"`
}

// secretPathRe is code, not prompt text: the scan never records files that look like secrets.
var secretPathRe = regexp.MustCompile(`(?i)(^|[/\\])(\.env(\..*)?|.*\.(pem|key|p12|pfx|keystore|jks|asc|gpg)|id_(rsa|dsa|ecdsa|ed25519)(\.pub)?|credentials(\.json)?|secrets?(\..+)?|\.npmrc|\.pypirc|\.netrc|\.git-credentials)$`)

var skipDirs = map[string]bool{".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true, "target": true,
	".venv": true, "venv": true, "__pycache__": true, ".next": true, ".idea": true, ".gradle": true, "bin": true, "obj": true}

var repoFileKinds = []struct {
	kind  string
	paths []string
}{
	{"agent-instructions", []string{"AGENTS.md", ".github/copilot-instructions.md", ".cursorrules"}},
	{"contributing", []string{"CONTRIBUTING.md", "STYLEGUIDE.md", ".editorconfig", "docs/CONTRIBUTING.md", ".github/CONTRIBUTING.md"}},
	{"ci", []string{".gitlab-ci.yml", ".circleci/config.yml", "Jenkinsfile", "azure-pipelines.yml", "bitbucket-pipelines.yml"}},
	{"task-runner", []string{"Makefile", "justfile", "Taskfile.yml", "package.json", "pyproject.toml", "go.mod", "Cargo.toml",
		"package-lock.json", "yarn.lock", "pnpm-lock.yaml", "poetry.lock", "uv.lock", "Cargo.lock", "Gemfile.lock"}},
	{"pr-template", []string{".github/pull_request_template.md", ".github/PULL_REQUEST_TEMPLATE.md", "docs/pull_request_template.md", "PULL_REQUEST_TEMPLATE.md"}},
}

var repoGlobKinds = []struct{ kind, glob string }{
	{"ci", ".github/workflows/*.yml"}, {"ci", ".github/workflows/*.yaml"},
	{"agent-instructions", ".cursor/rules/*"},
	{"pr-template", ".github/PULL_REQUEST_TEMPLATE/*"},
	{"skill", ".claude/skills/*/SKILL.md"},
	{"claude-agent", ".claude/agents/*.md"},
}

func fileFind(kind, repo, path string) (Find, bool) {
	if secretPathRe.MatchString(path) {
		return Find{}, false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return Find{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return Find{}, false
	}
	defer f.Close()
	h := sha256.New()
	_, _ = io.Copy(h, f)
	return Find{Kind: kind, Repo: repo, Path: slashPath(path), Size: st.Size(), SHA256: hex.EncodeToString(h.Sum(nil))}, true
}

// scanRoots finds repos at or directly under each root, plus user-level locations.
func scanSetup(roots []string) Inventory {
	inv := Inventory{}
	seenRepo := map[string]bool{}
	var repos []string
	for _, r := range roots {
		r = normPath(r, "")
		inv.Roots = append(inv.Roots, slashPath(r))
		cands := []string{r}
		if entries, err := os.ReadDir(r); err == nil {
			for _, e := range entries {
				if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
					cands = append(cands, filepath.Join(r, e.Name()))
				}
			}
		}
		for _, c := range cands {
			if fileExists(filepath.Join(c, ".git")) && !seenRepo[strings.ToLower(c)] {
				seenRepo[strings.ToLower(c)] = true
				repos = append(repos, c)
			}
		}
	}
	sort.Strings(repos)
	for _, repo := range repos {
		inv.Finds = append(inv.Finds, scanRepo(repo, &inv)...)
	}
	inv.Finds = append(inv.Finds, scanUserLevel(&inv)...)
	if name := gitUserFirstName(); name != "" {
		inv.Finds = append(inv.Finds, Find{Kind: "identity", Data: map[string]any{"git_user_name": gitConfigUserName(), "os_user": osUser()}})
	}
	inv.Notes = append(inv.Notes, platformNotes(repos)...)
	return inv
}

func gitConfigUserName() string {
	out, _ := runGit("", "config", "user.name")
	return out
}

func repoNameFor(path string) string {
	n := strings.Trim(nonAlnumRn.ReplaceAllString(strings.ToLower(filepath.Base(path)), "-"), "-")
	return firstNonEmpty(n, "repo")
}

func scanRepo(repo string, inv *Inventory) []Find {
	name := repoNameFor(repo)
	origin, _ := runGit(repo, "config", "--get", "remote.origin.url")
	rf := Find{Kind: "repo", Repo: name, Path: slashPath(repo), Data: map[string]any{"offer": origin != ""}}
	if origin != "" {
		rf.Data["origin"] = redactURL(origin)
		rf.Data["default_branch"] = defaultBranch(repo)
	} else {
		rf.Data["note"] = "no origin remote; listed but not offered"
	}
	out := []Find{rf}
	for _, k := range repoFileKinds {
		for _, p := range k.paths {
			if f, ok := fileFind(k.kind, name, filepath.Join(repo, filepath.FromSlash(p))); ok {
				out = append(out, f)
			}
		}
	}
	for _, g := range repoGlobKinds {
		matches, _ := filepath.Glob(filepath.Join(repo, filepath.FromSlash(g.glob)))
		for _, m := range matches {
			if f, ok := fileFind(g.kind, name, m); ok {
				out = append(out, f)
			}
		}
	}
	for _, d := range []string{"docs/adr", "docs/decisions", "adr", "doc/adr"} {
		if p := filepath.Join(repo, filepath.FromSlash(d)); isDir(p) {
			out = append(out, Find{Kind: "decision-records", Repo: name, Path: slashPath(p)})
		}
	}
	// nested CLAUDE.md files and docs style guides, depth-limited
	_ = filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(repo, p)
		depth := strings.Count(filepath.ToSlash(rel), "/")
		if d.IsDir() {
			if p != repo && (skipDirs[d.Name()] || depth >= 4) {
				return filepath.SkipDir
			}
			return nil
		}
		base := strings.ToLower(d.Name())
		relSlash := strings.ToLower(filepath.ToSlash(rel))
		switch {
		case base == "claude.md":
			if f, ok := fileFind("agent-instructions", name, p); ok {
				out = append(out, f)
			}
		case strings.HasPrefix(relSlash, "docs/") && strings.Contains(base, "style") && strings.HasSuffix(base, ".md"):
			if f, ok := fileFind("contributing", name, p); ok {
				out = append(out, f)
			}
		}
		return nil
	})
	hist := map[string]any{}
	if b, err := runGit(repo, "for-each-ref", "--count=50", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads", "refs/remotes"); err == nil && b != "" {
		hist["branches"] = splitLines(b)
	}
	if s, err := runGit(repo, "log", "-50", "--format=%s"); err == nil && s != "" {
		hist["subjects"] = splitLines(s)
	}
	if len(hist) > 0 {
		out = append(out, Find{Kind: "git-history", Repo: name, Data: hist})
	}
	return out
}

var urlCredRe = regexp.MustCompile(`//[^/@]+@`)

// redactURL drops credentials embedded in a remote URL.
func redactURL(u string) string { return urlCredRe.ReplaceAllString(u, "//") }

func scanUserLevel(inv *Inventory) []Find {
	cfgDir := claudeConfigDir()
	inv.UserLocations = append(inv.UserLocations, slashPath(cfgDir))
	var out []Find
	if f, ok := fileFind("agent-instructions", "", filepath.Join(cfgDir, "CLAUDE.md")); ok {
		out = append(out, f)
	}
	for _, g := range []struct{ kind, glob string }{{"skill", "skills/*/SKILL.md"}, {"claude-agent", "agents/*.md"}} {
		matches, _ := filepath.Glob(filepath.Join(cfgDir, filepath.FromSlash(g.glob)))
		for _, m := range matches {
			if f, ok := fileFind(g.kind, "", m); ok {
				out = append(out, f)
			}
		}
	}
	if names := mcpServerNames(); len(names) > 0 {
		out = append(out, Find{Kind: "mcp", Data: map[string]any{"servers": names}})
	}
	return out
}

// mcpServerNames reads server names only, never commands, env or tokens.
func mcpServerNames() []string {
	set := map[string]bool{}
	for _, p := range []string{filepath.Join(homeDir(), ".claude.json"), filepath.Join(claudeConfigDir(), "settings.json")} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var m struct {
			McpServers map[string]json.RawMessage `json:"mcpServers"`
			Projects   map[string]struct {
				McpServers map[string]json.RawMessage `json:"mcpServers"`
			} `json:"projects"`
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		for k := range m.McpServers {
			set[k] = true
		}
		for _, pr := range m.Projects {
			for k := range pr.McpServers {
				set[k] = true
			}
		}
	}
	var names []string
	for k := range set {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func platformNotes(repos []string) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	var notes []string
	if _, err := posixShell(); err != nil {
		notes = append(notes, "Git Bash wasn't found. Claude Code on Windows needs Git for Windows, and so do the Construct's setup steps and checks.")
	}
	for _, r := range repos {
		if v, _ := runGit(r, "config", "--get", "core.longpaths"); v != "true" {
			notes = append(notes, fmt.Sprintf("%s: core.longpaths is off; deep pod paths can pass 260 characters. To enable: git -C %q config core.longpaths true", filepath.Base(r), slashPath(r)))
		}
	}
	h := strings.ToLower(constructHome())
	if od := strings.ToLower(os.Getenv("OneDrive")); (od != "" && strings.HasPrefix(h, od)) || strings.Contains(h, `\onedrive`) {
		notes = append(notes, "CONSTRUCT_HOME is inside OneDrive; file locks and renames there are unreliable. Set CONSTRUCT_HOME to a local folder such as %USERPROFILE%\\construct-home.")
	}
	return notes
}

// insideScanned reports whether a source path lies in a scanned root or user-level location.
func insideScanned(path string, inv Inventory) bool {
	p := normPath(path, "")
	for _, r := range append(append([]string{}, inv.Roots...), inv.UserLocations...) {
		if within(p, normPath(r, "")) {
			return true
		}
	}
	return false
}
