package extannounce

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logtest"
)

// nonceWindow is how long the fake Discord remembers a nonce, as Discord does for a few minutes.
const nonceWindow = 5 * time.Minute

// sentMessage is a message the fake Discord created.
type sentMessage struct {
	id      snowflake.ID
	channel snowflake.ID
	mc      discord.MessageCreate
	file    string // the attachment's content, "" for none
}

// message is m as Discord returns it.
func (m *sentMessage) message() *discord.Message {
	return &discord.Message{ID: m.id, ChannelID: m.channel, Embeds: m.mc.Embeds, Components: m.mc.Components}
}

// fakeDiscord is a fake of CreateMessage that, like Discord, answers a repeated nonce sent with
// enforce_nonce inside its window with the message already created, creating nothing.
type fakeDiscord struct {
	clock *clocktest.Clock

	mu     sync.Mutex
	calls  []sentMessage // every call, failed ones included
	posted []sentMessage // the messages created
	nonces map[string]sentMessage
	at     map[string]time.Time
	// fail, when set, decides a call's error before anything is created.
	fail func(channel snowflake.ID, mc discord.MessageCreate) error
	// lose, when set and true, creates the message and then loses the answer (an ambiguous outcome).
	lose func() bool
	// after, when set, runs once the message is created, before the answer returns.
	after func()
	// block, when set, makes a call wait for its context to end and fail with its error; it is
	// called as the wait starts.
	block func()
}

// CreateMessage honours the call's context: one already ended fails the call.
func (d *fakeDiscord) CreateMessage(channel snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt,
) (*discord.Message, error) {
	ctx := discordtest.RequestContext(opts)
	d.mu.Lock()
	if block := d.block; block != nil && ctx != nil {
		d.calls = append(d.calls, sentMessage{channel: channel, mc: mc})
		d.mu.Unlock()
		block()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	defer d.mu.Unlock()
	call := sentMessage{channel: channel, mc: mc}
	for _, f := range mc.Files {
		b, err := io.ReadAll(f.Reader)
		if err != nil {
			return nil, err
		}
		call.file = string(b)
	}
	d.calls = append(d.calls, call)
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if d.fail != nil {
		if err := d.fail(channel, mc); err != nil {
			return nil, err
		}
	}
	if prev, ok := d.nonces[mc.Nonce]; ok && mc.EnforceNonce && d.clock.Now().Sub(d.at[mc.Nonce]) < nonceWindow {
		return prev.message(), nil
	}
	call.id = snowflake.ID(len(d.posted) + 1)
	d.posted = append(d.posted, call)
	if mc.Nonce != "" {
		if d.nonces == nil {
			d.nonces, d.at = map[string]sentMessage{}, map[string]time.Time{}
		}
		d.nonces[mc.Nonce], d.at[mc.Nonce] = call, d.clock.Now()
	}
	if d.lose != nil && d.lose() {
		return nil, errors.New("read: connection reset by peer")
	}
	if d.after != nil {
		d.after()
	}
	return call.message(), nil
}

func (d *fakeDiscord) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

func (d *fakeDiscord) sent() []sentMessage {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]sentMessage(nil), d.posted...)
}

// restErr is the error disgo returns for a Discord answer with status and code.
func restErr(status int, code rest.JSONErrorCode) error {
	return &rest.Error{Response: &http.Response{StatusCode: status, Status: http.StatusText(status)}, Code: code}
}

// postRow is an outbox row's sending state.
type postRow struct {
	attempts  int
	lastError string
	nextAt    time.Time
	sentAt    *time.Time
}

