package dashboard

import (
	"fmt"
	"testing"
	"time"
)

// backoffStart is when the backoff tests begin.
func backoffStart() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

// failN counts n failures from addr, a second apart from now, returning the time after the last
// and the block the last one started.
func failN(b *backoff, addr string, now time.Time, n int) (time.Time, time.Duration) {
	var length time.Duration
	for range n {
		length = b.fail(addr, now)
		now = now.Add(time.Second)
	}
	return now, length
}

// TestBackoffCounting: the 5th failure within 10 minutes blocks for 15 minutes; 4 don't.
func TestBackoffCounting(t *testing.T) {
	t.Parallel()
	b := newBackoff()
	now, length := failN(b, "a", backoffStart(), failLimit-1)
	if length != 0 || b.blocked("a", now) {
		t.Fatalf("blocked after %d failures", failLimit-1)
	}
	if length = b.fail("a", now); length != firstBlock {
		t.Fatalf("5th failure: block %v, want %v", length, firstBlock)
	}
	if !b.blocked("a", now) || !b.blocked("a", now.Add(firstBlock-time.Second)) {
		t.Error("not blocked during the block")
	}
	if b.blocked("a", now.Add(firstBlock)) {
		t.Error("blocked after the block")
	}
	if b.blocked("b", now) {
		t.Error("another address blocked")
	}
	// A failure during the block (a request already past the check) neither counts nor extends.
	if length := b.fail("a", now.Add(time.Minute)); length != 0 || b.blocked("a", now.Add(firstBlock)) {
		t.Error("a failure during the block counted")
	}
}

// TestBackoffWindow: failures older than 10 minutes drop out of the count.
func TestBackoffWindow(t *testing.T) {
	t.Parallel()
	b := newBackoff()
	now := backoffStart()
	for i := range 20 {
		if length := b.fail("a", now); length != 0 {
			t.Fatalf("failure %d, %v apart: blocked", i+1, failWindow/4)
		}
		now = now.Add(failWindow / 4) // 4 in any 10 minutes: never 5
	}
	// 4 failures, then the 5th just inside the first one's window.
	b = newBackoff()
	b.fail("a", backoffStart())
	failN(b, "a", backoffStart().Add(time.Minute), 3)
	if length := b.fail("a", backoffStart().Add(failWindow-time.Second)); length != firstBlock {
		t.Errorf("5 within 10 minutes: block %v", length)
	}
	b = newBackoff()
	b.fail("a", backoffStart())
	failN(b, "a", backoffStart().Add(time.Minute), 3)
	if length := b.fail("a", backoffStart().Add(failWindow)); length != 0 {
		t.Errorf("first failure 10 minutes old still counted: block %v", length)
	}
}

// TestBackoffDoubling: each block starting within 24 hours of the last one's end doubles, up
// to an hour; after 24 hours without one it is 15 minutes again.
func TestBackoffDoubling(t *testing.T) {
	t.Parallel()
	b := newBackoff()
	now := backoffStart()
	for i, want := range []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, time.Hour, time.Hour} {
		var length time.Duration
		now, length = failN(b, "a", now, failLimit)
		if length != want {
			t.Fatalf("block %d: %v, want %v", i+1, length, want)
		}
		now = now.Add(length) // the block ends
	}
	now = now.Add(blockMemory - time.Minute)
	if _, length := failN(b, "a", now, failLimit); length != time.Hour {
		t.Errorf("within 24 hours: %v, want 1h", length)
	}
	b = newBackoff()
	now, _ = failN(b, "a", backoffStart(), failLimit)
	now = now.Add(firstBlock + blockMemory)
	if _, length := failN(b, "a", now, failLimit); length != firstBlock {
		t.Errorf("24 hours after the last block: %v, want %v", length, firstBlock)
	}
}

// TestBackoffSucceed: a sign-in drops the failures but keeps the block history, so the next
// block within 24 hours still doubles; an address without history is forgotten.
func TestBackoffSucceed(t *testing.T) {
	t.Parallel()
	b := newBackoff()
	now, _ := failN(b, "a", backoffStart(), failLimit-1)
	b.succeed("a")
	if b.size() != 0 {
		t.Errorf("%d addresses kept after a sign-in without history", b.size())
	}
	now, length := failN(b, "a", now, failLimit-1)
	if length != 0 || b.blocked("a", now) {
		t.Fatal("failures before the sign-in still counted")
	}
	if now, length = failN(b, "a", now, 1); length != firstBlock { // the 5th since the sign-in
		t.Fatalf("5th failure: %v", length)
	}
	now = now.Add(firstBlock)
	b.succeed("a")
	now, _ = failN(b, "a", now, failLimit-1)
	b.succeed("a")
	if after, length := failN(b, "a", now, failLimit-1); length != 0 || b.blocked("a", after) {
		t.Fatal("failures before the second sign-in still counted")
	}
	if _, length := failN(b, "a", now.Add(time.Hour), failLimit); length != 2*firstBlock {
		t.Errorf("block after a sign-in within 24 hours: %v, want %v", length, 2*firstBlock)
	}
	b.succeed("never-failed") // nothing to do
	if b.size() != 1 {
		t.Errorf("%d addresses kept, want 1", b.size())
	}
}

