package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type Standard struct {
	ID        string
	Title     string
	Authority string
	Section   string
	Repo      string // "" applies everywhere
}

var (
	stdSectionRe = regexp.MustCompile(`(?i)^# (default|learned) standards\s*$`)
	stdRuleRe    = regexp.MustCompile(`^## (OS-\d+) — (.+)$`)
	stdAuthRe    = regexp.MustCompile(`^authority:\s*(\S+)`)
	stdRepoRe    = regexp.MustCompile(`^repo:\s*(\S+)`)
)

var validAuthorities = map[string]bool{"may-rule": true, "propose": true, "escalate": true}

func standardsPath() string { return homePath("operator", "standards.md") }

func parseStandards(text string) []Standard {
	var out []Standard
	section := ""
	for _, line := range splitLines(text) {
		if m := stdSectionRe.FindStringSubmatch(line); m != nil {
			section = strings.ToLower(m[1])
			continue
		}
		if m := stdRuleRe.FindStringSubmatch(line); m != nil {
			out = append(out, Standard{ID: m[1], Title: strings.TrimSpace(m[2]), Section: section})
			continue
		}
		if m := stdAuthRe.FindStringSubmatch(line); m != nil && len(out) > 0 && out[len(out)-1].Authority == "" {
			out[len(out)-1].Authority = m[1]
		}
		if m := stdRepoRe.FindStringSubmatch(line); m != nil && len(out) > 0 && out[len(out)-1].Repo == "" {
			out[len(out)-1].Repo = m[1]
		}
	}
	return out
}

func loadStandards() []Standard {
	data, err := os.ReadFile(standardsPath())
	if err != nil {
		return nil
	}
	return parseStandards(string(data))
}

func findStandard(id string) *Standard {
	for _, s := range loadStandards() {
		if strings.EqualFold(s.ID, id) {
			s := s
			return &s
		}
	}
	return nil
}

// setStandardAuthority rewrites the first authority: line after the rule's heading.
func setStandardAuthority(text, id, auth string) (string, error) {
	lines := strings.Split(normalizeNewlines(text), "\n")
	in := false
	for i, line := range lines {
		if m := stdRuleRe.FindStringSubmatch(line); m != nil {
			if in {
				break
			}
			in = strings.EqualFold(m[1], id)
			continue
		}
		if in && stdAuthRe.MatchString(line) {
			lines[i] = "authority: " + auth
			return strings.Join(lines, "\n"), nil
		}
	}
	if !in {
		return "", fmt.Errorf("%s is not in operator/standards.md", id)
	}
	return "", fmt.Errorf("%s has no authority: line", id)
}

// appendStandard adds OS-<max+1> under Learned, creating the section if missing; repo scopes it to one repo.
func appendStandard(text, title, rule, why, auth, repo string) (string, string) {
	text = normalizeNewlines(text)
	max := 0
	for _, s := range parseStandards(text) {
		if n, err := strconv.Atoi(strings.TrimPrefix(s.ID, "OS-")); err == nil && n > max {
			max = n
		}
	}
	id := fmt.Sprintf("OS-%d", max+1)
	hasLearned := false
	for _, line := range strings.Split(text, "\n") {
		if m := stdSectionRe.FindStringSubmatch(line); m != nil && strings.EqualFold(m[1], "learned") {
			hasLearned = true
		}
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(text, "\n"))
	if !hasLearned {
		b.WriteString("\n\n# Learned standards\n")
	}
	fmt.Fprintf(&b, "\n## %s — %s\nauthority: %s\n", id, title, auth)
	if repo != "" {
		fmt.Fprintf(&b, "repo: %s\n", repo)
	}
	fmt.Fprintf(&b, "\n%s\n", rule)
	if why != "" {
		fmt.Fprintf(&b, "\n**Why:** %s\n", why)
	}
	return b.String(), id
}

var (
	citeOSRe    = regexp.MustCompile(`OS-\d+`)
	citeHouseRe = regexp.MustCompile(`(?i)house-style\s*§\s*(\d+)`)
	citeDecRe   = regexp.MustCompile(`\bd-\d+\b`)
)

// checkOperatorCitation verifies the citation kinds the program can check; anything else passes on trust.
// repo is the repo of the lane being answered; "" (a cross-lane decision) can't rest on a repo-scoped standard.
func checkOperatorCitation(cite, repo string) error {
	var problems []string
	for _, id := range citeOSRe.FindAllString(cite, -1) {
		s := findStandard(id)
		switch {
		case s == nil:
			problems = append(problems, id+" is not in operator/standards.md")
		case s.Authority != "may-rule":
			problems = append(problems, fmt.Sprintf("%s is %q: escalate to %s with it as your proposed answer", id, s.Authority, cfgUser()))
		case s.Repo != "" && s.Repo != repo:
			problems = append(problems, fmt.Sprintf("%s applies only to %s", id, s.Repo))
		}
	}
	for _, m := range citeHouseRe.FindAllStringSubmatch(cite, -1) {
		if err := checkHouseStyleSection(m[1]); err != nil {
			problems = append(problems, err.Error())
		}
	}
	for _, id := range citeDecRe.FindAllString(cite, -1) {
		var d Decision
		switch err := readRecord("decisions", id, &d); {
		case err != nil:
			problems = append(problems, id+": no decision "+id)
		case !d.Approved:
			problems = append(problems, id+" isn't approved")
		case d.State != "active":
			problems = append(problems, id+" is retired")
		}
	}
	if len(problems) > 0 {
		return errors.New("citation refused: " + strings.Join(problems, "; "))
	}
	return nil
}

func checkHouseStyleSection(n string) error {
	p := cfgHouseStyle()
	if p == "" {
		return errors.New("house-style §" + n + ": no house style configured")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return errors.New("house-style §" + n + ": house style file unreadable")
	}
	re := regexp.MustCompile(`^##\s*` + n + `\s*[—–-]`)
	for _, line := range splitLines(string(data)) {
		if re.MatchString(line) {
			return nil
		}
	}
	return errors.New("house style has no §" + n)
}

// resolveAuthor implements §13: who an answer or decision is attributed to.
func resolveAuthor(isOp bool, by, cite, relayed string, relayedSet bool, repo string) (string, error) {
	if !isOp {
		if relayedSet {
			return "", errors.New("--relayed is only for Operator recording the human's words")
		}
		return normalizeBy(by), nil
	}
	if relayedSet {
		if strings.TrimSpace(relayed) == "" {
			return "", errors.New("--relayed needs the human's exact words")
		}
		return "human", nil
	}
	if cite == "" {
		return "", errors.New("Operator needs --cite to decide on its own; if answered in chat, pass --relayed \"<their exact words>\"")
	}
	if err := checkOperatorCitation(cite, repo); err != nil {
		return "", err
	}
	return "operator", nil
}
