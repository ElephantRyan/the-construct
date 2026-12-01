// Command build compiles bin/construct and creates the operator entry point:
// a symlink on Linux and macOS, a one-line operator.cmd shim on Windows. Run it with `go run ./tools/build`.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func main() {
	if err := os.MkdirAll("bin", 0o755); err != nil {
		fail(err)
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	out := filepath.Join("bin", "construct"+exe)
	cmd := exec.Command("go", "build", "-o", out, "./src")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fail(err)
	}
	if runtime.GOOS == "windows" {
		shim := "@\"%~dp0construct.exe\" operator %*\r\n"
		if err := os.WriteFile(filepath.Join("bin", "operator.cmd"), []byte(shim), 0o644); err != nil {
			fail(err)
		}
	} else {
		link := filepath.Join("bin", "operator")
		_ = os.Remove(link)
		if err := os.Symlink("construct", link); err != nil {
			fail(err)
		}
	}
	abs, _ := filepath.Abs("bin")
	fmt.Printf("Built %s. Put %s on your PATH, then run: construct setup --agent  (or just: operator)\n", out, abs)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "build:", err)
	os.Exit(1)
}