// row reads outbox row id; false when it is gone.
func (h *harness) row(id int64) (postRow, bool) {
	h.t.Helper()
	var r postRow
	err := h.pool.QueryRow(h.ctx, `SELECT attempts, last_error, next_at, sent_at FROM extannounce_posts WHERE id = $1`, id).
		Scan(&r.attempts, &r.lastError, &r.nextAt, &r.sentAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return postRow{}, false
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return r, true
}

// queue writes an outbox row for url with changes, due now, as the handoff does for a change
// made now (by the database's clock).
func (h *harness) queue(url string, changes ...extindex.Change) int64 {
	h.t.Helper()
	raw, err := (&extindex.ChangeSet{Changes: changes}).Encode()
	if err != nil {
		h.t.Fatal(err)
	}
	return h.queueRaw(url, raw)
}

// queuedChanges is the base of the change IDs of rows queue writes.
const queuedChanges = 1 << 40

// queueRaw writes an outbox row for url with the stored diff raw, due now. Its change ID is
// past any the index logs in a test.
func (h *harness) queueRaw(url string, raw []byte) int64 {
	h.t.Helper()
	h.change++
	var id int64
	if err := h.pool.QueryRow(h.ctx, `INSERT INTO extannounce_posts (guild_id, change_id, url, created_at, diff, next_at)
		VALUES ($1, $2, $3, now(), $4, $5) RETURNING id`, testGuild, queuedChanges+h.change, url, raw, h.clock.Now()).Scan(&id); err != nil {
		h.t.Fatal(err)
	}
	return id
}

// sendHarness is a harness whose repositories (testURL, then others) are seeded, each routed to
// its channel, so rows queued for them are sent by the next run.
func sendHarness(t *testing.T, channels ...snowflake.ID) *harness {
	t.Helper()
	h := newHarness(t)
	ix := h.ix.Current()
	ix.Repositories = nil
	s := Settings{}
	for i, ch := range channels {
		u := repoURL(i)
		ix.Repositories = append(ix.Repositories, extindex.Repository{URL: u, Link: extindex.LinkAPK})
		s.Routes = append(s.Routes, Route{URL: u, Channel: ch})
		h.serve(u, v2Body("Repo", pkgAlpha5()))
	}
	h.ix.Set(ix)
	h.set.Set(s)
	h.poll(0)
	return h
}

func repoURL(i int) string {
	if i == 0 {
		return testURL
	}
	return fmt.Sprintf("https://repo%d.example.org/index.json", i)
}

// update is an update of a package named name.
func update(name string) extindex.Change {
	pkg := "org.example." + strings.ToLower(strings.ReplaceAll(name, " ", ""))
	return extindex.Change{
		Kind: extindex.Updated,
		Old:  extindex.Package{Pkg: pkg, Name: name, Code: 1, Version: "1.0", Content: extindex.ContentSafe, Langs: []string{"en"}},
		New: extindex.Package{
			Pkg: pkg, Name: name, Code: 2, Version: "1.1", Content: extindex.ContentSafe, Langs: []string{"en"},
			APK: "https://repo.example.org/apk/" + pkg + ".apk",
		},
	}
}

// shownLines is the first name each sent message lists, by channel (its first embed's description).
func shownLines(msgs []sentMessage) []string {
	out := make([]string, len(msgs))
	for i := range msgs {
		desc := msgs[i].mc.Embeds[0].Description
		name, _, _ := strings.Cut(strings.TrimPrefix(desc, "**"), "**")
		out[i] = fmt.Sprintf("%d:%s", msgs[i].channel, name)
	}
	return out
}

// A sent message: the rendered post with the row's nonce, enforced, pinging nobody; the row
// keeps its message ID.
func TestSendMessage(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	id := h.queue(testURL, update("Alpha"))
	h.poll(runEvery)
	sent := h.dc.sent()
	if len(sent) != 1 {
		t.Fatalf("%d messages", len(sent))
	}
	mc := sent[0].mc
	want, _ := postRenderer(testRepo(), extindex.Filter{}).render(newPublish([]extindex.Change{update("Alpha")}, nil, 0))
	if sent[0].channel != 7 || mc.Nonce != fmt.Sprintf("extannounce-%d", id) || !mc.EnforceNonce ||
		mc.AllowedMentions == nil || !reflect.DeepEqual(*mc.AllowedMentions, discord.AllowedMentions{}) ||
		mc.Content != "" || len(mc.Files) != 0 || !reflect.DeepEqual(mc.Embeds, want.embeds) {
		t.Errorf("message = %+v", mc)
	}
	r, ok := h.row(id)
	if !ok || r.sentAt == nil || !r.sentAt.Equal(h.clock.Now()) {
		t.Errorf("row = %+v", r)
	}
	// Sent rows aren't sent again.
	h.poll(runEvery)
	if n := h.dc.callCount(); n != 1 {
		t.Errorf("%d calls after a second run", n)
	}
}

// A partial post to a channel the cache doesn't have carries changes.md; changes the row didn't
// store are counted in it.
func TestSendFileWithOmitted(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	raw, err := (&extindex.ChangeSet{Omitted: map[extindex.ChangeKind]int{extindex.Updated: 400}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	h.queueRaw(testURL, raw)
	h.poll(runEvery)
	sent := h.dc.sent()
	if len(sent) != 1 || len(sent[0].mc.Files) != 1 || sent[0].mc.Files[0].Name != attachmentName ||
		sent[0].file != "… 400 more lines not shown\n" ||
		sent[0].mc.Embeds[0].Title != "400 extensions updated" || sent[0].mc.Embeds[0].Description != "and 400 more" {
		t.Errorf("sent = %+v", sent)
	}
}

// A crash between Discord's answer and the row's update posts once: the next run, inside the
// nonce window, gets the message already created and records it.
func TestSendCrashAfterAnswer(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	id := h.queue(testURL, update("Alpha"))
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	h.dc.after = cancel // the process dies with the answer in hand
	if err := h.step(ctx, runEvery); !errors.Is(err, context.Canceled) {
		t.Fatalf("run = %v, want the context's end", err)
	}
	if r, _ := h.row(id); r.sentAt != nil {
		t.Fatalf("row marked sent: %+v", r)
	}
	h.dc.after = nil
	h.restart()
	h.poll(time.Minute)
	sent := h.dc.sent()
	r, _ := h.row(id)
	if len(sent) != 1 || h.dc.callCount() != 2 || r.sentAt == nil {
		t.Errorf("%d messages, %d calls, row %+v", len(sent), h.dc.callCount(), r)
	}
}

// An ambiguous outcome is retried at once and after 30 s with the same nonce, then on the
// channel's backoff; an answer lost after Discord created the message posts once.
func TestSendAmbiguous(t *testing.T) {
	t.Parallel()
	t.Run("lost answer", func(t *testing.T) {
		t.Parallel()
		h := sendHarness(t, 7)
		id := h.queue(testURL, update("Alpha"))
		lost := false
		h.dc.lose = func() bool { lost = !lost; return lost } // the first answer only
		h.poll(runEvery)
		r, _ := h.row(id)
		if n := len(h.dc.sent()); n != 1 || h.dc.callCount() != 2 || r.sentAt == nil || r.attempts != 0 {
			t.Errorf("%d messages, %d calls, row %+v", n, h.dc.callCount(), r)
		}
	})
	t.Run("server errors", func(t *testing.T) {
		t.Parallel()
		h := sendHarness(t, 7)
		id := h.queue(testURL, update("Alpha"))
		h.dc.fail = func(snowflake.ID, discord.MessageCreate) error { return restErr(http.StatusBadGateway, 0) }
		h.poll(runEvery)
		r, _ := h.row(id)
		// The call and its immediate retry are one attempt.
		if h.dc.callCount() != 2 || r.attempts != 1 || r.lastError != "HTTP 502" || !r.nextAt.Equal(h.clock.Now().Add(resendAfter)) {
			t.Fatalf("after the first run: %d calls, row %+v", h.dc.callCount(), r)
		}
		if hl := h.m.Health(h.ctx); hl.Worst() != core.StateOK || waitingText(&hl, 7) != "1, attempt 1" {
			t.Errorf("health = %+v", hl)
		}
		h.poll(resendAfter)
		r, _ = h.row(id)
		if h.dc.callCount() != 3 || r.attempts != 2 || !r.nextAt.Equal(h.clock.Now().Add(2*time.Minute)) {
			t.Fatalf("after the second run: %d calls, row %+v", h.dc.callCount(), r)
		}
		h.poll(2 * time.Minute)
		if hl := h.m.Health(h.ctx); hl.Worst() != core.StateDegraded || waitingText(&hl, 7) != "1, attempt 3" {
			t.Errorf("health = %+v", hl)
		}
		h.dc.fail = nil
		h.poll(4 * time.Minute)
		if r, _ := h.row(id); r.sentAt == nil || len(h.dc.sent()) != 1 {
			t.Errorf("row %+v after recovery", r)
		}
		if hl := h.m.Health(h.ctx); hl.Worst() != core.StateOK {
			t.Errorf("health after recovery = %+v", hl)
		}
	})
}

// A missing channel holds back only its own rows; once it is back they are sent in order. The
// channel isn't cached, so Discord's 10003 decides.
func TestSendMissingChannel(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 100, 200)
	h.queue(repoURL(0), update("A1"))
	h.queue(repoURL(1), update("B1"))
	h.queue(repoURL(0), update("A2"))
	h.queue(repoURL(1), update("B2"))
	h.dc.fail = func(ch snowflake.ID, _ discord.MessageCreate) error {
		if ch == 100 {
			return restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel)
		}
		return nil
	}
	h.poll(runEvery)
	if got := shownLines(h.dc.sent()); !reflect.DeepEqual(got, []string{"200:B1", "200:B2"}) {
		t.Errorf("sent %v", got)
	}
	if h.dc.callCount() != 3 {
		t.Errorf("%d calls, want one to the missing channel and two to the other", h.dc.callCount())
	}
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateDegraded || healthtest.Problems(&hl) != "channel 100: Channel deleted" ||
		waitingText(&hl, 100) != "2, attempt 1" {
		t.Errorf("health = %+v", hl)
	}
	h.dc.fail = nil
	h.poll(runEvery) // still inside the channel's minute
	if n := len(h.dc.sent()); n != 2 {
		t.Errorf("sent during the wait: %d", n)
	}
	h.poll(runEvery)
	if got := shownLines(h.dc.sent()); !reflect.DeepEqual(got, []string{"200:B1", "200:B2", "100:A1", "100:A2"}) {
		t.Errorf("sent %v", got)
	}
}

// typedNilErr is a nil *rest.Error as an error: the programmer error ADR 0014's G15 covers.
func typedNilErr() error {
	var re *rest.Error
	return re
}

// A send failing with a wrapped typed-nil *rest.Error reads as HTTP 0, not ambiguous (G15): the
// row waits on the channel's backoff rather than being sent again at once.
func TestSendTypedNil(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	logs := &logtest.Log{}
	h.m = New(Deps{
		Settings: h.set, Pool: h.pool, GuildID: testGuild, Index: h.idx, REST: h.dc, Caches: h.caches, Locales: h.locales,
		Would: &h.would, Now: h.clock.Now, Log: slog.New(logs),
	})
	id := h.queue(testURL, update("Alpha"))
	h.dc.fail = func(snowflake.ID, discord.MessageCreate) error {
		return fmt.Errorf("create message: %w", typedNilErr())
	}
	h.poll(runEvery)
	r, _ := h.row(id)
	if h.dc.callCount() != 1 || r.attempts != 1 || r.lastError != "HTTP 0" || !r.nextAt.Equal(h.clock.Now().Add(chanWait(1))) {
		t.Errorf("%d calls, row %+v, want one call and a wait of %v", h.dc.callCount(), r, chanWait(1))
	}
	if w := warnings(logs); !slices.Equal(w, []string{"post waiting"}) {
		t.Errorf("warnings = %q, want one post waiting", w)
	}
}

// Missing access and permissions wait on the channel's backoff, doubling to an hour.
func TestSendMissingPermissions(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	id := h.queue(testURL, update("Alpha"))
	h.dc.fail = func(snowflake.ID, discord.MessageCreate) error {
		return restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction)
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}
	for i, w := range want {
		h.poll(runEvery + time.Duration(i)*time.Hour)
		r, _ := h.row(id)
		if r.attempts != i+1 || r.lastError != reasonMissingPermissions || !r.nextAt.Equal(h.clock.Now().Add(w)) {
			t.Errorf("attempt %d: row %+v, want a wait of %v", i+1, r, w)
		}
	}
	if h.dc.callCount() != 3 {
		t.Errorf("%d calls", h.dc.callCount())
	}
}

