package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// ownerViewer is the server's owner.
func ownerViewer() *webapi.Viewer {
	return &webapi.Viewer{
		UserID: ownerID, Username: "owner", Member: core.Member{UserID: ownerID, GuildOwnerID: ownerID},
		Caps: []core.CapID{CapCasesView, CapChannels, CapPurge},
	}
}

// decode is body as a T.
func decode[T any](t *testing.T, d done) T {
	t.Helper()
	var out T
	if d.err != nil || d.status != http.StatusOK {
		t.Fatalf("%d %s %v", d.status, d.body, d.err)
	}
	if err := json.Unmarshal([]byte(d.body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestListChannels: the channels the viewer can see, by position, with what they may do in each.
func TestListChannels(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	list := func(v *webapi.Viewer) string {
		channels := decode[Channels](t, e.send(t, change{path: PathChannels, viewer: v})).Channels
		out := make([]string, 0, len(channels))
		for _, c := range channels {
			parent := ""
			if c.ParentID != nil {
				parent = "<" + c.ParentID.String()[16:]
			}
			out = append(out, fmt.Sprintf("%s%s %d %s", c.Name, parent, c.Delay, strings.Join(c.Actions, "+")))
		}
		return strings.Join(out, "\n")
	}
	const staff = `thread<101 9 purge+slowmode+lock
thread-shut<102 9 
private<101 9 purge+slowmode+lock
thread-silent<116 9 purge
thread-log<050 9 slowmode+lock
general 7 purge+slowmode+lock
no-manage 7 
forum 7 slowmode+lock
news 7 purge+lock
voice 7 purge+slowmode+lock
voice-shut 7 
category 0 
bot-shut 7 purge+slowmode+lock
no-threads 7 purge+slowmode+lock
stage 7 purge+slowmode+lock
media 7 slowmode+lock
bot-blind 7 purge+slowmode+lock
mod-log 7 slowmode+lock`
	if got := list(nil); got != staff {
		t.Errorf("staff:\n%s", got)
	}
	if got := list(ownerViewer()); !strings.Contains(got, "no-view 7 purge+slowmode") || !strings.Contains(got, "private-shut<116 9 purge+slowmode") ||
		!strings.Contains(got, "thread-hidden<103") || strings.Contains(got, "orphan") || strings.Contains(got, "elsewhere") {
		t.Errorf("owner:\n%s", got)
	}
	v := staffViewer()
	v.Caps = []core.CapID{CapCasesView}
	if got := list(&v); strings.Contains(got, "purge") || strings.Contains(got, "slowmode") || strings.Contains(got, "lock") {
		t.Errorf("without the capabilities:\n%s", got)
	}
}

// TestPurgeRoutes: a purge from the page is always shown first, and deletes what was shown, once.
func TestPurgeRoutes(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	ids := e.fill(general, 5)
	d := e.send(t, change{path: PathPurgePreview, value: general.String(), body: `{"count":3}`})
	p := decode[PurgePreview](t, d)
	if p.Count != 3 || !p.From.Equal(ids[2].Time()) || !p.To.Equal(ids[0].Time()) || p.Kept != "" || p.Scanned != 3 || d.summary != "" {
		t.Errorf("preview %+v, summary %q", p, d.summary)
	}
	if len(e.deleted()) != 0 || len(e.actionRows(t)) != 0 {
		t.Fatal("a preview did something")
	}
	confirm := fmt.Sprintf(`{"token":%q}`, p.Token)
	if got := e.send(t, change{path: PathPurge, value: thread.String(), body: confirm}).problem(t); got != "409 refused: Expired." {
		t.Errorf("in another channel: %s", got)
	}
	if got := e.send(t, change{path: PathPurge, value: general.String(), body: confirm, viewer: ownerViewer()}).problem(t); got != "409 refused: Expired." {
		t.Errorf("by another viewer: %s", got)
	}
	d = e.send(t, change{path: PathPurge, value: general.String(), body: confirm})
	a := decode[ChannelAction](t, d)
	if a.State != StateDone || a.Purge == nil || a.Purge.Deleted != 3 || a.Source != "dashboard" || a.ChannelName != "general" || a.FinishedAt == nil {
		t.Errorf("action %+v %+v", a, a.Purge)
	}
	if want := fmt.Sprintf("purge: channel %d, 3 of 3 messages", general); d.summary != want {
		t.Errorf("summary %q, want %q", d.summary, want)
	}
	if got := slices.Concat(e.deleted()...); !slices.Equal(got, ids[:3]) {
		t.Errorf("deleted %v", got)
	}
	if posts := e.modPosts(t); len(posts) != 1 || !strings.HasSuffix(posts[0], "Result: 3 deleted | via dashboard") {
		t.Errorf("posts %q", posts)
	}
	if got := e.send(t, change{path: PathPurge, value: general.String(), body: confirm}).problem(t); got != "409 refused: Expired." {
		t.Errorf("again: %s", got)
	}
}

// TestPurgeRouteRunning: a purge that takes longer answers its running row, which the page reads
// again until it ended.
func TestPurgeRouteRunning(t *testing.T) {
	t.Parallel()
	gate := newGate()
	e := newChannelEnv(t, envOpts{rest: gate.wrap, wait: time.Nanosecond})
	e.fill(general, 2)
	p := decode[PurgePreview](t, e.send(t, change{path: PathPurgePreview, value: general.String(), body: `{"count":2}`}))
	d := e.send(t, change{path: PathPurge, value: general.String(), body: fmt.Sprintf(`{"token":%q}`, p.Token)})
	a := decode[ChannelAction](t, d)
	if a.State != StateRunning || a.FinishedAt != nil || d.summary != fmt.Sprintf("purge: channel %d, 2 messages, running", general) {
		t.Errorf("action %+v, summary %q", a, d.summary)
	}
	close(gate.release)
	<-e.mod.queue.Settled()
	if a = decode[ChannelAction](t, e.send(t, change{path: PathChannelAction, value: a.ID})); a.State != StateDone || a.Purge.Deleted != 2 {
		t.Errorf("then %+v", a)
	}
}

// TestActionAnswer: an action Discord took answers with its result, though its row can't be read again
// and its channel is gone.
func TestActionAnswer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		path string
		body func(e testEnv) string
	}{
		{PathSlowmode, func(testEnv) string { return `{"delay":"30s"}` }},
		{PathPurge, func(e testEnv) string {
			p := decode[PurgePreview](t, e.send(t, change{path: PathPurgePreview, value: general.String(), body: `{"count":2}`}))
			return fmt.Sprintf(`{"token":%q}`, p.Token)
		}},
	} {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			var e testEnv
			gone := func(r discordREST) discordREST {
				return goneREST{discordREST: r, gone: func() { e.client.Caches.RemoveChannel(general) }}
			}
			e = newChannelEnv(t, envOpts{rest: gone})
			e.fill(general, 2)
			body := tt.body(e)
			e.mod.section.Read = func(context.Context, func(db.DBTX) error) error { return errors.New("connection refused") }
			a := decode[ChannelAction](t, e.send(t, change{path: tt.path, value: general.String(), body: body}))
			if a.State != StateDone || a.FinishedAt == nil || a.ChannelName != "general" || a.ID == "" || a.ID == "0" {
				t.Errorf("action %+v", a)
			}
		})
	}
}

