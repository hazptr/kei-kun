package antispam

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// startQueue runs q's job as the host would. endJob ends the job's context (the start of
// shutdown) and waits for it to return; cleanup drains the queue.
func startQueue(tb testing.TB, q *actionq.Queue) (endJob func()) {
	tb.Helper()
	ctx, cancel := context.WithCancel(context.WithoutCancel(tb.Context()))
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := q.Job().Run(ctx); err != nil {
			tb.Errorf("run = %v", err)
		}
	})
	endJob = sync.OnceFunc(func() {
		cancel()
		wg.Wait()
	})
	tb.Cleanup(func() {
		endJob()
		if err := q.Drain(context.WithoutCancel(tb.Context())); err != nil {
			tb.Errorf("drain = %v", err)
		}
	})
	return endJob
}

// withActionTimeout gives m's action queue, not yet started, timeout per action.
func withActionTimeout(m *Module, timeout time.Duration) {
	cfg := actionConfig(actionQueueBytes, nil, m.reportDropped)
	cfg.Timeout = timeout
	m.queue = actionq.New(cfg, m.now, m.log)
}

// waitFor receives from ch or fails the test after a generous bound.
func waitFor(tb testing.TB, ch <-chan struct{}, what string) {
	tb.Helper()
	select {
	case <-ch:
	case <-time.After(30 * time.Second):
		tb.Fatalf("timed out waiting for %s", what)
	}
}

// field is the value of the health field named name, "" if absent.
func field(fields []core.Field, name string) string {
	for _, f := range fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// restErr is the error disgo returns for an HTTP status.
func restErr(code int) error {
	return &rest.Error{Response: &http.Response{StatusCode: code, Status: http.StatusText(code)}}
}

// typedNilErr is a nil *rest.Error as an error: the programmer error ADR 0014's G15 covers, bare as
// a wrapper of ours returning one would.
func typedNilErr() error {
	var re *rest.Error
	return re
}

// wrappedTypedNil is typedNilErr wrapped with %w; its text ends in "<nil>".
func wrappedTypedNil(what string) error {
	return fmt.Errorf("%s: %w", what, typedNilErr())
}

// failedActions is the queue's count of items that failed or panicked.
func failedActions(tb testing.TB, m *Module) string {
	tb.Helper()
	_, _, fields := m.queue.Health(tb.Context())
	return field(fields, "Failed actions")
}

// TestRefused: only a definite refusal keeps a claim.
func TestRefused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"403", fmt.Errorf("ban: %w", restErr(http.StatusForbidden)), true},
		{"404", discordtest.ErrUnknownMember, true},
		{"429", restErr(http.StatusTooManyRequests), false},
		{"503", restErr(http.StatusServiceUnavailable), false},
		{"deadline", fmt.Errorf("error locking bucket in rest client: %w", context.DeadlineExceeded), false},
		{"cancelled", context.Canceled, false},
		{"eof", fmt.Errorf("error doing request in rest client: %w", io.ErrUnexpectedEOF), false},
		{"reset", errors.New("read: connection reset by peer"), false},
		{"typed nil wrapped", wrappedTypedNil("ban"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := refused(tt.err); got != tt.want {
				t.Errorf("refused(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// messageFrom is message n of another plain member.
func messageFrom(n int, user, channelID snowflake.ID, content string) discord.Message {
	m := message(n, channelID, content)
	m.Author = discord.User{ID: user, Username: "other_" + user.String()}
	return m
}

// countCalls counts the recorded calls of method.
func countCalls(r *discordtest.Rest, method string) int {
	n := 0
	for _, m := range r.Methods() {
		if m == method {
			n++
		}
	}
	return n
}

// deletedMessages counts the messages deleted, singly or in bulk.
func deletedMessages(r *discordtest.Rest) int {
	n := countCalls(r, discordtest.MethodDeleteMessage)
	for _, b := range r.BulkDeletes() {
		n += len(b.MessageIDs)
	}
	return n
}

// banned lists the users banned, in order.
func banned(r *discordtest.Rest) []snowflake.ID {
	var out []snowflake.ID
	calls := r.Calls()
	for i := range calls {
		if calls[i].Method == discordtest.MethodAddBan {
			out = append(out, calls[i].UserID)
		}
	}
	return out
}

// TestChainDoesNotWaitOnREST: with the ban held on Discord's rate limit, the chain step returns
// at once, a second honeypot message is a repeat, and another member's duplicate run is timed
// out before the ban goes through.
func TestChainDoesNotWaitOnREST(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	timeoutWaiting, openTimeout := h.gates.hold(discordtest.MethodUpdateMember)
	defer openTimeout()
	const other = snowflake.ID(1215000000000000099)

	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(1, honeypotCh, spamText)))
	waitFor(t, waiting, "the ban at the gate")
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(2, honeypotCh, spamText)))
	for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(3+i, other, ch, dupText)))
	}
	waitFor(t, timeoutWaiting, "the other member's timeout while the ban waits")
	openTimeout()
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != 0 {
		t.Fatalf("bans made = %d before the gate opened", n)
	}

	open()
	h.svc.flush()
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != 1 {
		t.Errorf("bans = %d, want 1: the second message is a repeat", n)
	}
	if got := len(h.cases(t)); got != 2 {
		t.Errorf("cases = %d, want the ban's and the timeout's", got)
	}
	if got := len(h.hits(t)); got != 1 {
		t.Errorf("hits = %d, want 1", got)
	}
}

