package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func init() {
	register("review", "review <lane> [--with smith|security|standards|<role>] [--model m]   O/H", cmdReview)
	register("review-pr", "review-pr <url> [--model m] [--wait]   O/H", cmdReviewPR)
	register("review-job", "", cmdReviewJob)
}

var verdictRe = regexp.MustCompile(`(?im)verdict\**\s*:|^#+\s*verdict\s*$`)

// parseVerdict takes the last Verdict marker: the rest of that line, or the next non-blank line.
func parseVerdict(report string) string {
	report = normalizeNewlines(report)
	locs := verdictRe.FindAllStringIndex(report, -1)
	if len(locs) == 0 {
		return "unknown"
	}
	last := locs[len(locs)-1]
	rest := report[last[1]:]
	line, after, _ := strings.Cut(rest, "\n")
	v := strings.Trim(line, " :*#\t")
	if v == "" {
		for _, l := range strings.Split(after, "\n") {
			if t := strings.Trim(l, " :*#\t"); t != "" {
				v = t
				break
			}
		}
	}
	if v == "" {
		return "unknown"
	}
	return clip(v, 100)
}

func findingsPath(parts ...string) string {
	return statePath(append([]string{"findings"}, parts...)...)
}

func stamp() string { return time.Now().UTC().Format("20060102T150405Z") }

var reviewerGitCmds = []string{"diff", "log", "show", "merge-base", "status", "blame"}

func reviewerTools(role string) string {
	tools := []string{"Read", "Grep", "Glob"}
	for _, g := range reviewerGitCmds {
		tools = append(tools, "Bash(git "+g+":*)")
	}
	if len(loadConfig().Skills[role]) > 0 {
		tools = append(tools, "Skill")
	}
	return strings.Join(tools, ",")
}

const readOnlyDisallowed = "Edit,Write,NotebookEdit,MultiEdit,PowerShell"

func cmdReview(a Args) error {
	if err := refuseInWorker("review"); err != nil {
		return err
	}
	l, err := loadLane(a.Arg(0))
	if err != nil {
		return err
	}
	if l.PodState != "leased" || l.isReview() {
		return fmt.Errorf("%s has no leased pod to review", l.Name)
	}
	with := firstNonEmpty(a.Get("with"), "smith")
	if !isLaneReviewer(with) {
		return fmt.Errorf("%s isn't a lane reviewer (any role except operator, worker, setup, review-pr and ci)", with)
	}
	clone, err := repoPath(l.Repo)
	if err != nil {
		return err
	}
	base, err := runGit(l.Pod, "merge-base", "origin/"+defaultBranch(clone), "HEAD")
	if err != nil {
		return err
	}
	stat, _ := runGit(l.Pod, "diff", "--stat", base)
	prompt, err := renderRole(with, l.Repo)
	if err != nil {
		return err
	}
	pf, err := writePromptFile("review-"+with+"-"+l.Name, prompt)
	if err != nil {
		return err
	}
	bin, err := claudeBin()
	if err != nil {
		return err
	}
	args := []string{"-p", "--append-system-prompt-file", pf, "--permission-mode", "dontAsk",
		"--allowedTools", reviewerTools(with), "--disallowedTools", readOnlyDisallowed}
	if m, _ := resolveModel(with, a.Get("model")); m != "" {
		args = append(args, "--model", m)
	}
	kickoff := fmt.Sprintf("Review Construct lane %q (branch %s). The merge-base with the default branch is %s.\n"+
		"Run exactly `git diff %s` to see the change. Files changed:\n%s\n\nEnd your report with a line starting `Verdict:`.",
		l.Name, l.Branch, base, base, firstNonEmpty(stat, "(none)"))
	cmd := exec.Command(bin, args...)
	cmd.Dir = l.Pod
	cmd.Env = sessionEnv(map[string]string{"CONSTRUCT_HOME": constructHome(), "PATH": pathWithBin()})
	cmd.Stdin = strings.NewReader(kickoff)
	fmt.Printf("Reviewing %s with %s…\n", l.Name, with)
	out, runErr := cmd.Output()
	report := strings.TrimSpace(string(out))
	if runErr != nil && report == "" {
		return fmt.Errorf("the %s review failed: %v", with, runErr)
	}
	file := findingsPath(l.Name, stamp()+"-"+with+".md")
	if err := atomicWrite(file, []byte(report+"\n")); err != nil {
		return err
	}
	verdict := parseVerdict(report)
	err = withLock(func() error {
		if err := mutateLane(l.Name, func(x *Lane) error {
			x.note(fmt.Sprintf("review (%s): %s", with, verdict))
			return nil
		}); err != nil {
			return err
		}
		return appendEvent("lane.review", map[string]any{"lane": l.Name, "with": with, "verdict": verdict, "file": file})
	})
	if err != nil {
		return err
	}
	fmt.Printf("Verdict: %s\nReport: %s\nVerify the findings, then forward with: construct tell %s --file %q\n", verdict, file, l.Name, file)
	return nil
}

