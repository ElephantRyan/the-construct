package main

import "strings"

// normalizeBy maps every spelling of the human to "human".
func normalizeBy(by string) string {
	b := strings.TrimSpace(by)
	if b == "" || strings.EqualFold(b, "human") || strings.EqualFold(b, cfgUser()) {
		return "human"
	}
	return b
}

func displayBy(by string, relayed bool) string {
	if by == "human" {
		name := cfgUser()
		if relayed {
			return name + " via Operator"
		}
		return name
	}
	return by
}
