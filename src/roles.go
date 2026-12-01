package main

import (
	"errors"
	"os"
)

func inWorker() bool     { return os.Getenv("CONSTRUCT_LANE") != "" }
func isOperator() bool   { return os.Getenv("CONSTRUCT_ROLE") == "operator" }
func workerLane() string { return os.Getenv("CONSTRUCT_LANE") }

// inAgent is true inside any Construct-launched session (worker, Operator, setup agent).
func inAgent() bool { return inWorker() || os.Getenv("CONSTRUCT_ROLE") != "" }

func refuseInWorker(what string) error {
	if inWorker() {
		return errors.New(what + " is not for workers; ask Operator instead (construct ask)")
	}
	return nil
}

// requireHuman refuses inside any Construct session.
func requireHuman(what string) error {
	if inAgent() {
		return errors.New(what + " is for the human only")
	}
	return nil
}

// requireHumanOrRelayed allows Operator only when it records the human's exact words.
func requireHumanOrRelayed(what string, a Args) (string, error) {
	if inWorker() || (inAgent() && !isOperator()) {
		return "", errors.New(what + " is for the human only")
	}
	if isOperator() {
		r := a.Get("relayed")
		if r == "" {
			return "", errors.New(what + " is for the human; if they said yes in chat, pass --relayed \"<their exact words>\"")
		}
		return r, nil
	}
	if a.Has("relayed") {
		return "", errors.New("--relayed is only for Operator recording the human's words")
	}
	return "", nil
}

func requireWorker(what string) (string, error) {
	l := workerLane()
	if l == "" {
		return "", errors.New(what + " runs inside a worker session (CONSTRUCT_LANE is not set)")
	}
	return l, nil
}
