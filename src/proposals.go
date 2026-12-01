package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

func init() {
	register("propose", "propose setting <key> [value] --why \"…\" | convention \"<one line>\" [--for roles] | skill <name> --file <path> [--for roles] | role <name> --file <agent.md>   O/H (not W)", cmdPropose)
	register("proposals", "proposals [p-N] [--all]   any", cmdProposals)
	register("conventions", "conventions   any", cmdConventions)
	register("reject", `reject <p-N> [--relayed "words"]   H, or O with --relayed`, cmdReject)
}

var skillNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var scriptExts = map[string]bool{".py": true, ".sh": true, ".bash": true, ".zsh": true, ".js": true, ".mjs": true, ".ts": true,
	".rb": true, ".pl": true, ".php": true, ".go": true, ".ps1": true, ".cmd": true, ".bat": true, ".exe": true}
var textExts = map[string]bool{".md": true, ".txt": true, ".json": true, ".yaml": true, ".yml": true, ".csv": true}

func proposer() string {
	if isOperator() {
		return "operator"
	}
	return "human"
}

// createProposal stores a pending proposal and appends proposal.new; callers hold no lock.
func createProposal(p *Proposal, draft func(id string) error) error {
	return withLock(func() error {
		id, err := nextID("p")
		if err != nil {
			return err
		}
		p.ID, p.State, p.Created = id, "pending", nowStamp()
		if draft != nil {
			if err := draft(id); err != nil {
				return err
			}
		}
		if err := writeRecord("proposals", id, p); err != nil {
			return err
		}
		return appendEvent("proposal.new", map[string]any{"id": id, "kind": p.Kind, "key": p.Key, "by": p.By, "batch": p.Batch})
	})
}

func cmdPropose(a Args) error {
	if err := refuseInWorker("propose"); err != nil {
		return err
	}
	p, draft, err := buildProposal(a.Arg(0), Args{Pos: a.Pos[min(1, len(a.Pos)):], Flags: a.Flags, Bools: a.Bools}, "", nil)
	if err != nil {
		return err
	}
	p.By = proposer()
	if err := createProposal(p, draft); err != nil {
		return err
	}
	fmt.Printf("Proposed %s: %s\n", p.ID, describeProposal(p))
	fmt.Printf("It takes effect when %s approves: construct approve %s\n", cfgUser(), p.ID)
	return nil
}

// buildProposal validates a proposal of any kind; draft (if non-nil) snapshots files once the id is known.
func buildProposal(kind string, a Args, batch string, pendingRepos map[string]bool) (*Proposal, func(string) error, error) {
	p := &Proposal{Kind: kind, Why: a.Get("why"), Batch: batch}
	switch kind {
	case "setting":
		key := a.Arg(0)
		if key == "" {
			return nil, nil, fmt.Errorf("usage: propose setting <key> [value] --why \"…\"; keys: %s", settingKeysHelp())
		}
		value := a.Arg(1)
		if err := validateSetting(key, value, pendingRepos); err != nil {
			return nil, nil, err
		}
		p.Key, p.Value, p.Before = key, value, currentSetting(key)
		return p, nil, nil
	case "convention":
		line := strings.TrimSpace(a.Arg(0))
		if line == "" || strings.ContainsAny(line, "\r\n") {
			return nil, nil, errors.New(`a convention is one line: propose convention "<one line>" [--for roles]`)
		}
		roles := a.CSV("for")
		if len(roles) == 0 {
			roles = []string{"everyone"}
		}
		for _, r := range roles {
			if r != "everyone" && r != "reviewers" && !roleKnown(r) {
				return nil, nil, fmt.Errorf("unknown role %q (everyone, reviewers, %s)", r, strings.Join(allRoles(), ", "))
			}
		}
		repo, err := scopeRepo(a.Get("repo"), pendingRepos)
		if err != nil {
			return nil, nil, err
		}
		p.Value, p.Roles, p.Repo = strings.TrimPrefix(line, "- "), roles, repo
		return p, nil, nil
	case "skill":
		return buildSkillProposal(p, a)
	case "role":
		return buildRoleProposal(p, a)
	case "standard":
		title, rule := strings.TrimSpace(a.Get("title")), strings.TrimSpace(a.Get("rule"))
		if title == "" || rule == "" {
			return nil, nil, errors.New(`a standard needs --title "…" and --rule "…"`)
		}
		repo, err := scopeRepo(a.Get("repo"), pendingRepos)
		if err != nil {
			return nil, nil, err
		}
		p.Key, p.Value, p.Before, p.Repo = title, rule, a.Get("why-rule"), repo
		return p, nil, nil
	}
	return nil, nil, errors.New("propose setting|convention|skill|role …")
}

