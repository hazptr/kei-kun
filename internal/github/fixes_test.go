package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// Members and messages of the fixed reply tests.
const (
	fixA snowflake.ID = 1215000000000000101
	fixB snowflake.ID = 1215000000000000102
)

// fixHarness is the hints harness with hints off and fixed replies on in hintChan and hintForum: every
// issue of hintItems is open but #7.
type fixHarness struct {
	*hintsHarness
	out *failingREST
	msg snowflake.ID // the last message posted
}

// failingREST refuses sends with err while it is set, the rest is the fake's: it holds what was sent.
type failingREST struct {
	*discordtest.Rest
	err      error
	once     bool                  // only the next one
	attempts int                   // refused
	last     discord.MessageCreate // the last one refused
}

func (r *failingREST) CreateMessage(ch snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	if r.err != nil {
		r.attempts++
		r.last = mc
		err := r.err
		if r.once {
			r.err = nil
		}
		return nil, err
	}
	return r.Rest.CreateMessage(ch, mc, opts...)
}

func newFixHarness(t *testing.T) *fixHarness {
	t.Helper()
	h := &fixHarness{hintsHarness: newHintsHarness(t), msg: 1215000000000001000}
	h.edit(func(s *Settings) {
		s.Hints, s.HintChannels = HintsOff, nil
		s.Fixed, s.FixedChannels = FixedOn, []snowflake.ID{hintChan, hintForum}
	})
	h.out = &failingREST{Rest: h.rest}
	h.m.discord.REST = h.out
	// The module's guild isn't the one events are built for.
	h.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: testGuild, OwnerID: owner}})
	h.client.Caches.AddRole(discord.Role{ID: staffRole, GuildID: testGuild})
	return h
}

// restart is the hints harness's, with the same Discord.
func (h *fixHarness) restart() {
	h.hintsHarness.restart()
	h.m.discord.REST = h.out
}

// makeStaff gives user the staff role.
func (h *fixHarness) makeStaff(user snowflake.ID) {
	for _, g := range []snowflake.ID{testGuild, discordtest.GuildID} {
		h.client.Caches.AddMember(discord.Member{GuildID: g, User: discord.User{ID: user}, RoleIDs: []snowflake.ID{staffRole}})
	}
}

func (h *fixHarness) edit(fn func(s *Settings)) {
	s := h.set.Current()
	fn(&s)
	h.set.Set(s)
}

// say posts content by author in ch and lets the queue store what it names; it returns the message.
func (h *fixHarness) say(ch, author snowflake.ID, content string, roles ...snowflake.ID) snowflake.ID {
	h.t.Helper()
	h.msg++
	h.send(hintMsg(h.msg, ch, author, content, roles...))
	return h.msg
}

// send posts m by a member of the server, and Discord holds it.
func (h *fixHarness) send(m discord.Message) {
	h.t.Helper()
	if _, ok := h.client.Caches.Member(testGuild, m.Author.ID); !ok {
		h.client.Caches.AddMember(discord.Member{GuildID: testGuild, User: m.Author})
	}
	h.rest.SetMessage(m)
	h.post(m)
}

// closeIssue closes issue n now as reason by closer, and polls GitHub.
func (h *fixHarness) closeIssue(n int, reason, closer string) {
	h.t.Helper()
	h.gh.edit(appID, func(r *ghRepo) {
		it := r.items[n]
		it.state, it.reason, it.closer, it.updated = "closed", reason, closer, h.clk.Now()
	})
	h.run(pollEvery)
}

func (h *fixHarness) reopen(n int) {
	h.t.Helper()
	h.gh.edit(appID, func(r *ghRepo) { r.items[n].state, r.items[n].updated = "open", h.clk.Now() })
	h.run(pollEvery)
}

// publish logs a change set as if the index was polled now and last a minute ago, and lists its packages.
func (h *fixHarness) publish(changes ...extindex.Change) {
	c := h.cat
	c.mu.Lock()
	defer c.mu.Unlock()
	now := h.clk.Now()
	c.log = append(c.log, extindex.ChangeSet{ID: int64(len(c.log) + 1), URL: extRepo, Since: now.Add(-time.Minute), At: now, Changes: changes})
	if c.listed == nil {
		c.listed = map[string][]extindex.Listing{}
	}
	for i := range changes {
		k := changes[i].Pkg()
		if changes[i].Kind == extindex.Removed {
			delete(c.listed, k)
		} else {
			c.listed[k] = []extindex.Listing{{URL: extRepo, Code: changes[i].New.Code}}
		}
	}
}

