package extannounce

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// publish serves testURL listing Alpha at code, then polls once it is due: one change set
// logged per new code.
func (h *harness) publish(code int64) {
	h.t.Helper()
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: code}))
	h.due()
}

// seeded is a harness whose testURL is seeded with Alpha 5, posts on to channel 7.
func seeded(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.set.set(Settings{Enabled: true, Channel: 7})
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	return h
}

// posted are the names of Alpha's versions the sent messages list, in order.
func (h *harness) posted() []string {
	h.t.Helper()
	sent := h.dc.sent()
	out := make([]string, len(sent))
	for i := range sent {
		out[i] = sent[i].mc.Embeds[0].Description
	}
	return out
}

func (h *harness) outbox() int { return h.count(`SELECT count(*) FROM extannounce_posts`) }

func (h *harness) changes() int { return len(extindextest.Changes(h.t, h.pool, testGuild)) }

// The first poll of a repository seeds it: no change set, no post. A change after it is logged,
// handed off with the change's time and ID, and sent by the same step.
func TestHandoffPosts(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	if h.changes() != 0 || h.outbox() != 0 || h.cursor() != 0 || len(h.dc.sent()) != 0 {
		t.Fatalf("the seed logged or posted: %d changes, %d rows", h.changes(), h.outbox())
	}
	h.publish(6)
	if n := len(h.dc.sent()); n != 1 || h.dc.sent()[0].channel != 7 {
		t.Fatalf("sent %d messages", n)
	}
	c := extindextest.Changes(t, h.pool, testGuild)[0]
	var changeID int64
	var copied time.Time
	if err := h.pool.QueryRow(h.ctx, `SELECT change_id, created_at FROM extannounce_posts`).Scan(&changeID, &copied); err != nil {
		t.Fatal(err)
	}
	if !copied.Equal(c.At) || changeID != c.ID || h.cursor() != c.ID {
		t.Errorf("row of change %d created %v for change %d at %v; cursor %d", changeID, copied, c.ID, c.At, h.cursor())
	}
	// Handed off once: later steps read nothing new.
	h.poll(runEvery)
	if h.outbox() != 1 || len(h.dc.sent()) != 1 {
		t.Errorf("%d rows, %d sent after another step", h.outbox(), len(h.dc.sent()))
	}
}

// How many packages the index lists after a change goes with it into the outbox: a publish that
// updates every package says so.
func TestHandoffListed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.set.set(Settings{Enabled: true, Channel: 7})
	pkgs := make([]tpkg, 30, 31)
	for i := range pkgs {
		pkgs[i] = tpkg{id: fmt.Sprintf("sample%02d", i), name: fmt.Sprintf("Sample %02d", i), code: 5}
	}
	h.serve(testURL, v2Body("Repo", pkgs...))
	h.poll(0)
	for i := range pkgs {
		pkgs[i].code = 6
	}
	h.serve(testURL, v2Body("Repo", append(pkgs, tpkg{id: "newcomer", name: "Newcomer", code: 1})...))
	h.due()
	sent := h.dc.sent()
	if len(sent) != 1 || len(sent[0].mc.Embeds) != 2 || sent[0].mc.Embeds[1].Title != "All 30 extensions updated" {
		t.Errorf("sent %+v", sent)
	}
}

// While posts are off the handoff moves the cursor past every change set without a row; turned
// on, only changes from then on are posted.
func TestHandoffOff(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.set.set(Settings{Channel: 7})
	h.publish(6)
	h.publish(7)
	if h.changes() != 2 || h.outbox() != 0 || len(h.dc.sent()) != 0 {
		t.Fatalf("off: %d changes, %d rows, %d sent", h.changes(), h.outbox(), len(h.dc.sent()))
	}
	cs := extindextest.Changes(t, h.pool, testGuild)
	if last := cs[len(cs)-1].ID; h.cursor() != last {
		t.Errorf("cursor %d, want %d", h.cursor(), last)
	}
	h.set.set(Settings{Enabled: true, Channel: 7})
	h.poll(runEvery)
	if h.outbox() != 0 || len(h.dc.sent()) != 0 {
		t.Errorf("turned on: %d rows, %d sent from before", h.outbox(), len(h.dc.sent()))
	}
	h.publish(8)
	if got := h.posted(); len(got) != 1 || !strings.Contains(got[0], "1.6.8") {
		t.Errorf("posted %q", got)
	}
}