// scopeRepo validates an optional --repo scope against repos.conf and the batch's pending repos.
func scopeRepo(repo string, pendingRepos map[string]bool) (string, error) {
	if repo == "" || pendingRepos[repo] {
		return repo, nil
	}
	if _, err := repoPath(repo); err != nil {
		return "", err
	}
	return repo, nil
}

func buildSkillProposal(p *Proposal, a Args) (*Proposal, func(string) error, error) {
	name, file := a.Arg(0), a.Get("file")
	installed := installedSkills()
	if file == "" {
		return nil, nil, errors.New("propose skill needs --file <SKILL.md|folder>; to assign an installed skill, propose setting skills.<role>")
	}
	if !skillNameRe.MatchString(name) {
		return nil, nil, fmt.Errorf("skill name must match %s", skillNameRe)
	}
	src := normPath(file, "")
	dir := src
	if !isDir(src) {
		if !strings.EqualFold(filepath.Base(src), "SKILL.md") {
			return nil, nil, errors.New("--file must be a SKILL.md or a skill folder")
		}
		dir = filepath.Dir(src)
	}
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return nil, nil, fmt.Errorf("no SKILL.md in %s", dir)
	}
	meta, body := splitFrontmatter(string(data))
	if meta["name"] != name {
		return nil, nil, fmt.Errorf("SKILL.md frontmatter name is %q, not %q", meta["name"], name)
	}
	if meta["description"] == "" || strings.TrimSpace(body) == "" {
		return nil, nil, errors.New("SKILL.md needs a description and a non-empty body")
	}
	files, scripts, err := collectSkillFiles(dir, src)
	if err != nil {
		return nil, nil, err
	}
	p.Key, p.Scripts, p.Before = name, scripts, "new"
	for _, r := range a.CSV("for") {
		if !roleKnown(r) {
			return nil, nil, fmt.Errorf("unknown role %q", r)
		}
		p.Roles = append(p.Roles, r)
	}
	if s, ok := installed[name]; ok {
		p.Before = "update"
		if treeHash(s.Dir, nil) == treeHash(dir, files) {
			return nil, nil, fmt.Errorf("skill %s is identical to the installed version", name)
		}
	}
	draft := func(id string) error {
		dst := statePath("proposals", "skill-drafts", id)
		p.Value = dst
		return copyFiles(dir, dst, files)
	}
	return p, draft, nil
}

// collectSkillFiles lists files to snapshot, refusing symlinks and anything over 1MB in total.
func collectSkillFiles(dir, single string) ([]string, []string, error) {
	var files, scripts []string
	var total int64
	if !isDir(single) {
		return []string{"SKILL.md"}, nil, nil
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" && d.IsDir() {
			return filepath.SkipDir
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("symlinks aren't allowed in a skill (%s)", p)
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		if total > 1<<20 {
			return errors.New("a skill can be at most 1MB")
		}
		rel, _ := filepath.Rel(dir, p)
		files = append(files, rel)
		ext := strings.ToLower(filepath.Ext(p))
		if info.Mode()&0o111 != 0 && os.PathSeparator == '/' || scriptExts[ext] || !textExts[ext] {
			scripts = append(scripts, filepath.ToSlash(rel))
		}
		return nil
	})
	return files, scripts, err
}

func copyFiles(src, dst string, files []string) error {
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(src, rel))
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(out, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func treeHash(dir string, files []string) string {
	if files == nil {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(dir, p)
				files = append(files, rel)
			} else if err == nil && d.IsDir() && d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		})
	}
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		data, _ := os.ReadFile(filepath.Join(dir, f))
		io.WriteString(h, filepath.ToSlash(f)+"\x00")
		h.Write(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func buildRoleProposal(p *Proposal, a Args) (*Proposal, func(string) error, error) {
	name, file := a.Arg(0), a.Get("file")
	if !skillNameRe.MatchString(name) {
		return nil, nil, fmt.Errorf("role name must match %s", skillNameRe)
	}
	if isBuiltinRole(name) {
		return nil, nil, fmt.Errorf("%s is a built-in role; pick another name", name)
	}
	src := normPath(file, "")
	info, err := os.Lstat(src)
	if err != nil || info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return nil, nil, errors.New("--file must be a single agent .md file")
	}
	if info.Size() > 256*1024 {
		return nil, nil, errors.New("a role prompt can be at most 256KB")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return nil, nil, err
	}
	if _, body := splitFrontmatter(string(data)); strings.TrimSpace(body) == "" {
		return nil, nil, errors.New("the role prompt body is empty")
	}
	p.Key, p.Before = name, "new"
	if fileExists(filepath.Join(addedRolesDir(), name+".md")) {
		p.Before = "update"
	}
	draft := func(id string) error {
		dst := statePath("proposals", "role-drafts", id+".md")
		p.Value = dst
		return atomicWrite(dst, data)
	}
	return p, draft, nil
}