// fixes moves the clock by d and runs the job once.
func (h *fixHarness) fixes(d time.Duration) {
	h.t.Helper()
	h.clk.Advance(d)
	if err := h.m.runFixes(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

// fixed closes #1 by a pull request and publishes its extension, a minute apart.
func (h *fixHarness) fixed() {
	h.t.Helper()
	h.closeIssue(1, "completed", "pr")
	h.fixes(0)
	h.clk.Advance(time.Minute)
	h.publish(updated(scansPkg, "Example Scans", 9))
}

// told are the messages sent, as "channel>reply: content".
func (h *fixHarness) told() []string {
	created := h.rest.Created()
	out := make([]string, 0, len(created))
	for _, c := range created {
		to := "-"
		if r := c.Message.MessageReference; r != nil {
			to = r.MessageID.String()
		}
		out = append(out, fmt.Sprintf("%d>%s: %s", c.ChannelID, to, c.Message.Content))
	}
	return out
}

// want checks how many messages were sent.
func (h *fixHarness) want(what string, n int) {
	h.t.Helper()
	if got := h.told(); len(got) != n {
		h.t.Fatalf("%s: %d messages, want %d: %q", what, len(got), n, got)
	}
}

// state is issue n's row as "state reason", "" without one.
func (h *fixHarness) state(n int) string {
	h.t.Helper()
	var out string
	if err := h.pool.QueryRow(h.ctx, `SELECT coalesce((SELECT trim(state || ' ' || reason) FROM github_fixes WHERE number = $1), '')`, n).Scan(&out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// mentions are the stored mentions as "channel#number message asker result", in order.
func (h *fixHarness) mentions() []string {
	h.t.Helper()
	rows, err := h.pool.Query(h.ctx, `SELECT format('%s#%s %s %s %s', m.channel_id, m.number, coalesce(a.message, 0), coalesce(a.asker, 0), coalesce(m.result, '-'))
		FROM github_mentions m, LATERAL (SELECT max(message_id) AS message, (array_agg(asker_id ORDER BY message_id DESC) FILTER (WHERE asker_id IS NOT NULL))[1] AS asker
			FROM github_asks a WHERE a.repo = m.repo AND a.number = m.number AND a.channel_id = m.channel_id) a
		ORDER BY m.channel_id, m.number`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (h *fixHarness) wantMentions(what string, want ...string) {
	h.t.Helper()
	if got := h.mentions(); !slices.Equal(got, want) {
		h.t.Errorf("%s: mentions = %q, want %q", what, got, want)
	}
}

func fixRow(ch snowflake.ID, n int, msg, asker snowflake.ID, result string) string {
	return fmt.Sprintf("%d#%d %d %d %s", ch, n, msg, asker, result)
}

const doneByOne = "Out now in **Example Scans 1.6.9**: [#1](https://github.com/example-org/app/issues/1) Example Scans: pages blank\nUpdate the extension."

// TestFixedReply is the whole way: an issue named in a channel, closed by a pull request, published:
// one reply to that message, pinging who asked, and never another.
func TestFixedReply(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	msg := h.say(hintChan, fixA, "any news on #1?")
	h.fixes(0)
	h.closeIssue(1, "completed", "pr")
	h.fixes(0)
	if got := h.state(1); got != "waiting" {
		t.Fatalf("after the closing: %q", got)
	}
	h.want("before the publish", 0)
	h.clk.Advance(time.Minute)
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.fixes(0)
	want := fmt.Sprintf("%d>%d: <@%d> %s", hintChan, msg, fixA, doneByOne)
	if got := h.told(); len(got) != 1 || got[0] != want {
		t.Fatalf("told = %q\nwant   %q", got, want)
	}
	mc := h.rest.Created()[0].Message
	am := mc.AllowedMentions
	if !slices.Equal(am.Users, []snowflake.ID{fixA}) || len(am.Parse) != 0 || len(am.Roles) != 0 || am.RepliedUser ||
		!mc.Flags.Has(discord.MessageFlagSuppressEmbeds) || !mc.EnforceNonce || mc.Nonce == "" || len(mc.Nonce) > 25 {
		t.Errorf("message = %+v, mentions %+v", mc, am)
	}
	h.wantMentions("after", fixRow(hintChan, 1, msg, fixA, "sent"))

	h.publish(updated(scansPkg, "Example Scans", 10))
	h.say(hintChan, fixB, "and #1?")
	for range 5 {
		h.fixes(tellEvery)
	}
	h.restart()
	h.fixes(tellEvery)
	h.want("after another publish, mention and restart", 1)
}

// TestFixRows is ADR 0027 §1's table: what closed the issue decides its row.
func TestFixRows(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1 #2 #3")
	h.say(hintChan, fixB, "#4 #5 #6")
	tests := []struct {
		n                    int
		reason, closer, want string
	}{
		{1, "completed", "pr", "waiting"},
		{2, "completed", "commit", "waiting"},
		{3, "completed", "", "closed by_hand"},
		{4, "completed", "unmerged", "closed by_hand"},
		{5, "not_planned", "", "closed not_planned"},
		{6, "duplicate", "", "closed duplicate"},
	}
	for _, tt := range tests {
		h.gh.edit(appID, func(r *ghRepo) {
			it := r.items[tt.n]
			it.state, it.reason, it.closer, it.updated = "closed", tt.reason, tt.closer, h.clk.Now()
		})
	}
	h.run(pollEvery)
	h.fixes(0)
	for _, tt := range tests {
		if got := h.state(tt.n); got != tt.want {
			t.Errorf("%s by %q: %q, want %q", tt.reason, tt.closer, got, tt.want)
		}
	}
	if h.gh.queries != 1 {
		t.Errorf("%d queries, want one for the repository", h.gh.queries)
	}
	// Whatever is published, only the two closed by a change are told.
	h.clk.Advance(time.Minute)
	h.publish(updated(scansPkg, "Example Scans", 9), updated(readerPkg, "Other Reader", 9), updated(thirdPkg, "Third Source", 9),
		updated(fourthPkg, "Fourth Source", 9))
	for range 4 {
		h.fixes(tellEvery)
	}
	h.want("after the publish", 1)
	if got := h.told()[0]; !strings.Contains(got, "[#1]") || !strings.Contains(got, "[#2]") || strings.Count(got, "[#") != 2 {
		t.Errorf("told %q, want #1 and #2", got)
	}
}

// TestFixManyClosed: more closings at once than one query takes are asked about over the next runs.
func TestFixManyClosed(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	const first, n = 20, githubapi.MaxClosings + 1
	many := make([]ghItem, 0, n)
	for i := range n {
		many = append(many, ghItem{number: first + i, title: "Closed", state: "closed", reason: "completed", closer: "pr", updated: h.clk.Now()})
	}
	h.gh.put(appID, many...)
	h.run(pollEvery)
	for i := range n {
		h.say(hintChan, fixA+snowflake.ID(i), fmt.Sprintf("#%d", first+i))
	}
	rows := func() (out int) {
		for i := range n {
			if h.state(first+i) == "waiting" {
				out++
			}
		}
		return out
	}
	h.fixes(0)
	if got := rows(); got != githubapi.MaxClosings {
		t.Errorf("%d rows after one run, want %d", got, githubapi.MaxClosings)
	}
	h.fixes(syncEvery)
	if got := rows(); got != n {
		t.Errorf("%d rows after two runs, want %d", got, n)
	}
}

// TestClosingFix: GitHub's answer gives a row only when it is about the closing the index has.
func TestClosingFix(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		g    githubapi.Closing
		want fixState
	}{
		"a change":            {githubapi.Closing{Completed: true, Change: true, At: at}, fixWaiting},
		"by hand":             {githubapi.Closing{Completed: true, At: at}, fixClosed},
		"missing":             {githubapi.Closing{Missing: true}, fixClosed},
		"reopened since":      {githubapi.Closing{Change: true, At: at}, ""},
		"another closing":     {githubapi.Closing{Completed: true, Change: true, At: at.Add(2 * closingSlack)}, ""},
		"without a time":      {githubapi.Closing{Completed: true, Change: true}, fixWaiting},
		"open, without event": {githubapi.Closing{}, ""},
	} {
		c := closing{closed: at}
		if f, ok := c.fix(tt.g, at); f.state != tt.want || ok != (tt.want != "") {
			t.Errorf("%s: %q, %v, want %q", name, f.state, ok, tt.want)
		}
	}
}

// TestFixQueryWaits: a wait for the rate limit or the run's end is no failure of the query.
func TestFixQueryWaits(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	ended, cancel := context.WithCancel(h.ctx)
	cancel()
	h.m.closingsFailed(h.ctx, h.ctx, appRepo, &githubapi.RateLimitError{})
	h.m.closingsFailed(h.ctx, h.ctx, appRepo, githubapi.ErrQueued)
	h.m.closingsFailed(h.ctx, ended, appRepo, context.Canceled)
	if len(h.m.queryFails) != 0 {
		t.Errorf("%v failures counted", h.m.queryFails)
	}
	h.m.closingsFailed(h.ctx, h.ctx, appRepo, errors.New("bad gateway"))
	h.m.closingsFailed(h.ctx, h.ctx, appRepo, &githubapi.RateLimitError{Code: http.StatusTooManyRequests})
	if h.m.queryFails[appRepo] != 2 {
		t.Errorf("%v failures, want 2", h.m.queryFails)
	}
}

// TestFixNoRow: what gets no row at all: an issue nobody asked about, one closed over 3 days ago, one
// with a skipped label, one of a repository without match.
func TestFixNoRow(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before func(h *fixHarness)
		after  func(h *fixHarness)
	}{
		"nobody asked": {},
		"old closing": {
			before: func(h *fixHarness) { h.say(hintChan, fixA, "#1") },
			after:  func(h *fixHarness) { h.clk.Advance(fixWindow) },
		},
		"skipped label": {before: func(h *fixHarness) {
			h.say(hintChan, fixA, "#1")
			h.edit(func(s *Settings) { s.Repositories[0].SkipLabels = "Bug" })
		}},
		"no match": {before: func(h *fixHarness) {
			h.say(hintChan, fixA, "#1")
			h.edit(func(s *Settings) { s.Repositories[0].Match = MatchOff })
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newFixHarness(t)
			if tt.before != nil {
				tt.before(h)
			}
			h.closeIssue(1, "completed", "pr")
			if tt.after != nil {
				tt.after(h)
			}
			h.fixes(0)
			if got := h.state(1); got != "" || h.gh.queries != 0 {
				t.Errorf("row %q after %d queries, want neither", got, h.gh.queries)
			}
		})
	}
}

// TestFixSkippedLater: a label added while the row waits, or once it is out but not told, drops it.
func TestFixSkippedLater(t *testing.T) {
	t.Parallel()
	for _, published := range []bool{false, true} {
		h := newFixHarness(t)
		h.say(hintChan, fixA, "#1")
		h.closeIssue(1, "completed", "pr")
		h.out.err = discordtest.RESTError(500, 0)
		h.fixes(0)
		h.clk.Advance(time.Minute)
		if published {
			h.publish(updated(scansPkg, "Example Scans", 9))
			h.fixes(0)
			if got := h.state(1); got != "published out" {
				t.Fatalf("row = %q", got)
			}
		}
		h.edit(func(s *Settings) { s.Repositories[0].SkipLabels = "bug" })
		h.out.err = nil
		if !published {
			h.publish(updated(scansPkg, "Example Scans", 9))
		}
		h.fixes(syncEvery)
		h.fixes(syncEvery)
		h.want("skipped", 0)
		if got := h.state(1); got != "" {
			t.Errorf("row = %q, want none", got)
		}
	}
}

// TestFixLoggedBeforeClosingSeen: a set logged after the closing but before the bot indexed it counts,
// and one from before the closing doesn't.
func TestFixLoggedBeforeClosingSeen(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.say(hintChan, fixA, "#3")
	h.clk.Advance(time.Minute)
	h.publish(updated(readerPkg, "Other Reader", 8))
	h.clk.Advance(10 * time.Minute)
	h.gh.edit(appID, func(r *ghRepo) {
		for _, n := range []int{1, 3} {
			r.items[n].state, r.items[n].reason, r.items[n].closer, r.items[n].updated = "closed", "completed", "pr", h.clk.Now()
		}
	})
	h.clk.Advance(90 * time.Second)
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.run(time.Minute)
	h.fixes(0)
	h.want("told", 1)
	if got := h.told()[0]; !strings.Contains(got, "[#1]") {
		t.Errorf("told %q", got)
	}
	if got := h.state(3); got != "waiting" {
		t.Errorf("#3, published before it closed: %q", got)
	}
}

// TestFixPages: more sets than a page holds are all read, in order.
func TestFixPages(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.closeIssue(1, "completed", "pr")
	h.fixes(0)
	for i := range 2*setPage + 1 {
		h.clk.Advance(2 * time.Minute)
		h.publish(updated(readerPkg, "Other Reader", int64(i+2)))
	}
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.fixes(0)
	h.want("told", 1)
	// The next run reads nothing again: nothing waits.
	calls := h.cat.count()
	h.fixes(syncEvery)
	if got := h.cat.count(); got != calls {
		t.Errorf("the catalog was read %d times with nothing waiting", got-calls)
	}
}

// TestFixPublishedBefore: a set logged before an issue closed isn't its fix, though one that waits longer
// needs the set read.
func TestFixPublishedBefore(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1 #3")
	h.closeIssue(3, "completed", "pr")
	h.fixes(0)
	h.clk.Advance(time.Minute)
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.clk.Advance(time.Minute)
	h.closeIssue(1, "completed", "pr")
	h.fixes(0) // reads the set for #3
	h.want("published before the closing", 0)
	if got := h.state(1); got != "waiting" {
		t.Errorf("#1 = %q", got)
	}
}

// TestFixAcrossClosing: a set polled across the closing that isn't about the issue moves its row on
// though no repository has published anything since; the next one tells.
func TestFixAcrossClosing(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	closed := h.clk.Now()
	h.closeIssue(1, "completed", "pr")
	h.fixes(0)
	h.publish(updated("com.example.other", "Other", 3))
	set := &h.cat.log[len(h.cat.log)-1]
	set.Since, set.At = closed.Add(-30*time.Second), closed.Add(30*time.Second)
	h.fixes(time.Minute)
	if got := h.state(1); got != "waiting" {
		t.Errorf("#1 = %q", got)
	}
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.fixes(time.Minute)
	h.want("published after the closing", 1)
}

// TestFixDowntime: closed, published and the bot down for hours: told once it is back, all in one
// message per channel; what waited its three days is settled as no version, and not told.
func TestFixDowntime(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1 #3")
	h.closeIssue(1, "completed", "pr")
	h.closeIssue(3, "completed", "pr")
	h.fixes(0)
	h.clk.Advance(2 * time.Hour)
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.clk.Advance(fixWindow) // down; #3's fix never came
	h.restart()
	h.fixes(0)
	h.want("back", 1)
	if got := h.state(3); got != "closed no_version" {
		t.Errorf("#3 = %q", got)
	}
	// Off for longer than that, it is old news.
	h = newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.closeIssue(1, "completed", "pr")
	h.fixes(0)
	h.clk.Advance(time.Minute)
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.clk.Advance(fixWindow + tellWindow)
	h.fixes(0)
	h.want("after four days", 0)
	if got := h.state(1); got != "closed no_version" {
		t.Errorf("#1 = %q", got)
	}
}

// TestFixBulk: a publish that ties many issues in many channels sends one message a channel, at most
// maxTells a run and one a channel in tellEvery, ten issues at most in each; nothing is lost.
func TestFixBulk(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	const channels = 7
	var many []ghItem
	for n := 20; n < 32; n++ {
		many = append(many, ghItem{number: n, title: "Example Scans part " + string(rune('a'+n-20)), updated: at(n)})
	}
	h.gh.put(appID, many...)
	h.gh.edit(appID, func(r *ghRepo) {
		for n := 20; n < 32; n++ {
			r.items[n].updated = h.clk.Now()
		}
	})
	h.run(pollEvery)
	chans := make([]snowflake.ID, channels)
	for i := range chans {
		chans[i] = 9500 + snowflake.ID(i)
	}
	h.edit(func(s *Settings) { s.FixedChannels = chans })
	for n := 20; n < 32; n++ {
		h.say(chans[0], fixA+snowflake.ID(n), fmt.Sprintf("#%d", n))
	}
	for _, ch := range chans[1:] {
		h.say(ch, fixB+ch, "#20")
	}
	for n := 20; n < 32; n++ {
		h.gh.edit(appID, func(r *ghRepo) {
			r.items[n].state, r.items[n].reason, r.items[n].closer, r.items[n].updated = "closed", "completed", "pr", h.clk.Now()
		})
	}
	h.run(pollEvery)
	h.fixes(0)
	h.clk.Advance(time.Minute)
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.fixes(0)
	h.want("first run", maxTells)
	if got := strings.Count(h.told()[0], "[#"); got != maxFixLines {
		t.Errorf("%d issues in the first message", got)
	}
	if got := len(h.rest.Created()[0].Message.AllowedMentions.Users); got != maxPings {
		t.Errorf("%d pings", got)
	}
	h.fixes(syncEvery)
	h.want("second run", channels)
	h.fixes(syncEvery)
	h.want("within ten minutes", channels)
	h.fixes(tellEvery)
	h.want("after ten minutes", channels+1)
	if got := h.told()[channels]; strings.Count(got, "[#") != 2 {
		t.Errorf("the rest = %q", got)
	}
	h.fixes(tellEvery)
	h.want("done", channels+1)
}

// TestFixClosedAgain: reopened, nothing is said; closed again it starts over, and the channel hears of
// the new version, without naming it again.
func TestFixClosedAgain(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	h.fixes(0)
	h.want("first", 1)
	h.reopen(1)
	h.fixes(tellEvery)
	if got := h.state(1); got != "" {
		t.Errorf("reopened: row %q", got)
	}
	h.closeIssue(1, "completed", "pr")
	h.fixes(0)
	h.fixes(tellEvery)
	h.want("closed again, not published", 1)
	h.publish(updated(scansPkg, "Example Scans", 10))
	h.fixes(0)
	h.want("published again", 2)
	if got := h.told()[1]; !strings.Contains(got, "1.6.10") {
		t.Errorf("told %q", got)
	}
	// Discord drops a message with a nonce it saw lately.
	if sent := h.rest.Created(); sent[0].Message.Nonce == sent[1].Message.Nonce {
		t.Errorf("the second reply has the first one's nonce %q", sent[1].Message.Nonce)
	}
}

// TestFixReopenedBeforeSend: an issue reopened, or closed for another reason, between the decision and the
// send isn't told, even when the sync writes it while the job runs.
func TestFixReopenedBeforeSend(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		`UPDATE github_items SET state = 'open', closed_at = NULL, state_reason = '' WHERE number = 1`,
		`UPDATE github_items SET state_reason = 'not_planned' WHERE number = 1`,
		`UPDATE github_items SET closed_at = closed_at + interval '1 minute' WHERE number = 1`,
	} {
		h := newFixHarness(t)
		h.say(hintChan, fixA, "#1")
		h.fixed()
		// The catalog is read after the rows were checked and before the send.
		h.cat.setHook(func(ctx context.Context) {
			if _, err := h.pool.Exec(ctx, sql); err != nil {
				t.Error(err)
			}
		})
		h.fixes(0)
		if got := h.state(1); got != "published out" {
			t.Fatalf("row = %q", got)
		}
		h.want(sql, 0)
	}
}

// TestFixStaleClosing: GitHub answering about another closing than the index has leaves the issue for the
// next run; an issue GitHub no longer has is by hand.
func TestFixStaleClosing(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1 #2")
	h.closeIssue(1, "completed", "pr")
	h.closeIssue(2, "completed", "pr")
	h.gh.edit(appID, func(r *ghRepo) {
		r.items[1].eventAt = r.items[1].updated.Add(closingSlack + time.Second)
		delete(r.items, 2)
	})
	h.fixes(0)
	if a, b := h.state(1), h.state(2); a != "" || b != "closed by_hand" {
		t.Errorf("rows = %q, %q", a, b)
	}
	h.gh.edit(appID, func(r *ghRepo) { r.items[1].eventAt = r.items[1].updated.Add(closingSlack) })
	h.fixes(syncEvery)
	if got := h.state(1); got != "waiting" {
		t.Errorf("within the slack: %q", got)
	}
}

// TestFixQueryFails: a failing query leaves the issue, shows in health from the third time, and clears.
func TestFixQueryFails(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.closeIssue(1, "completed", "pr")
	h.gh.setFail("/graphql", 502)
	failing := func() bool {
		return slices.ContainsFunc(h.m.Health(h.ctx).Problems, func(p core.Problem) bool { return p.Text.English() == msgHealthFixedQuery().English() })
	}
	for i := range queryFailsShown {
		if failing() {
			t.Errorf("shown after %d failures", i)
		}
		h.fixes(syncEvery)
	}
	if !failing() || h.state(1) != "" {
		t.Errorf("failing %v, row %q", failing(), h.state(1))
	}
	h.gh.setFail("/graphql", 0)
	h.fixes(syncEvery)
	if failing() || h.state(1) != "waiting" {
		t.Errorf("recovered: failing %v, row %q", failing(), h.state(1))
	}
	// With nothing left to ask there is nothing failing; another repository's failures are its own.
	h.m.queryFails["example-org/other"] = queryFailsShown
	if !failing() {
		t.Error("another repository's failures not shown")
	}
	h.fixes(syncEvery)
	if failing() {
		t.Error("failing with nothing to ask")
	}
}

// TestFixQueryAlwaysRefused: a repository whose query GitHub always refuses with a limit that names no
// time shows in health and doesn't keep the next one from its query.
func TestFixQueryAlwaysRefused(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	const otherID, other = 6, "example-org/other"
	h.gh.add(otherID, other)
	h.edit(func(s *Settings) {
		s.Repositories = append(slices.Clone(s.Repositories), Repository{Repo: other, Match: MatchOn, FormFields: "Extension name"})
	})
	h.gh.put(otherID, ghItem{number: 901, title: "Example Scans: broken", updated: h.clk.Now()})
	h.run(pollEvery)
	h.say(hintChan, fixA, "#1")
	h.say(hintChan, fixA, "https://github.com/"+other+"/issues/901")
	h.gh.edit(otherID, func(r *ghRepo) {
		it := r.items[901]
		it.state, it.reason, it.closer, it.updated = "closed", "completed", "pr", h.clk.Now()
	})
	h.closeIssue(1, "completed", "pr")
	h.gh.mu.Lock()
	h.gh.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/graphql" {
			return false
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || bytes.Contains(body, []byte(`"name":"app"`)) {
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		return false
	}
	h.gh.mu.Unlock()
	for range 12 {
		h.fixes(syncEvery)
	}
	if h.state(1) != "" || h.state(901) != "waiting" {
		t.Errorf("rows %q and %q, want none and waiting", h.state(1), h.state(901))
	}
	if !slices.ContainsFunc(h.m.Health(h.ctx).Problems, func(p core.Problem) bool { return p.Text.English() == msgHealthFixedQuery().English() }) {
		t.Errorf("not shown after %v failures", h.m.queryFails)
	}
}

// TestFixTokenRejected: a 401 stops the module's requests, the query included.
func TestFixTokenRejected(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.closeIssue(1, "completed", "pr")
	h.gh.setFail("/graphql", 401)
	h.fixes(0)
	n := len(h.gh.requests())
	h.fixes(syncEvery)
	if !h.c.TokenRejected() || len(h.gh.requests()) != n {
		t.Errorf("rejected %v, %d more requests", h.c.TokenRejected(), len(h.gh.requests())-n)
	}
}

// TestMentions is ADR 0027 §2: which messages make a channel wait.
func TestMentions(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.gh.put(appID, ghItem{number: 9, title: "A change", pr: true, updated: h.clk.Now()},
		ghItem{number: 10, title: "Long closed", state: "closed", reason: "completed", updated: h.clk.Now().Add(-fixWindow - time.Hour)})
	h.run(pollEvery)
	h.fixes(0) // reads the repositories' names
	author := fixA
	for _, tt := range []struct {
		name, content string
		ch            snowflake.ID
		want          int
	}{
		{"a number", "#1", hintChan, 1},
		{"a full reference", "see example-org/app#2", hintChan, 1},
		{"an alias", "app#3", hintChan, 1},
		{"a link", "https://github.com/example-org/app/issues/4", hintChan, 1},
		{"a masked link in capitals", "[this](https://GitHub.com/Example-Org/App/issues/5#issuecomment-1)", hintChan, 1},
		{"a link in code", "`https://github.com/example-org/app/issues/4`", hintChan, 0},
		{"a link in a quote", "> https://github.com/example-org/app/issues/4", hintChan, 0},
		{"a link in a spoiler", "||https://github.com/example-org/app/issues/4||", hintChan, 0},
		{"a link to a pull request", "https://github.com/example-org/app/pull/4", hintChan, 0},
		{"a link to another repository", "https://github.com/example-org/other/issues/4", hintChan, 0},
		{"a link to another site", "https://github.com.example.org/example-org/app/issues/4", hintChan, 0},
		{"a link with a longer number", "https://github.com/example-org/app/issues/4x", hintChan, 0},
		{"a pull request", "#9", hintChan, 0},
		{"long closed", "#10", hintChan, 0},
		{"missing", "#99", hintChan, 0},
		{"more than three", "#1 #2 #3 #4", hintChan, 3},
		{"a number and its link", "#1 https://github.com/example-org/app/issues/1", hintChan, 1},
		{"a channel not listed", "#1", hintUnlisted, 0},
		{"a thread under a listed one", "#1", hintThread, 1},
		{"a forum post", "#1", hintPost2, 1},
		{"an uncached thread", "#1", hintUncached, 0},
	} {
		if _, err := h.pool.Exec(h.ctx, `DELETE FROM github_mentions`); err != nil {
			t.Fatal(err)
		}
		author++
		h.say(tt.ch, author, tt.content)
		if got := h.mentions(); len(got) != tt.want {
			t.Errorf("%s: %q, want %d", tt.name, got, tt.want)
		}
	}
	h.want("nothing is sent for a mention", 0)
}

// TestMentionFormerName: links by a repository's new name on GitHub count while it is configured by the old
// one.
func TestMentionFormerName(t *testing.T) {
	t.Parallel()
	names := map[string]string{"example-org/new": appRepo}
	repos := newRefRepos([]Repository{{Repo: appRepo}}, nil)
	const link = "https://github.com/example-org/New/issues/3"
	if got := mentionedIssues(link, repos, names); !slices.Equal(got, []refKey{{appRepo, 3}}) {
		t.Errorf("new name = %v", got)
	}
	if got := mentionedIssues(link, repos, nil); len(got) != 0 {
		t.Errorf("before the names are read = %v", got)
	}
}

// TestMentionClaimed: a message another step answered still asks.
func TestMentionClaimed(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	msg := &core.Message{Event: discordtest.GuildMessage(h.client, hintMsg(77, hintChan, fixA, "#1")), Claimed: "autoresp"}
	if v, err := h.m.OnMessage(h.ctx, msg); v != core.Pass || err != nil {
		t.Fatal(v, err)
	}
	h.flush()
	h.wantMentions("claimed", fixRow(hintChan, 1, 77, fixA, "-"))
}

// TestMentionBots: what a bot or webhook posts asks nothing.
func TestMentionBots(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	bot := hintMsg(77, hintChan, fixA, "#1")
	bot.Author.Bot = true
	h.post(bot)
	hook, id := hintMsg(78, hintChan, fixA, "#1"), fixB
	hook.WebhookID = &id
	h.post(hook)
	h.wantMentions("bots")
}

// TestMentionedIssues: links count toward the three of a message, and only with a number an issue can have.
func TestMentionedIssues(t *testing.T) {
	t.Parallel()
	repos := newRefRepos([]Repository{{Repo: appRepo}}, nil)
	const link = "https://github.com/example-org/app/issues/"
	for content, want := range map[string]int{
		"#1 " + link + "2 " + link + "3 " + link + "4": maxRefs,
		link + "0":                    0,
		link + "99999999999999999999": 0,
	} {
		if got := mentionedIssues(content, repos, nil); len(got) != want {
			t.Errorf("%q: %v, want %d", content, got, want)
		}
	}
}

// TestMentionLimit: a member's mentions are limited, whatever the channel.
func TestMentionLimit(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	for i := range 4 {
		h.edit(func(s *Settings) { s.FixedChannels = append(s.FixedChannels, 9600+snowflake.ID(i)) })
		h.say(9600+snowflake.ID(i), fixA, "#1 #2 #3")
	}
	if got := len(h.mentions()); got != memberRefs {
		t.Errorf("%d mentions, want %d", got, memberRefs)
	}
	h.clk.Advance(memberWindow)
	h.say(hintChan, fixA, "#1")
	if got := len(h.mentions()); got != memberRefs+1 {
		t.Errorf("after the window: %d", got)
	}
}

// reply is author answering to in ch.
func (h *fixHarness) reply(ch, author, to snowflake.ID, content string, roles ...snowflake.ID) snowflake.ID {
	h.t.Helper()
	h.msg++
	m := hintMsg(h.msg, ch, author, content, roles...)
	m.Type = discord.MessageTypeReply
	m.ReferencedMessage = &discord.Message{ID: 1, ChannelID: ch, Author: discord.User{ID: to}}
	h.send(m)
	return h.msg
}

// TestAsker is ADR 0027 §2's list of whom the reply may ping.
func TestAsker(t *testing.T) {
	t.Parallel()
	const staff snowflake.ID = 1215000000000000150
	h := newFixHarness(t)
	h.makeStaff(staff)
	h.owned(hintPost, hintForum, fixA, "", nil)
	h.owned(hintThread, hintChan, fixA, "", nil)

	h.wantMentions("nothing yet")
	m := h.say(hintPost, fixB, "#1")
	h.wantMentions("in a forum post, its owner", fixRow(hintPost, 1, m, fixA, "-"))
	h.clear()
	m = h.say(hintThread, fixB, "#1")
	h.wantMentions("in someone's text thread, the author", fixRow(hintThread, 1, m, fixB, "-"))
	h.clear()
	h.owned(hintPost, hintForum, staff, "", nil)
	m = h.say(hintPost, fixB, "#1")
	h.wantMentions("in staff's forum post, the author", fixRow(hintPost, 1, m, fixB, "-"))
	h.clear()

	m = h.reply(hintChan, staff, fixB, "same as #1", staffRole)
	h.wantMentions("staff answering someone, that person", fixRow(hintChan, 1, m, fixB, "-"))
	h.clear()
	m = h.reply(hintChan, fixA, fixB, "same as #1")
	h.wantMentions("a member answering someone, the author", fixRow(hintChan, 1, m, fixA, "-"))
	m = h.say(hintChan, staff, "#1 again", staffRole)
	h.wantMentions("staff naming it later, still who asked", fixRow(hintChan, 1, m, fixA, "-"))
	m = h.say(hintChan, fixB, "me too, #1")
	h.wantMentions("another member later, that one", fixRow(hintChan, 1, m, fixB, "-"))
	h.clear()
	m = h.reply(hintChan, staff, staff, "#1", staffRole)
	h.wantMentions("staff among themselves, nobody", fixRow(hintChan, 1, m, 0, "-"))
	h.clear()
	const bot snowflake.ID = 1215000000000000151
	for _, g := range []snowflake.ID{testGuild, discordtest.GuildID} {
		h.client.Caches.AddMember(discord.Member{GuildID: g, User: discord.User{ID: bot, Bot: true}})
	}
	h.owned(hintPost, hintForum, bot, "", nil)
	m = h.say(hintPost, fixB, "#1")
	h.wantMentions("in a bot's forum post, the author", fixRow(hintPost, 1, m, fixB, "-"))
}

func (h *fixHarness) clear() {
	h.t.Helper()
	if _, err := h.pool.Exec(h.ctx, `DELETE FROM github_mentions`); err != nil {
		h.t.Fatal(err)
	}
	h.clk.Advance(memberWindow)
}

// owned makes id a thread of owner under parent: cached, or in rest only when it is given.
func (h *fixHarness) owned(id, parent, owner snowflake.ID, metadata string, r *discordtest.Rest) {
	h.t.Helper()
	if metadata == "" {
		metadata = `{}`
	}
	data := fmt.Sprintf(`{"id":"%d","type":11,"guild_id":"%d","parent_id":"%d","owner_id":"%d","name":"t","thread_metadata":%s}`,
		id, discordtest.GuildID, parent, owner, metadata)
	if r != nil {
		h.client.Caches.RemoveChannel(id)
		if err := r.SetChannel(data); err != nil {
			h.t.Fatal(err)
		}
		return
	}
	var th discord.GuildThread
	if err := json.Unmarshal([]byte(data), &th); err != nil {
		h.t.Fatal(err)
	}
	h.client.Caches.AddChannel(th)
	var forum discord.GuildForumChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":15,"guild_id":"%d","name":"f"}`, hintForum, discordtest.GuildID), &forum); err != nil {
		h.t.Fatal(err)
	}
	h.client.Caches.AddChannel(forum)
}

// TestHintMentions: a hint in a thread makes it wait, pinging nobody; one outside a thread doesn't;
// a hint staff deleted is no one asking, but what someone named there is still told.
func TestHintMentions(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.edit(func(s *Settings) { s.Hints, s.HintChannels = HintsOn, []snowflake.ID{hintChan} })
	h.say(hintChan, fixB, "Third Source is slow")
	if len(h.hints(hintChan)) != 1 {
		t.Fatal("no hint outside the thread")
	}
	h.wantMentions("outside a thread")
	h.say(hintThread, fixA, "Example Scans doesn't load")
	if got := h.hints(hintThread); len(got) != 1 || len(got[0]) != 3 {
		t.Fatalf("hints = %q", got)
	}
	hint := h.sentHint(hintThread)
	h.wantMentions("in a thread", fixRow(hintThread, 1, hint, 0, "-"), fixRow(hintThread, 2, hint, 0, "-"), fixRow(hintThread, 5, hint, 0, "-"))
	m := h.say(hintThread, fixB, "is it #2?")
	h.remove(hintThread, hint)
	before := len(h.told())
	h.closeIssue(2, "completed", "pr")
	h.fixed()
	h.fixes(0)
	h.want("after the publish", before+1)
	if got := h.told()[before]; !strings.HasPrefix(got, fmt.Sprintf("%d>%d: ", hintThread, m)) || strings.Contains(got, "[#1]") || !strings.Contains(got, "[#2]") {
		t.Errorf("told %q, want #2 alone, to message %d", got, m)
	}
	h.wantMentions("hint deleted", fixRow(hintThread, 1, 0, 0, "gone"), fixRow(hintThread, 2, m, fixB, "sent"), fixRow(hintThread, 5, hint, 0, "-"))
}

// TestMentionAfterPublish: naming an issue whose answer is out announces nothing, but naming it again
// before the reply went out doesn't lose it.
func TestMentionAfterPublish(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	h.out.err = discordtest.RESTError(500, 0)
	h.fixes(0)
	h.out.err = nil
	h.clk.Advance(time.Minute)
	h.say(hintThread, fixB, "is #1 done?")
	again := h.say(hintChan, fixB, "#1 again")
	h.fixes(0)
	h.want("told", 1)
	if got := h.told()[0]; !strings.HasPrefix(got, fmt.Sprintf("%d>%d: <@%d>", hintChan, again, fixB)) {
		t.Errorf("told %q", got)
	}
}

// TestFixPlaces is ADR 0027 §3's table of what comes of a send.
func TestFixPlaces(t *testing.T) {
	t.Parallel()
	const post snowflake.ID = 9700
	for name, tt := range map[string]struct {
		setup func(h *fixHarness)
		want  string
		sent  int
	}{
		"a listed channel": {func(*fixHarness) {}, "sent", 1},
		"an archived thread": {func(h *fixHarness) {
			h.thread(post, `{"archived":true,"locked":false}`)
		}, "sent", 1},
		"a locked archived thread": {func(h *fixHarness) { h.thread(post, `{"archived":true,"locked":true}`) }, "locked", 0},
		"a locked cached thread":   {func(h *fixHarness) { h.owned(post, hintForum, fixA, `{"locked":true}`, nil); h.move(post) }, "locked", 0},
		"a deleted thread":         {func(h *fixHarness) { h.move(post) }, "gone", 0},
		"a thread elsewhere": {func(h *fixHarness) {
			h.owned(post, hintUnlisted, fixA, "", h.rest)
			h.move(post)
		}, "gone", 0},
		"no longer listed": {func(h *fixHarness) { h.edit(func(s *Settings) { s.FixedChannels = []snowflake.ID{hintForum} }) }, "gone", 0},
		"a thread not readable": {func(h *fixHarness) {
			h.move(post)
			h.rest.Fail(discordtest.MethodGetChannel, discordtest.RESTError(403, rest.JSONErrorCodeMissingAccess))
		}, "no_permission", 0},
		"a thread not read": {func(h *fixHarness) {
			h.move(post)
			h.rest.Fail(discordtest.MethodGetChannel, discordtest.RESTError(500, 0))
		}, "-", 0},
		"the message is deleted":                 {func(h *fixHarness) { h.remove(hintChan, h.msg) }, "gone", 0},
		"the message is deleted before the send": {func(h *fixHarness) { h.failSend(discordtest.ErrUnknownReference) }, "-", 0},
		"messages not readable": {func(h *fixHarness) {
			h.rest.Fail(discordtest.MethodGetMessage, discordtest.RESTError(403, rest.JSONErrorCodeMissingAccess))
		}, "no_permission", 0},
		"messages not read":      {func(h *fixHarness) { h.rest.Fail(discordtest.MethodGetMessage, discordtest.RESTError(500, 0)) }, "-", 0},
		"the channel is deleted": {func(h *fixHarness) { h.failSend(discordtest.ErrUnknownChannel) }, "gone", 0},
		"locked at the send":     {func(h *fixHarness) { h.failSend(discordtest.RESTError(403, rest.JSONErrorCodeThreadLocked)) }, "locked", 0},
		"no permission": {func(h *fixHarness) {
			h.failSend(discordtest.RESTError(403, rest.JSONErrorCodeLackPermissionsToPerformAction))
		}, "no_permission", 0},
		"another refusal": {func(h *fixHarness) { h.failSend(discordtest.RESTError(400, 0)) }, "failed", 0},
		"rate limited":    {func(h *fixHarness) { h.failSend(discordtest.RESTError(429, 0)) }, "-", 0},
		"a server error":  {func(h *fixHarness) { h.failSend(discordtest.RESTError(502, 0)) }, "-", 0},
		"a timeout":       {func(h *fixHarness) { h.failSend(context.DeadlineExceeded) }, "-", 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newFixHarness(t)
			h.say(hintChan, fixA, "#1")
			h.fixed()
			tt.setup(h)
			h.fixes(0)
			h.want("first run", tt.sent)
			got := h.mentions()
			if len(got) != 1 || !strings.HasSuffix(got[0], " "+tt.want) {
				t.Fatalf("mentions = %q, want %s", got, tt.want)
			}
			// What Discord may do later is tried again each run, for a day; the rest is settled.
			attempts := len(h.rest.Calls()) + h.out.attempts
			h.fixes(syncEvery)
			if again := len(h.rest.Calls())+h.out.attempts > attempts; again != (tt.want == "-") {
				t.Errorf("tried again: %v", again)
			}
			h.fixes(tellWindow)
			if got, want := h.mentions()[0], map[bool]string{true: "expired", false: tt.want}[tt.want == "-"]; !strings.HasSuffix(got, " "+want) {
				t.Errorf("a day later = %q, want %s", got, want)
			}
		})
	}
}

func (h *fixHarness) failSend(err error) { h.out.err = err }

// remove deletes message id of ch.
func (h *fixHarness) remove(ch, id snowflake.ID) {
	h.t.Helper()
	if err := h.rest.DeleteMessage(ch, id); err != nil {
		h.t.Fatal(err)
	}
}

// change edits message id of ch to content.
func (h *fixHarness) change(ch, id snowflake.ID, content string) {
	h.t.Helper()
	m, err := h.rest.GetMessage(ch, id)
	if err != nil {
		h.t.Fatal(err)
	}
	now := h.clk.Now()
	m.Content, m.EditedTimestamp = content, &now
	h.rest.SetMessage(*m)
}

// pinged are whom the messages sent ping.
func (h *fixHarness) pinged() (out []snowflake.ID) {
	for _, c := range h.rest.Created() {
		out = append(out, c.Message.AllowedMentions.Users...)
	}
	return out
}

// TestFixAskGone: a message deleted, or edited so that it doesn't name the issue, asks nothing any more,
// alone or among several issues; the one before it still does.
func TestFixAskGone(t *testing.T) {
	t.Parallel()
	for name, drop := range map[string]func(h *fixHarness, id snowflake.ID){
		"deleted": func(h *fixHarness, id snowflake.ID) { h.remove(hintChan, id) },
		"edited":  func(h *fixHarness, id snowflake.ID) { h.change(hintChan, id, "never mind") },
	} {
		t.Run(name+", several issues", func(t *testing.T) {
			t.Parallel()
			h := newFixHarness(t)
			first := h.say(hintChan, fixA, "#1")
			h.closeIssue(3, "completed", "pr")
			drop(h, h.say(hintChan, fixB, "#3"))
			h.fixed()
			h.publish(updated(readerPkg, "Other Reader", 9))
			h.fixes(0)
			h.want("told", 1)
			if got := h.told()[0]; !slices.Equal(h.pinged(), []snowflake.ID{fixA}) || strings.Contains(got, "[#3]") ||
				!strings.HasPrefix(got, fmt.Sprintf("%d>%d: ", hintChan, first)) {
				t.Errorf("told %q, pinged %v", got, h.pinged())
			}
			if got := h.mentions(); len(got) != 2 || !strings.HasSuffix(got[1], " gone") {
				t.Errorf("mentions = %q", got)
			}
		})
		t.Run(name+", one asked before", func(t *testing.T) {
			t.Parallel()
			h := newFixHarness(t)
			first := h.say(hintChan, fixA, "#1")
			drop(h, h.say(hintChan, fixB, "#1"))
			h.fixed()
			h.fixes(0)
			h.want("told", 1)
			if got := h.told()[0]; !strings.HasPrefix(got, fmt.Sprintf("%d>%d: <@%d>", hintChan, first, fixA)) {
				t.Errorf("told %q", got)
			}
		})
	}
	t.Run("edited, still named", func(t *testing.T) {
		t.Parallel()
		h := newFixHarness(t)
		h.change(hintChan, h.say(hintChan, fixA, "#1"), "still #1")
		h.fixed()
		h.fixes(0)
		if got := h.pinged(); !slices.Equal(got, []snowflake.ID{fixA}) {
			t.Errorf("pinged %v", got)
		}
	})
	t.Run("the default repository changed", func(t *testing.T) {
		t.Parallel()
		h := newFixHarness(t)
		h.say(hintChan, fixA, "app#1")
		h.edit(func(s *Settings) {
			s.Repositories = slices.Clone(s.Repositories)
			s.Repositories[0].Alias = "other"
		})
		h.fixed()
		h.fixes(0)
		h.want("the text means what it did", 1)
	})
	t.Run("asked anew after the publish", func(t *testing.T) {
		t.Parallel()
		h := newFixHarness(t)
		h.remove(hintChan, h.say(hintChan, fixA, "#1"))
		h.fixed()
		h.fixes(0)
		h.reopen(1)
		h.fixes(0)
		h.closeIssue(1, "completed", "pr")
		h.fixes(0)
		h.clk.Advance(time.Minute)
		h.publish(updated(scansPkg, "Example Scans", 10))
		h.clk.Advance(time.Minute)
		h.say(hintChan, fixB, "#1")
		h.fixes(0)
		h.want("named once it was out", 0)
	})
}

// TestAsksKept: of the messages naming an issue in a channel the newest are kept, and staff's many don't
// push out who asked.
func TestAsksKept(t *testing.T) {
	t.Parallel()
	const staff snowflake.ID = 1215000000000000150
	h := newFixHarness(t)
	h.makeStaff(staff)
	for range maxAsks + 2 {
		h.clk.Advance(memberWindow)
		h.say(hintChan, fixA, "#1")
	}
	for range maxAsks + 2 {
		h.clk.Advance(memberWindow)
		h.say(hintChan, staff, "#1", staffRole)
	}
	if n, asked := h.count(`SELECT count(*) FROM github_asks`), h.count(`SELECT count(asker_id) FROM github_asks`); n != 2*maxAsks || asked != maxAsks {
		t.Errorf("%d messages, %d with an asker", n, asked)
	}
	h.fixed()
	h.fixes(0)
	if got := h.told(); len(got) != 1 || !strings.HasPrefix(got[0], fmt.Sprintf("%d>%d: <@%d>", hintChan, h.msg, fixA)) {
		t.Errorf("told %q", got)
	}
}

// TestFixMemberLeft: who isn't in the member cache left and isn't pinged; until the cache is filled after a
// start, nobody is told, for a while.
func TestFixMemberLeft(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	h.client.Caches.RemoveMember(testGuild, fixA)
	g, _ := h.client.Caches.Guild(testGuild)
	g.MemberCount = 100
	h.client.Caches.AddGuild(g)
	h.fixes(0)
	h.want("members not loaded", 0)
	h.fixes(memberWait)
	h.want("not for long", 1)
	if got := h.pinged(); len(got) != 0 || strings.Contains(h.told()[0], "<@") {
		t.Errorf("pinged %v", got)
	}
}

// TestFixMembersUnread: after a new session nobody is told until the member list has been read, though the
// cache still holds as many members as before.
func TestFixMembersUnread(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	h.unread = true
	h.fixes(0)
	h.want("list not read", 0)
	h.unread = false
	h.fixes(0)
	h.want("list read", 1)
}

// TestFixEarlierAsker: when the newest who asked left, the one before is pinged.
func TestFixEarlierAsker(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	last := h.say(hintChan, fixB, "#1")
	h.client.Caches.RemoveMember(testGuild, fixB)
	h.fixed()
	h.fixes(0)
	h.want("told", 1)
	if got := h.told()[0]; !strings.HasPrefix(got, fmt.Sprintf("%d>%d: <@%d>", hintChan, last, fixA)) {
		t.Errorf("told %q", got)
	}
}

// TestFixMembersRefill: each time the member cache is filled anew is waited for, not only the first.
func TestFixMembersRefill(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	members := func(n int) {
		g, _ := h.client.Caches.Guild(testGuild)
		g.MemberCount = n
		h.client.Caches.AddGuild(g)
	}
	members(100)
	h.fixes(0)
	members(1)
	h.fixed()
	members(100)
	h.fixes(memberWait)
	h.want("filling again", 0)
	h.fixes(memberWait)
	h.want("not for long", 1)
}

// TestFixStuckChannels: channels whose sends keep failing don't keep the others waiting.
func TestFixStuckChannels(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	stuck := make([]snowflake.ID, maxTells)
	for i := range stuck {
		stuck[i] = 9500 + snowflake.ID(i)
	}
	h.edit(func(s *Settings) { s.FixedChannels = append(slices.Clone(stuck), hintChan) })
	for i, ch := range stuck {
		h.say(ch, fixB+snowflake.ID(i), "#1")
	}
	h.clk.Advance(time.Minute)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	h.rest.FailWhere(discordtest.MethodGetMessage, discordtest.RESTError(500, 0), func(c discordtest.Call) bool { return slices.Contains(stuck, c.ChannelID) })
	h.fixes(0)
	h.want("the longest waiting first", 0)
	h.fixes(syncEvery)
	h.want("then the others", 1)
}

// TestFixWithdrawnAgain: after a rollback before the send, a newer version is announced, even in a rebuild;
// so is the old one coming back, but not one before it, and after three days nothing is.
func TestFixWithdrawnAgain(t *testing.T) {
	t.Parallel()
	// withdrawn closes #1, publishes its fix after d and takes it back.
	withdrawn := func(t *testing.T, d time.Duration) *fixHarness {
		t.Helper()
		h := newFixHarness(t)
		h.say(hintChan, fixA, "#1")
		h.closeIssue(1, "completed", "pr")
		h.fixes(0)
		h.clk.Advance(d)
		h.publish(updated(scansPkg, "Example Scans", 9))
		h.cat.listed[scansPkg][0].Code = 8
		h.fixes(0)
		if got := h.state(1); got != "waiting withdrawn" {
			t.Fatalf("row = %q", got)
		}
		return h
	}
	t.Run("a newer version", func(t *testing.T) {
		t.Parallel()
		h := withdrawn(t, time.Minute)
		h.publish(seen(updated(scansPkg, "Example Scans", 8)))
		h.fixes(syncEvery)
		h.want("the version before again", 0)
		h.publish(append(fillers(maxSet, fillUpdated), updated(scansPkg, "Example Scans", 10))...)
		h.fixes(syncEvery)
		h.want("a newer one", 1)
		if got := h.told()[0]; !strings.Contains(got, "1.6.10") {
			t.Errorf("told %q", got)
		}
	})
	t.Run("the same version again", func(t *testing.T) {
		t.Parallel()
		h := newFixHarness(t)
		h.say(hintChan, fixA, "#1")
		h.fixed()
		h.publish(removed(scansPkg, "Example Scans")) // one bad poll
		h.fixes(0)
		if got := h.state(1); got != "waiting withdrawn" {
			t.Fatalf("row = %q", got)
		}
		h.clk.Advance(5 * time.Minute)
		h.publish(seen(readded(scansPkg, "Example Scans", 9)))
		h.fixes(0)
		h.want("back", 1)
		if got := h.told()[0]; !strings.Contains(got, "1.6.9") {
			t.Errorf("told %q", got)
		}
	})
	t.Run("three days count from the withdrawal", func(t *testing.T) {
		t.Parallel()
		h := withdrawn(t, fixWindow-time.Hour)
		h.fixes(fixWindow - time.Hour)
		h.clk.Advance(time.Minute)
		h.publish(updated(scansPkg, "Example Scans", 10))
		h.fixes(0)
		h.want("within them", 1)
	})
	t.Run("too late", func(t *testing.T) {
		t.Parallel()
		h := withdrawn(t, time.Minute)
		h.fixes(fixWindow)
		if got := h.state(1); got != "closed withdrawn" {
			t.Errorf("row = %q", got)
		}
		h.publish(updated(scansPkg, "Example Scans", 10))
		h.fixes(syncEvery)
		h.want("after three days", 0)
	})
}

// TestFixTwoRepositories: an extension two repositories list is announced by neither, also when the second
// adds it before the send.
func TestFixTwoRepositories(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]bool{"before the publish": true, "before the send": false} {
		h := newFixHarness(t)
		h.say(hintChan, fixA, "#1")
		h.fixed()
		if !before {
			h.failSend(discordtest.RESTError(500, 0))
			h.fixes(0)
			h.failSend(nil)
		}
		h.cat.listed[scansPkg] = append(h.cat.listed[scansPkg], extindex.Listing{URL: extRepo2, Code: 9})
		h.fixes(syncEvery)
		h.want(name, 0)
		if got := h.state(1); got != "waiting several" {
			t.Errorf("%s: row %q", name, got)
		}
		if page, _ := h.getFixes("status=several"); len(page.Items) != 1 || page.Items[0].Status != FixStatusSeveral {
			t.Errorf("%s: page %+v", name, page.Items)
		}
		h.fixes(fixWindow)
		if got := h.state(1); got != "closed several" {
			t.Errorf("%s, three days later: row %q", name, got)
		}
	}
}

