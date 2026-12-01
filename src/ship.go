package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func init() {
	register("ship", `ship <lane> [--title "…"] [--body-file f|-] [--skip-ci "why"]   O/H`, cmdShip)
}

// shipProblems gathers every unmet gate so ship can fail with all of them at once.
func shipProblems(l *Lane, a Args) []string {
	var probs []string
	if l.State != "in-review" {
		probs = append(probs, fmt.Sprintf("state is %s, not in-review", l.State))
	}
	if open, _ := openQuestionsFor(l.Name); len(open) > 0 {
		var ids []string
		for _, q := range open {
			ids = append(ids, q.ID)
		}
		probs = append(probs, "open questions: "+strings.Join(ids, ", "))
	}
	if un, _ := unackedFor(l.Name); len(un) > 0 {
		probs = append(probs, "unacknowledged decisions: "+strings.Join(un, ", "))
	}
	if l.PodState != "leased" {
		probs = append(probs, "the pod isn't leased")
		return probs
	}
	if out, err := runGit(l.Pod, "status", "--porcelain"); err != nil || out != "" {
		probs = append(probs, "uncommitted changes in the pod")
	}
	clone, _ := repoPath(l.Repo)
	if n, err := runGit(l.Pod, "rev-list", "--count", "origin/"+defaultBranch(clone)+"..HEAD"); err != nil || n == "0" {
		probs = append(probs, "no commits ahead of origin/"+defaultBranch(clone))
	}
	if !a.Has("skip-ci") {
		if p := ciShipProblem(l); p != "" {
			probs = append(probs, p+` (or --skip-ci "why")`)
		}
	} else if strings.TrimSpace(a.Get("skip-ci")) == "" {
		probs = append(probs, `--skip-ci needs a reason`)
	}
	if l.PR == "" && cfgPRFormat() != "" && a.Get("body-file") == "" {
		probs = append(probs, "a PR format is configured ("+cfgPRFormat()+"); write the body to match and pass --body-file")
	}
	return probs
}

func cmdShip(a Args) error {
	if err := refuseInWorker("ship"); err != nil {
		return err
	}
	l, err := loadLane(a.Arg(0))
	if err != nil {
		return err
	}
	if l.isReview() {
		return fmt.Errorf("%s is a review job; it has nothing to ship", l.Name)
	}
	if probs := shipProblems(l, a); len(probs) > 0 {
		return fmt.Errorf("can't ship %s:\n- %s", l.Name, strings.Join(probs, "\n- "))
	}
	if _, err := runGit(l.Pod, "push", "-u", "origin", l.Branch); err != nil {
		return err
	}
	if l.PR != "" {
		return withLock(func() error {
			if err := mutateLane(l.Name, func(x *Lane) error { x.note("pushed update to " + x.PR); return nil }); err != nil {
				return err
			}
			fmt.Printf("Pushed %s; %s is updated\n", l.Branch, l.PR)
			return appendEvent("lane.shipped", map[string]any{"lane": l.Name, "pr": l.PR, "update": true})
		})
	}
	body := ""
	switch f := a.Get("body-file"); f {
	case "":
		body = "Ticket: " + firstNonEmpty(l.Ticket, l.Name) + "\n\n"
	case "-":
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		body = string(b)
	default:
		b, err := os.ReadFile(expandPath(f))
		if err != nil {
			return err
		}
		body = string(b)
	}
	bodyFile := findingsPath(l.Name + "-pr-body.md")
	if err := atomicWrite(bodyFile, []byte(body)); err != nil {
		return err
	}
	title := a.Get("title")
	if title == "" {
		title = strings.TrimSpace(strings.Trim(l.Ticket+": "+l.Goal, ": "))
		title = firstNonEmpty(title, l.Name)
	}
	cmd := exec.Command("gh", "pr", "create", "--draft", "--title", title, "--body-file", bodyFile, "--head", l.Branch)
	cmd.Dir = l.Pod
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("gh pr create failed: %s", strings.TrimSpace(string(out)))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	url := strings.TrimSpace(lines[len(lines)-1])
	return withLock(func() error {
		if err := mutateLane(l.Name, func(x *Lane) error {
			x.PR = url
			x.note("shipped: " + url)
			if a.Has("skip-ci") {
				x.note("shipped without the CI gate: " + a.Get("skip-ci"))
			}
			return nil
		}); err != nil {
			return err
		}
		fmt.Printf("Shipped %s as a draft PR: %s\n", l.Name, url)
		return appendEvent("lane.shipped", map[string]any{"lane": l.Name, "pr": url})
	})
}
