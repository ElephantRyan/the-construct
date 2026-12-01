package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func init() {
	register("setup", "setup [--agent [--root d]… [--model m]]   wizard: H, TTY only; --agent: any (not W)", cmdSetup)
	register("setup scan", "setup scan [--root d]… [--json]   any", cmdSetupScan)
	register("setup add", `setup add <setting|convention|skill|standard|role> … [--repo r] --from <src> --why "…" [--check]   setup agent, O, H (not W)`, cmdSetupAdd)
	register("setup plan", "setup plan [--json]   any", cmdSetupPlan)
	register("setup apply", `setup apply [--only p-N,…] [--except p-N,…] [--relayed "words"]   H, or O with --relayed`, cmdSetupApply)
	boolFlags["agent"] = true
	boolFlags["check"] = true
}

type SetupBatch struct {
	ID        string    `json:"id"`
	Inventory Inventory `json:"inventory"`
	Opened    string    `json:"opened"`
	Standards string    `json:"standards,omitempty"` // "fresh" renders an empty standards file instead of the defaults
}

func batchPath() string { return statePath("setup", "current.json") }

func openBatch() (*SetupBatch, error) {
	var b SetupBatch
	if err := readJSONFile(batchPath(), &b); err != nil {
		if errors.Is(err, errNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if b.ID == "" {
		return nil, nil
	}
	return &b, nil
}

func batchProposals(id string) ([]Proposal, error) {
	ps, err := listRecords[Proposal]("proposals")
	if err != nil {
		return nil, err
	}
	var out []Proposal
	for _, p := range ps {
		if p.Batch == id {
			out = append(out, p)
		}
	}
	return out, nil
}

// newBatch opens setup-N, rejecting any earlier open batch's pending items.
func newBatch(inv Inventory) (*SetupBatch, error) {
	var b *SetupBatch
	err := withLock(func() error {
		old, err := openBatch()
		if err != nil {
			return err
		}
		if old != nil {
			ps, err := batchProposals(old.ID)
			if err != nil {
				return err
			}
			dropped := 0
			for _, p := range ps {
				if p.State == "pending" {
					dropDraft(&p)
					p.State, p.DecidedBy = "rejected", "setup"
					if err := writeRecord("proposals", p.ID, p); err != nil {
						return err
					}
					dropped++
				}
			}
			if dropped > 0 {
				fmt.Printf("Dropped %d pending item(s) from the previous plan %s.\n", dropped, old.ID)
			}
		}
		id, err := nextID("setup")
		if err != nil {
			return err
		}
		b = &SetupBatch{ID: id, Inventory: inv, Opened: nowStamp()}
		return writeJSONFile(batchPath(), b)
	})
	return b, err
}

func scanRootsFrom(a Args) []string {
	roots := a.All("root")
	if len(roots) == 0 {
		cwd, _ := os.Getwd()
		roots = []string{cwd}
		if parent := normPath(cwd+"/..", ""); !pathEq(parent, normPath(cwd, "")) {
			roots = append(roots, parent)
		}
	}
	return roots
}

func cmdSetupScan(a Args) error {
	inv := scanSetup(scanRootsFrom(a))
	_ = appendEvent("setup.scanned", map[string]any{"roots": inv.Roots, "finds": len(inv.Finds)})
	if a.Bool("json") {
		b, _ := json.MarshalIndent(inv, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	printInventory(os.Stdout, inv)
	return nil
}

func printInventory(w io.Writer, inv Inventory) {
	fmt.Fprintf(w, "Scanned: %s (plus %s)\n", strings.Join(inv.Roots, ", "), strings.Join(inv.UserLocations, ", "))
	byKind := map[string][]Find{}
	var kinds []string
	for _, f := range inv.Finds {
		if _, ok := byKind[f.Kind]; !ok {
			kinds = append(kinds, f.Kind)
		}
		byKind[f.Kind] = append(byKind[f.Kind], f)
	}
	for _, k := range kinds {
		fmt.Fprintf(w, "%s:\n", k)
		for _, f := range byKind[k] {
			switch {
			case f.Kind == "repo":
				origin, _ := f.Data["origin"].(string)
				note, _ := f.Data["note"].(string)
				fmt.Fprintf(w, "  %-14s %s  %s\n", f.Repo, f.Path, firstNonEmpty(origin, note))
			case f.Path != "":
				fmt.Fprintf(w, "  %-14s %s\n", f.Repo, f.Path)
			default:
				b, _ := json.Marshal(f.Data)
				fmt.Fprintf(w, "  %-14s %s\n", f.Repo, clip(string(b), 120))
			}
		}
	}
	for _, n := range inv.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
}

func cmdSetup(a Args) error {
	if a.Bool("agent") {
		return setupAgent(a)
	}
	if err := requireHuman("setup"); err != nil {
		return err
	}
	if !stdinIsTTY() {
		return errors.New("the setup wizard needs a terminal; an agent can run construct setup --agent instead")
	}
	return runWizard(os.Stdin, os.Stdout, scanRootsFrom(a))
}

var plannedRe = regexp.MustCompile(`(?im)^\W*result\W*:\s*planned\s+(\d+)\s+items?`)

func setupAgent(a Args) error {
	if err := refuseInWorker("setup --agent"); err != nil {
		return err
	}
	inv := scanSetup(scanRootsFrom(a))
	_ = appendEvent("setup.scanned", map[string]any{"roots": inv.Roots, "finds": len(inv.Finds)})
	b, err := newBatch(inv)
	if err != nil {
		return err
	}
	prompt, err := renderRole("setup", "")
	if err != nil {
		return err
	}
	pf, err := writePromptFile("setup", prompt)
	if err != nil {
		return err
	}
	bin, err := claudeBin()
	if err != nil {
		return err
	}
	tools := []string{"Read", "Grep", "Glob", "Bash(git log:*)", "Bash(git branch:*)", "Bash(git remote:*)", "Bash(git config --get:*)",
		"Bash(construct setup add:*)", "Bash(" + slashPath(constructBin()) + " setup add:*)"}
	args := []string{"-p", "--append-system-prompt-file", pf, "--permission-mode", "dontAsk", "--allowedTools", strings.Join(tools, ","),
		"--disallowedTools", readOnlyDisallowed}
	for _, d := range append(append([]string{}, inv.Roots...), inv.UserLocations...) {
		args = append(args, "--add-dir", d)
	}
	if m, _ := resolveModel("setup", a.Get("model")); m != "" {
		args = append(args, "--model", m)
	}
	invJSON, _ := json.MarshalIndent(inv, "", "  ")
	cfgJSON, _ := json.MarshalIndent(loadConfig(), "", "  ")
	kickoff := fmt.Sprintf("Plan the Construct setup for this workplace. Your batch is %s.\n\nSetting keys: %s.\nItem kinds: setting, convention, skill, standard, role.\n\n"+
		"Current config:\n%s\n\nScan inventory:\n%s\n", b.ID, settingKeysHelp(), cfgJSON, invJSON)
	if err := os.MkdirAll(constructHome(), 0o755); err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = constructHome()
	cmd.Env = sessionEnv(map[string]string{"CONSTRUCT_HOME": constructHome(), "CONSTRUCT_ROLE": "setup", "PATH": pathWithBin()})
	cmd.Stdin = strings.NewReader(kickoff)
	cmd.Stderr = os.Stderr
	fmt.Printf("The setup agent is reading %d finds from %s…\n", len(inv.Finds), strings.Join(inv.Roots, ", "))
	out, runErr := cmd.Output()
	report := strings.TrimSpace(string(out))
	file := findingsPath("setup", stamp()+"-setup.md")
	_ = atomicWrite(file, []byte(report+"\n"))
	m := plannedRe.FindAllStringSubmatch(report, -1)
	if len(m) == 0 {
		_ = appendEvent("setup.failed", map[string]any{"batch": b.ID, "file": file})
		return fmt.Errorf("the setup agent didn't finish (no `Result: planned N items` line; %v). Report: %s", runErr, file)
	}
	_ = appendEvent("setup.planned", map[string]any{"batch": b.ID, "items": m[len(m)-1][1], "file": file})
	fmt.Println(report)
	fmt.Println()
	if err := printPlan(os.Stdout, b); err != nil {
		return err
	}
	fmt.Printf("\nReport: %s\nNext: review with construct setup plan, then apply with construct setup apply (or --only / --except ids).\n", file)
	return nil
}

func cmdSetupAdd(a Args) error {
	if err := refuseInWorker("setup add"); err != nil {
		return err
	}
	b, err := openBatch()
	if err != nil {
		return err
	}
	if b == nil {
		return errors.New("no setup plan is open; start one with construct setup --agent")
	}
	from, why := strings.TrimSpace(a.Get("from")), strings.TrimSpace(a.Get("why"))
	if from == "" || why == "" {
		return errors.New(`setup add needs --from <file[:line]|scan> and --why "…"`)
	}
	if from != "scan" {
		path := from
		if i := strings.LastIndex(from, ":"); i > 1 {
			if _, err := strconv.Atoi(from[i+1:]); err == nil {
				path = from[:i]
			}
		}
		if !fileExists(expandPath(path)) {
			return fmt.Errorf("--from %s doesn't exist", from)
		}
		if !insideScanned(path, b.Inventory) {
			return fmt.Errorf("--from %s is outside the scanned locations", from)
		}
	}
	kind := a.Arg(0)
	rest := Args{Pos: a.Pos[min(1, len(a.Pos)):], Flags: a.Flags, Bools: a.Bools}
	by := "human"
	switch {
	case isOperator():
		by = "operator"
	case os.Getenv("CONSTRUCT_ROLE") == "setup":
		by = "setup"
	}
	var items []*Proposal
	var draft func(string) error
	if kind == "skill" && a.Get("file") == "" {
		// assigning an installed skill is a skills.<role> setting per role
		name := strings.TrimPrefix(rest.Arg(0), "/")
		if _, ok := installedSkills()[name]; !ok {
			return fmt.Errorf("skill %q isn't installed; pass --file to install it", name)
		}
		roles := a.CSV("for")
		if len(roles) == 0 {
			return errors.New("setup add skill <name> needs --for roles")
		}
		for _, r := range roles {
			current := loadConfig().Skills[r]
			value := strings.Join(appendUniqueStr(current, name), ",")
			p, _, err := buildProposal("setting", Args{Pos: []string{"skills." + r, value}}, b.ID, nil)
			if err != nil {
				return err
			}
			items = append(items, p)
		}
	} else {
		pending, err := pendingRepos(b.ID)
		if err != nil {
			return err
		}
		p, d, err := buildProposal(kind, rest, b.ID, pending)
		if err != nil {
			return err
		}
		items, draft = []*Proposal{p}, d
	}
	existing, err := batchProposals(b.ID)
	if err != nil {
		return err
	}
	for _, p := range items {
		p.By, p.Why, p.Source = by, why, from
		if a.Bool("check") {
			fmt.Printf("Valid (not recorded): %s\n", describeProposal(p))
			continue
		}
		if dup := findDuplicate(existing, p); dup != "" {
			fmt.Printf("Already planned as %s\n", dup)
			continue
		}
		if err := createProposal(p, draft); err != nil {
			return err
		}
		fmt.Printf("Planned %s: %s (from %s)\n", p.ID, describeProposal(p), from)
	}
	return nil
}

func appendUniqueStr(xs []string, x string) []string {
	for _, v := range xs {
		if v == x {
			return xs
		}
	}
	return append(append([]string{}, xs...), x)
}

func pendingRepos(batch string) (map[string]bool, error) {
	ps, err := batchProposals(batch)
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, p := range ps {
		if p.State == "pending" && p.Kind == "setting" && strings.HasPrefix(p.Key, "repo.") && p.Value != "" {
			m[p.Key[5:]] = true
		}
	}
	return m, nil
}

func findDuplicate(existing []Proposal, p *Proposal) string {
	for _, e := range existing {
		if e.State == "pending" && e.Kind == p.Kind && e.Key == p.Key && e.Value == p.Value && e.Repo == p.Repo &&
			strings.Join(e.Roles, ",") == strings.Join(p.Roles, ",") && p.Kind != "skill" && p.Kind != "role" {
			return e.ID
		}
	}
	return ""
}

// planGroup orders items: repos, pods, settings, checks, skills, roles, conventions, standards.
func planGroup(p Proposal) (int, string) {
	switch {
	case p.Kind == "setting" && strings.HasPrefix(p.Key, "repo."):
		return 0, "repos"
	case p.Kind == "setting" && p.Key == "pods":
		return 1, "pods"
	case p.Kind == "setting" && strings.HasPrefix(p.Key, "checks."):
		return 3, "checks"
	case p.Kind == "setting" && strings.HasPrefix(p.Key, "skills."), p.Kind == "skill":
		return 4, "skills"
	case p.Kind == "setting":
		return 2, "settings"
	case p.Kind == "role":
		return 5, "roles"
	case p.Kind == "convention":
		return 6, "conventions"
	}
	return 7, "standards"
}

// conflictKeys finds setting keys with more than one distinct pending value.
func conflictKeys(ps []Proposal) map[string]bool {
	vals := map[string]map[string]bool{}
	for _, p := range ps {
		if p.State == "pending" && p.Kind == "setting" {
			if vals[p.Key] == nil {
				vals[p.Key] = map[string]bool{}
			}
			vals[p.Key][p.Value] = true
		}
	}
	out := map[string]bool{}
	for k, v := range vals {
		if len(v) > 1 {
			out[k] = true
		}
	}
	return out
}

func sortedPlan(ps []Proposal) []Proposal {
	out := append([]Proposal{}, ps...)
	sort.SliceStable(out, func(i, j int) bool {
		gi, _ := planGroup(out[i])
		gj, _ := planGroup(out[j])
		if gi != gj {
			return gi < gj
		}
		return idNum(out[i].ID) < idNum(out[j].ID)
	})
	return out
}

func printPlan(w io.Writer, b *SetupBatch) error {
	ps, err := batchProposals(b.ID)
	if err != nil {
		return err
	}
	var pending []Proposal
	for _, p := range ps {
		if p.State == "pending" {
			pending = append(pending, p)
		}
	}
	fmt.Fprintf(w, "Setup plan %s (%d item(s))\n", b.ID, len(pending))
	conflicts := conflictKeys(pending)
	group := ""
	for _, p := range sortedPlan(pending) {
		if _, g := planGroup(p); g != group {
			group = g
			fmt.Fprintf(w, "%s:\n", g)
		}
		mark := ""
		if conflicts[p.Key] {
			mark = "  ⚠ CONFLICT: pick one with --only or --except"
		}
		fmt.Fprintf(w, "  %-6s %s%s\n         from: %s — %s\n", p.ID, describeProposal(&p), mark, p.Source, p.Why)
	}
	for _, n := range b.Inventory.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
	return nil
}

func cmdSetupPlan(a Args) error {
	b, err := openBatch()
	if err != nil {
		return err
	}
	if b == nil {
		fmt.Println("No setup plan is open.")
		return nil
	}
	if a.Bool("json") {
		ps, err := batchProposals(b.ID)
		if err != nil {
			return err
		}
		out, _ := json.MarshalIndent(map[string]any{"batch": b.ID, "items": sortedPlan(ps), "notes": b.Inventory.Notes}, "", "  ")
		fmt.Println(string(out))
		return nil
	}
	return printPlan(os.Stdout, b)
}

func idSet(csv []string) map[string]bool {
	m := map[string]bool{}
	for _, x := range csv {
		m[x] = true
	}
	return m
}

func cmdSetupApply(a Args) error {
	relayed, err := requireHumanOrRelayed("setup apply", a)
	if err != nil {
		return err
	}
	b, err := openBatch()
	if err != nil {
		return err
	}
	if b == nil {
		return errors.New("no setup plan is open")
	}
	only, except := idSet(a.CSV("only")), idSet(a.CSV("except"))
	ps, err := batchProposals(b.ID)
	if err != nil {
		return err
	}
	var selected []Proposal
	for _, p := range ps {
		if p.State != "pending" || except[p.ID] || (len(only) > 0 && !only[p.ID]) {
			continue
		}
		selected = append(selected, p)
	}
	if c := conflictKeys(selected); len(c) > 0 {
		var keys []string
		for k := range c {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return fmt.Errorf("conflicting items for %s; pick one with --only or --except (construct setup plan shows them)", strings.Join(keys, ", "))
	}
	if err := renderOperatorFiles(b.Standards == "fresh"); err != nil {
		return err
	}
	applied, failed := 0, 0
	batchApplying = true
	defer func() { batchApplying = false }()
	for _, p := range sortedPlan(selected) {
		if err := decideProposal(p.ID, true, relayed); err != nil {
			failed++
			fmt.Printf("  ✗ %s: %v\n", p.ID, err)
			continue
		}
		applied++
	}
	rejected := 0
	for id := range except {
		if p, err := loadProposal(id); err == nil && p.State == "pending" && p.Batch == b.ID {
			if err := decideProposal(id, false, relayed); err == nil {
				rejected++
			}
		}
	}
	err = withLock(func() error {
		left, err := batchProposals(b.ID)
		if err != nil {
			return err
		}
		pendingLeft := 0
		for _, p := range left {
			if p.State == "pending" {
				pendingLeft++
			}
		}
		if pendingLeft == 0 {
			_ = os.Remove(batchPath())
		}
		return appendEvent("setup.applied", map[string]any{"batch": b.ID, "applied": applied, "failed": failed, "rejected": rejected})
	})
	if err != nil {
		return err
	}
	fmt.Printf("\nSetup %s: %d applied, %d failed (still pending), %d rejected.\n", b.ID, applied, failed, rejected)
	if applied > 0 {
		fmt.Println(restartHint)
	}
	fmt.Println("Next steps:")
	fmt.Println("  - Optional, only for --attachable workers: trust each pod once (construct fields init prints the commands).")
	fmt.Println("  - Start Operator: operator")
	return nil
}

func freshStandards() string {
	_, body := splitFrontmatter(defaultTemplate("standards.md"))
	pre := body
	if i := strings.Index(body, "# Default standards"); i >= 0 {
		pre = body[:i]
	}
	return strings.TrimRight(pre, "\n") + "\n\n# Default standards\n\n# Learned standards\n"
}

// renderOperatorFiles renders policy.md and standards.md from defaults when missing; they are user-owned afterwards.
func renderOperatorFiles(fresh bool) error {
	vars := map[string]string{"user": cfgUser(), "house_style": slashPath(cfgHouseStyle()), "knowledge": slashPath(cfgKnowledge())}
	if !fileExists(homePath("operator", "policy.md")) {
		if err := atomicWrite(homePath("operator", "policy.md"), []byte(renderTemplate(defaultTemplate("policy.md"), vars))); err != nil {
			return err
		}
	}
	if !fileExists(standardsPath()) {
		text := renderTemplate(defaultTemplate("standards.md"), vars)
		if fresh {
			text = freshStandards()
		}
		if err := atomicWrite(standardsPath(), []byte(text)); err != nil {
			return err
		}
	}
	return nil
}

// pickRepos parses "1,3", "all" or blank (none) against n choices.
func pickRepos(input string, n int) ([]int, error) {
	input = strings.TrimSpace(strings.ToLower(input))
	if input == "" {
		return nil, nil
	}
	if input == "all" {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out, nil
	}
	seen := map[int]bool{}
	var out []int
	for _, part := range strings.Split(input, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, err := strconv.Atoi(part)
		if err != nil || k < 1 || k > n {
			return nil, fmt.Errorf("%q isn't a choice from 1 to %d", part, n)
		}
		if !seen[k-1] {
			seen[k-1] = true
			out = append(out, k-1)
		}
	}
	return out, nil
}

// wizard asks questions on r/w; answers become items in a batch, applied at the end through the same path as setup apply.
type wizard struct {
	in  *bufio.Reader
	out io.Writer
}

func (wz *wizard) ask(q, def string) string {
	if def != "" {
		fmt.Fprintf(wz.out, "%s [%s]: ", q, def)
	} else {
		fmt.Fprintf(wz.out, "%s: ", q)
	}
	line, _ := wz.in.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func (wz *wizard) yes(q string, def bool) bool {
	d := "y/N"
	if def {
		d = "Y/n"
	}
	a := strings.ToLower(wz.ask(q+" ("+d+")", ""))
	if a == "" {
		return def
	}
	return strings.HasPrefix(a, "y")
}

func (wz *wizard) add(argv ...string) {
	if err := runSetupArgs(argv); err != nil {
		fmt.Fprintf(wz.out, "  skipped: %v\n", err)
	}
}

func runSetupArgs(argv []string) error { return cmdSetupAdd(parseArgs(argv)) }

func runWizard(r io.Reader, w io.Writer, roots []string) error {
	wz := &wizard{in: bufio.NewReader(r), out: w}
	fmt.Fprintln(w, "┌─ The Construct ──────────────────────────────────────────────┐")
	fmt.Fprintln(w, "│ Operator is the Claude session you talk to. It plans work     │")
	fmt.Fprintln(w, "│ into lanes; each lane is one ticket, one worker, one branch,  │")
	fmt.Fprintln(w, "│ in its own pod (a git worktree). Nothing changes until you    │")
	fmt.Fprintln(w, "│ approve this plan at the end.                                 │")
	fmt.Fprintln(w, "└───────────────────────────────────────────────────────────────┘")
	if b, _ := openBatch(); b != nil && wz.yes("A setup plan ("+b.ID+") is waiting. Review it first?", true) {
		_ = printPlan(w, b)
		if wz.yes("Apply it now?", false) {
			return cmdSetupApply(Args{Flags: map[string][]string{}, Bools: map[string]bool{}})
		}
	}
	inv := scanSetup(roots)
	b, err := newBatch(inv)
	if err != nil {
		return err
	}
	// 1. You
	user := wz.ask("Your name", cfgUser())
	wz.add("setting", "user", user, "--from", "scan", "--why", "wizard")
	wz.add("setting", "branch_prefix", wz.ask("Branch prefix", cfgBranchPrefix()), "--from", "scan", "--why", "wizard")
	for {
		f := wz.ask("Branch format ({prefix}, {lane}, {ticket})", cfgBranchFormat())
		if validBranchFormat(f) == nil {
			if f != "{prefix}/{lane}" {
				wz.add("setting", "branch_format", f, "--from", "scan", "--why", "wizard")
			}
			break
		}
		fmt.Fprintln(w, "  a format needs {lane} or {ticket}")
	}
	// 2. Repos
	var offered []Find
	for _, f := range inv.Finds {
		if f.Kind == "repo" && f.Data["offer"] == true {
			offered = append(offered, f)
		}
	}
	for i, f := range offered {
		fmt.Fprintf(w, "  %d. %s  %s\n", i+1, f.Repo, f.Path)
	}
	if len(offered) > 0 {
		for {
			picks, err := pickRepos(wz.ask(`Repos to use ("1,3", "all", blank for none)`, "all"), len(offered))
			if err != nil {
				fmt.Fprintln(w, " ", err)
				continue
			}
			for _, i := range picks {
				wz.add("setting", "repo."+offered[i].Repo, offered[i].Path, "--from", "scan", "--why", "wizard")
			}
			break
		}
	}
	for {
		e := wz.ask("Add a repo by hand as name=/abs/path (blank to continue)", "")
		if e == "" {
			break
		}
		name, path, _ := strings.Cut(e, "=")
		wz.add("setting", "repo."+strings.TrimSpace(name), strings.TrimSpace(path), "--from", "scan", "--why", "wizard")
	}
	// 3. Pods
	wz.add("setting", "pods", wz.ask("How many pods (parallel lanes)", "4"), "--from", "scan", "--why", "wizard")
	// 4. Models
	fmt.Fprintln(w, "Models: blank = Claude Code's default; or a name like opus, sonnet, haiku, or a full model id.")
	if m := wz.ask("Operator model", ""); m != "" {
		wz.add("setting", "model.operator", m, "--from", "scan", "--why", "wizard")
	}
	if m := wz.ask("Worker model (blank = same as Operator)", ""); m != "" {
		wz.add("setting", "model.worker", m, "--from", "scan", "--why", "wizard")
	}
	sm, _ := resolveModel("smith", "")
	fmt.Fprintf(w, "  (Smith, the adversarial reviewer, uses %s by default.)\n", firstNonEmpty(sm, "the default"))
	// 5. Standards
	if !fileExists(standardsPath()) && !wz.yes("Start with the 9 default standards? (no = start fresh)", true) {
		b.Standards = "fresh"
		_ = writeJSONFile(batchPath(), b)
	}
	// 6. Skills
	for _, s := range scanSkills() {
		roles, held := suggestRoles(s)
		if len(roles) == 0 {
			continue
		}
		q := fmt.Sprintf("Use skill /%s for %s?", s.Name, strings.Join(roles, ", "))
		if held != "" {
			q += " (" + held + ")"
		}
		if wz.yes(q, true) {
			wz.add("skill", s.Name, "--for", strings.Join(roles, ","), "--from", slashPath(s.Dir)+"/SKILL.md", "--why", "wizard")
		}
	}
	// 7. Policy and sources
	sources := []struct{ key, q, why, kind string }{
		{"house_style", "House-style file", "lets Operator cite house-style §n", "contributing"},
		{"knowledge", "Knowledge folder", "reference notes Operator may cite", "decision-records"},
		{"pr_format", "PR format file", "ship checks PR bodies follow it", "pr-template"},
		{"workspace_md", "Workspace CLAUDE.md", "appended to every worker's prompt", "agent-instructions"},
	}
	for _, s := range sources {
		def := ""
		for _, f := range inv.Finds {
			if f.Kind == s.kind && f.Path != "" {
				def = f.Path
				break
			}
		}
		if wz.yes(fmt.Sprintf("%s? (%s)", s.q, s.why), def != "") {
			if v := wz.ask("  path", def); v != "" {
				wz.add("setting", s.key, v, "--from", "scan", "--why", "wizard")
			}
		}
	}
	if wz.yes("A writable notes folder for Operator? (it can edit notes there)", false) {
		wz.add("setting", "writable.add", wz.ask("  folder", ""), "--from", "scan", "--why", "wizard")
	}
	if note := wz.ask("One sentence on what your product does, for the security reviewer (blank to skip)", ""); note != "" {
		wz.add("setting", "domain_note", note, "--from", "scan", "--why", "wizard")
	}
	// 8. Headroom
	if _, err := exec.LookPath("headroom"); err != nil && !headroomHealthy() {
		fmt.Fprintln(w, "Headroom (an optional token-saving proxy) isn't installed; leaving it off.")
		wz.add("setting", "headroom", "off", "--from", "scan", "--why", "wizard")
	} else {
		v := "off"
		if wz.yes("Route sessions through Headroom?", true) {
			v = "on"
		}
		wz.add("setting", "headroom", v, "--from", "scan", "--why", "wizard")
	}
	if err := printPlan(w, b); err != nil {
		return err
	}
	if !wz.yes("Apply this plan?", true) {
		fmt.Fprintln(w, "Left the plan open; apply it later with construct setup apply.")
		return nil
	}
	return cmdSetupApply(Args{Flags: map[string][]string{}, Bools: map[string]bool{}})
}

func init() {
	firstRunOffer = func() error {
		fmt.Println("The Construct isn't set up yet.")
		fmt.Println("  a) let the setup agent read your repos and build a plan you approve (recommended)")
		fmt.Println("  b) answer the setup questions yourself")
		fmt.Println("  c) continue with defaults")
		fmt.Print("Choose [a]: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "", "a":
			if err := setupAgent(Args{Flags: map[string][]string{}, Bools: map[string]bool{}}); err != nil {
				return err
			}
			fmt.Print("Apply the plan now? [Y/n]: ")
			line, _ = bufio.NewReader(os.Stdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(line)); a == "" || strings.HasPrefix(a, "y") {
				return cmdSetupApply(Args{Flags: map[string][]string{}, Bools: map[string]bool{}})
			}
		case "b":
			return runWizard(os.Stdin, os.Stdout, scanRootsFrom(Args{}))
		}
		return nil
	}
}
