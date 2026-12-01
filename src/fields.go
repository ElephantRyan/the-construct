package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func init() {
	register("fields init", "fields init [--count N]   O/H", cmdFieldsInit)
	register("sweep", "sweep   O/H", cmdSweep)
	register("reclaim", "reclaim <lane> --yes   O/H (refused in worker)", cmdReclaim)
}

var podNameRe = regexp.MustCompile(`^pod-(\d+)$`)

// slots lists pod-N dirs sorted numerically.
func slots() []string {
	entries, err := os.ReadDir(podsDir())
	if err != nil {
		return nil
	}
	type slot struct {
		n    int
		path string
	}
	var ss []slot
	for _, e := range entries {
		if m := podNameRe.FindStringSubmatch(e.Name()); m != nil && e.IsDir() {
			n, _ := strconv.Atoi(m[1])
			ss = append(ss, slot{n, filepath.Join(podsDir(), e.Name())})
		}
	}
	sort.Slice(ss, func(i, j int) bool { return ss[i].n < ss[j].n })
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.path
	}
	return out
}

func dirEmpty(p string) bool {
	entries, err := os.ReadDir(p)
	return err == nil && len(entries) == 0
}

func slotHolder(slot string, lanes []Lane) *Lane {
	for i := range lanes {
		l := &lanes[i]
		if l.Pod != "" && pathEq(filepath.Clean(l.Pod), filepath.Clean(slot)) && (l.PodState == "leased" || l.PodState == "exile") {
			return l
		}
	}
	return nil
}

func freeSlot(lanes []Lane) string {
	for _, s := range slots() {
		if slotHolder(s, lanes) == nil && dirEmpty(s) {
			return s
		}
	}
	return ""
}

func cmdFieldsInit(a Args) error {
	if err := refuseInWorker("fields init"); err != nil {
		return err
	}
	n := 4
	if c := a.Get("count"); c != "" {
		v, err := strconv.Atoi(c)
		if err != nil || v < 1 || v > 16 {
			return errors.New("--count must be 1–16")
		}
		n = v
	}
	created, err := fieldsInit(n)
	if err != nil {
		return err
	}
	fmt.Printf("The Fields: %d pod slots in %s (%d new)\n", len(slots()), podsDir(), created)
	fmt.Println("Headless workers need nothing more. For --attachable workers, trust each pod once:")
	for _, s := range slots() {
		fmt.Printf("  cd %q && claude   (accept the trust prompt, then exit)\n", s)
	}
	return nil
}

// fieldsInit creates pod-1..n; it never removes slots.
func fieldsInit(n int) (int, error) {
	created := 0
	for i := 1; i <= n; i++ {
		p := filepath.Join(podsDir(), fmt.Sprintf("pod-%d", i))
		if !isDir(p) {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return created, err
			}
			created++
		}
	}
	return created, nil
}

func branchExists(clone, branch string) bool {
	_, err := runGit(clone, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// leasePod turns an empty slot into a worktree of the lane's branch; this is slow work done outside the lock.
func leasePod(clone, slot, branch string) error {
	def := defaultBranch(clone)
	if _, err := runGit(clone, "fetch", "origin", def); err != nil {
		return err
	}
	if branchExists(clone, branch) {
		_, err := runGit(clone, "worktree", "add", slot, branch)
		return err
	}
	_, err := runGit(clone, "worktree", "add", "--no-track", "-b", branch, slot, "origin/"+def)
	return err
}

func podProblems(pod string) []string {
	if !isDir(pod) {
		return []string{"MISSING on disk"}
	}
	var probs []string
	if out, err := runGit(pod, "status", "--porcelain"); err != nil || out != "" {
		probs = append(probs, "uncommitted changes")
	}
	if out, err := runGit(pod, "log", "HEAD", "--not", "--remotes", "--oneline"); err != nil || out != "" {
		probs = append(probs, "commits not on any remote")
	}
	return probs
}

func recreateSlot(slot string) error {
	_ = os.RemoveAll(slot)
	return os.MkdirAll(slot, 0o755)
}

// releasePod removes a clean worktree or reports why the pod must be exiled.
func releasePod(l *Lane) (state, problems string) {
	clone, err := repoPath(l.Repo)
	if err != nil {
		return "exile", err.Error()
	}
	if l.isReview() {
		_, _ = runGit(clone, "worktree", "remove", "--force", l.Pod)
		_, _ = runGit(clone, "worktree", "prune")
		_ = recreateSlot(l.Pod)
		return "released", ""
	}
	if probs := podProblems(l.Pod); len(probs) > 0 {
		return "exile", strings.Join(probs, "; ")
	}
	if _, err := runGit(clone, "worktree", "remove", l.Pod); err != nil {
		return "exile", "could not remove: " + err.Error()
	}
	_, _ = runGit(clone, "worktree", "prune")
	if err := recreateSlot(l.Pod); err != nil {
		return "exile", "could not recreate slot: " + err.Error()
	}
	return "released", ""
}

func cmdReclaim(a Args) error {
	if err := refuseInWorker("reclaim"); err != nil {
		return err
	}
	l, err := loadLane(a.Arg(0))
	if err != nil {
		return err
	}
	if l.PodState != "exile" {
		return fmt.Errorf("%s is not exiled (pod %s)", l.Name, firstNonEmpty(l.PodState, "none"))
	}
	if !a.Bool("yes") {
		return fmt.Errorf("reclaim destroys the work in %s (%s). The branch %s is kept. Rerun with --yes to do it", l.Pod, l.Problems, l.Branch)
	}
	clone, err := repoPath(l.Repo)
	if err != nil {
		return err
	}
	if _, err := runGit(clone, "worktree", "remove", "--force", l.Pod); err != nil && isDir(filepath.Join(l.Pod, ".git")) {
		return err
	}
	_, _ = runGit(clone, "worktree", "prune")
	if err := recreateSlot(l.Pod); err != nil {
		return err
	}
	return withLock(func() error {
		if err := mutateLane(l.Name, func(x *Lane) error {
			x.PodState, x.Problems = "released", ""
			x.note("pod reclaimed; branch " + x.Branch + " kept")
			return nil
		}); err != nil {
			return err
		}
		fmt.Printf("Reclaimed %s; branch %s is kept in %s\n", l.Pod, l.Branch, l.Repo)
		return appendEvent("pod.reclaim", map[string]any{"lane": l.Name, "pod": l.Pod})
	})
}

func cmdSweep(a Args) error {
	if err := refuseInWorker("sweep"); err != nil {
		return err
	}
	lanes, err := loadLanes()
	if err != nil {
		return err
	}
	fmt.Println("Pods not released:")
	any := false
	for _, l := range lanes {
		if l.Pod == "" || l.PodState == "released" || l.PodState == "" {
			continue
		}
		any = true
		health := "clean"
		if probs := podProblems(l.Pod); len(probs) > 0 {
			health = strings.Join(probs, "; ")
		}
		fmt.Printf("  %-20s %-8s %-10s %s  (%s)\n", l.Name, l.PodState, l.State, l.Pod, health)
	}
	if !any {
		fmt.Println("  none")
	}
	var free, orphan []string
	for _, s := range slots() {
		if slotHolder(s, lanes) != nil {
			continue
		}
		if dirEmpty(s) {
			free = append(free, filepath.Base(s))
		} else {
			orphan = append(orphan, s)
		}
	}
	fmt.Printf("Free slots: %s\n", orNone(free))
	for _, o := range orphan {
		fmt.Printf("ORPHAN %s (not empty, held by no lane; inspect it by hand)\n", o)
	}
	return nil
}
