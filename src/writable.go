package main

import (
	"errors"
	"fmt"
)

func init() {
	register("writable", "writable [add|rm <dir>]   list: any; change: H", cmdWritable)
}

// checkWritableDir applies the §12.3 refusals for a folder Operator may edit.
func checkWritableDir(dir string) (string, error) {
	p := normPath(dir, "")
	switch {
	case !fileExists(p):
		return "", fmt.Errorf("%s doesn't exist", p)
	case !isDir(p):
		return "", fmt.Errorf("%s isn't a directory", p)
	case pathEq(p, normPath(homeDir(), "")) || isFSRoot(p):
		return "", fmt.Errorf("%s is too broad; pick a notes folder", p)
	}
	ch := normPath(constructHome(), "")
	if within(p, ch) || within(ch, p) {
		return "", fmt.Errorf("%s overlaps the Construct home", p)
	}
	if inGitRepo(p) {
		return "", fmt.Errorf("%s is inside a git repo; code changes go through a lane", p)
	}
	return p, nil
}

func isFSRoot(p string) bool {
	return len(p) <= 3 && (p == "/" || (len(p) >= 2 && p[1] == ':'))
}

func cmdWritable(a Args) error {
	op := a.Arg(0)
	if op == "" {
		ws := loadConfig().OperatorWrites
		if len(ws) == 0 {
			fmt.Println("No writable folders; Operator may edit only home (outside repos), the temp dir and its memory.")
		}
		for _, w := range ws {
			fmt.Println(w)
		}
		return nil
	}
	if err := requireHuman("writable " + op); err != nil {
		return err
	}
	c := *loadConfig()
	switch op {
	case "add":
		p, err := checkWritableDir(a.Arg(1))
		if err != nil {
			return err
		}
		c.OperatorWrites = appendUnique(c.OperatorWrites, p)
		if err := saveConfig(&c); err != nil {
			return err
		}
		fmt.Printf("Operator may now edit %s (its prompt mentions it after the next restart)\n", p)
		return appendEvent("writable.add", map[string]any{"dir": p})
	case "rm":
		p := normPath(a.Arg(1), "")
		var keep []string
		for _, w := range c.OperatorWrites {
			if !pathEq(normPath(w, ""), p) {
				keep = append(keep, w)
			}
		}
		c.OperatorWrites = keep
		if err := saveConfig(&c); err != nil {
			return err
		}
		fmt.Printf("Removed %s\n", p)
		return appendEvent("writable.rm", map[string]any{"dir": p})
	}
	return errors.New("usage: writable [add|rm <dir>]")
}

func appendUnique(xs []string, x string) []string {
	for _, v := range xs {
		if pathEq(v, x) {
			return xs
		}
	}
	return append(xs, x)
}
