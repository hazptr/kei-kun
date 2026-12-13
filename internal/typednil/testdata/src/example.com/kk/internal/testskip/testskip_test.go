package testskip

import "fmt"

type fakeErr struct{}

func (*fakeErr) Error() string { return "fake" }

func notFound() *fakeErr { return nil }

func wrap() error {
	var e *fakeErr
	return fmt.Errorf("x: %w", e)
}

var _ = wrap
var _ = notFound
