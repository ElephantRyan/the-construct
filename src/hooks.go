package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

func init() {
	register("hook", "hook <event> [--role operator]   hooks", cmdHook)
}

type HookInput struct {
	SessionID      string          `json:"session_id"`
	Cwd            string          `json:"cwd"`
	HookEventName  string          `json:"hook_event_name"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	StopHookActive bool            `json:"stop_hook_active"`
	Source         string          `json:"source"`
}

var operatorWakeEvents = map[string]bool{
	"question.ask": true, "lane.state": true, "decision.ack": true, "lane.close": true, "lane.stalled": true,
	"review.done": true, "review.failed": true, "ci.done": true, "ci.failed": true, "ci.discovered": true,
}

func cmdHook(a Args) error {
	in, _ := io.ReadAll(os.Stdin)
	code := runHook(a.Arg(0), a.Get("role"), in, os.Stdout, os.Stderr)
	if code != 0 {
		return &exitError{code: code}
	}
	return nil
}

func pollInterval() time.Duration {
	v := os.Getenv("CONSTRUCT_POLL")
	if v == "" {
		return 3 * time.Second
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	if n, err := strconv.ParseFloat(v, 64); err == nil {
		return time.Duration(n * float64(time.Second))
	}
	return 3 * time.Second
}

// hookLane finds the lane from CONSTRUCT_LANE, else from whichever lane's pod contains cwd.
func hookLane(cwd string) string {
	if l := workerLane(); l != "" {
		return l
	}
	if cwd == "" {
		return ""
	}
	c := normPath(cwd, "")
	lanes, _ := loadLanes()
	for _, l := range lanes {
		if l.Pod != "" && l.PodState == "leased" && within(c, normPath(l.Pod, "")) {
			return l.Name
		}
	}
	return ""
}

// runHook is the testable core of `construct hook`; it returns the process exit code.
func runHook(event, role string, raw []byte, stdout, stderr io.Writer) int {
	var in HookInput
	_ = json.Unmarshal(raw, &in)
	if event == "operator-wait" {
		return operatorWait(stderr)
	}
	if event == "pre-tool" {
		return preTool(role, in, stdout)
	}
	lane := hookLane(in.Cwd)
	if lane == "" {
		return 0
	}
	switch event {
	case "session-start", "prompt", "post-tool":
		text, err := claimPending(lane)
		if err != nil {
			fmt.Fprintln(stderr, "construct hook:", err)
			return 0
		}
		names := map[string]string{"session-start": "SessionStart", "prompt": "UserPromptSubmit", "post-tool": "PostToolUse"}
		if event == "session-start" {
			text = strings.TrimSpace(laneBriefing(lane) + "\n\n" + text)
		}
		if text == "" {
			return 0
		}
		writeJSONOut(stdout, map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": names[event], "additionalContext": text}})
	case "stop":
		text, _ := claimPending(lane)
		if text != "" {
			writeJSONOut(stdout, map[string]any{"decision": "block", "reason": text})
			return 0
		}
		un, _ := unackedFor(lane)
		if len(un) > 0 && !in.StopHookActive {
			writeJSONOut(stdout, map[string]any{"decision": "block", "reason": fmt.Sprintf(
				"You have unacknowledged Construct decisions: %s. Run `construct ack <id> --impact none|rework` for each before stopping.", strings.Join(un, ", "))})
		}
	case "wait":
		return laneWait(lane, stderr)
	}
	return 0
}

func writeJSONOut(w io.Writer, v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintln(w, string(b))
}

func laneBriefing(name string) string {
	l, err := loadLane(name)
	if err != nil {
		return ""
	}
	un, _ := unackedFor(name)
	open, _ := openQuestionsFor(name)
	var qs []string
	for _, q := range open {
		qs = append(qs, q.ID)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Construct lane %s\n", l.Name)
	fmt.Fprintf(&b, "Repo: %s  Branch: %s  State: %s\n", l.Repo, l.Branch, l.State)
	if l.Ticket != "" {
		fmt.Fprintf(&b, "Ticket: %s\n", l.Ticket)
	}
	if l.Goal != "" {
		fmt.Fprintf(&b, "Goal: %s\n", l.Goal)
	}
	if len(l.Areas) > 0 {
		fmt.Fprintf(&b, "Areas: %s\n", strings.Join(l.Areas, ", "))
	}
	fmt.Fprintf(&b, "Unacked decisions: %s\n", orNone(un))
	fmt.Fprintf(&b, "Open questions: %s", orNone(qs))
	return b.String()
}

// claimPending renders everything not yet delivered to a lane and marks it delivered.
func claimPending(lane string) (string, error) {
	var items []string
	err := withLock(func() error {
		now := nowStamp()
		qs, err := listRecords[Question]("questions")
		if err != nil {
			return err
		}
		for _, q := range qs {
			if q.Lane != lane || q.State != "answered" || q.SeenAt != "" {
				continue
			}
			who := displayBy(q.AnsweredBy, q.Relayed != "")
			if q.Citation != "" {
				who += ", citing " + q.Citation
			}
			items = append(items, fmt.Sprintf("## Answer to %s (by %s)\nQ: %s\nA: %s", q.ID, who, q.Text, q.Answer))
			q.SeenAt = now
			if err := writeRecord("questions", q.ID, q); err != nil {
				return err
			}
		}
		ds, err := listRecords[Decision]("decisions")
		if err != nil {
			return err
		}
		for _, d := range ds {
			dl := d.delivery(lane)
			if dl == nil || dl.InjectedAt != "" || !d.Approved {
				continue
			}
			var b strings.Builder
			fmt.Fprintf(&b, "## Decision %s: %s\nBy %s. Why you're getting it: %s\n", d.ID, d.Title, displayBy(d.By, d.Relayed != ""), dl.Reason)
			if d.Body != "" {
				b.WriteString(d.Body + "\n")
			}
			affects := "(no declared scope)"
			if len(d.Affects) > 0 {
				affects = strings.Join(d.Affects, ", ")
			}
			fmt.Fprintf(&b, "Affects: %s\n→ Check it against your work, then run: construct ack %s --impact none (or --impact rework --note \"…\")", affects, d.ID)
			items = append(items, b.String())
			dl.InjectedAt = now
			if err := writeRecord("decisions", d.ID, d); err != nil {
				return err
			}
		}
		ms, err := listRecords[Message]("messages")
		if err != nil {
			return err
		}
		for _, m := range ms {
			if m.Lane != lane || m.InjectedAt != "" {
				continue
			}
			items = append(items, fmt.Sprintf("## Message %s from %s\n%s", m.ID, m.From, m.Text))
			m.InjectedAt = now
			if err := writeRecord("messages", m.ID, m); err != nil {
				return err
			}
		}
		if len(items) > 0 {
			return appendEvent("lane.delivered", map[string]any{"lane": lane, "items": len(items)})
		}
		return nil
	})
	if err != nil || len(items) == 0 {
		return "", err
	}
	return "# Construct: new items for lane " + lane + "\n\n" + strings.Join(items, "\n\n"), nil
}

// laneWait is the asyncRewake waiter: exit 2 with pending items wakes the idle session.
func laneWait(lane string, stderr io.Writer) int {
	var gen int64
	err := withLock(func() error {
		return mutateLane(lane, func(l *Lane) error {
			l.WaitGen++
			gen = l.WaitGen
			return nil
		})
	})
	if err != nil {
		return 0
	}
	for {
		time.Sleep(pollInterval())
		l, err := loadLane(lane)
		if err != nil || !l.inFlight() || l.WaitGen != gen {
			return 0
		}
		text, err := claimPending(lane)
		if err == nil && text != "" {
			fmt.Fprintln(stderr, text)
			return 2
		}
	}
}

func operatorWait(stderr io.Writer) int {
	gen := strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.Itoa(os.Getpid())
	if err := withLock(func() error { return atomicWrite(statePath("operator.gen"), []byte(gen)) }); err != nil {
		return 0
	}
	for {
		time.Sleep(pollInterval())
		cur, _ := os.ReadFile(statePath("operator.gen"))
		if strings.TrimSpace(string(cur)) != gen {
			return 0
		}
		reapDeadWorkers()
		lines, err := readNewEvents()
		if err != nil {
			continue
		}
		var wake []string
		for _, e := range parseEvents(strings.Join(lines, "\n")) {
			if operatorWakeEvents[e.Event] {
				wake = append(wake, e.Raw)
			}
		}
		if len(wake) > 0 {
			fmt.Fprintf(stderr, "# Construct events for Operator\n- %s\n\nRun construct status and act per your playbook.\n", strings.Join(wake, "\n- "))
			return 2
		}
	}
}

func cursorPath() string { return statePath("operator.cursor") }

// readNewEvents returns complete event lines past the operator cursor and advances it.
func readNewEvents() ([]string, error) {
	var lines []string
	err := withLock(func() error {
		off := int64(0)
		if b, err := os.ReadFile(cursorPath()); err == nil {
			off, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		}
		f, err := os.Open(statePath("events.jsonl"))
		if err != nil {
			return nil
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if st.Size() < off {
			off = 0
		}
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return err
		}
		r := bufio.NewReader(f)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			off += int64(len(line))
			lines = append(lines, strings.TrimRight(line, "\r\n"))
		}
		return atomicWrite(cursorPath(), []byte(strconv.FormatInt(off, 10)))
	})
	return lines, err
}

// moveCursorToEnd stops Operator being woken by history.
func moveCursorToEnd() error {
	return withLock(func() error {
		size := int64(0)
		if st, err := os.Stat(statePath("events.jsonl")); err == nil {
			size = st.Size()
		}
		return atomicWrite(cursorPath(), []byte(strconv.FormatInt(size, 10)))
	})
}

func reapDeadWorkers() {
	lanes, err := loadLanes()
	if err != nil {
		return
	}
	for _, l := range lanes {
		reapDeadCI(l.Name)
		if !l.inFlight() || l.PID == 0 || pidAlive(l.PID) {
			continue
		}
		why := "resume with construct lane start " + l.Name
		if l.isReview() {
			why = fmt.Sprintf("see logs/%s.log, close with construct lane close %s --abandon, then rerun review-pr <url>", l.Name, l.Name)
		}
		_ = withLock(func() error {
			x, err := loadLane(l.Name)
			if err != nil || x.PID != l.PID {
				return err
			}
			if x.Session == "" {
				x.Session = sessionFromLog(x.Name)
			}
			x.PID = 0
			x.note("worker process exited")
			if err := saveLane(x); err != nil {
				return err
			}
			return appendEvent("lane.stalled", map[string]any{"lane": x.Name, "why": why})
		})
	}
}

// reapDeadCI marks a running CI job whose process died as an error.
func reapDeadCI(name string) {
	_ = withLock(func() error {
		l, err := loadLane(name)
		if err != nil || l.CI == nil || l.CI.State != "running" || l.CI.PID == 0 || pidAlive(l.CI.PID) {
			return err
		}
		l.CI.State, l.CI.Summary, l.CI.PID = "error", "the ci job exited without a result; see logs", 0
		if err := saveLane(l); err != nil {
			return err
		}
		return appendEvent("ci.failed", map[string]any{"lane": name, "summary": l.CI.Summary})
	})
}

// sessionFromLog finds the first session_id in the lane's stream log.
func sessionFromLog(lane string) string {
	f, err := os.Open(statePath("logs", lane+".jsonl"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var m struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(sc.Bytes(), &m) == nil && m.SessionID != "" {
			return m.SessionID
		}
	}
	return ""
}