// goneREST calls gone once Discord took an action.
type goneREST struct {
	discordREST
	gone func()
}

func (g goneREST) UpdateChannel(ch snowflake.ID, u discord.ChannelUpdate, opts ...rest.RequestOpt) (discord.Channel, error) {
	defer g.gone()
	return g.discordREST.UpdateChannel(ch, u, opts...)
}

func (g goneREST) BulkDeleteMessages(ch snowflake.ID, ids []snowflake.ID, opts ...rest.RequestOpt) error {
	defer g.gone()
	return g.discordREST.BulkDeleteMessages(ch, ids, opts...)
}

// TestSlowmodeRoute: the delay set, its row and its trail; a refusal of Discord, and no answer.
func TestSlowmodeRoute(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, want, summary string
		err                 error
	}{
		{"set", "", "slowmode: channel %d, 30s", nil},
		{
			"refused", "502 discord_failed: Slowmode failed: missing permissions.", "slowmode: channel %d, 30s, failed",
			refusal(rest.JSONErrorCodeLackPermissionsToPerformAction),
		},
		{
			"no answer", "502 discord_no_answer: No answer from Discord. Check before trying again.",
			"slowmode: channel %d, 30s, no answer", errors.New("connection reset"),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newChannelEnv(t, envOpts{})
			if tt.err != nil {
				e.rest.Fail(discordtest.MethodUpdateChannel, tt.err)
			}
			d := e.send(t, change{path: PathSlowmode, value: general.String(), body: `{"delay":"30s"}`})
			if want := fmt.Sprintf(tt.summary, general); d.summary != want {
				t.Errorf("summary %q, want %q", d.summary, want)
			}
			if tt.err != nil {
				if got := d.problem(t); got != tt.want {
					t.Errorf("answer %q, want %q", got, tt.want)
				}
				return
			}
			if a := decode[ChannelAction](t, d); a.State != StateDone || a.Delay == nil || *a.Delay != 30 || a.Purge != nil {
				t.Errorf("action %+v", a)
			}
		})
	}
}

