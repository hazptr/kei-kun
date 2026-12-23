// Package shadowlogtest is a shadow log for tests of the modules that write to one.
package shadowlogtest

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// Log keeps the entries recorded, as the module gave them. The zero value is ready.
type Log struct {
	mu      sync.Mutex
	entries []shadowlog.Entry
}

// Record implements the modules' shadow log.
func (l *Log) Record(_ context.Context, e shadowlog.Entry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, e)
}

// Take is the entries recorded since the last Take.
func (l *Log) Take() []shadowlog.Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := slices.Clone(l.entries)
	l.entries = nil
	return out
}

// AnyMessage matches any message but none, as the Message of an entry wanted.
const AnyMessage = ^snowflake.ID(0)

// Want fails tb unless the entries recorded since the last Take are exactly want, and takes them.
func (l *Log) Want(tb testing.TB, want ...shadowlog.Entry) {
	tb.Helper()
	got := l.Take()
	for i := range min(len(got), len(want)) {
		if want[i].Message == AnyMessage && got[i].Message != 0 {
			got[i].Message = AnyMessage
		}
	}
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		tb.Errorf("shadow log\n got %+v\nwant %+v", got, want)
	}
}