func describeProposal(p *Proposal) string {
	switch p.Kind {
	case "setting":
		return fmt.Sprintf("setting %s = %q (was %q)", p.Key, p.Value, p.Before)
	case "convention":
		return fmt.Sprintf("convention for %s%s: %s", strings.Join(p.Roles, ", "), inRepo(p.Repo), p.Value)
	case "skill":
		s := fmt.Sprintf("skill %s (%s)", p.Key, p.Before)
		if len(p.Roles) > 0 {
			s += " for " + strings.Join(p.Roles, ", ")
		}
		if len(p.Scripts) > 0 {
			s += " ⚠ scripts: " + strings.Join(p.Scripts, ", ")
		}
		return s
	case "role":
		return fmt.Sprintf("reviewer role %s (%s)", p.Key, p.Before)
	case "standard":
		return fmt.Sprintf("standard %q (propose%s): %s", p.Key, inRepo(p.Repo), clip(p.Value, 80))
	}
	return p.Kind
}

func inRepo(repo string) string {
	if repo == "" {
		return ""
	}
	return " in " + repo
}

func loadProposal(id string) (*Proposal, error) {
	var p Proposal
	if err := readRecord("proposals", id, &p); err != nil {
		return nil, fmt.Errorf("no proposal %s", id)
	}
	return &p, nil
}

// applyProposal makes an approved proposal's change, re-running the same validation.
func applyProposal(p *Proposal) error {
	switch p.Kind {
	case "setting":
		return applySetting(p.Key, p.Value)
	case "convention":
		return addConvention(p.Value, p.Roles, p.Repo)
	case "skill":
		return installSkill(p)
	case "role":
		dst := filepath.Join(addedRolesDir(), p.Key+".md")
		if fileExists(dst) {
			_ = os.MkdirAll(statePath("role-backups"), 0o755)
			if err := os.Rename(dst, statePath("role-backups", p.Key+"-"+time.Now().UTC().Format("20060102T150405Z")+".md")); err != nil {
				return err
			}
		}
		data, err := os.ReadFile(p.Value)
		if err != nil {
			return err
		}
		return atomicWrite(dst, data)
	case "standard":
		text, _ := appendStandard(readStandardsText(), p.Key, p.Value, p.Before, "propose", p.Repo)
		return atomicWrite(standardsPath(), []byte(text))
	}
	return fmt.Errorf("unknown proposal kind %q", p.Kind)
}

func installSkill(p *Proposal) error {
	dst := filepath.Join(userSkillsDir(), p.Key)
	if isDir(dst) {
		_ = os.MkdirAll(statePath("skill-backups"), 0o755)
		if err := os.Rename(dst, statePath("skill-backups", p.Key+"-"+time.Now().UTC().Format("20060102T150405Z"))); err != nil {
			return err
		}
	}
	var files []string
	_ = filepath.WalkDir(p.Value, func(x string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(p.Value, x)
			files = append(files, rel)
		}
		return nil
	})
	if err := copyFiles(p.Value, dst, files); err != nil {
		return err
	}
	if len(p.Roles) == 0 {
		return nil
	}
	c := *loadConfig()
	c.Skills = cloneSkills(c.Skills)
	for _, r := range p.Roles {
		found := false
		for _, n := range c.Skills[r] {
			found = found || n == p.Key
		}
		if !found {
			c.Skills[r] = append(c.Skills[r], p.Key)
		}
	}
	return saveConfig(&c)
}