// TestChannelRouteRefusals: what each route refuses, with nothing done.
func TestChannelRouteRefusals(t *testing.T) {
	t.Parallel()
	const notFound = "404 not_found: Not found."
	e := newChannelEnv(t, envOpts{})
	e.fill(general, 2)
	for _, tt := range []struct {
		path string
		ch   snowflake.ID
		body string
		want string
	}{
		{PathPurgePreview, noManage, `{"count":1}`, "409 refused: Missing here: Manage Messages."},
		{PathPurgePreview, botShut, `{"count":1}`, "409 refused: Bot lacks Manage Messages here."},
		{PathPurgePreview, threadShut, `{"count":1}`, "409 refused: Missing here: Manage Messages."},
		{PathPurgePreview, modLog, `{"count":1}`, "409 refused: Log channel."},
		{PathPurgePreview, forum, `{"count":1}`, "409 refused: No messages here."},
		{PathPurgePreview, general, `{}`, "409 refused: Count or After needed."},
		{PathPurgePreview, general, `{"count":0}`, "409 refused: Count: 1 to 500."},
		{PathPurgePreview, general, `{"count":501}`, "409 refused: Count: 1 to 500."},
		{PathPurgePreview, noView, `{"count":1}`, notFound},
		{PathPurgePreview, threadHidden, `{"count":1}`, notFound},
		{PathPurgePreview, privateShut, `{"count":1}`, notFound},
		{PathPurgePreview, elsewhere, `{"count":1}`, notFound},
		{PathPurgePreview, threadOrphan, `{"count":1}`, notFound},
		{PathPurge, noView, `{"token":"x"}`, notFound},
		{PathPurge, general, `{"token":""}`, "409 refused: Expired."},
		{PathSlowmode, noView, `{"delay":"5s"}`, notFound},
		{PathSlowmode, noManage, `{"delay":"5s"}`, "409 refused: Missing here: Manage Channels."},
		{PathSlowmode, threadSilent, `{"delay":"5s"}`, "409 refused: Missing here: Manage Threads."},
		{PathSlowmode, news, `{"delay":"5s"}`, "409 refused: No slowmode here."},
		{PathSlowmode, general, `{"delay":""}`, "409 refused: Slowmode: 0 to 6h, whole seconds."},
	} {
		if got := e.send(t, change{path: tt.path, value: tt.ch.String(), body: tt.body}).problem(t); got != tt.want {
			t.Errorf("%s %d %s: %s, want %s", tt.path, tt.ch, tt.body, got, tt.want)
		}
	}
	for _, id := range []string{"x", "0", "-1", "99999999999999999999", "12"} {
		if got := e.send(t, change{path: PathChannelAction, value: id}).problem(t); got != notFound {
			t.Errorf("action %q: %s", id, got)
		}
		if got := e.send(t, change{path: PathSlowmode, value: id, body: `{"delay":"5s"}`}).problem(t); got != notFound {
			t.Errorf("channel %q: %s", id, got)
		}
	}
	if len(e.deleted()) != 0 || len(e.actionRows(t)) != 0 {
		t.Errorf("deleted %v, rows %+v", e.deleted(), e.actionRows(t))
	}
	e.rest.Fail(discordtest.MethodGetMessages, errors.New("connection reset"))
	if got := e.send(t, change{path: PathPurgePreview, value: general.String(), body: `{"count":1}`}).problem(t); !strings.HasPrefix(got, "503 discord_unavailable") {
		t.Errorf("unreadable: %s", got)
	}
}

