package main

import (
	"fmt"
	"regexp"
	"strings"
)

func cleanGlob(p string) string {
	p = strings.TrimPrefix(strings.ReplaceAll(p, `\`, "/"), "./")
	return strings.TrimSuffix(p, "/")
}

func hasWildcard(p string) bool { return strings.ContainsAny(p, "*?") }

// globMatch matches routing patterns: plain patterns match the path or anything beneath; ** crosses directories; * and ? stay in one segment.
func globMatch(pattern, path string) bool {
	pattern, path = cleanGlob(pattern), cleanGlob(path)
	if !hasWildcard(pattern) {
		return path == pattern || strings.HasPrefix(path, pattern+"/")
	}
	return globRegexp(pattern).MatchString(path)
}

var globCache = map[string]*regexp.Regexp{}

func globRegexp(pattern string) *regexp.Regexp {
	if re, ok := globCache[pattern]; ok {
		return re
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '*' && strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case c == '*' && strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re := regexp.MustCompile(b.String())
	globCache[pattern] = re
	return re
}

func literalPrefix(p string) string {
	p = cleanGlob(p)
	if i := strings.IndexAny(p, "*?"); i >= 0 {
		return p[:i]
	}
	return p
}

// globsOverlap is conservative: one literal prefix is a prefix of the other.
func globsOverlap(a, b string) bool {
	pa, pb := literalPrefix(a), literalPrefix(b)
	return strings.HasPrefix(pa, pb) || strings.HasPrefix(pb, pa)
}

// route adds a delivery to each eligible lane; it returns the lanes newly delivered to.
func route(d *Decision, lanes []Lane, explicit []string, changed map[string][]string) []string {
	var added []string
	for _, l := range lanes {
		if !l.inFlight() || l.isReview() || l.Name == d.FromLane || d.delivery(l.Name) != nil {
			continue
		}
		reason := ""
		switch {
		case len(explicit) > 0:
			for _, e := range explicit {
				if e == l.Name {
					reason = "explicitly addressed"
				}
			}
		case len(d.Affects) == 0:
			reason = "decision has no declared scope; delivered to every in-flight lane"
		default:
			reason = matchReason(d.Affects, l.Areas, changed[l.Name])
		}
		if reason != "" {
			d.Deliveries = append(d.Deliveries, Delivery{Lane: l.Name, Reason: reason})
			added = append(added, l.Name)
		}
	}
	return added
}

func matchReason(affects, areas, changed []string) string {
	for _, f := range changed {
		for _, g := range affects {
			if globMatch(g, f) {
				return fmt.Sprintf("changed file %s matches %s", f, g)
			}
		}
	}
	for _, a := range areas {
		for _, g := range affects {
			if globsOverlap(a, g) {
				return fmt.Sprintf("lane area %s overlaps %s", a, g)
			}
		}
	}
	return ""
}
