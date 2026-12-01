package main

import (
	"errors"
	"fmt"
	"strings"
)

func init() {
	register("models", "models [set <role> <model> | unset <role>]   list: any; set/unset: H", cmdModels)
}

// resolveModel implements §17; it returns the model ("" = Claude Code's default) and where it came from.
func resolveModel(role, override string) (string, string) {
	if override != "" {
		return override, "override"
	}
	if m := loadConfig().Models[role]; m != "" {
		return m, "config"
	}
	if m := roleFrontmatterModel(role); m != "" {
		return m, "agents/" + role + ".md"
	}
	if role != "operator" {
		if m, _ := resolveModel("operator", ""); m != "" {
			return m, "Operator's model"
		}
	}
	return "", "Claude Code default"
}

func cmdModels(a Args) error {
	switch a.Arg(0) {
	case "":
		for _, r := range allRoles() {
			m, src := resolveModel(r, "")
			fmt.Printf("  %-12s %-28s (%s)\n", r, firstNonEmpty(m, "default"), src)
		}
		lanes, _ := loadLanes()
		for _, l := range lanes {
			if l.inFlight() && l.Model != "" {
				fmt.Printf("  lane %-7s %-28s (lane override)\n", l.Name, l.Model)
			}
		}
		return nil
	case "set", "unset":
		if err := requireHuman("models " + a.Arg(0)); err != nil {
			return err
		}
		role, model := a.Arg(1), a.Arg(2)
		if !roleKnown(role) {
			return fmt.Errorf("unknown role %q (roles: %s)", role, strings.Join(allRoles(), ", "))
		}
		c := *loadConfig()
		if c.Models == nil {
			c.Models = map[string]string{}
		}
		event := "model.unset"
		if a.Arg(0) == "set" {
			if err := validModel(model); err != nil {
				return err
			}
			c.Models[role] = model
			event = "model.set"
		} else {
			delete(c.Models, role)
		}
		if err := saveConfig(&c); err != nil {
			return err
		}
		m, src := resolveModel(role, "")
		fmt.Printf("%s now uses %s (%s)\n", role, firstNonEmpty(m, "default"), src)
		return appendEvent(event, map[string]any{"role": role, "model": model})
	}
	return errors.New("usage: models [set <role> <model> | unset <role>]")
}

func roleKnown(role string) bool {
	for _, r := range allRoles() {
		if r == role {
			return true
		}
	}
	return false
}
