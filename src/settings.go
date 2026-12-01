package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var repoNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

var plainSettingKeys = []string{"user", "branch_prefix", "branch_format", "pr_format", "house_style", "knowledge", "workspace_md",
	"domain_note", "headroom", "writable.add", "writable.rm", "model.<role>", "skills.<role>", "checks.<repo>", "repo.<name>", "pods"}

func settingKeysHelp() string { return strings.Join(plainSettingKeys, ", ") }

// currentSetting renders a key's current value for a proposal's `before`.
func currentSetting(key string) string {
	c := loadConfig()
	switch {
	case key == "user":
		return c.User
	case key == "branch_prefix":
		return c.BranchPrefix
	case key == "branch_format":
		return c.BranchFormat
	case key == "pr_format":
		return c.PRFormat
	case key == "house_style":
		return c.HouseStyle
	case key == "knowledge":
		return c.Knowledge
	case key == "workspace_md":
		return c.WorkspaceMD
	case key == "domain_note":
		return c.DomainNote
	case key == "headroom":
		if c.Headroom == nil {
			return ""
		}
		if *c.Headroom {
			return "on"
		}
		return "off"
	case key == "writable.add" || key == "writable.rm":
		return strings.Join(c.OperatorWrites, ", ")
	case strings.HasPrefix(key, "model."):
		return c.Models[key[6:]]
	case strings.HasPrefix(key, "skills."):
		return strings.Join(c.Skills[key[7:]], ",")
	case strings.HasPrefix(key, "checks."):
		if rc, ok := c.Checks[key[7:]]; ok {
			b, _ := json.Marshal(rc)
			return string(b)
		}
	case strings.HasPrefix(key, "repo."):
		p, _ := repoPath(key[5:])
		return p
	case key == "pods":
		return strconv.Itoa(len(slots()))
	}
	return ""
}

// setConfigField applies a config-backed key to c, validating it.
func setConfigField(c *Config, key, value string, pendingRepos map[string]bool) error {
	pathKey := func(dst *string) error {
		if value == "" {
			*dst = ""
			return nil
		}
		if !fileExists(expandPath(value)) {
			return fmt.Errorf("%s: %s doesn't exist", key, value)
		}
		*dst = value
		return nil
	}
	switch {
	case key == "user" || key == "branch_prefix":
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s can't be cleared", key)
		}
		if key == "user" {
			c.User = value
		} else {
			c.BranchPrefix = value
		}
	case key == "branch_format":
		if value != "" {
			if err := validBranchFormat(value); err != nil {
				return err
			}
		}
		c.BranchFormat = value
	case key == "pr_format":
		return pathKey(&c.PRFormat)
	case key == "house_style":
		return pathKey(&c.HouseStyle)
	case key == "knowledge":
		return pathKey(&c.Knowledge)
	case key == "workspace_md":
		return pathKey(&c.WorkspaceMD)
	case key == "domain_note":
		c.DomainNote = value
	case key == "headroom":
		switch strings.ToLower(value) {
		case "":
			c.Headroom = nil
		case "on", "true", "1":
			v := true
			c.Headroom = &v
		case "off", "false", "0":
			v := false
			c.Headroom = &v
		default:
			return errors.New("headroom is on, off, or empty to detect")
		}
	case key == "writable.add":
		p, err := checkWritableDir(value)
		if err != nil {
			return err
		}
		c.OperatorWrites = appendUnique(c.OperatorWrites, p)
	case key == "writable.rm":
		p := normPath(value, "")
		var keep []string
		for _, w := range c.OperatorWrites {
			if !pathEq(normPath(w, ""), p) {
				keep = append(keep, w)
			}
		}
		c.OperatorWrites = keep
	case strings.HasPrefix(key, "model."):
		role := key[6:]
		if !roleKnown(role) {
			return fmt.Errorf("unknown role %q", role)
		}
		if c.Models == nil {
			c.Models = map[string]string{}
		}
		if value == "" || value == "default" {
			delete(c.Models, role)
			return nil
		}
		if err := validModel(value); err != nil {
			return err
		}
		c.Models[role] = value
	case strings.HasPrefix(key, "skills."):
		role := key[7:]
		if !roleKnown(role) {
			return fmt.Errorf("unknown role %q", role)
		}
		installed := installedSkills()
		var names []string
		for _, n := range strings.Split(value, ",") {
			n = strings.TrimPrefix(strings.TrimSpace(n), "/")
			if n == "" {
				continue
			}
			if _, ok := installed[n]; !ok {
				return fmt.Errorf("skill %q isn't installed", n)
			}
			names = append(names, n)
		}
		if c.Skills == nil {
			c.Skills = map[string][]string{}
		}
		if len(names) == 0 {
			delete(c.Skills, role)
		} else {
			c.Skills[role] = names
		}
	case strings.HasPrefix(key, "checks."):
		repo := key[7:]
		if !pendingRepos[repo] {
			if _, err := repoPath(repo); err != nil {
				return err
			}
		}
		if c.Checks == nil {
			c.Checks = map[string]RepoChecks{}
		}
		if value == "" {
			delete(c.Checks, repo)
			return nil
		}
		rc, err := parseRepoChecks(value)
		if err != nil {
			return err
		}
		c.Checks[repo] = rc
	default:
		return fmt.Errorf("unknown setting %q; keys: %s", key, settingKeysHelp())
	}
	return nil
}