// addConvention appends "- line" to each target section ("## role", or "## role @ repo" when scoped), creating the file or section if needed.
func addConvention(line string, roles []string, repo string) error {
	text := ""
	if data, err := os.ReadFile(conventionsPath()); err == nil {
		text = normalizeNewlines(string(data))
	} else {
		text = "# Conventions\n\nOne line each. `## everyone` applies to every agent, `## reviewers` to reviewers, `## <role>` to one role.\nAdd ` @ <repo>` to a heading to limit it to lanes in that repo.\n"
	}
	for _, role := range roles {
		heading := role
		if repo != "" {
			heading = role + " @ " + repo
		}
		lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		start := -1
		for i, l := range lines {
			if strings.TrimSpace(l) == "## "+heading {
				start = i
				break
			}
		}
		if start < 0 {
			lines = append(lines, "", "## "+heading, "- "+line)
		} else {
			end := len(lines)
			for i := start + 1; i < len(lines); i++ {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), "## ") || strings.HasPrefix(strings.TrimSpace(lines[i]), "# ") {
					end = i
					break
				}
			}
			insert := end
			for insert > start+1 && strings.TrimSpace(lines[insert-1]) == "" {
				insert--
			}
			lines = append(lines[:insert], append([]string{"- " + line}, lines[insert:]...)...)
		}
		text = strings.Join(lines, "\n") + "\n"
	}
	return atomicWrite(conventionsPath(), []byte(text))
}

func dropDraft(p *Proposal) {
	if (p.Kind == "skill" || p.Kind == "role") && p.Value != "" && within(normPath(p.Value, ""), normPath(statePath("proposals"), "")) {
		_ = os.RemoveAll(p.Value)
	}
}

// batchApplying suppresses the per-item restart hint while setup apply prints it once.
var batchApplying bool

const restartHint = "New lanes and reviews pick this up now; Operator needs a restart for its own prompt."

// decideProposal approves (applies) or rejects a pending proposal on the human's say-so.
func decideProposal(id string, approve bool, relayed string) error {
	return withLock(func() error {
		p, err := loadProposal(id)
		if err != nil {
			return err
		}
		if p.State != "pending" {
			return fmt.Errorf("%s is already %s", id, p.State)
		}
		if approve {
			if err := applyProposal(p); err != nil {
				return fmt.Errorf("%s can't be applied: %w", id, err)
			}
			p.State = "applied"
		} else {
			dropDraft(p)
			p.State = "rejected"
		}
		p.DecidedBy, p.Relayed = "human", relayed
		if err := writeRecord("proposals", id, p); err != nil {
			return err
		}
		event := "proposal.applied"
		verb := "Applied"
		if !approve {
			event, verb = "proposal.rejected", "Rejected"
		}
		fmt.Printf("%s %s: %s\n", verb, id, describeProposal(p))
		if approve && !batchApplying {
			fmt.Println(restartHint)
		}
		return appendEvent(event, map[string]any{"id": id, "kind": p.Kind, "relayed": relayed != ""})
	})
}

func cmdReject(a Args) error {
	relayed, err := requireHumanOrRelayed("reject", a)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(a.Arg(0), "p-") {
		return errors.New("usage: reject <p-N>")
	}
	return decideProposal(a.Arg(0), false, relayed)
}

func cmdProposals(a Args) error {
	if id := a.Arg(0); id != "" {
		p, err := loadProposal(id)
		if err != nil {
			return err
		}
		fmt.Printf("%s  %s  by %s  [%s]\n", p.ID, describeProposal(p), p.By, p.State)
		if p.Why != "" {
			fmt.Printf("why: %s\n", p.Why)
		}
		if p.Source != "" {
			fmt.Printf("source: %s\n", p.Source)
		}
		if p.Kind == "skill" && p.Before == "update" && p.State == "pending" {
			fmt.Println(skillDiff(filepath.Join(userSkillsDir(), p.Key), p.Value))
		}
		return nil
	}
	ps, err := listRecords[Proposal]("proposals")
	if err != nil {
		return err
	}
	shown := 0
	for _, p := range ps {
		if p.State != "pending" && !a.Bool("all") {
			continue
		}
		shown++
		fmt.Printf("  %-6s %-8s %s\n", p.ID, p.State, describeProposal(&p))
	}
	if shown == 0 {
		fmt.Println("No pending proposals.")
	}
	return nil
}

// skillDiff shows installed vs proposed with git diff --no-index, which exists everywhere git does.
func skillDiff(installed, proposed string) string {
	cmd := exec.Command("git", "diff", "--no-index", "--no-color", "--src-prefix=installed/", "--dst-prefix=proposed/", installed, proposed)
	out, _ := cmd.CombinedOutput()
	return string(out)
}

func cmdConventions(a Args) error {
	data, err := os.ReadFile(conventionsPath())
	if err != nil {
		fmt.Println("No conventions yet (propose one with construct propose convention \"…\").")
		return nil
	}
	fmt.Print(normalizeNewlines(string(data)))
	return nil
}