// seen is c with a version listed before.
func seen(c extindex.Change) extindex.Change {
	c.Seen = true
	return c
}

// TestFixAskers: who asked is forgotten after 30 days, though staff keep naming the issue.
func TestFixAskers(t *testing.T) {
	t.Parallel()
	const staff snowflake.ID = 1215000000000000150
	h := newFixHarness(t)
	h.makeStaff(staff)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	h.fixes(0)
	h.reopen(1)
	h.clk.Advance(fixKeep - time.Hour)
	last := h.say(hintChan, staff, "#1", staffRole)
	known := func() int {
		return h.count(`SELECT (SELECT count(asker_id) FROM github_asks) + (SELECT count(pinged_id) FROM github_mentions)`)
	}
	h.fixes(0)
	if got := known(); got != 2 {
		t.Fatalf("within 30 days: %d of the asker and whom was pinged", got)
	}
	h.fixes(2 * time.Hour)
	if got := known(); got != 0 {
		t.Errorf("after 30 days: %d still stored", got)
	}
	h.wantMentions("the mention stays", fixRow(hintChan, 1, last, 0, "sent"))
}

// thread makes post an uncached thread of the forum, where the mention is.
func (h *fixHarness) thread(post snowflake.ID, metadata string) {
	h.t.Helper()
	h.owned(post, hintForum, fixA, metadata, h.rest)
	h.move(post)
}