func parseRepoChecks(value string) (RepoChecks, error) {
	var rc RepoChecks
	dec := json.NewDecoder(strings.NewReader(value))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rc); err != nil {
		return rc, fmt.Errorf("checks must be RepoChecks JSON ({\"setup\":[…],\"checks\":[{\"name\",\"run\",\"mirrors\"}],\"notes\"}): %v", err)
	}
	return rc, validateRepoChecks(rc)
}

func validateRepoChecks(rc RepoChecks) error {
	if len(rc.Checks) == 0 {
		return errors.New("checks need at least one check")
	}
	seen := map[string]bool{}
	for _, c := range rc.Checks {
		if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Run) == "" {
			return errors.New("each check needs a name and a run")
		}
		if seen[c.Name] {
			return fmt.Errorf("duplicate check name %q", c.Name)
		}
		seen[c.Name] = true
		if strings.ContainsAny(c.Run, "\r\n") {
			return fmt.Errorf("check %q: run must be a single line", c.Name)
		}
	}
	for _, s := range rc.Setup {
		if strings.ContainsAny(s, "\r\n") {
			return errors.New("each setup step must be a single line")
		}
	}
	return nil
}

func validateRepoEntry(name, path string) error {
	if !repoNameRe.MatchString(name) {
		return fmt.Errorf("repo name %q must match %s", name, repoNameRe)
	}
	if path == "" {
		lanes, _ := loadLanes()
		for _, l := range lanes {
			if l.Repo == name && l.inFlight() {
				return fmt.Errorf("lane %s still uses repo %s", l.Name, name)
			}
		}
		return nil
	}
	p := expandPath(path)
	if !filepath.IsAbs(p) {
		return fmt.Errorf("repo path must be absolute: %s", path)
	}
	if !fileExists(filepath.Join(p, ".git")) {
		return fmt.Errorf("%s isn't a git clone", path)
	}
	if out, err := runGit(p, "remote", "get-url", "origin"); err != nil || out == "" {
		return fmt.Errorf("%s has no origin remote", path)
	}
	return nil
}

// validateSetting checks a key/value without changing anything.
func validateSetting(key, value string, pendingRepos map[string]bool) error {
	switch {
	case strings.HasPrefix(key, "repo."):
		return validateRepoEntry(key[5:], value)
	case key == "pods":
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 16 {
			return errors.New("pods must be a count from 1 to 16")
		}
		return nil
	}
	c := *loadConfig()
	c.Models, c.Skills, c.Checks = cloneMap(c.Models), cloneSkills(c.Skills), cloneChecks(c.Checks)
	return setConfigField(&c, key, value, pendingRepos)
}

// applySetting validates again and makes the change.
func applySetting(key, value string) error {
	switch {
	case strings.HasPrefix(key, "repo."):
		name := key[5:]
		if err := validateRepoEntry(name, value); err != nil {
			return err
		}
		repos, err := loadRepos()
		if err != nil {
			return err
		}
		var out []repoEntry
		for _, r := range repos {
			if r.Name != name {
				out = append(out, r)
			}
		}
		if value != "" {
			out = append(out, repoEntry{Name: name, Path: expandPath(value)})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return saveRepos(out)
	case key == "pods":
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 16 {
			return errors.New("pods must be a count from 1 to 16")
		}
		_, err = fieldsInit(n)
		return err
	}
	c := *loadConfig()
	c.Models, c.Skills, c.Checks = cloneMap(c.Models), cloneSkills(c.Skills), cloneChecks(c.Checks)
	if err := setConfigField(&c, key, value, nil); err != nil {
		return err
	}
	return saveConfig(&c)
}

func cloneMap(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneSkills(m map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range m {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func cloneChecks(m map[string]RepoChecks) map[string]RepoChecks {
	out := map[string]RepoChecks{}
	for k, v := range m {
		out[k] = v
	}
	return out
}