// TestTimeoutsFlowDuringBanRaid: with many raiders' bans stuck on the ban bucket, a duplicate
// spammer is still timed out before any ban goes through.
func TestTimeoutsFlowDuringBanRaid(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	banWaiting, openBans := h.gates.hold(discordtest.MethodAddBan)
	defer openBans()
	timeoutWaiting, openTimeout := h.gates.hold(discordtest.MethodUpdateMember)
	defer openTimeout()
	const raiders = 20
	for i := range raiders {
		raider := snowflake.ID(1215000000000001000 + i)
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(i+1, raider, honeypotCh, spamText)))
	}
	for range maxBanActions {
		waitFor(t, banWaiting, "bans at the gate")
	}
	const spammer = snowflake.ID(1215000000000000099)
	for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(100+i, spammer, ch, dupText)))
	}
	waitFor(t, timeoutWaiting, "the spammer's timeout while the bans wait")
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != 0 {
		t.Fatalf("bans made = %d before the gate opened", n)
	}
	openTimeout()
	openBans()
	h.svc.flush()
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != raiders {
		t.Errorf("bans = %d, want %d", n, raiders)
	}
	if n := countCalls(h.rest, discordtest.MethodUpdateMember); n != 1 {
		t.Errorf("timeouts = %d, want 1", n)
	}
}

// TestShadowSwitchedDuringBacklog: switching shadow mode on while bans wait in the queue stops
// the ones not yet started; their hits are recorded as shadow.
func TestShadowSwitchedDuringBacklog(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	const raiders = maxBanActions + 2
	for i := range raiders {
		raider := snowflake.ID(1215000000000001000 + i)
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(i+1, raider, honeypotCh, spamText)))
	}
	for range maxBanActions {
		waitFor(t, waiting, "bans at the gate")
	}
	h.live.set(func(s *Settings) { s.Shadow = true })
	open()
	h.svc.flush()

	if n := countCalls(h.rest, discordtest.MethodAddBan); n != maxBanActions {
		t.Errorf("bans = %d, want only the %d already running", n, maxBanActions)
	}
	shadow := 0
	for _, hit := range h.hits(t) {
		if hit.Shadow {
			shadow++
		}
	}
	if shadow != raiders-maxBanActions {
		t.Errorf("shadow hits = %d, want %d", shadow, raiders-maxBanActions)
	}
}

