package db_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// rollbackFrom is the first migration the rollback steps take back.
const rollbackFrom = 70

// TestRollbackSteps: docs/operations.md's rollback steps take back every migration from rollbackFrom on,
// newest first, name those with nothing to take back, and remove the numbers of all: one left out stops
// the bot at the next upgrade.
func TestRollbackSteps(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "operations.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, steps, _ := strings.Cut(string(doc), "\n### Rolling back\n")
	steps, _, _ = strings.Cut(steps, "\n## ")

	files, err := filepath.Glob(filepath.Join("migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	last := 0
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".sql")
		number, _, _ := strings.Cut(name, "_")
		v, err := strconv.Atoi(number)
		if err != nil {
			t.Fatal(err)
		}
		if v < rollbackFrom {
			continue
		}
		last = max(last, v)
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		_, down, _ := strings.Cut(string(b), "-- +goose Down")
		if undo := strings.TrimSpace(stripComments(down)); undo != "" && undo != "SELECT 1;" {
			want = append(want, name)
		} else if !strings.Contains(steps, "`"+number+"`") {
			t.Errorf("%s, with nothing to take back, isn't named", name)
		}
	}
	slices.Sort(want)
	slices.Reverse(want)

	loop := regexp.MustCompile(`(?s)for m in (.*?); do`).FindStringSubmatch(steps)
	if loop == nil {
		t.Fatal("no loop over the migrations")
	}
	if got := strings.Fields(strings.ReplaceAll(loop[1], "\\\n", " ")); !slices.Equal(got, want) {
		t.Errorf("the loop takes back %v, want %v", got, want)
	}
	if r := fmt.Sprintf("BETWEEN %d AND %d;", rollbackFrom, last); !strings.Contains(steps, r) {
		t.Errorf("the range isn't %s", r)
	}
}