var (
	prURLRe    = regexp.MustCompile(`^https?://github\.com/([^/]+)/([^/]+)/pull/(\d+)`)
	remoteRe   = regexp.MustCompile(`(?i)github\.com[:/]+([^/]+)/([^/]+?)(\.git)?/?$`)
	nonAlnumRn = regexp.MustCompile(`[^a-z0-9]+`)
)

type prJob struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Title string `json:"title"`
	Base  string `json:"base"`
	Head  string `json:"head"`
	Repo  string `json:"repo"`
}

// remoteMatches compares an origin URL (https or ssh, any case, with or without .git) to owner/repo.
func remoteMatches(remote, owner, repo string) bool {
	m := remoteRe.FindStringSubmatch(strings.TrimSpace(remote))
	return m != nil && strings.EqualFold(m[1], owner) && strings.EqualFold(m[2], strings.TrimSuffix(repo, ".git"))
}

func prJobName(repo, n string) string {
	return "pr-" + strings.Trim(nonAlnumRn.ReplaceAllString(strings.ToLower(repo), "-"), "-") + "-" + n
}

func cmdReviewPR(a Args) error {
	if err := refuseInWorker("review-pr"); err != nil {
		return err
	}
	url := a.Arg(0)
	m := prURLRe.FindStringSubmatch(url)
	if m == nil {
		return errors.New("review-pr needs a URL like https://github.com/<owner>/<repo>/pull/<n>")
	}
	owner, repoName, num := m[1], m[2], m[3]
	if _, err := exec.LookPath("gh"); err != nil {
		return errors.New("review-pr needs the GitHub CLI (gh) on PATH")
	}
	out, err := exec.Command("gh", "pr", "view", url, "--json", "title,baseRefName,headRefOid,url").Output()
	if err != nil {
		return fmt.Errorf("gh pr view failed: %v", err)
	}
	var info struct{ Title, BaseRefName, HeadRefOid, URL string }
	if err := json.Unmarshal(out, &info); err != nil {
		return fmt.Errorf("gh pr view: %v", err)
	}
	repos, err := loadRepos()
	if err != nil {
		return err
	}
	var repo *repoEntry
	for i := range repos {
		// the configured URL, not get-url, so insteadOf rewrites don't hide the GitHub name
		if o, err := runGit(repos[i].Path, "config", "--get", "remote.origin.url"); err == nil && remoteMatches(o, owner, repoName) {
			repo = &repos[i]
			break
		}
	}
	if repo == nil {
		return fmt.Errorf("no clone in repos.conf has origin %s/%s", owner, repoName)
	}
	name := prJobName(repoName, num)
	var slot string
	err = withLock(func() error {
		if l, err := loadLane(name); err == nil && l.inFlight() {
			return fmt.Errorf("%s is already in flight", name)
		}
		lanes, err := loadLanes()
		if err != nil {
			return err
		}
		slot = freeSlot(lanes)
		if slot == "" {
			return fmt.Errorf("all %d pods are busy", len(slots()))
		}
		return saveLane(&Lane{Name: name, Repo: repo.Name, Pod: slot, PodState: "leased", State: "provisioning", Kind: "review",
			PR: info.URL, Goal: info.Title, Created: nowStamp()})
	})
	if err != nil {
		return err
	}
	abort := func(e error) error {
		_ = withLock(func() error { return deleteRecord("lanes", name) })
		_ = recreateSlot(slot)
		return e
	}
	if _, err := runGit(repo.Path, "fetch", "origin", info.BaseRefName, "pull/"+num+"/head"); err != nil {
		return abort(err)
	}
	if _, err := runGit(repo.Path, "cat-file", "-e", info.HeadRefOid+"^{commit}"); err != nil {
		return abort(fmt.Errorf("head commit %s isn't available after fetch", info.HeadRefOid))
	}
	if _, err := runGit(repo.Path, "worktree", "add", "--detach", slot, info.HeadRefOid); err != nil {
		return abort(err)
	}
	job := prJob{Name: name, URL: info.URL, Title: info.Title, Base: info.BaseRefName, Head: info.HeadRefOid, Repo: repo.Name}
	if err := writeJSONFile(findingsPath(name, "job.json"), job); err != nil {
		return abort(err)
	}
	pid, err := startDetached(constructBin(), []string{"review-job", name}, sessionEnv(map[string]string{"CONSTRUCT_HOME": constructHome()}),
		constructHome(), "", logsPath(name+".log"))
	if err != nil {
		return abort(err)
	}
	err = withLock(func() error {
		if err := mutateLane(name, func(l *Lane) error {
			l.State, l.PID = "active", pid
			l.note("review-pr started")
			return nil
		}); err != nil {
			return err
		}
		return appendEvent("review.start", map[string]any{"lane": name, "url": info.URL})
	})
	if err != nil {
		return err
	}
	fmt.Printf("Reviewing %s as %s in the background (log: logs/%s.log). It never posts.\n", info.URL, name, name)
	if !a.Bool("wait") {
		return nil
	}
	for pidAlive(pid) {
		time.Sleep(time.Second)
	}
	l, _ := loadLane(name)
	if l != nil && len(l.Log) > 0 {
		fmt.Println(l.Log[len(l.Log)-1].Text)
	}
	return nil
}