// move moves the stored mentions to ch.
func (h *fixHarness) move(ch snowflake.ID) {
	h.t.Helper()
	if _, err := h.pool.Exec(h.ctx, `UPDATE github_mentions SET channel_id = $1`, int64(ch)); err != nil {
		h.t.Fatal(err)
	}
	m, err := h.rest.GetMessage(hintChan, h.msg)
	if err != nil {
		h.t.Fatal(err)
	}
	m.ChannelID = ch
	h.rest.SetMessage(*m)
}

// TestFixPausedChannel: a channel paused for permissions waits, and doesn't hold up the others.
func TestFixPausedChannel(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.say(hintThread, fixB, "#1")
	h.fixed()
	h.m.limits.pause(hintChan, h.clk.Now())
	h.fixes(0)
	h.want("paused", 1)
	if problems := h.m.Health(h.ctx).Problems; len(problems) != 1 {
		t.Errorf("problems = %+v", problems)
	}
	h.fixes(pauseFor)
	h.want("after the pause", 2)
}

// TestFixGlobalLimit: nothing is sent while Discord's global limit holds.
func TestFixGlobalLimit(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	g := &globalLimit{until: h.clk.Now().Add(time.Minute)}
	h.m.discord.Global = g
	h.fixes(0)
	h.want("held", 0)
	g.until = time.Time{}
	h.fixes(0)
	h.want("after it", 1)
}

