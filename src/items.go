package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

func init() {
	register("lane state", "lane state <active|blocked|in-review>   W (lane from env)", cmdLaneState)
	register("lane area", "lane area <lane> [--add g]… [--rm g]…   any", cmdLaneArea)
	register("ask", `ask "…" [--researched "…"] [--option "…"]…   W`, cmdAsk)
	register("answer", `answer <q-N> "…" [--by who] [--cite X] [--relayed "words"]   O/H`, cmdAnswer)
	register("decide", `decide "title" [--body] [--affects g]… [--to lane]… [--by --cite] [--relayed] [--local] [--from lane]   W: lane-local; O/H: cross`, cmdDecide)
	register("approve", `approve <d-N|p-N> [--relayed "words"]   H, or O with --relayed`, cmdApprove)
	register("retire", "retire <d-N>   O/H", cmdRetire)
	register("ack", `ack <d-N> --impact none|rework [--note "…"]   W`, cmdAck)
	register("note", `note "…"   W`, cmdNote)
	register("tell", `tell <lane> "…" [--file f] [--from x]   O/H`, cmdTell)
}

func loadLane(name string) (*Lane, error) {
	var l Lane
	if err := readRecord("lanes", name, &l); err != nil {
		if errors.Is(err, errNotFound) {
			return nil, fmt.Errorf("no lane %q", name)
		}
		return nil, err
	}
	return &l, nil
}

func saveLane(l *Lane) error {
	l.Updated = nowStamp()
	return writeRecord("lanes", l.Name, l)
}

func loadLanes() ([]Lane, error) { return listRecords[Lane]("lanes") }

// mutateLane loads, changes and saves a lane under the lock.
func mutateLane(name string, fn func(*Lane) error) error {
	return withLock(func() error {
		l, err := loadLane(name)
		if err != nil {
			return err
		}
		if err := fn(l); err != nil {
			return err
		}
		return saveLane(l)
	})
}

// unackedFor lists approved decisions delivered to a lane and not yet acked.
func unackedFor(lane string) ([]string, error) {
	ds, err := listRecords[Decision]("decisions")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range ds {
		if dl := d.delivery(lane); dl != nil && dl.AckedAt == "" && d.Approved {
			out = append(out, d.ID)
		}
	}
	return out, nil
}

func openQuestionsFor(lane string) ([]Question, error) {
	qs, err := listRecords[Question]("questions")
	if err != nil {
		return nil, err
	}
	var out []Question
	for _, q := range qs {
		if q.Lane == lane && q.State == "open" {
			out = append(out, q)
		}
	}
	return out, nil
}

func cmdLaneState(a Args) error {
	lane, err := requireWorker("lane state")
	if err != nil {
		return err
	}
	state := a.Arg(0)
	switch state {
	case "active", "blocked", "in-review":
	default:
		return errors.New("lane state must be active, blocked or in-review")
	}
	return withLock(func() error {
		if state == "in-review" {
			un, err := unackedFor(lane)
			if err != nil {
				return err
			}
			if len(un) > 0 {
				return fmt.Errorf("refused: unacknowledged decisions %s; run construct ack <id> --impact none|rework for each first", strings.Join(un, ", "))
			}
		}
		if err := mutateLane(lane, func(l *Lane) error {
			l.State = state
			l.note("state → " + state)
			return nil
		}); err != nil {
			return err
		}
		fmt.Printf("%s is %s\n", lane, state)
		return appendEvent("lane.state", map[string]any{"lane": lane, "state": state})
	})
}

func cmdLaneArea(a Args) error {
	name := a.Arg(0)
	if name == "" {
		return errors.New("usage: lane area <lane> [--add g] [--rm g]")
	}
	return mutateLane(name, func(l *Lane) error {
		for _, g := range a.CSV("rm") {
			var keep []string
			for _, x := range l.Areas {
				if x != g {
					keep = append(keep, x)
				}
			}
			l.Areas = keep
		}
		for _, g := range a.CSV("add") {
			dup := false
			for _, x := range l.Areas {
				dup = dup || x == g
			}
			if !dup {
				l.Areas = append(l.Areas, g)
			}
		}
		fmt.Printf("%s areas: %s\n", l.Name, strings.Join(l.Areas, ", "))
		return nil
	})
}

func cmdAsk(a Args) error {
	lane, err := requireWorker("ask")
	if err != nil {
		return err
	}
	text := strings.TrimSpace(a.Arg(0))
	if text == "" {
		return errors.New(`usage: ask "question" [--researched "what you found"] [--option "…"]`)
	}
	var id string
	err = withLock(func() error {
		if _, err := loadLane(lane); err != nil {
			return err
		}
		id, err = nextID("q")
		if err != nil {
			return err
		}
		q := Question{ID: id, Lane: lane, Text: text, Researched: a.Get("researched"), Options: a.All("option"), State: "open", AskedAt: nowStamp()}
		if err := writeRecord("questions", id, q); err != nil {
			return err
		}
		if err := mutateLane(lane, func(l *Lane) error {
			l.State = "blocked"
			l.note("asked " + id)
			return nil
		}); err != nil {
			return err
		}
		return appendEvent("question.ask", map[string]any{"id": id, "lane": lane})
	})
	if err != nil {
		return err
	}
	fmt.Printf("Asked %s. Stop now and end your turn; the answer will be injected when it arrives.\n", id)
	return nil
}

