package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, fmt.Errorf("git %s: %s", strings.Join(args, " "), firstNonEmpty(s, err.Error()))
	}
	return s, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// defaultBranch reads refs/remotes/origin/HEAD, falling back to master.
func defaultBranch(clone string) string {
	out, err := runGit(clone, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if err == nil && strings.HasPrefix(out, "refs/remotes/origin/") {
		return strings.TrimPrefix(out, "refs/remotes/origin/")
	}
	return "master"
}

func reposConfPath() string { return homePath("fields", "repos.conf") }

type repoEntry struct{ Name, Path string }

func loadRepos() ([]repoEntry, error) {
	f, err := os.Open(reposConfPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []repoEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimSuffix(sc.Text(), "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.Index(line, " #"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		name, path, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out = append(out, repoEntry{Name: strings.TrimSpace(name), Path: expandPath(strings.TrimSpace(path))})
	}
	return out, sc.Err()
}

func repoPath(name string) (string, error) {
	repos, err := loadRepos()
	if err != nil {
		return "", err
	}
	for _, r := range repos {
		if r.Name == name {
			return r.Path, nil
		}
	}
	return "", fmt.Errorf("unknown repo %q (not in fields/repos.conf)", name)
}

func saveRepos(repos []repoEntry) error {
	var b strings.Builder
	b.WriteString("# name=/abs/path/to/primary/clone\n")
	for _, r := range repos {
		fmt.Fprintf(&b, "%s=%s\n", r.Name, slashPath(r.Path))
	}
	return atomicWrite(reposConfPath(), []byte(b.String()))
}

// changedFiles lists files changed against the merge-base with origin/<default>, plus untracked non-ignored files.
func changedFiles(pod, clone string) []string {
	if pod == "" || !isDir(pod) {
		return nil
	}
	base, err := runGit(pod, "merge-base", "origin/"+defaultBranch(clone), "HEAD")
	var files []string
	if err == nil {
		if out, err := runGit(pod, "diff", "--name-only", base); err == nil && out != "" {
			files = append(files, splitLines(out)...)
		}
	}
	if out, err := runGit(pod, "ls-files", "--others", "--exclude-standard"); err == nil && out != "" {
		files = append(files, splitLines(out)...)
	}
	return files
}