// cachedChannel is a channel of kind as the gateway caches it.
func cachedChannel(tb testing.TB, id snowflake.ID, kind discord.ChannelType) discord.GuildChannel {
	tb.Helper()
	var ch discord.UnmarshalChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","parent_id":"1","name":"c"}`,
		id, kind, testGuild), &ch); err != nil {
		tb.Fatal(err)
	}
	gc, ok := ch.Channel.(discord.GuildChannel)
	if !ok {
		tb.Fatalf("%T isn't a guild channel", ch)
	}
	return gc
}

// A cached thread is refused without a call; the row waits and health names the channel.
func TestSendCachedThread(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 300)
	h.caches.AddChannel(cachedChannel(t, 300, discord.ChannelTypeGuildPublicThread))
	id := h.queue(testURL, update("Alpha"))
	h.poll(runEvery)
	r, _ := h.row(id)
	if h.dc.callCount() != 0 || r.attempts != 1 || r.lastError != reasonNotText || r.sentAt != nil {
		t.Errorf("%d calls, row %+v", h.dc.callCount(), r)
	}
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateDegraded || waitingText(&hl, 300) != "1, attempt 1" {
		t.Errorf("health = %+v", hl)
	}
	// A text channel in the cache is sent to.
	h.caches.AddChannel(cachedChannel(t, 300, discord.ChannelTypeGuildText))
	h.poll(time.Minute)
	if r, _ := h.row(id); r.sentAt == nil || h.dc.callCount() != 1 {
		t.Errorf("%d calls, row %+v", h.dc.callCount(), r)
	}
}