// TestIsFailure: denied and expired count; cancelled, busy, unavailable and blocked don't.
func TestIsFailure(t *testing.T) {
	t.Parallel()
	for loc, want := range map[string]bool{
		signinDenied: true, signinExpired: true,
		signinCancelled: false, signinBusy: false, signinUnavailable: false, signinBlocked: false,
	} {
		if isFailure(loc) != want {
			t.Errorf("isFailure(%s) = %t", loc, !want)
		}
	}
}

// TestBackoffPrune: at the cap, expired addresses are pruned before a new one is added.
func TestBackoffPrune(t *testing.T) {
	t.Parallel()
	b := newBackoff()
	for i := range backoffCap {
		b.fail(fmt.Sprint("old", i), backoffStart())
	}
	if b.size() != backoffCap {
		t.Fatalf("%d addresses, want %d", b.size(), backoffCap)
	}
	b.fail("new", backoffStart().Add(failWindow))
	if b.size() != 1 {
		t.Errorf("%d addresses after pruning, want 1", b.size())
	}
	// A blocked address is kept for 24 hours after its block, for the doubling.
	b = newBackoff()
	now, _ := failN(b, "blocked", backoffStart(), failLimit)
	for i := range backoffCap - 1 {
		b.fail(fmt.Sprint("old", i), now)
	}
	b.fail("new", now.Add(firstBlock+blockMemory-time.Minute))
	if b.size() != 2 {
		t.Errorf("%d addresses, want the block and the new one", b.size())
	}
}

// TestBackoffSizeBound: full of live addresses, a new one evicts a batch: entries with only
// failures first (the soonest to expire first), then ended blocks kept for the doubling, live
// blocks last.
func TestBackoffSizeBound(t *testing.T) {
	t.Parallel()
	b := newBackoff()
	failN(b, "blocked", backoffStart(), failLimit)
	failN(b, "ended", backoffStart().Add(-time.Hour), failLimit) // its block ended at 11:15
	now := backoffStart().Add(time.Minute)
	b.fail("soonest", now)
	for i := range backoffCap - 3 {
		b.fail(fmt.Sprint("live", i), now.Add(time.Second))
	}
	for i := range 3 * backoffCap {
		b.fail(fmt.Sprint("flood", i), now.Add(2*time.Second))
		if b.size() > backoffCap {
			t.Fatalf("%d addresses, over the cap", b.size())
		}
	}
	if !b.blocked("blocked", now.Add(3*time.Second)) {
		t.Error("a flood of new addresses lifted a block")
	}
	if _, kept := b.addrs["ended"]; !kept {
		t.Error("an ended block's history went before entries with only failures")
	}
	if _, kept := b.addrs["soonest"]; kept {
		t.Error("the soonest to expire wasn't evicted first")
	}
	// Only blocks: ended ones before live ones, then the live block ending first.
	b = newBackoff()
	failN(b, "ended", backoffStart().Add(-time.Hour), failLimit)
	for i := range backoffCap - 1 {
		failN(b, fmt.Sprint("b", i), backoffStart().Add(time.Duration(i)*time.Millisecond), failLimit)
	}
	failN(b, "late", backoffStart().Add(time.Minute), failLimit)
	_, endedKept := b.addrs["ended"]
	_, b0Kept := b.addrs["b0"]
	_, lastKept := b.addrs[fmt.Sprint("b", evictBatch-1)] // the batch: ended, b0 … b(evictBatch-2)
	if endedKept || b0Kept || !lastKept || b.size() != backoffCap-evictBatch+1 || !b.blocked("late", backoffStart().Add(2*time.Minute)) {
		t.Errorf("only blocks: ended kept %t, b0 kept %t, b%d kept %t, %d addresses", endedKept, b0Kept, evictBatch-1, lastKept, b.size())
	}
}

// size is how many addresses are kept.
func (b *backoff) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.addrs)
}
