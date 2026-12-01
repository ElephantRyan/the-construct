package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type Check struct {
	Name    string `json:"name"`
	Run     string `json:"run"`
	Mirrors string `json:"mirrors,omitempty"`
}

type RepoChecks struct {
	Setup  []string `json:"setup,omitempty"`
	Checks []Check  `json:"checks"`
	Notes  string   `json:"notes,omitempty"`
}

type Config struct {
	User           string                `json:"user,omitempty"`
	BranchPrefix   string                `json:"branch_prefix,omitempty"`
	BranchFormat   string                `json:"branch_format,omitempty"`
	PRFormat       string                `json:"pr_format,omitempty"`
	WorkspaceMD    string                `json:"workspace_md,omitempty"`
	HouseStyle     string                `json:"house_style,omitempty"`
	Knowledge      string                `json:"knowledge,omitempty"`
	DomainNote     string                `json:"domain_note,omitempty"`
	Headroom       *bool                 `json:"headroom,omitempty"`
	Models         map[string]string     `json:"models,omitempty"`
	Skills         map[string][]string   `json:"skills,omitempty"`
	OperatorWrites []string              `json:"operator_writes,omitempty"`
	Checks         map[string]RepoChecks `json:"checks,omitempty"`
}

var cachedConfig *Config

func configPath() string { return homePath("config.json") }

func configExists() bool { return fileExists(configPath()) }

// loadConfig reads config.json once per process; a missing file is an empty config.
func loadConfig() *Config {
	if cachedConfig != nil {
		return cachedConfig
	}
	c := &Config{}
	if err := readJSONFile(configPath(), c); err != nil && !errors.Is(err, errNotFound) {
		fmt.Fprintf(os.Stderr, "construct: warning: config.json unreadable (%v); using defaults\n", err)
		c = &Config{}
	}
	cachedConfig = c
	return c
}

func saveConfig(c *Config) error {
	cachedConfig = c
	return writeJSONFile(configPath(), c)
}

func resetConfigCache() { cachedConfig = nil }

func osUser() string {
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return os.Getenv("USERNAME")
}

func gitUserFirstName() string {
	out, err := exec.Command("git", "config", "user.name").Output()
	if err != nil {
		return ""
	}
	f := strings.Fields(string(out))
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

func cfgUser() string {
	if v := os.Getenv("CONSTRUCT_USER"); v != "" {
		return v
	}
	if v := loadConfig().User; v != "" {
		return v
	}
	if v := gitUserFirstName(); v != "" {
		return v
	}
	if v := osUser(); v != "" {
		return v
	}
	return "you"
}

func cfgBranchPrefix() string {
	if v := os.Getenv("CONSTRUCT_BRANCH_PREFIX"); v != "" {
		return v
	}
	if v := loadConfig().BranchPrefix; v != "" {
		return v
	}
	if v := osUser(); v != "" {
		return v
	}
	return "construct"
}

func cfgBranchFormat() string {
	if v := os.Getenv("CONSTRUCT_BRANCH_FORMAT"); v != "" {
		return v
	}
	if v := loadConfig().BranchFormat; v != "" {
		return v
	}
	return "{prefix}/{lane}"
}

func validBranchFormat(f string) error {
	if !strings.Contains(f, "{lane}") && !strings.Contains(f, "{ticket}") {
		return errors.New("branch format needs {lane} or {ticket}")
	}
	return nil
}

func laneBranch(lane, ticket string) string {
	if ticket == "" {
		ticket = lane
	}
	r := strings.NewReplacer("{prefix}", cfgBranchPrefix(), "{lane}", lane, "{ticket}", ticket)
	return r.Replace(cfgBranchFormat())
}

func cfgPath(envName, val string) string {
	if envName != "" {
		if v := os.Getenv(envName); v != "" {
			return expandPath(v)
		}
	}
	if val == "" {
		return ""
	}
	return expandPath(val)
}

func cfgWorkspaceMD() string { return cfgPath("CONSTRUCT_WORKSPACE_MD", loadConfig().WorkspaceMD) }
func cfgHouseStyle() string  { return cfgPath("CONSTRUCT_HOUSE_STYLE", loadConfig().HouseStyle) }
func cfgKnowledge() string   { return cfgPath("", loadConfig().Knowledge) }

// cfgPRFormat only counts when the file exists.
func cfgPRFormat() string {
	p := cfgPath("", loadConfig().PRFormat)
	if p == "" || !fileExists(p) {
		return ""
	}
	return p
}

func cfgHeadroom() bool {
	switch os.Getenv("CONSTRUCT_HEADROOM") {
	case "0":
		return false
	case "1":
		return true
	}
	if h := loadConfig().Headroom; h != nil {
		return *h
	}
	_, err := exec.LookPath("headroom")
	return err == nil
}

func cfgHeadroomURL() string {
	if v := os.Getenv("CONSTRUCT_HEADROOM_URL"); v != "" {
		return v
	}
	return "http://127.0.0.1:8787"
}

func cfgOperatorWrites() []string {
	var out []string
	for _, p := range loadConfig().OperatorWrites {
		out = append(out, normPath(p, ""))
	}
	return out
}

func claudeConfigDir() string {
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		return normPath(v, "")
	}
	return normPath("~/.claude", "")
}

func podsDir() string {
	if v := os.Getenv("CONSTRUCT_PODS_DIR"); v != "" {
		return normPath(v, constructHome())
	}
	return homePath("fields", "pods")
}

func workerPermissionMode() string {
	if v := os.Getenv("CONSTRUCT_WORKER_PERMISSION_MODE"); v != "" {
		return v
	}
	return "auto"
}