// A message Discord refuses as invalid (50035) is sent once more in the minimal form; refused
// again, the row is dropped. Any other 400 waits on the channel's backoff.
func TestSendInvalid(t *testing.T) {
	t.Parallel()
	t.Run("other 400", func(t *testing.T) {
		t.Parallel()
		h := sendHarness(t, 7)
		id := h.queue(testURL, update("Alpha"))
		h.dc.fail = func(snowflake.ID, discord.MessageCreate) error { return restErr(http.StatusBadRequest, 50006) }
		h.poll(runEvery)
		r, ok := h.row(id)
		if !ok || h.dc.callCount() != 1 || r.attempts != 1 || r.lastError != "Discord error 50006" ||
			!r.nextAt.Equal(h.clock.Now().Add(time.Minute)) {
			t.Errorf("%d calls, row %+v (kept %v)", h.dc.callCount(), r, ok)
		}
	})
	invalid := restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody)
	t.Run("minimal sent", func(t *testing.T) {
		t.Parallel()
		h := sendHarness(t, 7)
		id := h.queue(testURL, update("Alpha"))
		h.dc.fail = func(_ snowflake.ID, mc discord.MessageCreate) error {
			if mc.Embeds[0].Title != "" { // the full form; the minimal one has no title
				return invalid
			}
			return nil
		}
		h.poll(runEvery)
		sent := h.dc.sent()
		r, _ := h.row(id)
		if h.dc.callCount() != 2 || len(sent) != 1 || sent[0].mc.Embeds[0].Description != "1 extension updated" ||
			sent[0].mc.Nonce != fmt.Sprintf("extannounce-%d", id) || r.sentAt == nil {
			t.Errorf("%d calls, sent %+v, row %+v", h.dc.callCount(), sent, r)
		}
	})
	t.Run("dropped", func(t *testing.T) {
		t.Parallel()
		h := sendHarness(t, 7)
		id := h.queue(testURL, update("Alpha"))
		later := h.queue(testURL, update("Beta"))
		h.dc.fail = func(_ snowflake.ID, mc discord.MessageCreate) error {
			if strings.Contains(mc.Embeds[0].Description, "Beta") {
				return nil
			}
			return invalid
		}
		h.poll(runEvery)
		if _, ok := h.row(id); ok {
			t.Errorf("refused row kept")
		}
		if r, _ := h.row(later); r.sentAt == nil || h.dc.callCount() != 3 {
			t.Errorf("%d calls, later row %+v", h.dc.callCount(), r)
		}
	})
}