// TestClaimRelease: a ban or timeout keeps its claim only when Discord definitely refused it
// (a 4xx other than 429); anything else gives the claim back, so the next trigger acts again.
func TestClaimRelease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		method   string
		err      error // nil: the call is held until the action's timeout
		wantRuns int   // bans or timeouts tried for two bursts, one alert each
	}{
		{"ban rate limited", discordtest.MethodAddBan, restErr(http.StatusTooManyRequests), 2},
		{"ban timed out", discordtest.MethodAddBan, nil, 2},
		{"ban server error", discordtest.MethodAddBan, restErr(http.StatusBadGateway), 2},
		{"ban connection reset", discordtest.MethodAddBan, errors.New("read: connection reset by peer"), 2},
		{"ban refused", discordtest.MethodAddBan, restErr(http.StatusForbidden), 1},
		{"timeout rate limited", discordtest.MethodUpdateMember, restErr(http.StatusTooManyRequests), 2},
		{"timeout timed out", discordtest.MethodUpdateMember, nil, 2},
		{"timeout server error", discordtest.MethodUpdateMember, restErr(http.StatusInternalServerError), 2},
		{"timeout refused", discordtest.MethodUpdateMember, restErr(http.StatusForbidden), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var opts []func(*Module)
			if tt.err == nil { // only the held rows run out of time
				opts = append(opts, func(m *Module) { withActionTimeout(m, 50*time.Millisecond) })
			}
			h := newHarness(t, baseConfig(), opts...)
			if tt.err != nil {
				h.rest.Fail(tt.method, tt.err)
			} else {
				_, open := h.gates.hold(tt.method)
				defer open()
			}
			burst := func(n int) {
				if tt.method == discordtest.MethodAddBan {
					h.send(message(n, honeypotCh, spamText))
					return
				}
				for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
					h.send(message(n+i, ch, dupText))
				}
			}
			burst(1)
			burst(10)
			// One alert per attempt; a burst that is a repeat or late copies posts none.
			if got := h.alerts(t); len(got) != tt.wantRuns {
				t.Errorf("alerts = %q, want %d", got, tt.wantRuns)
			}
			if n := len(h.cases(t)); n != 0 {
				t.Errorf("cases = %d, want none for failed actions", n)
			}
		})
	}
}

// TestHitAfterBanTimeout: a ban held until the action's time runs out still gets its hit row,
// with the error, and its alert.
func TestHitAfterBanTimeout(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig(), func(m *Module) { withActionTimeout(m, 50*time.Millisecond) })
	_, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	h.send(message(1, honeypotCh, spamText))
	hits := h.hits(t)
	if len(hits) != 1 || hits[0].Error == nil {
		t.Fatalf("hits = %+v, want one with the ban's error", hits)
	}
	if got := h.alerts(t); !slices.Equal(got, []string{"Honeypot: ban failed"}) {
		t.Errorf("alerts = %q, want the failed ban's", got)
	}
}

// alerts returns the posted alert titles.
func (h *harness) alerts(tb testing.TB) []string {
	tb.Helper()
	var out []string
	for _, c := range h.rest.Calls() {
		if c.Method == discordtest.MethodCreateMessage && c.Message != nil {
			for i := range c.Message.Embeds {
				out = append(out, c.Message.Embeds[i].Title)
			}
		}
	}
	return out
}

// TestMemberOrderAcrossRules: an app's honeypot message and the installing member's own
// duplicate run reach the chain on different shards; their actions still run in enqueue order,
// one at a time, so a strike count under escalation sees the earlier action's case.
func TestMemberOrderAcrossRules(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.client.Caches.AddMember(discord.Member{
		GuildID: guildID, User: discord.User{ID: userID, Username: username}, RoleIDs: []snowflake.ID{plainRole},
	})
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()

	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, appMessage(1, honeypotCh, spamText, userID, userInstalled())))
	waitFor(t, waiting, "the ban at the gate")
	for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(2+i, ch, dupText)))
	}
	if n := countCalls(h.rest, discordtest.MethodUpdateMember); n != 0 {
		t.Fatalf("timeouts = %d while the member's ban waits", n)
	}
	open()
	h.svc.flush()

	var got []string
	for _, c := range h.rest.Calls() {
		if c.Method == discordtest.MethodAddBan || c.Method == discordtest.MethodUpdateMember {
			got = append(got, c.Method)
		}
	}
	if want := []string{discordtest.MethodAddBan, discordtest.MethodUpdateMember}; !slices.Equal(got, want) {
		t.Errorf("member actions = %v, want %v", got, want)
	}
	cs := h.cases(t)
	if len(cs) != 2 || cs[0].Action != string(ActionBan) || cs[1].Action != string(ActionTimeout) {
		t.Errorf("cases = %+v, want the ban's then the timeout's", cs)
	}
}

