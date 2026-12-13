package main

import (
	"testing"

	"golang.org/x/tools/go/analysis"
)

// TestAnalyzers: the passes are valid together (names unique, facts registered once), which a
// pass added later must keep.
func TestAnalyzers(t *testing.T) {
	t.Parallel()
	if err := analysis.Validate(analyzers()); err != nil {
		t.Fatal(err)
	}
}