type globalLimit struct{ until time.Time }

func (g *globalLimit) Until() time.Time { return g.until }

// TestFixWithdrawn: a package gone, rolled back or, for a removal, listed again before the send is left
// out; with none left nothing is said.
func TestFixWithdrawn(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change extindex.Change
		then   func(l map[string][]extindex.Listing, k string)
	}{
		"gone":         {updated(scansPkg, "Example Scans", 9), func(l map[string][]extindex.Listing, k string) { delete(l, k) }},
		"rolled back":  {updated(scansPkg, "Example Scans", 9), func(l map[string][]extindex.Listing, k string) { l[k][0].Code = 8 }},
		"listed again": {removed("old.scans", "Example Scans"), func(l map[string][]extindex.Listing, k string) { l[k] = []extindex.Listing{{URL: extRepo, Code: 1}} }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newFixHarness(t)
			if tt.change.Kind == extindex.Removed {
				h.cat.set(ext(readerPkg, "Other Reader"))
			}
			h.say(hintChan, fixA, "#1")
			h.closeIssue(1, "completed", "pr")
			h.clk.Advance(time.Minute)
			h.publish(tt.change)
			h.failSend(discordtest.RESTError(500, 0))
			h.fixes(0)
			h.failSend(nil)
			tt.then(h.cat.listed, tt.change.Pkg())
			h.fixes(syncEvery)
			h.want(name, 0)
			if got := h.state(1); got != "waiting withdrawn" {
				t.Errorf("row = %q", got)
			}
		})
	}
}

