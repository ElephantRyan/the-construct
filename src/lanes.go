package main

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

func init() {
	register("lane new", "lane new <lane> --repo r [--ticket K] [--goal \"…\"] [--area g]… [--branch b] [--model m]   O/H", cmdLaneNew)
	register("lane close", "lane close <lane> [--abandon]   O/H", cmdLaneClose)
	register("lane model", "lane model <lane> <model>|--clear   O/H", cmdLaneModel)
}

var laneNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// validModel rejects empty values, whitespace and bare integers (a menu pick typed in the wrong place).
func validModel(m string) error {
	if strings.TrimSpace(m) == "" || strings.ContainsAny(m, " \t\r\n") {
		return fmt.Errorf("invalid model %q", m)
	}
	if _, err := strconv.Atoi(m); err == nil {
		return fmt.Errorf("invalid model %q: a bare number looks like a menu pick, not a model name", m)
	}
	return nil
}

func cmdLaneNew(a Args) error {
	if err := refuseInWorker("lane new"); err != nil {
		return err
	}
	name, repo := a.Arg(0), a.Get("repo")
	if !laneNameRe.MatchString(name) {
		return errors.New("usage: lane new <lane> --repo r (lane names use letters, digits, . _ -)")
	}
	if repo == "" {
		return errors.New("lane new needs --repo")
	}
	if m := a.Get("model"); a.Has("model") {
		if err := validModel(m); err != nil {
			return err
		}
	}
	clone, err := repoPath(repo)
	if err != nil {
		return err
	}
	branch := a.Get("branch")
	if branch == "" {
		branch = laneBranch(name, a.Get("ticket"))
	}
	var slot string
	err = withLock(func() error {
		if _, err := loadLane(name); err == nil {
			return fmt.Errorf("lane %q already exists", name)
		}
		lanes, err := loadLanes()
		if err != nil {
			return err
		}
		slot = freeSlot(lanes)
		if slot == "" {
			return fmt.Errorf("all %d pods are busy (construct sweep shows them; fields init --count N adds slots)", len(slots()))
		}
		now := nowStamp()
		return saveLane(&Lane{Name: name, Repo: repo, Branch: branch, Pod: slot, PodState: "leased", State: "provisioning",
			Areas: a.CSV("area"), Goal: a.Get("goal"), Ticket: a.Get("ticket"), Model: a.Get("model"), Created: now})
	})
	if err != nil {
		return err
	}
	if err := leasePod(clone, slot, branch); err != nil {
		_ = withLock(func() error { return deleteRecord("lanes", name) })
		_ = recreateSlot(slot)
		return fmt.Errorf("leasing %s failed: %w", slot, err)
	}
	var routed []string
	err = withLock(func() error {
		l, err := loadLane(name)
		if err != nil {
			return err
		}
		l.State = "active"
		l.note("lane created in " + slot)
		if err := saveLane(l); err != nil {
			return err
		}
		ds, err := listRecords[Decision]("decisions")
		if err != nil {
			return err
		}
		for _, d := range ds {
			if d.Scope != "cross" || d.State != "active" {
				continue
			}
			if added := route(&d, []Lane{*l}, nil, nil); len(added) > 0 {
				routed = append(routed, d.ID)
				if err := writeRecord("decisions", d.ID, d); err != nil {
					return err
				}
			}
		}
		return appendEvent("lane.new", map[string]any{"lane": name, "repo": repo, "branch": branch, "pod": slot})
	})
	if err != nil {
		return err
	}
	fmt.Printf("Lane %s: %s on %s in %s\n", name, repo, branch, slot)
	if len(routed) > 0 {
		fmt.Printf("Standing decisions delivered: %s\n", strings.Join(routed, ", "))
	}
	fmt.Printf("Start the worker with: construct lane start %s\n", name)
	return nil
}

func cmdLaneModel(a Args) error {
	if err := refuseInWorker("lane model"); err != nil {
		return err
	}
	name, m := a.Arg(0), a.Arg(1)
	if !a.Bool("clear") {
		if err := validModel(m); err != nil {
			return err
		}
	}
	return withLock(func() error {
		if err := mutateLane(name, func(l *Lane) error {
			l.Model = m
			if a.Bool("clear") {
				l.Model = ""
			}
			return nil
		}); err != nil {
			return err
		}
		fmt.Printf("%s model: %s (takes effect at the next lane start)\n", name, firstNonEmpty(m, "default"))
		return appendEvent("lane.model", map[string]any{"lane": name, "model": m})
	})
}

// stopWorker stops a lane's worker process tree or bg session.
func stopWorker(l *Lane) {
	if l.Mode == "bg" && l.Session != "" {
		_ = exec.Command("claude", "stop", l.Session).Run()
	}
	if l.PID > 0 && pidAlive(l.PID) {
		_ = stopTree(l.PID)
	}
}

func cmdLaneClose(a Args) error {
	if err := refuseInWorker("lane close"); err != nil {
		return err
	}
	name := a.Arg(0)
	abandon := a.Bool("abandon")
	l, err := loadLane(name)
	if err != nil {
		return err
	}
	if !l.inFlight() {
		return fmt.Errorf("%s is already %s", name, l.State)
	}
	if !abandon {
		un, err := unackedFor(name)
		if err != nil {
			return err
		}
		if len(un) > 0 {
			return fmt.Errorf("refused: %s has unacknowledged decisions %s (close with --abandon to drop the lane anyway)", name, strings.Join(un, ", "))
		}
	}
	stopWorker(l)
	podState, problems := l.PodState, l.Problems
	if l.PodState == "leased" {
		podState, problems = releasePod(l)
	}
	state := "done"
	if abandon {
		state = "abandoned"
	}
	err = withLock(func() error {
		if err := mutateLane(name, func(x *Lane) error {
			x.State, x.PodState, x.Problems, x.PID = state, podState, problems, 0
			x.note("closed: " + state)
			return nil
		}); err != nil {
			return err
		}
		return appendEvent("lane.close", map[string]any{"lane": name, "state": state, "pod_state": podState})
	})
	if err != nil {
		return err
	}
	if podState == "exile" {
		fmt.Printf("Closed %s (%s). Pod EXILED, left in place: %s (%s). Fix it by hand, or construct reclaim %s --yes to destroy it.\n", name, state, l.Pod, problems, name)
		return nil
	}
	fmt.Printf("Closed %s (%s); pod released\n", name, state)
	return nil
}