// A backlog of 12 rows is sent over three runs, five at a time, in order.
func TestSendBacklog(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	want := make([]string, 0, 12)
	for i := range 12 {
		name := fmt.Sprintf("Ext %02d", i)
		h.queue(testURL, update(name))
		want = append(want, "7:"+name)
	}
	for run, n := range []int{5, 10, 12, 12} {
		h.poll(runEvery)
		if got := len(h.dc.sent()); got != n {
			t.Errorf("run %d: %d sent, want %d", run+1, got, n)
		}
	}
	if got := shownLines(h.dc.sent()); !reflect.DeepEqual(got, want) {
		t.Errorf("order %v", got)
	}
}

// A row whose every change the filters now drop is deleted unsent, without a call and without
// counting against the run's rows.
func TestSendFiltered(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	ix := h.ix.Current()
	ix.Content = extindex.ContentSafeOnly
	h.ix.Set(ix)
	nsfw := update("Hidden")
	nsfw.New.Content = extindex.ContentNSFW
	ids := make([]int64, 0, 6)
	for range 6 {
		ids = append(ids, h.queue(testURL, nsfw))
	}
	kept := h.queue(testURL, update("Shown"))
	h.poll(runEvery)
	for _, id := range ids {
		if _, ok := h.row(id); ok {
			t.Errorf("filtered row %d kept", id)
		}
	}
	if r, _ := h.row(kept); r.sentAt == nil || h.dc.callCount() != 1 {
		t.Errorf("%d calls, row %+v", h.dc.callCount(), r)
	}
}