// TestFixOneMessage: six issues of one publish in one channel are one message.
func TestFixOneMessage(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1 #2 #3")
	h.say(hintChan, fixB, "#4 #5 #6")
	for n := 1; n <= 6; n++ {
		h.closeIssue(n, "completed", "pr")
	}
	h.fixes(0)
	h.clk.Advance(time.Minute)
	h.cat.set(ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader"), ext(thirdPkg, "Third Source"))
	h.publish(updated(scansPkg, "Example Scans", 9), updated(readerPkg, "Other Reader", 9), updated(thirdPkg, "Third Source", 9),
		removed(fourthPkg, "Fourth Source"))
	h.fixes(0)
	h.want("told", 1)
	got := h.told()[0]
	if !strings.HasPrefix(got, fmt.Sprintf("%d>-: <@%d> <@%d> Out now:\n", hintChan, fixA, fixB)) || strings.Count(got, "[#") != 6 ||
		!strings.HasSuffix(got, "\nUpdate the extensions.\n**Fourth Source** was removed: [#6](https://github.com/example-org/app/issues/6) Fourth Source search") {
		t.Errorf("told %q", got)
	}
}

// TestFixPings: who asked over 14 days ago, is staff by now, or was pinged about it in another channel
// isn't pinged; nor is anyone with fixed_ping off.
func TestFixPings(t *testing.T) {
	t.Parallel()
	pinged := func(h *fixHarness) (out []snowflake.ID) {
		for _, c := range h.rest.Created() {
			out = append(out, c.Message.AllowedMentions.Users...)
		}
		return out
	}
	t.Run("14 days", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			d    time.Duration
			want int
		}{{pingWindow - time.Hour, 1}, {pingWindow + 24*time.Hour, 0}} {
			h := newFixHarness(t)
			h.say(hintChan, fixA, "#1")
			h.clk.Advance(tt.d)
			h.fixed()
			h.fixes(0)
			h.want("told", 1)
			if got := pinged(h); len(got) != tt.want {
				t.Errorf("asked %v ago: pinged %v", tt.d, got)
			}
		}
	})
	t.Run("staff by now", func(t *testing.T) {
		t.Parallel()
		h := newFixHarness(t)
		h.say(hintChan, fixA, "#1")
		h.makeStaff(fixA)
		h.fixed()
		h.fixes(0)
		if got := pinged(h); len(got) != 0 || strings.Contains(h.told()[0], "<@") {
			t.Errorf("pinged %v", got)
		}
	})
	t.Run("off", func(t *testing.T) {
		t.Parallel()
		h := newFixHarness(t)
		h.edit(func(s *Settings) { s.FixedPing = false })
		h.say(hintChan, fixA, "#1")
		h.fixed()
		h.fixes(0)
		if got := pinged(h); len(got) != 0 || strings.Contains(h.told()[0], "<@") {
			t.Errorf("pinged %v", got)
		}
	})
	t.Run("once a person", func(t *testing.T) {
		t.Parallel()
		h := newFixHarness(t)
		h.say(hintChan, fixA, "#1")
		h.say(hintThread, fixA, "#1")
		h.fixed()
		h.fixes(0)
		h.want("both channels", 2)
		if got := pinged(h); !slices.Equal(got, []snowflake.ID{fixA}) {
			t.Errorf("pinged %v, want once", got)
		}
	})
	t.Run("refused elsewhere", func(t *testing.T) {
		t.Parallel()
		h := newFixHarness(t)
		h.say(hintChan, fixA, "#1")
		h.say(hintThread, fixA, "#1")
		h.fixed()
		h.failSend(discordtest.RESTError(400, 0))
		h.out.once = true
		h.fixes(0)
		h.want("the other channel", 1)
		if got := pinged(h); !slices.Equal(got, []snowflake.ID{fixA}) {
			t.Errorf("pinged %v, want who the refused message didn't", got)
		}
	})
}