func cmdAnswer(a Args) error {
	if err := refuseInWorker("answer"); err != nil {
		return err
	}
	id, text := a.Arg(0), strings.TrimSpace(a.Arg(1))
	if id == "" || text == "" {
		return errors.New(`usage: answer <q-N> "answer" [--by who] [--cite X] [--relayed "words"]`)
	}
	var pre Question
	if err := readRecord("questions", id, &pre); err != nil {
		return fmt.Errorf("no question %s", id)
	}
	repo := ""
	if l, err := loadLane(pre.Lane); err == nil {
		repo = l.Repo
	}
	author, err := resolveAuthor(isOperator(), a.Get("by"), a.Get("cite"), a.Get("relayed"), a.Has("relayed"), repo)
	if err != nil {
		return err
	}
	return withLock(func() error {
		var q Question
		if err := readRecord("questions", id, &q); err != nil {
			return fmt.Errorf("no question %s", id)
		}
		if q.State != "open" {
			return fmt.Errorf("%s is already answered", id)
		}
		q.State, q.Answer, q.AnsweredBy, q.AnsweredAt = "answered", text, author, nowStamp()
		q.Relayed, q.Citation = a.Get("relayed"), a.Get("cite")
		if err := writeRecord("questions", id, q); err != nil {
			return err
		}
		open, err := openQuestionsFor(q.Lane)
		if err != nil {
			return err
		}
		if err := mutateLane(q.Lane, func(l *Lane) error {
			l.note("answered " + id)
			if len(open) == 0 && l.State == "blocked" {
				l.State = "active"
			}
			return nil
		}); err != nil {
			return err
		}
		fmt.Printf("Answered %s for %s (by %s)\n", id, q.Lane, displayBy(author, q.Relayed != ""))
		return appendEvent("question.answer", map[string]any{"id": id, "lane": q.Lane, "by": author})
	})
}

func cmdDecide(a Args) error {
	title := strings.TrimSpace(a.Arg(0))
	if title == "" {
		return errors.New(`usage: decide "title" [--body "…"] [--affects glob]… [--to lane]…`)
	}
	d := Decision{Title: title, Body: a.Get("body"), Affects: a.CSV("affects"), State: "active", CreatedAt: nowStamp(), Citation: a.Get("cite"), Relayed: a.Get("relayed")}
	explicit := a.CSV("to")
	if lane := workerLane(); lane != "" || a.Bool("local") {
		d.Scope, d.Approved = "lane", true
		if lane != "" {
			d.FromLane, d.By = lane, "worker:"+lane
			if a.Has("relayed") {
				return errors.New("--relayed is only for Operator recording the human's words")
			}
		} else {
			d.FromLane = a.Get("from")
			if d.FromLane == "" {
				return errors.New("--local needs --from <lane>")
			}
			repo := ""
			if l, err := loadLane(d.FromLane); err == nil {
				repo = l.Repo
			}
			author, err := resolveAuthor(isOperator(), a.Get("by"), a.Get("cite"), a.Get("relayed"), a.Has("relayed"), repo)
			if err != nil {
				return err
			}
			d.By = author
		}
	} else {
		author, err := resolveAuthor(isOperator(), a.Get("by"), a.Get("cite"), a.Get("relayed"), a.Has("relayed"), "")
		if err != nil {
			return err
		}
		d.Scope, d.By, d.Approved, d.FromLane = "cross", author, author == "human", a.Get("from")
	}
	// changed files are read unlocked; git is slow work
	changed := map[string][]string{}
	if d.Scope == "cross" {
		lanes, err := loadLanes()
		if err != nil {
			return err
		}
		for _, l := range lanes {
			if l.inFlight() && l.PodState == "leased" {
				clone, _ := repoPath(l.Repo)
				changed[l.Name] = changedFiles(l.Pod, clone)
			}
		}
	}
	var routed []string
	err := withLock(func() error {
		id, err := nextID("d")
		if err != nil {
			return err
		}
		d.ID = id
		if d.Scope == "cross" {
			lanes, err := loadLanes()
			if err != nil {
				return err
			}
			routed = route(&d, lanes, explicit, changed)
		}
		if err := writeRecord("decisions", id, d); err != nil {
			return err
		}
		return appendEvent("decision.new", map[string]any{"id": id, "scope": d.Scope, "by": d.By, "routed": routed})
	})
	if err != nil {
		return err
	}
	if d.Scope == "lane" {
		fmt.Printf("Recorded %s (lane-local). If this affects another lane, ask instead.\n", d.ID)
		return nil
	}
	status := "approved"
	if !d.Approved {
		status = "awaiting the human's approval (construct approve " + d.ID + ")"
	}
	fmt.Printf("Recorded %s (cross-lane, %s). Routed to: %s\n", d.ID, status, orNone(routed))
	return nil
}