// TestShutdownWithHeldBan: a ban held past the host's shutdown budget is cancelled by the
// module's Drain, its hit still recorded, and what is queued behind it dropped. (A message still
// in the chain at shutdown having its action run by Drain: cmd/kei-kun's TestModulesThroughHost.)
func TestShutdownWithHeldBan(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(1, honeypotCh, spamText)))
	waitFor(t, waiting, "the ban at the gate")
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(2, honeypotCh, spamText))) // repeat: a queued delete

	// The host drains the module once its chain has: half for the ban, half for its hit row.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Second)
	defer cancel()
	if err := h.svc.host.Shutdown(ctx); err == nil || !strings.HasPrefix(err.Error(), "drain antispam: ") {
		t.Errorf("Shutdown = %v, want antispam's Drain error for the queued delete dropped", err)
	}
	if ctx.Err() != nil {
		t.Error("Shutdown returned after its deadline")
	}
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != 0 {
		t.Errorf("bans = %d, want the held ban cancelled", n)
	}
	if hits := h.hits(t); len(hits) != 1 || hits[0].Error == nil {
		t.Errorf("hits = %+v, want the cancelled ban's", hits)
	}
	if _, detail, fields := h.svc.m.queue.Health(t.Context()); field(fields, "Dropped actions") != "1" ||
		field(fields, "Dropped protected actions") != "" || detail != "dropping actions: shutdown" {
		t.Errorf("health = %q %v, want the queued delete dropped at shutdown", detail, fields)
	}
	waitFor(t, h.svc.m.queue.Settled(), "idle queue")
}

// TestDeleteFloodCoalesced: a member flooding the honeypot while their ban waits takes one
// queue slot per 100 deletes, each one bulk delete, and another member is still banned.
func TestDeleteFloodCoalesced(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	const flood = 300
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(1, honeypotCh, spamText)))
	waitFor(t, waiting, "the ban at the gate")
	for i := 2; i <= flood; i++ {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(i, honeypotCh, spamText)))
	}
	const neighbour = snowflake.ID(1215000000000000099)
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(flood+1, neighbour, honeypotCh, spamText)))
	waitFor(t, waiting, "the neighbour's ban at the gate")

	if _, _, fields := h.svc.m.queue.Health(t.Context()); field(fields, "Queued actions") != "3" ||
		field(fields, "Dropped actions") != "0" {
		t.Errorf("queue = %v, want the 3 delete batches queued, none dropped", fields)
	}
	open()
	h.svc.flush()
	got := banned(h.rest)
	slices.Sort(got)
	if want := []snowflake.ID{userID, neighbour}; !slices.Equal(got, want) {
		t.Errorf("bans = %v, want %v", got, want)
	}
	if n := deletedMessages(h.rest); n != flood-1 {
		t.Errorf("deleted = %d, want every repeat (%d)", n, flood-1)
	}
	if n := countCalls(h.rest, discordtest.MethodBulkDeleteMessages); n != 3 {
		t.Errorf("bulk deletes = %d, want one per batch", n)
	}
}

// TestDeleteAll: deletes go per channel and reason, in bulk where Discord allows it, singly for
// Reasons of test deletes that are not honeypot repeats.
const (
	spamReason  = "duplicate spam in 3 channels"
	otherReason = "duplicate spam in 4 channels"
)

// testDelete is a pending delete of message n in ch from the plain test member.
func testDelete(n int, ch snowflake.ID, reason string) pendingDelete {
	m := message(n, ch, spamText)
	return pendingDelete{
		guildID: guildID, who: sender{User: m.Author, Member: m.Member}, msg: m,
		reason: reason, honeypot: reason == honeypotReason, what: "test",
	}
}

