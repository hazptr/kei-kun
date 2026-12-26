// Package goldentest compares a test's output with a file in its package's testdata. Test-only.
package goldentest

import (
	"os"
	"path/filepath"
	"testing"
)

// Check compares got with testdata/name and reports whether they match; GOLDEN_UPDATE=1 writes the
// file instead.
func Check(tb testing.TB, name, got string) bool {
	tb.Helper()
	p := filepath.Join("testdata", name)
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
			tb.Fatal(err)
		}
		return true
	}
	want, err := os.ReadFile(p) //nolint:gosec // a name the test gives
	if err != nil {
		tb.Fatalf("%v (GOLDEN_UPDATE=1 writes it)", err)
	}
	if got != string(want) {
		tb.Errorf("%s differs (GOLDEN_UPDATE=1 writes it):\n%s", p, got)
		return false
	}
	return true
}
