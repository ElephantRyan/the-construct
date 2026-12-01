package main

import (
	"fmt"
	"sort"
)

func printHelp() {
	fmt.Println("construct — orchestrate Claude Code agents across your repos")
	fmt.Println()
	fmt.Println("W = worker may run it, O = Operator, H = human only.")
	fmt.Println()
	names := make([]string, 0, len(commands))
	for n, c := range commands {
		if c.usage != "" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Printf("  %s\n", commands[n].usage)
	}
}
