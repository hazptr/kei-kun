package logtest_test

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/hazptr/kei-kun/internal/logtest"
)

// TestLog: a record is kept with its attributes, a group's and its logger's, and found by message
// and level.
func TestLog(t *testing.T) {
	t.Parallel()
	l := &logtest.Log{}
	log := slog.New(l)
	failed := l.Logged("failed")
	log.Info("started", slog.Int("n", 1))
	select {
	case <-failed:
		t.Fatal("told of a record not logged")
	default:
	}
	log.With(slog.String("module", "m")).Error("failed", slog.Any("err", errors.New("down")),
		slog.Group("route", slog.String("key", "a")))
	<-failed
	<-l.Logged("failed") // logged before the wait

	if got := l.All(); len(got) != 2 || got[0].String() != "INFO started n=1" {
		t.Fatalf("records %v", got)
	}
	got := l.Errors()
	if len(got) != 1 || got[0].String() != "ERROR failed err=down route.key=a module=m" || got[0].Attrs["route.key"] != "a" || got[0].Err == nil {
		t.Errorf("errors %v", got)
	}
	if len(l.Find("failed")) != 1 || len(l.At(slog.LevelError, "")) != 1 || len(l.At(slog.LevelInfo, "failed")) != 0 {
		t.Error("found by the wrong message or level")
	}
}
