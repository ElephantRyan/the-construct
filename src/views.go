package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func init() {
	register("status", "status [--all] [--json]   any", cmdStatus)
	register("lane ls", "lane ls   any (alias of status)", cmdStatus)
	register("show", "show <lane>   any", cmdShow)
	register("ledger", "ledger   any", cmdLedger)
	register("log", "log   any (last 30 events)", cmdLog)
}

func workerState(l *Lane) string {
	switch {
	case l.Mode == "bg" && l.Session != "" && l.inFlight():
		return "bg"
	case l.PID > 0 && pidAlive(l.PID):
		return "running"
	case l.PID > 0:
		return "DEAD"
	}
	return "-"
}

func ageSince(stamp string) string {
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return ""
	}
	return humanAge(time.Since(t))
}

func latestFor(l *Lane) string {
	if l.PR != "" {
		return l.PR
	}
	if len(l.Log) == 0 {
		return ""
	}
	last := l.Log[len(l.Log)-1]
	return clip(last.Text, 60) + " (" + ageSince(last.At) + ")"
}

func cmdStatus(a Args) error {
	lanes, err := loadLanes()
	if err != nil {
		return err
	}
	qs, _ := listRecords[Question]("questions")
	ds, _ := listRecords[Decision]("decisions")
	if a.Bool("json") {
		b, _ := json.MarshalIndent(map[string]any{"lanes": lanes, "questions": qs, "decisions": ds}, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Printf("%-22s %-12s %-8s %-12s %-6s %s\n", "LANE", "STATE", "WORKER", "TICKET", "UNACK", "LATEST")
	shown := 0
	for i := range lanes {
		l := &lanes[i]
		if !a.Bool("all") && !l.inFlight() && l.PodState != "exile" {
			continue
		}
		shown++
		state := l.State
		if l.PodState == "exile" {
			state += "/EXILE"
		}
		ticket := firstNonEmpty(l.Ticket, "-")
		if l.isReview() {
			ticket = prNumber(l.PR)
		}
		un, _ := unackedFor(l.Name)
		fmt.Printf("%-22s %-12s %-8s %-12s %-6d %s\n", clip(l.Name, 22), state, workerState(l), clip(ticket, 12), len(un), latestFor(l))
		if workerState(l) == "running" {
			if act, age := latestActivity(l.Name); act != "" {
				fmt.Printf("    ↳ %s (%s)\n", act, age)
			}
		}
	}
	if shown == 0 {
		fmt.Println("(no lanes in flight)")
	}
	var open []string
	for _, q := range qs {
		if q.State == "open" {
			open = append(open, fmt.Sprintf("  %s [%s] %s", q.ID, q.Lane, clip(q.Text, 100)))
			for _, o := range q.Options {
				open = append(open, "      - "+clip(o, 90))
			}
		}
	}
	section("OPEN QUESTIONS", open)
	var rework, awaiting []string
	for _, d := range ds {
		for _, dl := range d.Deliveries {
			if dl.Impact == "rework" {
				rework = append(rework, fmt.Sprintf("  %s → %s: %s", d.ID, dl.Lane, clip(dl.Note, 100)))
			}
		}
		if d.Scope == "cross" && !d.Approved && d.State == "active" {
			awaiting = append(awaiting, fmt.Sprintf("  %s %s (by %s, citing %s) — construct approve %s", d.ID, clip(d.Title, 80), d.By, d.Citation, d.ID))
		}
	}
	section("REWORK CAUSED BY DECISIONS", rework)
	section("OPERATOR DECISIONS AWAITING", awaiting)
	ps, _ := listRecords[Proposal]("proposals")
	var props []string
	for _, p := range ps {
		if p.State == "pending" {
			props = append(props, fmt.Sprintf("  %s %s", p.ID, describeProposal(&p)))
		}
	}
	section("PROPOSALS AWAITING", props)
	if gs, _ := policyGaps(); len(gs) > 0 {
		fmt.Printf("\n%d policy gap(s) (construct gaps)\n", len(gs))
	}
	return nil
}

func section(title string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Printf("\n%s\n%s\n", title, strings.Join(lines, "\n"))
}

func cmdShow(a Args) error {
	l, err := loadLane(a.Arg(0))
	if err != nil {
		return err
	}
	m, _ := resolveModel("worker", l.Model)
	fmt.Printf("%s  [%s]  repo %s  branch %s\n", l.Name, l.State, l.Repo, firstNonEmpty(l.Branch, "-"))
	fmt.Printf("pod: %s (%s)\n", firstNonEmpty(l.Pod, "-"), firstNonEmpty(l.PodState, "-"))
	for _, kv := range [][2]string{{"ticket", l.Ticket}, {"goal", l.Goal}, {"areas", strings.Join(l.Areas, ", ")}, {"PR", l.PR}, {"problems", l.Problems}, {"worker model", firstNonEmpty(m, "default")}} {
		if kv[1] != "" {
			fmt.Printf("%s: %s\n", kv[0], kv[1])
		}
	}
	if l.CI != nil {
		fmt.Printf("CI: %s — %s\n", l.CI.State, l.CI.Summary)
	}
	fmt.Println("\nProgress:")
	for _, e := range l.Log {
		fmt.Printf("  %s  %s\n", e.At, e.Text)
	}
	qs, _ := listRecords[Question]("questions")
	var ql []string
	for _, q := range qs {
		if q.Lane != l.Name {
			continue
		}
		line := fmt.Sprintf("  %s [%s] %s", q.ID, q.State, q.Text)
		for _, o := range q.Options {
			line += "\n      - " + o
		}
		if q.State == "answered" {
			seen := "not yet delivered"
			if q.SeenAt != "" {
				seen = "delivered"
			}
			line += fmt.Sprintf("\n      → %s (by %s; %s)", q.Answer, displayBy(q.AnsweredBy, q.Relayed != ""), seen)
		}
		ql = append(ql, line)
	}
	section("Questions:", ql)
	ds, _ := listRecords[Decision]("decisions")
	var dl []string
	for _, d := range ds {
		if d.Scope == "lane" && d.FromLane == l.Name {
			dl = append(dl, fmt.Sprintf("  %s (lane-local) %s", d.ID, d.Title))
			continue
		}
		if x := d.delivery(l.Name); x != nil {
			status := "pending"
			switch {
			case x.AckedAt != "":
				status = "acked:" + x.Impact
				if x.Note != "" {
					status += " — " + x.Note
				}
			case x.InjectedAt != "":
				status = "delivered NOT acked"
			}
			dl = append(dl, fmt.Sprintf("  %s %s [%s]", d.ID, d.Title, status))
		}
	}
	section("Decisions:", dl)
	ms, _ := listRecords[Message]("messages")
	var ml []string
	for _, m := range ms {
		if m.Lane == l.Name {
			st := "queued"
			if m.InjectedAt != "" {
				st = "delivered"
			}
			first, _, _ := strings.Cut(m.Text, "\n")
			ml = append(ml, fmt.Sprintf("  %s from %s [%s] %s", m.ID, m.From, st, clip(first, 80)))
		}
	}
	section("Messages:", ml)
	return nil
}

func cmdLedger(a Args) error {
	ds, err := listRecords[Decision]("decisions")
	if err != nil {
		return err
	}
	any := false
	for _, d := range ds {
		if d.Scope != "cross" {
			continue
		}
		any = true
		approval := "approved"
		if !d.Approved {
			approval = "AWAITING approval"
		}
		fmt.Printf("%s  %s  [%s, %s]  by %s", d.ID, d.Title, d.State, approval, displayBy(d.By, d.Relayed != ""))
		if d.Citation != "" {
			fmt.Printf(", citing %s", d.Citation)
		}
		fmt.Println()
		if len(d.Affects) > 0 {
			fmt.Printf("    affects: %s\n", strings.Join(d.Affects, ", "))
		}
		for _, x := range d.Deliveries {
			st := "pending"
			switch {
			case x.AckedAt != "":
				st = "acked " + x.Impact
			case x.InjectedAt != "":
				st = "delivered"
			}
			fmt.Printf("    → %-20s %-14s %s\n", x.Lane, st, x.Reason)
		}
	}
	if !any {
		fmt.Println("No cross-lane decisions yet.")
	}
	return nil
}

func cmdLog(a Args) error {
	evs, err := readEvents()
	if err != nil {
		return err
	}
	if len(evs) > 30 {
		evs = evs[len(evs)-30:]
	}
	for _, e := range evs {
		fmt.Println(e.Raw)
	}
	return nil
}