// A row unsent for 7 days (by the database's clock) is dropped before it is sent, logged at
// warn; health is Degraded for an hour.
func TestSendDropsAfterSevenDays(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	old := h.queue(testURL, update("Old"), update("Older"))
	h.dc.fail = func(snowflake.ID, discord.MessageCreate) error {
		return restErr(http.StatusForbidden, rest.JSONErrorCodeMissingAccess)
	}
	h.poll(runEvery)
	// Its repository was seeded before it, so only the age drops it.
	extindextest.AgeSeeds(t, h.pool, testGuild, 8*24*time.Hour)
	h.exec(`UPDATE extannounce_posts SET created_at = now() - interval '7 days 1 minute' WHERE id = $1`, old)
	young := h.queue(testURL, update("Young"))
	h.dc.fail = nil
	h.poll(2 * time.Minute)
	if _, ok := h.row(old); ok {
		t.Errorf("old row kept")
	}
	if r, _ := h.row(young); r.sentAt == nil || len(h.dc.sent()) != 1 {
		t.Errorf("young row %+v, %d sent", r, len(h.dc.sent()))
	}
	if len(h.logs.At(slog.LevelWarn, "unsent post dropped")) == 0 {
		t.Errorf("drop not logged: %q", warnings(h.logs))
	}
	if hl := h.m.Health(h.ctx); healthtest.Problems(&hl) != "1 unsent post dropped: too old" {
		t.Errorf("health = %+v", hl)
	}
	h.clock.Advance(droppedFor)
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateOK {
		t.Errorf("health an hour later = %+v", hl)
	}
}

// The nonce is left out once it would pass Discord's 25 characters.
func TestSendNonceLength(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	raw, err := (&extindex.ChangeSet{Changes: []extindex.Change{update("Alpha")}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []int64{9_999_999_999_999, 10_000_000_000_000} {
		h.exec(`INSERT INTO extannounce_posts (id, guild_id, change_id, url, created_at, diff, next_at)
			OVERRIDING SYSTEM VALUE VALUES ($1, $2, $3, $4, now(), $5, $6)`, id, testGuild, i+1, testURL, raw, h.clock.Now())
	}
	h.poll(runEvery)
	sent := h.dc.sent()
	if len(sent) != 2 || sent[0].mc.Nonce != "extannounce-9999999999999" || !sent[0].mc.EnforceNonce ||
		sent[1].mc.Nonce != "" || sent[1].mc.EnforceNonce {
		t.Errorf("sent = %+v", sent)
	}
}

// A removed repository's rows are deleted unsent once a poll has deleted its feed (Removed),
// logged at info.
func TestSendRemovedRepository(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7, 8)
	h.queue(repoURL(1), update("Gone"))
	ix := h.ix.Current()
	ix.Repositories = ix.Repositories[:1]
	h.ix.Set(ix)
	h.poll(runEvery)
	if h.dc.callCount() != 0 || h.count(`SELECT count(*) FROM extannounce_posts`) != 0 {
		t.Errorf("%d calls, %d rows", h.dc.callCount(), h.count(`SELECT count(*) FROM extannounce_posts`))
	}
	if len(h.logs.At(slog.LevelInfo, "repository removed")) == 0 {
		t.Errorf("removal not logged")
	}
}

func TestNextPost(t *testing.T) {
	t.Parallel()
	now := healthNow()
	chans := map[string]snowflake.ID{"a": 1, "b": 1, "c": 2, "d": 0}
	h := func(id int64, url string, wait time.Duration) head {
		return head{ID: id, URL: url, NextAt: now.Add(wait), Pending: 1}
	}
	cases := []struct {
		name  string
		heads []head
		want  int64 // 0: none
	}{
		{"lowest id", []head{h(3, "c", 0), h(2, "b", 0), h(4, "a", 0)}, 2},
		{"waiting head holds its channel", []head{h(1, "a", time.Minute), h(2, "b", 0), h(3, "c", 0)}, 3},
		{"nothing due", []head{h(1, "a", time.Minute), h(2, "c", time.Second)}, 0},
		{"repository gone or without a channel", []head{h(1, "x", 0), h(2, "d", 0), h(5, "c", 0)}, 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := nextPost(tc.heads, chans, now)
			if (tc.want == 0) == ok || ok && got.head.ID != tc.want {
				t.Errorf("nextPost = %+v, %v; want %d", got, ok, tc.want)
			}
		})
	}
	got := channelHeads([]head{h(4, "b", 0), h(3, "a", time.Hour), h(9, "c", 0)}, chans)
	if len(got) != 2 || got[0].channel != 1 || got[0].head.ID != 3 || got[0].pending != 2 || got[1].channel != 2 {
		t.Errorf("channelHeads = %+v", got)
	}
}