// Turning posts off stops the rows already queued: the next run sends none and deletes them,
// health showing them until it does, so turning posts on again posts only what changes after.
func TestHandoffOffQueued(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.failChannel()
	h.publish(6)
	h.publish(7)
	if h.outbox() != 2 || len(h.dc.sent()) != 0 {
		t.Fatalf("queued %d rows, sent %d", h.outbox(), len(h.dc.sent()))
	}
	h.dc.fail = nil
	h.set.set(Settings{Channel: 7})
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateOK || healthtest.Figure(&hl, "Unsent posts being deleted") != "2" {
		t.Errorf("health off with a queue = %+v", hl)
	}
	h.poll(time.Hour)
	if h.outbox() != 0 || len(h.dc.sent()) != 0 {
		t.Fatalf("off: %d rows, %d sent", h.outbox(), len(h.dc.sent()))
	}
	if hl := h.m.Health(h.ctx); healthtest.Text(&hl) != "* Posts: Off\n" {
		t.Errorf("health off = %+v", hl)
	}
	h.set.set(Settings{Enabled: true, Channel: 7})
	h.poll(runEvery)
	if len(h.dc.sent()) != 0 {
		t.Errorf("turned on: %d sent from before", len(h.dc.sent()))
	}
	h.publish(8)
	if got := h.posted(); len(got) != 1 || !strings.Contains(got[0], "1.6.8") {
		t.Errorf("posted %q", got)
	}
}

// A change set already in the outbox is handed off again as a no-op: one row per change.
func TestInsertPostOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	c := extindex.ChangeSet{ID: 41, URL: testURL, At: h.clock.t, Changes: []extindex.Change{update("Alpha")}}
	for range 2 {
		if err := insertPost(h.ctx, h.pool, testGuild, &c, h.clock.t); err != nil {
			t.Fatal(err)
		}
	}
	if n := h.outbox(); n != 1 {
		t.Errorf("%d rows for one change set", n)
	}
}