// TestFixCrash: a message sent but not recorded isn't sent twice, though another issue got due meanwhile;
// that one has its own.
func TestFixCrash(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1 #3")
	h.closeIssue(3, "completed", "pr")
	h.fixed()
	h.fixes(0)
	h.want("sent", 1)
	// As if the bot stopped before it recorded the send.
	if _, err := h.pool.Exec(h.ctx, `UPDATE github_mentions SET told_closing = NULL, told_at = NULL, result = NULL, nonce = $1 WHERE number = 1`,
		h.rest.Created()[0].Message.Nonce); err != nil {
		t.Fatal(err)
	}
	h.publish(updated(readerPkg, "Other Reader", 9))
	h.restart()
	h.fixes(syncEvery)
	sent := h.rest.Created()
	if len(sent) != 2 || sent[1].Message.Nonce != sent[0].Message.Nonce || sent[1].Message.Content != sent[0].Message.Content {
		t.Fatalf("after the crash: %q", h.told())
	}
	h.fixes(tellEvery)
	sent = h.rest.Created()
	if len(sent) != 3 || sent[2].Message.Nonce == sent[0].Message.Nonce || !strings.Contains(sent[2].Message.Content, "[#3]") ||
		strings.Contains(sent[2].Message.Content, "[#1]") {
		t.Fatalf("the other issue: %q", h.told())
	}
}

