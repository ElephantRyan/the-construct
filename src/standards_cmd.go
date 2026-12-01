package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

func init() {
	register("standards", "standards | standards set OS-n <may-rule|propose|escalate>   list: any; set: H", cmdStandards)
	register("gaps", `gaps | gaps add "…" [--lane l]   list: any; add: O/H`, cmdGaps)
	register("promote", "promote <q|d|g-N> --title \"…\" --rule \"…\" [--why] [--authority] [--repo r] | promote <id> --skip | promote --title --rule   H", cmdPromote)
}

func readStandardsText() string {
	data, err := os.ReadFile(standardsPath())
	if err != nil {
		return renderTemplate(defaultTemplate("standards.md"), map[string]string{"user": cfgUser()})
	}
	return normalizeNewlines(string(data))
}

func cmdStandards(a Args) error {
	if a.Arg(0) == "set" {
		if err := requireHuman("standards set"); err != nil {
			return err
		}
		id, auth := strings.ToUpper(a.Arg(1)), a.Arg(2)
		if !validAuthorities[auth] {
			return errors.New("authority must be may-rule, propose or escalate")
		}
		return withLock(func() error {
			text, err := setStandardAuthority(readStandardsText(), id, auth)
			if err != nil {
				return err
			}
			if err := atomicWrite(standardsPath(), []byte(text)); err != nil {
				return err
			}
			fmt.Printf("%s authority: %s\n", id, auth)
			return appendEvent("standard.set", map[string]any{"id": id, "authority": auth})
		})
	}
	ss := loadStandards()
	if len(ss) == 0 {
		fmt.Println("No standards yet (operator/standards.md is missing or empty).")
	}
	section := ""
	for _, s := range ss {
		if s.Section != section {
			section = s.Section
			fmt.Printf("%s standards:\n", section)
		}
		fmt.Printf("  %-6s %-9s %s%s\n", s.ID, s.Authority, s.Title, inRepo(s.Repo))
	}
	return nil
}

type gapItem struct{ ID, Lane, Text, Kind string }

// policyGaps lists escalations that no standard covered and that haven't been promoted or skipped.
func policyGaps() ([]gapItem, error) {
	var out []gapItem
	qs, err := listRecords[Question]("questions")
	if err != nil {
		return nil, err
	}
	for _, q := range qs {
		if q.State == "answered" && q.AnsweredBy != "operator" && q.Standard == "" {
			out = append(out, gapItem{q.ID, q.Lane, q.Text + " → " + q.Answer, "question"})
		}
	}
	ds, err := listRecords[Decision]("decisions")
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		if d.Scope == "cross" && d.By == "human" && d.Standard == "" {
			out = append(out, gapItem{d.ID, d.FromLane, d.Title, "decision"})
		}
	}
	gs, err := listRecords[Gap]("gaps")
	if err != nil {
		return nil, err
	}
	for _, g := range gs {
		if g.Standard == "" {
			out = append(out, gapItem{g.ID, g.Lane, g.Text, "gap"})
		}
	}
	return out, nil
}

func cmdGaps(a Args) error {
	if a.Arg(0) == "add" {
		if err := refuseInWorker("gaps add"); err != nil {
			return err
		}
		text := strings.TrimSpace(a.Arg(1))
		if text == "" {
			return errors.New(`usage: gaps add "what came up" [--lane l]`)
		}
		by := "human"
		if isOperator() {
			by = "operator"
		}
		return withLock(func() error {
			id, err := nextID("g")
			if err != nil {
				return err
			}
			if err := writeRecord("gaps", id, Gap{ID: id, Lane: a.Get("lane"), Text: text, By: by, CreatedAt: nowStamp()}); err != nil {
				return err
			}
			fmt.Printf("Logged %s\n", id)
			return appendEvent("gap.new", map[string]any{"id": id})
		})
	}
	gs, err := policyGaps()
	if err != nil {
		return err
	}
	if len(gs) == 0 {
		fmt.Println("No policy gaps.")
		return nil
	}
	fmt.Printf("%d policy gap(s): escalations no standard covered. Promote one with construct promote <id> --title … --rule …, or --skip.\n", len(gs))
	for _, g := range gs {
		fmt.Printf("  %-6s %-9s %-14s %s\n", g.ID, g.Kind, g.Lane, clip(g.Text, 100))
	}
	return nil
}

// markStandard records which standard (or "skip") a source item led to.
func markStandard(id, value string) error {
	switch {
	case strings.HasPrefix(id, "q-"):
		var q Question
		if err := readRecord("questions", id, &q); err != nil {
			return fmt.Errorf("no question %s", id)
		}
		q.Standard = value
		return writeRecord("questions", id, q)
	case strings.HasPrefix(id, "d-"):
		var d Decision
		if err := readRecord("decisions", id, &d); err != nil {
			return fmt.Errorf("no decision %s", id)
		}
		d.Standard = value
		return writeRecord("decisions", id, d)
	case strings.HasPrefix(id, "g-"):
		var g Gap
		if err := readRecord("gaps", id, &g); err != nil {
			return fmt.Errorf("no gap %s", id)
		}
		g.Standard = value
		return writeRecord("gaps", id, g)
	}
	return fmt.Errorf("%s is not a question, decision or gap", id)
}

func cmdPromote(a Args) error {
	if err := requireHuman("promote"); err != nil {
		return err
	}
	src := a.Arg(0)
	if a.Bool("skip") {
		if src == "" {
			return errors.New("promote --skip needs an id")
		}
		return withLock(func() error {
			if err := markStandard(src, "skip"); err != nil {
				return err
			}
			fmt.Printf("Skipped %s\n", src)
			return appendEvent("standard.skip", map[string]any{"source": src})
		})
	}
	title, rule := strings.TrimSpace(a.Get("title")), strings.TrimSpace(a.Get("rule"))
	if title == "" || rule == "" {
		return errors.New(`promote needs --title "…" and --rule "…"`)
	}
	auth := firstNonEmpty(a.Get("authority"), "propose")
	if !validAuthorities[auth] {
		return errors.New("authority must be may-rule, propose or escalate")
	}
	return withLock(func() error {
		repo := a.Get("repo")
		if repo != "" {
			if _, err := repoPath(repo); err != nil {
				return err
			}
		}
		text, id := appendStandard(readStandardsText(), title, rule, a.Get("why"), auth, repo)
		if src != "" {
			if err := markStandard(src, id); err != nil {
				return err
			}
		}
		if err := atomicWrite(standardsPath(), []byte(text)); err != nil {
			return err
		}
		fmt.Printf("Added %s — %s (%s)\n", id, title, auth)
		return appendEvent("standard.new", map[string]any{"id": id, "source": src, "authority": auth})
	})
}