func TestClassifySend(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want sendFailure
	}{
		{"timeout", fmt.Errorf("send: %w", context.DeadlineExceeded), sendFailure{reason: reasonTimeout, ambiguous: true, timeout: true}},
		{"connection", errors.New("connection reset"), sendFailure{reason: reasonConnection, ambiguous: true}},
		{"cancelled and timed out", errors.Join(context.Canceled, context.DeadlineExceeded), sendFailure{reason: reasonTimeout, ambiguous: true, timeout: true}},
		{"5xx", restErr(http.StatusServiceUnavailable, 0), sendFailure{reason: "HTTP 503", ambiguous: true}},
		{"unknown channel", restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel), sendFailure{reason: reasonUnknownChannel}},
		{"missing access", restErr(http.StatusForbidden, rest.JSONErrorCodeMissingAccess), sendFailure{reason: reasonMissingAccess}},
		{"invalid form", restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody), sendFailure{reason: "Discord error 50035", invalid: true}},
		{"other 400", restErr(http.StatusBadRequest, 50006), sendFailure{reason: "Discord error 50006"}},
		{"400", restErr(http.StatusBadRequest, 0), sendFailure{reason: "HTTP 400"}},
		{"429", restErr(http.StatusTooManyRequests, 0), sendFailure{reason: "HTTP 429"}},
		{"other code", restErr(http.StatusForbidden, 20001), sendFailure{reason: "Discord error 20001"}},
		{"typed nil", typedNilErr(), sendFailure{reason: "HTTP 0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := classifySend(fmt.Errorf("send post 1: %w", tc.err)); got != tc.want {
				t.Errorf("classifySend = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestChanWait(t *testing.T) {
	t.Parallel()
	for n, want := range map[int]time.Duration{1: time.Minute, 2: 2 * time.Minute, 6: 32 * time.Minute, 7: time.Hour, 1 << 30: time.Hour} {
		if got := chanWait(n); got != want {
			t.Errorf("chanWait(%d) = %v, want %v", n, got, want)
		}
	}
}

// TestPermissions pins what the module declares: everything its own calls need (ADR 0009).
func TestPermissions(t *testing.T) {
	t.Parallel()
	const want = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionEmbedLinks |
		discord.PermissionAttachFiles
	if Permissions != want {
		t.Errorf("Permissions = %d, want %d", Permissions, want)
	}
	if got := (*Module)(nil).Permissions(); got != want {
		t.Errorf("method = %d, want %d", got, want)
	}
}

// A row whose repository now posts to another channel than the one it failed on is sent there
// at once; until then health names the channel that failed.
func TestSendChannelChanged(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 100)
	id := h.queue(testURL, update("Alpha"))
	h.dc.fail = func(ch snowflake.ID, _ discord.MessageCreate) error {
		if ch == 100 {
			return restErr(http.StatusForbidden, rest.JSONErrorCodeMissingAccess)
		}
		return nil
	}
	h.poll(runEvery)
	s := h.set.Current()
	s.Routes[0].Channel = 200
	h.set.Set(s)
	if hl := h.m.Health(h.ctx); waitingText(&hl, 100) != "1, attempt 1" {
		t.Errorf("health = %+v", hl)
	}
	h.poll(time.Second)
	if r, _ := h.row(id); r.sentAt == nil || h.dc.callCount() != 2 || h.dc.sent()[0].channel != 200 {
		t.Errorf("%d calls, row %+v", h.dc.callCount(), r)
	}
}

// The run's sending budget: 60 s by default; ended, nothing more is sent or deleted.
func TestSendBudget(t *testing.T) {
	t.Parallel()
	t.Run("defaults", func(t *testing.T) {
		t.Parallel()
		m := New(Deps{GuildID: testGuild, Now: time.Now, Log: slog.New(slog.DiscardHandler)})
		b, cancel := m.sendBudget(t.Context())
		defer cancel()
		c, cancelCall := m.callCtx(b)
		defer cancelCall()
		bd, _ := b.Deadline()
		cd, _ := c.Deadline()
		if d := time.Until(bd); d <= sendBudget-time.Second || d > sendBudget {
			t.Errorf("budget of %v", d)
		}
		if d := time.Until(cd); d <= sendTimeout-time.Second || d > sendTimeout {
			t.Errorf("call timeout of %v", d)
		}
	})
	t.Run("ended before the loop", func(t *testing.T) {
		t.Parallel()
		h := sendHarness(t, 7)
		ix := h.ix.Current()
		ix.Content = extindex.ContentSafeOnly
		h.ix.Set(ix)
		nsfw := update("Hidden")
		nsfw.New.Content = extindex.ContentNSFW
		filtered := h.queue(testURL, nsfw)
		h.m.sendBudget = func(ctx context.Context) (context.Context, context.CancelFunc) {
			b, cancel := context.WithCancel(ctx)
			cancel()
			return b, cancel
		}
		h.poll(runEvery)
		if _, ok := h.row(filtered); !ok || h.dc.callCount() != 0 {
			t.Errorf("row deleted or sent after the budget: %d calls", h.dc.callCount())
		}
	})
	t.Run("cut call", func(t *testing.T) {
		t.Parallel()
		h := sendHarness(t, 7)
		id := h.queue(testURL, update("Alpha"))
		later := h.queue(testURL, update("Beta"))
		before, _ := h.row(id)
		var cut context.CancelFunc
		h.m.sendBudget = func(ctx context.Context) (context.Context, context.CancelFunc) {
			b, cancel := context.WithCancel(ctx)
			cut = cancel
			return b, cancel
		}
		h.dc.block = func() { cut() }
		h.poll(runEvery)
		// No full call yet: the row is as it was, and nothing after it was tried.
		if r, _ := h.row(id); !reflect.DeepEqual(r, before) || h.dc.callCount() != 1 {
			t.Errorf("%d calls, row %+v, want %+v", h.dc.callCount(), r, before)
		}
		if r, _ := h.row(later); r.attempts != 0 || r.sentAt != nil {
			t.Errorf("later row %+v", r)
		}
		h.dc.block = nil
		h.m.sendBudget = context.WithCancel
		h.poll(runEvery)
		if sent := h.dc.sent(); len(sent) != 2 || sent[0].mc.Nonce != fmt.Sprintf("extannounce-%d", id) {
			t.Errorf("sent %+v", sent)
		}
	})
	t.Run("cut after a full call", func(t *testing.T) {
		t.Parallel()
		h := sendHarness(t, 7)
		id := h.queue(testURL, update("Alpha"))
		h.dc.fail = func(snowflake.ID, discord.MessageCreate) error { return restErr(http.StatusServiceUnavailable, 0) }
		h.poll(runEvery) // one attempt: the call and its retry
		h.dc.fail = nil
		var cut context.CancelFunc
		h.m.sendBudget = func(ctx context.Context) (context.Context, context.CancelFunc) {
			b, cancel := context.WithCancel(ctx)
			cut = cancel
			return b, cancel
		}
		h.dc.block = func() { cut() }
		h.poll(resendAfter)
		if r, _ := h.row(id); r.attempts != 2 || r.lastError != reasonTimeout || !r.nextAt.Equal(h.clock.Now().Add(2*time.Minute)) {
			t.Errorf("row %+v", r)
		}
	})
}

// A call past its own timeout is ambiguous: no immediate retry (a rate-limit wait times out the
// same way), tried again after 30 s.
func TestSendCallTimeout(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	id := h.queue(testURL, update("Alpha"))
	h.m.callCtx = func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithDeadline(ctx, time.Unix(0, 0))
	}
	h.poll(runEvery)
	r, _ := h.row(id)
	if h.dc.callCount() != 1 || r.attempts != 1 || r.lastError != reasonTimeout || !r.nextAt.Equal(h.clock.Now().Add(resendAfter)) {
		t.Errorf("%d calls, row %+v", h.dc.callCount(), r)
	}
}

// waitingText is the group of the channel id's waiting posts: how many, and the attempts of the next.
func waitingText(h *core.Health, id snowflake.ID) string {
	for i := range h.Groups {
		if g := &h.Groups[i]; g.Title != nil && healthtest.Value(g.Title) == "channel "+id.String() {
			one := core.Health{Groups: []core.Group{*g}}
			return healthtest.Figure(&one, "Unsent posts") + ", attempt " + healthtest.Figure(&one, "Attempts")
		}
	}
	return ""
}