// TestChannelActionsVisible: the history, in SQL, and a single row, in Go, show the same rows: those
// of channels the viewer can see, a private thread's with Manage Threads in its parent.
func TestChannelActionsVisible(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	want := map[string]bool{}
	for _, c := range []struct {
		ch, parent snowflake.ID
		private    bool
		staff      bool
	}{
		{ch: general, staff: true},
		{ch: noManage, staff: true},
		{ch: noView},
		{ch: thread, parent: general, staff: true},
		{ch: threadHidden, parent: noView},
		{ch: private, parent: general, private: true, staff: true},
		{ch: privateShut, parent: noThreads, private: true},
		{ch: threadSilent, parent: noThreads, staff: true},
		{ch: 5},
		{ch: 6, parent: 5}, // deleted ones
	} {
		id, err := insertAction(t.Context(), e.pool, discordtest.GuildID, channelAction{
			channel: c.ch, action: ActionSlowmode, moderator: staffID, source: "bot", createdAt: testNow(),
			details: actionDetails{Name: "then", Parent: c.parent, Private: c.private, Delay: new(int)},
		})
		if err != nil {
			t.Fatal(err)
		}
		want[fmt.Sprint(id)] = c.staff
	}
	for _, v := range []*webapi.Viewer{nil, ownerViewer()} {
		listed := map[string]bool{}
		for _, a := range decode[ChannelActions](t, e.send(t, change{path: PathChannelActions, viewer: v})).Items {
			listed[a.ID] = true
		}
		for id, staff := range want {
			see := staff || v != nil
			d := e.send(t, change{path: PathChannelAction, value: id, viewer: v})
			if listed[id] != see || (d.status == http.StatusOK) != see {
				t.Errorf("owner %v, row %s: listed %v, read %d, want %v", v != nil, id, listed[id], d.status, see)
			}
		}
	}
}

// TestChannelActionsPages: filters, and pages that hold every row once, newest first.
func TestChannelActionsPages(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	r := rand.New(rand.NewPCG(1, 2))
	for range 60 {
		action := ActionPurge
		d := actionDetails{Purge: &purgeRecord{Asked: 1, Oldest: 1, Newest: 1, Filters: purgeQuery{Member: memberID}}}
		if r.IntN(2) == 0 {
			action, d = ActionSlowmode, actionDetails{Delay: new(int)}
		}
		if _, err := insertAction(t.Context(), e.pool, discordtest.GuildID, channelAction{
			channel: []snowflake.ID{general, noManage}[r.IntN(2)], action: action, moderator: []snowflake.ID{staffID, ownerID}[r.IntN(2)],
			source: "bot", createdAt: testNow(), details: d,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []url.Values{
		{},
		{"channel": {general.String()}},
		{"moderator": {ownerID.String()}},
		{"action": {"purge"}},
		{"channel": {general.String(), noManage.String()}, "action": {"purge", "slowmode"}, "moderator": {staffID.String()}},
	} {
		var want []string
		for _, a := range e.actionRows(t) {
			if (q["channel"] == nil || slices.Contains(q["channel"], a.channel.String())) &&
				(q["moderator"] == nil || slices.Contains(q["moderator"], a.moderator.String())) &&
				(q["action"] == nil || slices.Contains(q["action"], a.action)) {
				want = append(want, fmt.Sprint(a.id))
			}
		}
		var got []string
		q.Set("limit", "7")
		for {
			page := decode[ChannelActions](t, e.send(t, change{path: PathChannelActions, query: q.Encode()}))
			for _, a := range page.Items {
				got = append(got, a.ID)
				if _, ok := page.People[a.ModeratorID]; !ok {
					t.Fatalf("moderator %d not named", a.ModeratorID)
				}
				if a.Purge != nil {
					if _, ok := page.People[memberID]; !ok || a.Purge.Member == nil {
						t.Fatal("member purged not named")
					}
				}
			}
			if page.Next == "" {
				break
			}
			q.Set("before", page.Next)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%v: %v, want %v", q, got, want)
		}
	}
	for _, bad := range []string{"channel=x", "moderator=0", "action=lockdown", "limit=0", "before=x", "before=a&before=b", "state=done"} {
		if d := e.send(t, change{path: PathChannelActions, query: bad}); d.status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, d.status)
		}
	}
}

// TestDeletedChannelName: a row of a channel that is gone shows the name it had.
func TestDeletedChannelName(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	d := decode[ChannelAction](t, e.send(t, change{path: PathSlowmode, value: general.String(), body: `{"delay":"0"}`}))
	e.client.Caches.RemoveChannel(general)
	if a := decode[ChannelAction](t, e.send(t, change{path: PathChannelAction, value: d.ID, viewer: ownerViewer()})); a.ChannelName != "general" {
		t.Errorf("name %q", a.ChannelName)
	}
}
