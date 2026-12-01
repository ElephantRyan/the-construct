package main

type LogEntry struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

type CIRun struct {
	State   string `json:"state"`
	Head    string `json:"head,omitempty"`
	File    string `json:"file,omitempty"`
	Summary string `json:"summary,omitempty"`
	PID     int    `json:"pid,omitempty"`
	At      string `json:"at,omitempty"`
}

type Lane struct {
	Name     string     `json:"name"`
	Repo     string     `json:"repo"`
	Branch   string     `json:"branch,omitempty"`
	Pod      string     `json:"pod,omitempty"`
	PodState string     `json:"pod_state,omitempty"`
	State    string     `json:"state"`
	Areas    []string   `json:"areas,omitempty"`
	Goal     string     `json:"goal,omitempty"`
	Ticket   string     `json:"ticket,omitempty"`
	PR       string     `json:"pr,omitempty"`
	Log      []LogEntry `json:"log,omitempty"`
	Problems string     `json:"problems,omitempty"`
	WaitGen  int64      `json:"wait_gen,omitempty"`
	Session  string     `json:"session,omitempty"`
	Mode     string     `json:"mode,omitempty"`
	PID      int        `json:"pid,omitempty"`
	Model    string     `json:"model,omitempty"`
	Kind     string     `json:"kind,omitempty"`
	CI       *CIRun     `json:"ci,omitempty"`
	Created  string     `json:"created"`
	Updated  string     `json:"updated"`
}

type Question struct {
	ID         string   `json:"id"`
	Lane       string   `json:"lane"`
	Text       string   `json:"text"`
	Researched string   `json:"researched,omitempty"`
	Options    []string `json:"options,omitempty"`
	State      string   `json:"state"`
	Answer     string   `json:"answer,omitempty"`
	AnsweredBy string   `json:"answered_by,omitempty"`
	Relayed    string   `json:"relayed,omitempty"`
	Citation   string   `json:"citation,omitempty"`
	AskedAt    string   `json:"asked_at"`
	AnsweredAt string   `json:"answered_at,omitempty"`
	SeenAt     string   `json:"seen_at,omitempty"`
	Standard   string   `json:"standard,omitempty"`
}

type Delivery struct {
	Lane       string `json:"lane"`
	Reason     string `json:"reason"`
	InjectedAt string `json:"injected_at,omitempty"`
	AckedAt    string `json:"acked_at,omitempty"`
	Impact     string `json:"impact,omitempty"`
	Note       string `json:"note,omitempty"`
}

type Decision struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Body       string     `json:"body,omitempty"`
	Scope      string     `json:"scope"`
	State      string     `json:"state"`
	Affects    []string   `json:"affects,omitempty"`
	FromLane   string     `json:"from_lane,omitempty"`
	By         string     `json:"by"`
	Relayed    string     `json:"relayed,omitempty"`
	Citation   string     `json:"citation,omitempty"`
	Approved   bool       `json:"approved"`
	CreatedAt  string     `json:"created_at"`
	Deliveries []Delivery `json:"deliveries,omitempty"`
	Standard   string     `json:"standard,omitempty"`
}

type Message struct {
	ID         string `json:"id"`
	Lane       string `json:"lane"`
	From       string `json:"from"`
	Text       string `json:"text"`
	CreatedAt  string `json:"created_at"`
	InjectedAt string `json:"injected_at,omitempty"`
}

type Gap struct {
	ID        string `json:"id"`
	Lane      string `json:"lane,omitempty"`
	Text      string `json:"text"`
	By        string `json:"by"`
	CreatedAt string `json:"created_at"`
	Standard  string `json:"standard,omitempty"`
}

type Proposal struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Key       string   `json:"key,omitempty"`
	Value     string   `json:"value,omitempty"`
	Before    string   `json:"before,omitempty"`
	Roles     []string `json:"roles,omitempty"`
	Scripts   []string `json:"scripts,omitempty"`
	Why       string   `json:"why,omitempty"`
	By        string   `json:"by"`
	State     string   `json:"state"`
	Created   string   `json:"created"`
	DecidedBy string   `json:"decided_by,omitempty"`
	Relayed   string   `json:"relayed,omitempty"`
	Source    string   `json:"source,omitempty"`
	Batch     string   `json:"batch,omitempty"`
	Repo      string   `json:"repo,omitempty"` // conventions and standards: "" applies to every repo
}

func (l *Lane) inFlight() bool { return l.State != "done" && l.State != "abandoned" }

func (l *Lane) isReview() bool { return l.Kind == "review" }

func (l *Lane) note(text string) {
	l.Log = append(l.Log, LogEntry{At: nowStamp(), Text: text})
	if len(l.Log) > 50 {
		l.Log = l.Log[len(l.Log)-50:]
	}
}

func (d *Decision) delivery(lane string) *Delivery {
	for i := range d.Deliveries {
		if d.Deliveries[i].Lane == lane {
			return &d.Deliveries[i]
		}
	}
	return nil
}
