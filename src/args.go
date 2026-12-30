package main

import "strings"

var boolFlags = map[string]bool{
	"local": true, "abandon": true, "json": true, "yes": true, "watch": true, "all": true,
	"attachable": true, "skip": true, "clear": true, "wait": true, "follow": true, "takeover": true,
}

type Args struct {
	Pos   []string
	Flags map[string][]string
	Bools map[string]bool
	Rest  []string
}

// parseArgs accepts positionals and flags in any order; --k=v and --k v both work; everything after a bare -- is passed through.
func parseArgs(argv []string) Args {
	a := Args{Flags: map[string][]string{}, Bools: map[string]bool{}}
	for i := 0; i < len(argv); i++ {
		t := argv[i]
		if t == "--" {
			a.Rest = append(a.Rest, argv[i+1:]...)
			break
		}
		if !strings.HasPrefix(t, "--") || len(t) == 2 {
			a.Pos = append(a.Pos, t)
			continue
		}
		name, val, hasEq := strings.Cut(t[2:], "=")
		if boolFlags[name] && !hasEq {
			a.Bools[name] = true
			continue
		}
		if !hasEq {
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "--") {
				val = argv[i+1]
				i++
			}
		}
		a.Flags[name] = append(a.Flags[name], val)
	}
	return a
}

func (a Args) Get(name string) string {
	v := a.Flags[name]
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

func (a Args) All(name string) []string { return a.Flags[name] }

// CSV collects a repeatable flag and also splits each value on commas.
func (a Args) CSV(name string) []string {
	var out []string
	for _, v := range a.Flags[name] {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (a Args) Has(name string) bool {
	if a.Bools[name] {
		return true
	}
	_, ok := a.Flags[name]
	return ok
}

func (a Args) Bool(name string) bool { return a.Bools[name] }

func (a Args) Arg(i int) string {
	if i < len(a.Pos) {
		return a.Pos[i]
	}
	return ""
}