// deleteCalls lists the deletes made, in order, as "delete ch/id" and "bulk ch/[ids]".
func deleteCalls(r *discordtest.Rest) []string {
	var got []string
	bulks := r.BulkDeletes()
	calls := r.Calls()
	for i := range calls {
		switch c := &calls[i]; c.Method {
		case discordtest.MethodDeleteMessage:
			got = append(got, fmt.Sprintf("delete %d/%d", c.ChannelID, c.MessageID))
		case discordtest.MethodBulkDeleteMessages:
			got = append(got, fmt.Sprintf("bulk %d/%v", bulks[0].ChannelID, bulks[0].MessageIDs))
			bulks = bulks[1:]
		}
	}
	return got
}

// TestDeleteAll: per channel and reason, each message once, in bulk deletes of up to 100;
// singly for one left over or one too old for a bulk delete; nothing in shadow mode.
func TestDeleteAll(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	old := testDelete(0, chanA, spamReason)
	old.msg.ID = snowflake.New(clock().Add(-15 * 24 * time.Hour))
	refs := []pendingDelete{
		testDelete(1, chanA, spamReason), old, testDelete(2, chanA, spamReason), testDelete(3, chanB, spamReason),
		testDelete(1, chanA, spamReason), testDelete(4, chanA, otherReason), testDelete(5, chanA, otherReason),
		testDelete(6, chanA, spamReason),
	}
	if err := h.svc.m.deleteAll(t.Context(), refs); err != nil {
		t.Fatal(err)
	}
	want := []string{
		fmt.Sprintf("delete %d/%d", chanA, old.msg.ID),
		fmt.Sprintf("bulk %d/%v", chanA, []snowflake.ID{messageID(1), messageID(2), messageID(6)}),
		fmt.Sprintf("delete %d/%d", chanB, messageID(3)),
		fmt.Sprintf("bulk %d/%v", chanA, []snowflake.ID{messageID(4), messageID(5)}),
	}
	if got := deleteCalls(h.rest); !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}

	h.live.set(func(s *Settings) { s.Shadow = true })
	before := len(h.rest.Calls())
	if err := h.svc.m.deleteAll(t.Context(), refs); err != nil || len(h.rest.Calls()) != before {
		t.Errorf("shadow deleteAll = %v with %d calls, want none", err, len(h.rest.Calls())-before)
	}
}

