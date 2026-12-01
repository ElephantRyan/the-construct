package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

func init() {
	register("ci", "ci <lane> [--wait] | ci discover <repo> [--wait] [--report f] | ci checks [repo]   O/H", cmdCI)
	register("ci run", `ci run "<check>" [--lane l] [-- args]   W, ci agent, any`, cmdCIRun)
	register("ci-job", "", cmdCIJob)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func checksSummary(rc RepoChecks) string {
	var names []string
	for _, c := range rc.Checks {
		names = append(names, c.Name)
	}
	return fmt.Sprintf("%d checks (%s) + %d pod setup step(s)", len(rc.Checks), strings.Join(names, ", "), len(rc.Setup))
}

// ciLane finds the lane for ci run: --lane, CONSTRUCT_LANE, or the pod containing cwd (review jobs excluded).
func ciLane(flag string) (*Lane, error) {
	if name := firstNonEmpty(flag, workerLane()); name != "" {
		return loadLane(name)
	}
	cwd, _ := os.Getwd()
	c := normPath(cwd, "")
	lanes, err := loadLanes()
	if err != nil {
		return nil, err
	}
	for i := range lanes {
		l := &lanes[i]
		if !l.isReview() && l.PodState == "leased" && l.Pod != "" && within(c, normPath(l.Pod, "")) {
			return l, nil
		}
	}
	return nil, errors.New("not inside a lane's pod; pass --lane <lane>")
}

func cmdCIRun(a Args) error {
	name := a.Arg(0)
	if name == "" {
		return errors.New(`usage: ci run "<check>" [--lane l] [-- args]`)
	}
	l, err := ciLane(a.Get("lane"))
	if err != nil {
		return err
	}
	rc, ok := loadConfig().Checks[l.Repo]
	if !ok {
		return fmt.Errorf("repo %s has no approved checks", l.Repo)
	}
	var check *Check
	for i := range rc.Checks {
		if rc.Checks[i].Name == name {
			check = &rc.Checks[i]
		}
	}
	if check == nil {
		var names []string
		for _, c := range rc.Checks {
			names = append(names, c.Name)
		}
		return fmt.Errorf("no check %q for %s (checks: %s)", name, l.Repo, strings.Join(names, ", "))
	}
	clone, _ := repoPath(l.Repo)
	line := expandCheck(check.Run, clone)
	for _, x := range a.Rest {
		line += " " + shellQuote(x)
	}
	sh, err := posixShell()
	if err != nil {
		return err
	}
	cmd := exec.Command(sh, "-c", line)
	cmd.Dir = l.Pod
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &exitError{code: ee.ExitCode()}
	}
	return err
}

func cmdCI(a Args) error {
	if err := refuseInWorker("ci"); err != nil {
		return err
	}
	switch a.Arg(0) {
	case "checks":
		return ciChecksList(a.Arg(1))
	case "discover":
		return ciDiscover(a.Arg(1), a)
	case "":
		return errors.New("usage: ci <lane> [--wait] | ci discover <repo> | ci checks [repo]")
	}
	return ciLaneStart(a.Arg(0), a.Bool("wait"))
}

func ciChecksList(repo string) error {
	checks := loadConfig().Checks
	var repos []string
	for r := range checks {
		if repo == "" || r == repo {
			repos = append(repos, r)
		}
	}
	sort.Strings(repos)
	if len(repos) == 0 {
		fmt.Println("No approved checks. Discover them with construct ci discover <repo>.")
	}
	for _, r := range repos {
		rc := checks[r]
		fmt.Printf("%s: %s\n", r, checksSummary(rc))
		for _, s := range rc.Setup {
			fmt.Printf("  setup  %s\n", s)
		}
		for _, c := range rc.Checks {
			fmt.Printf("  %-10s %s", c.Name, c.Run)
			if c.Mirrors != "" {
				fmt.Printf("   (mirrors %s)", c.Mirrors)
			}
			fmt.Println()
		}
		if rc.Notes != "" {
			fmt.Printf("  notes: %s\n", rc.Notes)
		}
	}
	return nil
}

