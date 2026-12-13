package discordtest_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

// fakeTB records the failures Forbid reports instead of failing the test. Any other
// testing.TB method panics on the nil embedded TB, which shows Forbid started using it.
type fakeTB struct {
	testing.TB

	mu       sync.Mutex
	errs     []string
	cleanups []func()
}

func (*fakeTB) Helper() {}

func (f *fakeTB) Cleanup(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, fn)
}

// cleanup runs the registered cleanups, last first, as testing does.
func (f *fakeTB) cleanup() {
	f.mu.Lock()
	fns := slices.Clone(f.cleanups)
	f.mu.Unlock()
	for _, fn := range slices.Backward(fns) {
		fn()
	}
}

func (f *fakeTB) Errorf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs = append(f.errs, fmt.Sprintf(format, args...))
}

func (f *fakeTB) failures() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.errs)
}

func TestForbid(t *testing.T) {
	t.Parallel()
	allowMember := discordtest.Allow(discordtest.MethodGetMember, "test exception, ADR 0014 G2")
	tests := []struct {
		name  string
		allow []discordtest.Allowed
		// inside runs in the window, after after done.
		inside, after func(r *discordtest.Rest)
		wantFail      []string // substrings, one per failure
		wantMethods   []string
	}{
		{
			name:        "call inside the window fails",
			inside:      func(r *discordtest.Rest) { _ = r.DeleteMessage(1, 2) }, // the fake's error is nil
			wantFail:    []string{"REST call DeleteMessage inside a Forbid window (guild 0, channel 1, message 2, user 0)"},
			wantMethods: []string{discordtest.MethodDeleteMessage},
		},
		{
			name:  "failed call inside the window fails too",
			allow: []discordtest.Allowed{allowMember},
			inside: func(r *discordtest.Rest) {
				r.Fail(discordtest.MethodAddBan, errors.New("refused"))
				_ = r.AddBan(1, 2, 0) // the injected error is what is under test
			},
			wantFail:    []string{"REST call AddBan inside"},
			wantMethods: []string{discordtest.MethodAddBan},
		},
		{
			name:  "allowed call doesn't fail and is recorded",
			allow: []discordtest.Allowed{allowMember},
			inside: func(r *discordtest.Rest) {
				_, _ = r.GetMember(1, 2) // Unknown Member: only the call matters
			},
			wantMethods: []string{discordtest.MethodGetMember},
		},
		{
			name:  "allowance covers only its method",
			allow: []discordtest.Allowed{allowMember},
			inside: func(r *discordtest.Rest) {
				_, _ = r.GetMember(1, 2) // Unknown Member: only the call matters
				_, _ = r.GetUser(2)      // Unknown User: only the call matters
			},
			wantFail:    []string{"REST call GetUser inside"},
			wantMethods: []string{discordtest.MethodGetMember, discordtest.MethodGetUser},
		},
		{
			name:        "call after done doesn't fail",
			after:       func(r *discordtest.Rest) { _ = r.LeaveGuild(1) }, // the fake's error is nil
			wantMethods: []string{discordtest.MethodLeaveGuild},
		},
		{
			name: "call from another goroutine inside the window fails",
			inside: func(r *discordtest.Rest) {
				var wg sync.WaitGroup
				wg.Go(func() { _ = r.RemoveMember(1, 2) }) // the fake's error is nil
				wg.Wait()
			},
			wantFail:    []string{"REST call RemoveMember inside"},
			wantMethods: []string{discordtest.MethodRemoveMember},
		},
		{
			name:        "allowance without a reason fails",
			allow:       []discordtest.Allowed{discordtest.Allow(discordtest.MethodGetMember, "")},
			inside:      func(r *discordtest.Rest) { _, _ = r.GetMember(1, 2) }, // Unknown Member: only the call matters
			wantFail:    []string{`Allow("GetMember", "") needs a method and a reason`, "REST call GetMember inside"},
			wantMethods: []string{discordtest.MethodGetMember},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &discordtest.Rest{}
			tb := &fakeTB{}
			done := r.Forbid(tb, tt.allow...)
			if tt.inside != nil {
				tt.inside(r)
			}
			done()
			done() // a second done is harmless
			if tt.after != nil {
				tt.after(r)
			}
			got := tb.failures()
			if len(got) != len(tt.wantFail) {
				t.Fatalf("failures = %q, want %d matching %q", got, len(tt.wantFail), tt.wantFail)
			}
			for i, want := range tt.wantFail {
				if !strings.Contains(got[i], want) {
					t.Errorf("failure %d = %q, want it to contain %q", i, got[i], want)
				}
			}
			if m := r.Methods(); !slices.Equal(m, tt.wantMethods) {
				t.Errorf("recorded = %v, want %v", m, tt.wantMethods)
			}
		})
	}
}

// TestForbidOneWindow: a second window while one is open fails and changes nothing; once the
// first is done, a new one opens.
func TestForbidOneWindow(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	tb := &fakeTB{}
	done := r.Forbid(tb)
	inner := r.Forbid(tb)
	if got := tb.failures(); len(got) != 1 || !strings.Contains(got[0], "Forbid while a window is open") {
		t.Errorf("failures = %q, want the open window reported", got)
	}
	inner()
	_ = r.DeleteMessage(1, 2) // the fake's error is nil
	if n := len(tb.failures()); n != 2 {
		t.Errorf("failures after the inner done = %d, want 2: the first window is still open", n)
	}
	done()
	tb2 := &fakeTB{}
	done = r.Forbid(tb2)
	_ = r.DeleteMessage(1, 3) // the fake's error is nil
	done()
	if n := len(tb2.failures()); n != 1 {
		t.Errorf("failures in a new window = %d, want 1", n)
	}
}

// TestForbidClosesAtCleanup: a test that never calls done (it stopped early) has its window
// closed at cleanup, so later calls on the fake don't add failures to its own.
func TestForbidClosesAtCleanup(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	tb := &fakeTB{}
	_ = r.Forbid(tb) // never called: the cleanup closes the window
	tb.cleanup()
	_ = r.DeleteMessage(1, 2) // the fake's error is nil
	if got := tb.failures(); len(got) != 0 {
		t.Errorf("failures after cleanup = %q, want none", got)
	}
	tb2 := &fakeTB{}
	done := r.Forbid(tb2)
	defer done()
	if got := tb2.failures(); len(got) != 0 {
		t.Errorf("a new window after cleanup: failures %q, want none", got)
	}
}