// TestDeleteAllChunks: 101 messages in one channel take a bulk delete of 100 and a single one.
func TestDeleteAllChunks(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	refs := make([]pendingDelete, 101)
	ids := make([]snowflake.ID, 100)
	for i := range refs {
		refs[i] = testDelete(i+1, chanA, spamReason)
		if i < 100 {
			ids[i] = messageID(i + 1)
		}
	}
	if err := h.svc.m.deleteAll(t.Context(), refs); err != nil {
		t.Fatal(err)
	}
	want := []string{
		fmt.Sprintf("bulk %d/%v", chanA, ids),
		fmt.Sprintf("delete %d/%d", chanA, messageID(101)),
	}
	if got := deleteCalls(h.rest); !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

// TestBulkDeleteFails: a bulk delete Discord refuses with a 4xx falls back to single deletes;
// one cut short otherwise is an error and not retried.
func TestBulkDeleteFails(t *testing.T) {
	t.Parallel()
	refs := []pendingDelete{testDelete(1, chanA, spamReason), testDelete(2, chanA, spamReason)}
	bulk := fmt.Sprintf("bulk %d/%v", chanA, []snowflake.ID{messageID(1), messageID(2)})
	tests := []struct {
		name    string
		err     error
		wantErr bool
		want    []string
	}{
		{"refused", restErr(http.StatusBadRequest), false, []string{
			bulk, fmt.Sprintf("delete %d/%d", chanA, messageID(1)), fmt.Sprintf("delete %d/%d", chanA, messageID(2)),
		}},
		{"rate limited", restErr(http.StatusTooManyRequests), true, []string{bulk}},
		{"server error", restErr(http.StatusServiceUnavailable), true, []string{bulk}},
		{"timed out", context.DeadlineExceeded, true, []string{bulk}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			h.rest.Fail(discordtest.MethodBulkDeleteMessages, tt.err)
			err := h.svc.m.deleteAll(t.Context(), refs)
			if (err != nil) != tt.wantErr {
				t.Errorf("deleteAll = %v, want error %v", err, tt.wantErr)
			}
			if got := deleteCalls(h.rest); !slices.Equal(got, tt.want) {
				t.Errorf("calls = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestBulkDeleteTypedNil: a bulk delete failing with a wrapped typed-nil *rest.Error is not a
// refusal (G15): its error is returned and no single deletes follow.
func TestBulkDeleteTypedNil(t *testing.T) {
	t.Parallel()
	refs := []pendingDelete{testDelete(1, chanA, spamReason), testDelete(2, chanA, spamReason)}
	h := newHarness(t, baseConfig())
	h.rest.Fail(discordtest.MethodBulkDeleteMessages, wrappedTypedNil("bulk delete"))
	err := h.svc.m.deleteAll(t.Context(), refs)
	if err == nil || !strings.HasSuffix(err.Error(), "bulk delete: <nil>") {
		t.Errorf("deleteAll = %v, want the bulk delete's error", err)
	}
	want := []string{fmt.Sprintf("bulk %d/%v", chanA, []snowflake.ID{messageID(1), messageID(2)})}
	if got := deleteCalls(h.rest); !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

// TestDeleteAllRechecks: a batch deletes nothing of a member made exempt since (by the cache's
// roles over the message's), nor honeypot repeats once the channel is no longer the honeypot.
func TestDeleteAllRechecks(t *testing.T) {
	t.Parallel()
	refs := []pendingDelete{testDelete(1, honeypotCh, honeypotReason), testDelete(2, honeypotCh, honeypotReason)}
	tests := []struct {
		name   string
		change func(*harness)
		want   int // bulk deletes
	}{
		{"unchanged", func(*harness) {}, 1},
		{"member now exempt", func(h *harness) {
			h.client.Caches.AddMember(discord.Member{
				GuildID: guildID, User: discord.User{ID: userID, Username: username}, RoleIDs: []snowflake.ID{exemptRole},
			})
		}, 0},
		{"exempt roles changed", func(h *harness) {
			h.live.set(func(s *Settings) { s.ExemptRoles = []snowflake.ID{plainRole} })
		}, 0},
		{"honeypot moved", func(h *harness) { h.live.set(func(s *Settings) { s.HoneypotChannel = chanC }) }, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			tt.change(h)
			if err := h.svc.m.deleteAll(t.Context(), refs); err != nil {
				t.Fatal(err)
			}
			if got := deleteCalls(h.rest); len(got) != tt.want {
				t.Errorf("calls = %q, want %d", got, tt.want)
			}
		})
	}
}

// TestNoOpReleasesClaim: an action that finds, when it runs, that the settings no longer call
// for it gives its claim back, so the member's next trigger acts again.
func TestNoOpReleasesClaim(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(*Settings)
		undo   func(*Settings)
	}{
		{
			"honeypot moved",
			func(s *Settings) { s.HoneypotChannel = chanC },
			func(s *Settings) { s.HoneypotChannel = honeypotCh },
		},
		{
			"member's role made exempt",
			func(s *Settings) { s.ExemptRoles = []snowflake.ID{plainRole} },
			func(s *Settings) { s.ExemptRoles = []snowflake.ID{exemptRole} },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			// Raiders' bans fill the ban workers, so ours waits in the queue meanwhile.
			waiting, open := h.gates.hold(discordtest.MethodAddBan)
			defer open()
			for i := range maxBanActions {
				raider := snowflake.ID(1215000000000001000 + i)
				h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(i+1, raider, honeypotCh, spamText)))
				waitFor(t, waiting, "a raider's ban at the gate")
			}
			h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(10, honeypotCh, spamText)))
			h.live.set(tt.change)
			open()
			h.svc.flush()
			if got := banned(h.rest); slices.Contains(got, userID) || len(got) != maxBanActions {
				t.Fatalf("banned = %v, want only the raiders", got)
			}

			h.live.set(tt.undo)
			h.send(message(11, honeypotCh, spamText))
			if got := banned(h.rest); len(got) != maxBanActions+1 || got[maxBanActions] != userID {
				t.Errorf("banned = %v, want ours after the settings came back", got)
			}
		})
	}
}
