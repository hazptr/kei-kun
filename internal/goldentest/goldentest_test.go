package goldentest_test

import (
	"testing"

	"github.com/hazptr/kei-kun/internal/goldentest"
)

// recorder notes a failure instead of failing the test.
type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Errorf(string, ...any) { r.failed = true }

// TestCheck: the file's text passes, any other fails the test.
func TestCheck(t *testing.T) {
	t.Setenv("GOLDEN_UPDATE", "")
	if !goldentest.Check(t, "check.golden", "text\n") {
		t.Error("the same text differs")
	}
	r := &recorder{TB: t}
	if goldentest.Check(r, "check.golden", "text") || !r.failed {
		t.Error("another text passed")
	}
}
