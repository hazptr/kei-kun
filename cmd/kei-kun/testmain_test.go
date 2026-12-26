package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain gives the tests a temporary directory of their own and fails them when a bot under test
// served the CLI's socket at its default path there: outside a test run that is the path of a bot run
// by hand on this machine.
func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "kk")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }() // a leftover does no harm
	if err := os.Setenv("TMPDIR", dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	code := m.Run()
	if _, err := os.Lstat(filepath.Join(dir, "kei-kun")); err == nil {
		fmt.Fprintln(os.Stderr, "a test served the CLI's default socket: set its CLISocket")
		return 1
	}
	return code
}