func ciLaneStart(name string, wait bool) error {
	l, err := loadLane(name)
	if err != nil {
		return err
	}
	switch {
	case l.isReview():
		return fmt.Errorf("%s is a review job", name)
	case l.PodState != "leased":
		return fmt.Errorf("%s has no leased pod", name)
	case l.CI != nil && l.CI.State == "running" && pidAlive(l.CI.PID):
		return fmt.Errorf("a CI run for %s is already in progress", name)
	}
	if _, ok := loadConfig().Checks[l.Repo]; !ok {
		return fmt.Errorf("repo %s has no approved checks (construct ci discover %s)", l.Repo, l.Repo)
	}
	head, err := runGit(l.Pod, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	pid, err := startDetached(constructBin(), []string{"ci-job", "lane", name}, sessionEnv(map[string]string{"CONSTRUCT_HOME": constructHome()}),
		constructHome(), "", logsPath("ci-"+name+".log"))
	if err != nil {
		return err
	}
	err = mutateLane(name, func(x *Lane) error {
		x.CI = &CIRun{State: "running", Head: head, PID: pid, At: nowStamp()}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Printf("CI for %s started in the background at %s (log: logs/ci-%s.log)\n", name, head[:min(12, len(head))], name)
	if wait {
		for pidAlive(pid) {
			time.Sleep(time.Second)
		}
		if x, err := loadLane(name); err == nil && x.CI != nil {
			fmt.Printf("CI %s: %s\n", x.CI.State, x.CI.Summary)
		}
	}
	return nil
}

var ciResultRe = regexp.MustCompile("(?im)^\\W*result\\W*?:[\\s*_`]*(pass|fail)\\b(.*)$")

// parseCIResult takes the last Result line; no line means error.
func parseCIResult(report string) (string, string) {
	ms := ciResultRe.FindAllStringSubmatch(normalizeNewlines(report), -1)
	if len(ms) == 0 {
		return "error", "no Result: line in the CI report"
	}
	m := ms[len(ms)-1]
	state := strings.ToLower(m[1])
	summary := strings.Trim(m[2], " \t*_`—–-:")
	if summary == "" {
		summary = map[string]string{"pass": "all checks passed", "fail": "checks failed"}[state]
	}
	return state, summary
}

func ciAgentTools() string {
	tools := []string{"Read", "Grep", "Glob"}
	for _, g := range []string{"diff", "log", "show", "status", "rev-parse", "merge-base", "ls-files"} {
		tools = append(tools, "Bash(git "+g+":*)")
	}
	for _, g := range []string{"gh pr checks", "gh pr view", "gh pr list", "gh run list", "gh run view"} {
		tools = append(tools, "Bash("+g+":*)")
	}
	tools = append(tools, "Bash(construct ci run:*)", "Bash("+slashPath(constructBin())+" ci run:*)")
	return strings.Join(tools, ",")
}

func ciEnv(lane string) []string {
	set := map[string]string{"CONSTRUCT_HOME": constructHome(), "PATH": pathWithBin(),
		"BASH_DEFAULT_TIMEOUT_MS": "3600000", "BASH_MAX_TIMEOUT_MS": "3600000"}
	if lane != "" {
		set["CONSTRUCT_LANE"] = lane
	}
	return sessionEnv(set)
}

// runCIAgent runs the ci agent headless and returns its report.
func runCIAgent(dir, repo, kickoff string, extraTools []string, addDirs []string, promptName string) (string, error) {
	prompt, err := renderRole("ci", repo)
	if err != nil {
		return "", err
	}
	pf, err := writePromptFile(promptName, prompt)
	if err != nil {
		return "", err
	}
	bin, err := claudeBin()
	if err != nil {
		return "", err
	}
	tools := ciAgentTools()
	if len(extraTools) > 0 {
		tools += "," + strings.Join(extraTools, ",")
	}
	args := []string{"-p", "--append-system-prompt-file", pf, "--permission-mode", "dontAsk", "--allowedTools", tools, "--disallowedTools", readOnlyDisallowed}
	for _, d := range addDirs {
		args = append(args, "--add-dir", d)
	}
	if m, _ := resolveModel("ci", ""); m != "" {
		args = append(args, "--model", m)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	lane := ""
	if strings.HasPrefix(promptName, "ci-lane-") {
		lane = strings.TrimPrefix(promptName, "ci-lane-")
	}
	cmd.Env = ciEnv(lane)
	cmd.Stdin = strings.NewReader(kickoff)
	out, err := cmd.Output()
	report := strings.TrimSpace(string(out))
	if report == "" && err != nil {
		return "", fmt.Errorf("the ci agent failed: %v", err)
	}
	return report, nil
}

func cmdCIJob(a Args) error {
	switch a.Arg(0) {
	case "lane":
		return ciJobLane(a.Arg(1))
	case "discover":
		return ciJobDiscover(a.Arg(1), "")
	}
	return errors.New("usage: ci-job lane|discover <target>")
}

func ciKickoff(l *Lane, rc RepoChecks, clone, head string) string {
	var b strings.Builder
	def := defaultBranch(clone)
	fmt.Fprintf(&b, "Run the approved checks for Construct lane %q (repo %s).\nHEAD: %s\nBase: origin/%s\n\nChecks:\n", l.Name, l.Repo, head, def)
	for _, c := range rc.Checks {
		fmt.Fprintf(&b, "- %s: %s", c.Name, expandCheck(c.Run, clone))
		if c.Mirrors != "" {
			fmt.Fprintf(&b, " (mirrors %s)", c.Mirrors)
		}
		b.WriteString("\n")
	}
	if rc.Notes != "" {
		fmt.Fprintf(&b, "\nNotes: %s\n", rc.Notes)
	}
	if l.PR != "" {
		fmt.Fprintf(&b, "\nThe lane already has a PR (%s): also run `gh pr checks %s` and say which remote failures your local run reproduces.\n", l.PR, l.PR)
	}
	b.WriteString("\nRun each check with construct ci run \"<name>\". End with `Result: pass | fail — <summary>`.")
	return b.String()
}

func ciJobLane(name string) error {
	l, err := loadLane(name)
	if err != nil {
		return err
	}
	head := ""
	if l.CI != nil {
		head = l.CI.Head
	}
	finish := func(state, summary, file string) error {
		return withLock(func() error {
			x, err := loadLane(name)
			if err != nil {
				return err
			}
			x.CI = &CIRun{State: state, Head: head, File: file, Summary: summary, At: nowStamp()}
			x.note(fmt.Sprintf("ci %s: %s", state, summary))
			if err := saveLane(x); err != nil {
				return err
			}
			ev := "ci.done"
			if state == "error" {
				ev = "ci.failed"
			}
			return appendEvent(ev, map[string]any{"lane": name, "state": state, "summary": summary, "file": file})
		})
	}
	rc := loadConfig().Checks[l.Repo]
	clone, err := repoPath(l.Repo)
	if err != nil {
		return finish("error", err.Error(), "")
	}
	if err := runSetupSteps(l, rc, clone); err != nil {
		return finish("error", "pod setup failed: "+err.Error(), "")
	}
	report, err := runCIAgent(l.Pod, l.Repo, ciKickoff(l, rc, clone, head), nil, nil, "ci-lane-"+name)
	if err != nil {
		return finish("error", err.Error(), "")
	}
	file := findingsPath(name, stamp()+"-ci.md")
	if err := atomicWrite(file, []byte(report+"\n")); err != nil {
		return finish("error", err.Error(), "")
	}
	state, summary := parseCIResult(report)
	if now, err := runGit(l.Pod, "rev-parse", "HEAD"); err == nil && now != head {
		summary += " (HEAD moved during the run; rerun before shipping)"
		if state == "pass" {
			state = "fail"
		}
	}
	return finish(state, summary, file)
}

// runSetupSteps runs the approved setup steps in the pod, stopping at the first failure.
func runSetupSteps(l *Lane, rc RepoChecks, clone string) error {
	if len(rc.Setup) == 0 {
		return nil
	}
	sh, err := posixShell()
	if err != nil {
		return err
	}
	for _, step := range rc.Setup {
		cmd := exec.Command(sh, "-c", expandCheck(step, clone))
		cmd.Dir = l.Pod
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %s", step, clip(string(out), 200))
		}
	}
	return nil
}

var jsonBlockRe = regexp.MustCompile("(?s)```json\\s*\\n(.*?)```")

// lastJSONBlock returns the last fenced json block in a report.
func lastJSONBlock(report string) string {
	ms := jsonBlockRe.FindAllStringSubmatch(normalizeNewlines(report), -1)
	if len(ms) == 0 {
		return ""
	}
	return strings.TrimSpace(ms[len(ms)-1][1])
}

func ciDiscover(repo string, a Args) error {
	clone, err := repoPath(repo)
	if err != nil {
		return err
	}
	if f := a.Get("report"); f != "" {
		data, err := os.ReadFile(expandPath(f))
		if err != nil {
			return err
		}
		return fileDiscovery(repo, string(data), "")
	}
	_ = clone
	pid, err := startDetached(constructBin(), []string{"ci-job", "discover", repo}, sessionEnv(map[string]string{"CONSTRUCT_HOME": constructHome()}),
		constructHome(), "", logsPath("ci-discover-"+repo+".log"))
	if err != nil {
		return err
	}
	fmt.Printf("Discovering checks for %s in the background (log: logs/ci-discover-%s.log)\n", repo, repo)
	if a.Bool("wait") {
		for pidAlive(pid) {
			time.Sleep(time.Second)
		}
		ps, _ := listRecords[Proposal]("proposals")
		for i := len(ps) - 1; i >= 0; i-- {
			if ps[i].Key == "checks."+repo && ps[i].State == "pending" {
				fmt.Printf("Proposed %s: %s\n", ps[i].ID, describeProposal(&ps[i]))
				break
			}
		}
	}
	return nil
}

func ciJobDiscover(repo, _ string) error {
	clone, err := repoPath(repo)
	if err != nil {
		return appendEvent("ci.failed", map[string]any{"repo": repo, "summary": err.Error()})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Discover the checks for repo %s (primary clone: %s, default branch origin/%s).\n", repo, slashPath(clone), defaultBranch(clone))
	if rc, ok := loadConfig().Checks[repo]; ok {
		cur, _ := json.Marshal(rc)
		fmt.Fprintf(&b, "Currently approved checks (improve on these): %s\n", cur)
	}
	b.WriteString("Finish with one ```json block as described in your instructions.")
	var dirs []string
	repos, _ := loadRepos()
	for _, r := range repos {
		if r.Name != repo {
			dirs = append(dirs, r.Path)
		}
	}
	if k := cfgKnowledge(); k != "" {
		dirs = append(dirs, k)
	}
	report, err := runCIAgent(clone, repo, b.String(), []string{"Bash(make -n:*)"}, dirs, "ci-discover-"+repo)
	if err != nil {
		return appendEvent("ci.failed", map[string]any{"repo": repo, "summary": err.Error()})
	}
	file := findingsPath("ci-"+repo, stamp()+"-discover.md")
	if err := atomicWrite(file, []byte(report+"\n")); err != nil {
		return err
	}
	return fileDiscovery(repo, report, file)
}

// fileDiscovery turns a discovery report's last json block into a checks.<repo> proposal.
func fileDiscovery(repo, report, file string) error {
	if file == "" {
		file = findingsPath("ci-"+repo, stamp()+"-discover.md")
		if err := atomicWrite(file, []byte(report)); err != nil {
			return err
		}
	}
	block := lastJSONBlock(report)
	if block == "" {
		_ = appendEvent("ci.failed", map[string]any{"repo": repo, "summary": "no json block in the discovery report", "file": file})
		return fmt.Errorf("the discovery report has no ```json block (%s)", file)
	}
	if err := validateSetting("checks."+repo, block, nil); err != nil {
		_ = appendEvent("ci.failed", map[string]any{"repo": repo, "summary": err.Error(), "file": file})
		return fmt.Errorf("discovered checks are invalid: %w (%s)", err, file)
	}
	p := &Proposal{Kind: "setting", Key: "checks." + repo, Value: block, Before: currentSetting("checks." + repo),
		By: "ci", Why: "ci discovery; report: " + filepath.ToSlash(file)}
	if err := createProposal(p, nil); err != nil {
		return err
	}
	rc, _ := parseRepoChecks(block)
	fmt.Printf("Proposed %s: checks for %s: %s. Approve with construct approve %s\n", p.ID, repo, checksSummary(rc), p.ID)
	return appendEvent("ci.discovered", map[string]any{"repo": repo, "proposal": p.ID, "file": file})
}

// ciShipProblem is the ship gate; "" means CI doesn't block.
func ciShipProblem(l *Lane) string {
	if _, ok := loadConfig().Checks[l.Repo]; !ok {
		return ""
	}
	if l.CI == nil {
		return "CI never ran (construct ci " + l.Name + ")"
	}
	if l.CI.State == "running" {
		return "CI is still running"
	}
	if head, err := runGit(l.Pod, "rev-parse", "HEAD"); err == nil && head != l.CI.Head {
		return "CI ran at a different HEAD; rerun construct ci " + l.Name
	}
	if l.CI.State != "pass" {
		return "CI " + l.CI.State + ": " + l.CI.Summary
	}
	return ""
}
