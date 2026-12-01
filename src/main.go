package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// exitError carries a specific exit code out of a command.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

type command struct {
	usage string
	run   func(Args) error
}

var commands = map[string]command{}

func register(name, usage string, run func(Args) error) {
	commands[name] = command{usage: usage, run: run}
}

func main() {
	argv := os.Args[1:]
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"))
	if base == "operator" {
		argv = append([]string{"operator"}, argv...)
	}
	os.Exit(run(argv))
}

func run(argv []string) int {
	if len(argv) == 0 || argv[0] == "help" || argv[0] == "--help" || argv[0] == "-h" {
		printHelp()
		return 0
	}
	name, rest := argv[0], argv[1:]
	// two-word commands ("lane new", "setup scan") register as "lane new"
	if len(rest) > 0 {
		if c, ok := commands[name+" "+rest[0]]; ok {
			return finish(c.run(parseArgs(rest[1:])))
		}
	}
	c, ok := commands[name]
	if !ok {
		fmt.Fprintf(os.Stderr, "construct: unknown command %q (run `construct help`)\n", name)
		return 1
	}
	return finish(c.run(parseArgs(rest)))
}

func finish(err error) int {
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.msg != "" {
			fmt.Fprintln(os.Stderr, ee.msg)
		}
		return ee.code
	}
	fmt.Fprintf(os.Stderr, "construct: %v\n", err)
	return 1
}