// TestFixAnswerLost: when Discord's answer to a send is lost, the next one is the same message with the same
// nonce, though another issue got due meanwhile.
func TestFixAnswerLost(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1 #3")
	h.closeIssue(3, "completed", "pr")
	h.fixed()
	h.failSend(context.DeadlineExceeded)
	h.fixes(0)
	lost := h.out.last
	h.failSend(nil)
	h.publish(updated(readerPkg, "Other Reader", 9))
	h.fixes(syncEvery)
	h.want("the next run", 1)
	if sent := h.rest.Created()[0].Message; lost.Nonce == "" || sent.Nonce != lost.Nonce || sent.Content != lost.Content {
		t.Errorf("sent %q with nonce %q, want %q with %q", sent.Content, sent.Nonce, lost.Content, lost.Nonce)
	}
}

// TestFixNotRecorded: a send whose record fails is an error of the run, and the next one uses its nonce.
func TestFixNotRecorded(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	exec := func(sql string) {
		t.Helper()
		if _, err := h.pool.Exec(h.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE github_mentions ADD CONSTRAINT stuck CHECK (result IS NULL)`)
	if err := h.m.runFixes(h.ctx); err == nil {
		t.Fatal("no error")
	}
	exec(`ALTER TABLE github_mentions DROP CONSTRAINT stuck`)
	h.fixes(syncEvery)
	sent := h.rest.Created()
	if len(sent) != 2 || sent[0].Message.Nonce != sent[1].Message.Nonce {
		t.Errorf("sent %q", h.told())
	}
}

// TestFixStopped: a stop while Discord answers still records the message.
func TestFixStopped(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	ctx, cancel := context.WithCancel(h.ctx)
	h.rest.FailWhere(discordtest.MethodCreateMessage, nil, func(discordtest.Call) bool { cancel(); return false })
	_ = h.m.runFixes(ctx) // stopped after the send
	h.want("sent", 1)
	if got := h.mentions(); !strings.HasSuffix(got[0], " sent") {
		t.Errorf("mentions = %q", got)
	}
}

// TestFixTrial: trial and Shadow send nothing, log what they would have, and turning on sends nothing old;
// off forgets who waits.
func TestFixTrial(t *testing.T) {
	t.Parallel()
	for _, shadow := range []bool{false, true} {
		h := newFixHarness(t)
		if shadow {
			h.m.EnterShadow()
		} else {
			h.edit(func(s *Settings) { s.Fixed = FixedTrial })
		}
		msg := h.say(hintChan, fixA, "#1")
		h.fixed()
		h.fixes(0)
		h.want("trial", 0)
		h.wantMentions("trial", fixRow(hintChan, 1, msg, fixA, "trial"))
		if got := h.logs.String(); !strings.Contains(got, "would reply fixed") || !strings.Contains(got, "example-org/app#1") {
			t.Error("not logged")
		}
		h.would.Want(t, shadowlog.Entry{Kind: shadowlog.KindFixed, Channel: hintChan, Message: msg, Users: []snowflake.ID{fixA}, Detail: shadowlog.Detail{
			Links: []shadowlog.Link{{Text: "example-org/app#1", URL: "https://github.com/example-org/app/issues/1"}},
		}})
		h.edit(func(s *Settings) { s.Fixed = FixedOn })
		h.restart()
		h.fixes(syncEvery)
		h.want("turned on", 0)
		h.edit(func(s *Settings) { s.Fixed = FixedOff })
		h.fixes(syncEvery)
		h.wantMentions("off")
		if got := h.state(1); got != "" {
			t.Errorf("off: row %q", got)
		}
		h.say(hintChan, fixA, "#3")
		h.wantMentions("off records nothing")
	}
}

// TestFixDropIndex: a repository whose index is dropped loses its mentions and fixes with it.
func TestFixDropIndex(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.closeIssue(1, "completed", "pr")
	h.fixes(0)
	r := h.row(appRepo)
	if err := h.m.dropIndex(h.ctx, &r); err != nil {
		t.Fatal(err)
	}
	h.wantMentions("dropped")
	if got := h.state(1); got != "" {
		t.Errorf("row %q", got)
	}
}

// TestFixPurge: mentions last 30 days or as long as their issue's row, fixes 30 days, and the oldest
// mentions past the most kept go.
func TestFixPurge(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	old := h.say(hintChan, fixA, "#1")
	h.clk.Advance(20 * 24 * time.Hour)
	h.fixed()
	h.fixes(0)
	kept := h.say(hintChan, fixB, "#3")
	h.fixes(11 * 24 * time.Hour) // #1's mention is 31 days old, its row 11
	h.wantMentions("with its row", fixRow(hintChan, 1, old, 0, "sent"), fixRow(hintChan, 3, kept, fixB, "-"))
	h.fixes(19*24*time.Hour + time.Hour)
	h.wantMentions("without")
	if got := h.state(1); got != "" {
		t.Errorf("row %q", got)
	}

	now := h.clk.Now()
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO github_mentions (guild_id, repo, number, channel_id, created_at, mentioned_at)
		SELECT $1, $2, 1, n, $3::timestamptz - make_interval(secs => n), $3::timestamptz - make_interval(secs => n)
		FROM generate_series(1, $4::int) AS n`, testGuild, appRepo, now, maxMentions+3); err != nil {
		t.Fatal(err)
	}
	h.fixes(0)
	if n, oldest := h.count(`SELECT count(*) FROM github_mentions`), h.count(`SELECT max(channel_id) FROM github_mentions`); n != maxMentions || oldest != maxMentions {
		t.Errorf("%d mentions, the oldest %d", n, oldest)
	}
}

// TestFixCatalogErrors: a failing change log is the run's error, and nothing is decided or lost.
func TestFixCatalogErrors(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.fixed()
	h.cat.logErr = errors.New("down")
	if err := h.m.runFixes(h.ctx); err == nil {
		t.Error("no error")
	}
	h.cat.logErr = nil
	h.fixes(syncEvery)
	h.want("after it", 1)
}