// The cursor and the outbox rows commit together: a failure between them (the cursor's write
// refused) leaves both as they were, and the next run hands the change set off once.
func TestHandoffAtomic(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.exec(`CREATE FUNCTION refuse_cursor() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	h.exec(`CREATE TRIGGER refuse_cursor BEFORE INSERT OR UPDATE ON extannounce_cursor FOR EACH ROW EXECUTE FUNCTION refuse_cursor()`)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 6}))
	if err := h.step(h.ctx, h.untilDue()); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("run = %v, want the trigger's error", err)
	}
	if h.changes() != 1 || h.outbox() != 0 || h.cursor() != 0 {
		t.Fatalf("partly handed off: %d rows, cursor %d", h.outbox(), h.cursor())
	}
	h.exec(`DROP TRIGGER refuse_cursor ON extannounce_cursor`)
	h.restart() // a crash mid-handoff, then a new process
	h.poll(runEvery)
	h.poll(runEvery)
	if h.outbox() != 1 || len(h.dc.sent()) != 1 || h.cursor() == 0 {
		t.Errorf("%d rows, %d sent, cursor %d", h.outbox(), len(h.dc.sent()), h.cursor())
	}
}

// While the module isn't running (announcements invalid or not built) the log fills, one change
// set per publish; once it runs the backlog is handed off in one run and posted in order, five
// messages a run.
func TestHandoffBacklog(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	for code := int64(6); code <= 12; code++ {
		h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: code}))
		h.clock.t = h.clock.t.Add(h.untilDue())
		if err := h.idx.Poll(h.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if h.changes() != 7 {
		t.Fatalf("%d changes logged, want 7", h.changes())
	}
	h.poll(runEvery)
	if h.outbox() != 7 || len(h.dc.sent()) != sendRows {
		t.Fatalf("%d rows, %d sent after the first run", h.outbox(), len(h.dc.sent()))
	}
	h.poll(runEvery)
	got := h.posted()
	if len(got) != 7 {
		t.Fatalf("posted %d", len(got))
	}
	for i, d := range got {
		if want := fmt.Sprintf("→ 1.6.%d", 6+i); !strings.Contains(d, want) {
			t.Errorf("message %d: %q, want %q", i, d, want)
		}
	}
}

// A change set purged before it was handed off is reported: logged at warn once, health
// Degraded for an hour, the cursor moving on to what is left.
func TestHandoffExpired(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 6}))
	h.clock.t = h.clock.t.Add(h.untilDue())
	if err := h.idx.Poll(h.ctx); err != nil {
		t.Fatal(err)
	}
	extindextest.AgeChanges(t, h.pool, testGuild, 8*24*time.Hour)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 7}))
	h.clock.t = h.clock.t.Add(25 * time.Hour) // the index's daily purge is due
	if err := h.idx.Poll(h.ctx); err != nil {
		t.Fatal(err)
	}
	if h.changes() != 1 {
		t.Fatalf("%d changes after the purge, want the new one", h.changes())
	}
	h.poll(runEvery)
	if got := h.posted(); len(got) != 1 || !strings.Contains(got[0], "1.6.7") {
		t.Errorf("posted %q", got)
	}
	if w := h.logs.warnings(); !slices.Equal(w, []string{"changes expired before they were announced"}) {
		t.Errorf("warnings %q", w)
	}
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateDegraded || healthtest.Problems(&hl) != "Some changes were too old to announce" {
		t.Errorf("health = %+v", hl)
	}
	h.poll(runEvery)
	if n := len(h.logs.warnings()); n != 1 {
		t.Errorf("warned %d times", n)
	}
	h.clock.t = h.clock.t.Add(droppedFor)
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateOK {
		t.Errorf("health an hour later = %+v", hl)
	}
}

// Rows purged while the module wasn't running, with nothing logged after them, move the cursor
// to the purged ID: the expiry is noted once, and not again after a restart.
func TestHandoffExpiredEmpty(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 6}))
	h.clock.t = h.clock.t.Add(h.untilDue())
	if err := h.idx.Poll(h.ctx); err != nil {
		t.Fatal(err)
	}
	gone := extindextest.Changes(t, h.pool, testGuild)[0].ID
	extindextest.AgeChanges(t, h.pool, testGuild, 8*24*time.Hour)
	h.clock.t = h.clock.t.Add(25 * time.Hour) // the index's daily purge is due; nothing new published
	if err := h.idx.Poll(h.ctx); err != nil {
		t.Fatal(err)
	}
	if h.changes() != 0 {
		t.Fatalf("%d changes after the purge", h.changes())
	}
	h.poll(runEvery)
	if h.cursor() != gone || h.outbox() != 0 {
		t.Errorf("cursor %d, want %d; %d rows", h.cursor(), gone, h.outbox())
	}
	h.restart()
	h.poll(runEvery)
	if w := h.logs.warnings(); !slices.Equal(w, []string{"changes expired before they were announced"}) {
		t.Errorf("warnings %q", w)
	}
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateOK {
		t.Errorf("health after the restart = %+v", hl)
	}
}

// failChannel makes every send to the channel fail with missing access, so rows stay unsent.
func (h *harness) failChannel() {
	h.dc.fail = func(snowflake.ID, discord.MessageCreate) error {
		return restErr(http.StatusForbidden, rest.JSONErrorCodeMissingAccess)
	}
}

func (h *harness) setRepos(urls ...string) {
	s := h.ix.Current()
	s.Repositories = nil
	for _, u := range urls {
		s.Repositories = append(s.Repositories, extindex.Repository{URL: u, Link: extindex.LinkAPK})
	}
	h.ix.set(s)
}

// A repository removed from the settings is Unknown until a poll deletes its feed: its rows wait;
// after, it is Removed and they are deleted unsent.
func TestRemovedHeldUntilPoll(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.failChannel()
	h.publish(6)
	h.setRepos()
	h.clock.t = h.clock.t.Add(time.Hour)
	h.dc.fail = nil
	if err := h.m.run(h.ctx); err != nil { // no poll yet
		t.Fatal(err)
	}
	if h.outbox() != 1 || len(h.dc.sent()) != 0 {
		t.Fatalf("before the poll: %d rows, %d sent", h.outbox(), len(h.dc.sent()))
	}
	h.poll(runEvery)
	if h.outbox() != 0 || len(h.dc.sent()) != 0 || h.changes() != 0 {
		t.Errorf("after the poll: %d rows, %d sent, %d changes", h.outbox(), len(h.dc.sent()), h.changes())
	}
	if !h.logs.has("INFO repository removed") {
		t.Errorf("removal not logged")
	}
}

// Removed and re-added with no poll between: the feed, its seed and its rows stay, and the rows
// post.
func TestReaddedWithinInterval(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.failChannel()
	h.publish(6)
	h.setRepos()
	h.dc.fail = nil
	if err := h.m.run(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.setRepos(testURL)
	h.poll(time.Hour)
	if got := h.posted(); len(got) != 1 || !strings.Contains(got[0], "1.6.6") {
		t.Errorf("posted %q", got)
	}
}

// Removed, polled, re-added: the re-add is a new feed, seeded silently; its old rows wait
// (Unknown) until the seed, then the ones from before it are deleted, not posted.
func TestReaddedAfterPoll(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.failChannel()
	h.publish(6)
	h.setRepos()
	h.clock.t = h.clock.t.Add(time.Hour)
	if err := h.idx.Poll(h.ctx); err != nil { // the poll sees the removal; the module doesn't run
		t.Fatal(err)
	}
	h.setRepos(testURL)
	h.srv.mu.Lock()
	h.srv.err[testURL] = &extindex.StatusError{Code: 503}
	h.srv.mu.Unlock()
	h.dc.fail = nil
	h.poll(time.Hour) // the re-added feed isn't seeded yet: Unknown, held
	if h.outbox() != 1 || len(h.dc.sent()) != 0 {
		t.Fatalf("before the seed: %d rows, %d sent", h.outbox(), len(h.dc.sent()))
	}
	h.srv.mu.Lock()
	delete(h.srv.err, testURL)
	h.srv.mu.Unlock()
	h.poll(time.Hour)
	if h.outbox() != 0 || len(h.dc.sent()) != 0 {
		t.Errorf("after the seed: %d rows, %d sent", h.outbox(), len(h.dc.sent()))
	}
	if !h.logs.has("INFO repository re-added") {
		t.Errorf("re-add not logged")
	}
	// The new feed's own changes post.
	h.publish(7)
	if got := h.posted(); len(got) != 1 || !strings.Contains(got[0], "1.6.7") {
		t.Errorf("posted %q", got)
	}
}

// While the extensions group is invalid every repository is Unknown: no outbox row and no feed
// is deleted, rows wait, filters fail closed; fixed, the rows post.
func TestInvalidIndexHolds(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	const other = "https://other.example.org/index.json"
	h.setRepos(testURL, other)
	h.serve(other, v2Body("Other", pkgAlpha5()))
	h.poll(0)
	h.failChannel()
	h.publish(6)
	h.queue(other, update("Gone")) // a row whose repository a valid poll would remove
	h.invalidIndex()
	h.setRepos(testURL) // the stored group can't be read; this change isn't seen
	h.dc.fail = nil
	h.poll(time.Hour)
	if feeds := extindextest.FeedCount(t, h.pool, testGuild); h.outbox() != 2 || len(h.dc.sent()) != 0 || feeds != 2 {
		t.Fatalf("while invalid: %d rows, %d sent, %d feeds", h.outbox(), len(h.dc.sent()), feeds)
	}
	if f := h.idx.Filter(); f.Content != extindex.ContentSafeOnly {
		t.Errorf("filter while invalid = %+v", f)
	}
	h.restart()
	h.poll(time.Hour)
	if got := h.posted(); len(got) != 1 || !strings.Contains(got[0], "1.6.6") || h.outbox() != 1 {
		t.Errorf("fixed: posted %q, %d rows", got, h.outbox())
	}
}

// closedPool is a pool on the test's database that is closed: every query fails, as in an
// outage.
func (h *harness) closedPool() *pgxpool.Pool {
	h.t.Helper()
	p, err := pgxpool.NewWithConfig(h.ctx, h.pool.Config())
	if err != nil {
		h.t.Fatal(err)
	}
	p.Close()
	return p
}

// A database outage: both jobs return the error and nothing advances; on recovery the poll
// refetches, the handoff resumes from its cursor and the send from the outbox.
func TestDatabaseOutage(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 6}))
	down := h.closedPool()
	log := h.m.log
	idx := extindex.New(h.ix, nil, down, testGuild, h.srv, h.clock.now, log)
	m := New(h.set, down, testGuild, idx, h.dc, h.caches, h.locales, &h.would, h.clock.now, log)
	h.clock.t = h.clock.t.Add(h.untilDue())
	if err := idx.Poll(h.ctx); err == nil {
		t.Error("poll succeeded without a database")
	}
	if err := m.run(h.ctx); err == nil {
		t.Error("run succeeded without a database")
	}
	if h.changes() != 0 || h.outbox() != 0 || h.cursor() != 0 || len(h.dc.sent()) != 0 {
		t.Fatalf("advanced during the outage")
	}
	h.restart()
	h.poll(time.Second)
	if got := h.posted(); len(got) != 1 || !strings.Contains(got[0], "1.6.6") {
		t.Errorf("posted %q after recovery", got)
	}
}

// A restart mid-send keeps the nonce (TestSendCrashAfterAnswer); a restart between steps hands
// off nothing twice.
func TestRestartBetweenSteps(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.failChannel()
	h.publish(6)
	h.restart()
	h.dc.fail = nil
	h.poll(time.Hour)
	h.restart()
	h.poll(time.Hour)
	if h.outbox() != 1 || len(h.dc.sent()) != 1 {
		t.Errorf("%d rows, %d sent", h.outbox(), len(h.dc.sent()))
	}
}

// The job's context ending stops the handoff without an error of its own.
func TestHandoffContextEnded(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 6}))
	h.clock.t = h.clock.t.Add(h.untilDue())
	if err := h.idx.Poll(h.ctx); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(h.ctx)
	cancel()
	if err := h.m.run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("run = %v", err)
	}
	if h.outbox() != 0 || h.cursor() != 0 {
		t.Errorf("handed off after the context ended: %d rows, cursor %d", h.outbox(), h.cursor())
	}
}