func orNone(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}

func cmdApprove(a Args) error {
	id := a.Arg(0)
	relayed, err := requireHumanOrRelayed("approve", a)
	if err != nil {
		return err
	}
	if strings.HasPrefix(id, "p-") {
		return decideProposal(id, true, relayed)
	}
	if !strings.HasPrefix(id, "d-") {
		return errors.New("usage: approve <d-N|p-N>")
	}
	return withLock(func() error {
		var d Decision
		if err := readRecord("decisions", id, &d); err != nil {
			return fmt.Errorf("no decision %s", id)
		}
		if d.Approved {
			return fmt.Errorf("%s is already approved", id)
		}
		d.Approved = true
		if relayed != "" {
			d.Relayed = relayed
		}
		if err := writeRecord("decisions", id, d); err != nil {
			return err
		}
		fmt.Printf("Approved %s\n", id)
		return appendEvent("decision.approve", map[string]any{"id": id, "by": "human", "relayed": relayed != ""})
	})
}

func cmdRetire(a Args) error {
	if err := refuseInWorker("retire"); err != nil {
		return err
	}
	id := a.Arg(0)
	return withLock(func() error {
		var d Decision
		if err := readRecord("decisions", id, &d); err != nil {
			return fmt.Errorf("no decision %s", id)
		}
		d.State = "retired"
		if err := writeRecord("decisions", id, d); err != nil {
			return err
		}
		fmt.Printf("Retired %s; lanes created from now on won't receive it\n", id)
		return appendEvent("decision.retire", map[string]any{"id": id})
	})
}

func cmdAck(a Args) error {
	lane, err := requireWorker("ack")
	if err != nil {
		return err
	}
	id, impact, note := a.Arg(0), a.Get("impact"), strings.TrimSpace(a.Get("note"))
	if impact != "none" && impact != "rework" {
		return errors.New("ack needs --impact none or --impact rework")
	}
	if impact == "rework" && note == "" {
		return errors.New(`--impact rework needs --note "what you will change"`)
	}
	return withLock(func() error {
		var d Decision
		if err := readRecord("decisions", id, &d); err != nil {
			return fmt.Errorf("no decision %s", id)
		}
		dl := d.delivery(lane)
		if dl == nil {
			return fmt.Errorf("%s wasn't delivered to %s", id, lane)
		}
		if dl.AckedAt != "" {
			return fmt.Errorf("%s is already acked", id)
		}
		now := nowStamp()
		if dl.InjectedAt == "" {
			dl.InjectedAt = now
		}
		dl.AckedAt, dl.Impact, dl.Note = now, impact, note
		if err := writeRecord("decisions", id, d); err != nil {
			return err
		}
		if err := mutateLane(lane, func(l *Lane) error {
			l.note(strings.TrimSpace(fmt.Sprintf("acked %s: %s %s", id, impact, note)))
			return nil
		}); err != nil {
			return err
		}
		fmt.Printf("Acked %s (%s)\n", id, impact)
		return appendEvent("decision.ack", map[string]any{"id": id, "lane": lane, "impact": impact})
	})
}

func cmdNote(a Args) error {
	lane, err := requireWorker("note")
	if err != nil {
		return err
	}
	text := strings.TrimSpace(a.Arg(0))
	if text == "" {
		return errors.New(`usage: note "progress"`)
	}
	return mutateLane(lane, func(l *Lane) error {
		l.note(text)
		return nil
	})
}

func cmdTell(a Args) error {
	if err := refuseInWorker("tell"); err != nil {
		return err
	}
	lane, text := a.Arg(0), strings.TrimSpace(a.Arg(1))
	if f := a.Get("file"); f != "" {
		data, err := os.ReadFile(expandPath(f))
		if err != nil {
			return err
		}
		text = strings.TrimSpace(text + "\n\n" + normalizeNewlines(string(data)))
	}
	if lane == "" || text == "" {
		return errors.New(`usage: tell <lane> "text" [--file f] [--from x]`)
	}
	from := a.Get("from")
	if from == "" {
		from = "operator"
	}
	return withLock(func() error {
		if _, err := loadLane(lane); err != nil {
			return err
		}
		id, err := nextID("m")
		if err != nil {
			return err
		}
		if err := writeRecord("messages", id, Message{ID: id, Lane: lane, From: from, Text: text, CreatedAt: nowStamp()}); err != nil {
			return err
		}
		fmt.Printf("Queued %s for %s\n", id, lane)
		return appendEvent("message.new", map[string]any{"id": id, "lane": lane, "from": from})
	})
}