func reviewPRTools() string {
	tools := []string{"Read", "Grep", "Glob", "Skill"}
	for _, g := range []string{"diff", "log", "show", "merge-base", "status", "blame", "rev-parse", "fetch", "grep", "ls-files"} {
		tools = append(tools, "Bash(git "+g+":*)")
	}
	for _, g := range []string{"gh pr view", "gh pr diff", "gh pr checks", "gh auth status"} {
		tools = append(tools, "Bash("+g+":*)")
	}
	installed := installedSkills()
	for _, n := range loadConfig().Skills["review-pr"] {
		s, ok := installed[n]
		if !ok || !isDir(filepath.Join(s.Dir, "scripts")) {
			continue
		}
		scripts := slashPath(filepath.Join(s.Dir, "scripts"))
		forms := []string{scripts}
		if home := slashPath(homeDir()); strings.HasPrefix(scripts, home) {
			forms = append(forms, "~"+scripts[len(home):])
		}
		pys := []string{"python3"}
		if runtime.GOOS == "windows" {
			pys = append(pys, "python", "py")
		}
		for _, f := range forms {
			for _, py := range pys {
				tools = append(tools, "Bash("+py+" "+f+"/:*)")
			}
		}
	}
	return strings.Join(tools, ",")
}

func reviewPRKickoff(job prJob) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Review this pull request: %s\nTitle: %s\nBase: %s\nHead: %s\n\n", job.URL, job.Title, job.Base, job.Head)
	fmt.Fprintf(&b, "Your working directory is a clean worktree already at the head commit (confirm with `git rev-parse HEAD`); don't check anything else out.\n")
	if skills := loadConfig().Skills["review-pr"]; len(skills) > 0 {
		var s []string
		for _, n := range skills {
			s = append(s, "/"+n)
		}
		fmt.Fprintf(&b, "Use %s where they apply.\n", strings.Join(s, ", "))
	}
	b.WriteString("End with `Verdict: approve | approve with nits | request changes — <why>`.")
	return b.String()
}

// cmdReviewJob is the background half of review-pr.
func cmdReviewJob(a Args) error {
	name := a.Arg(0)
	var job prJob
	if err := readJSONFile(findingsPath(name, "job.json"), &job); err != nil {
		return err
	}
	l, err := loadLane(name)
	if err != nil {
		return err
	}
	finish := func(ok bool, verdict, file, why string) error {
		_ = stopAndReleaseReview(l)
		return withLock(func() error {
			x, err := loadLane(name)
			if err != nil {
				return err
			}
			x.PodState, x.PID = "released", 0
			if ok {
				x.State = "done"
				x.note("review-pr verdict: " + verdict + " (" + file + ")")
			} else {
				x.State = "abandoned"
				x.note("review-pr failed: " + why)
			}
			if err := saveLane(x); err != nil {
				return err
			}
			if ok {
				return appendEvent("review.done", map[string]any{"lane": name, "verdict": verdict, "file": file})
			}
			return appendEvent("review.failed", map[string]any{"lane": name, "why": why})
		})
	}
	prompt, err := renderRole("review-pr", job.Repo)
	if err != nil {
		return finish(false, "", "", err.Error())
	}
	pf, err := writePromptFile("review-pr-"+name, prompt)
	if err != nil {
		return finish(false, "", "", err.Error())
	}
	bin, err := claudeBin()
	if err != nil {
		return finish(false, "", "", err.Error())
	}
	args := []string{"-p", "--append-system-prompt-file", pf, "--permission-mode", "dontAsk",
		"--allowedTools", reviewPRTools(), "--disallowedTools", readOnlyDisallowed}
	if m, _ := resolveModel("review-pr", ""); m != "" {
		args = append(args, "--model", m)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = l.Pod
	cmd.Env = sessionEnv(map[string]string{"CONSTRUCT_HOME": constructHome()})
	cmd.Stdin = strings.NewReader(reviewPRKickoff(job))
	out, runErr := cmd.Output()
	report := strings.TrimSpace(string(out))
	if report == "" {
		return finish(false, "", "", fmt.Sprintf("claude produced no report (%v)", runErr))
	}
	file := findingsPath(name, stamp()+"-review-pr.md")
	if err := atomicWrite(file, []byte(report+"\n")); err != nil {
		return finish(false, "", "", err.Error())
	}
	return finish(true, parseVerdict(report), file, "")
}

func stopAndReleaseReview(l *Lane) error {
	clone, err := repoPath(l.Repo)
	if err != nil {
		return err
	}
	_, _ = runGit(clone, "worktree", "remove", "--force", l.Pod)
	_, _ = runGit(clone, "worktree", "prune")
	return recreateSlot(l.Pod)
}

// prNumber pulls "#n" from a review job's PR URL for status.
func prNumber(url string) string {
	if m := prURLRe.FindStringSubmatch(url); m != nil {
		return "PR #" + m[3]
	}
	return ""
}
