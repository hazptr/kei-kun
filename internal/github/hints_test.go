package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
)

// Channels and roles of the hints tests: a text channel and a forum listed, a thread under the
// text channel, forum posts (threads under the forum, named), a thread the cache doesn't hold
// and a channel not listed.
const (
	hintChan      snowflake.ID = 9001
	hintForum     snowflake.ID = 9002
	hintChan2     snowflake.ID = 9003
	hintThread    snowflake.ID = 9011
	hintPost      snowflake.ID = 9012 // named "Example Scans won't load"
	hintPost2     snowflake.ID = 9013 // named "Help"
	hintUncached  snowflake.ID = 9019
	hintUnlisted  snowflake.ID = 9020
	staffRole     snowflake.ID = 9101
	exemptRole    snowflake.ID = 9102
	plainRole     snowflake.ID = 9103
	uncachedRole  snowflake.ID = 9104
	thirdPkg                   = "example.third"
	fourthPkg                  = "example.fourth"
	hintTitleText              = "Open issues with "
)

// hintsHarness is the module with hints on over the sync harness's index of example-org/app
// (alias app) and a catalog of four extensions, each with open issues, with Discord faked.
type hintsHarness struct {
	*syncHarness
	rest   *discordtest.Rest
	client *bot.Client
	logs   *logtest.Buffer
	would  shadowlogtest.Log
	// updates are the status updates a module built from here on tells of; nil: none.
	updates *extstatus.Service
	// unread makes the member list one that hasn't been read.
	unread bool
}

// MembersListed implements memberListing.
func (h *hintsHarness) MembersListed() bool { return !h.unread }

// hintItems are the open issues: Example Scans #5, #2 (by its form field) and #1; Other Reader
// #3; Third Source #4; Fourth Source #6; and a closed one.
func hintItems() []ghItem {
	return []ghItem{
		{number: 1, title: "Example Scans: pages blank", updated: at(1)},
		{number: 2, title: "Crash on open", body: formBody("Example Scans"), updated: at(2)},
		{number: 3, title: "Other Reader timeout", updated: at(3)},
		{number: 4, title: "Third Source login", updated: at(4)},
		{number: 5, title: "Example Scans images", updated: at(5)},
		{number: 6, title: "Fourth Source search", updated: at(6)},
		{number: 7, title: "Example Scans old", state: "closed", updated: at(7)},
	}
}

func newHintsHarness(t *testing.T) *hintsHarness {
	t.Helper()
	sh := newSyncHarness(t)
	s := sh.set.Current()
	s.Repositories = []Repository{{Repo: appRepo, Alias: "app", Match: MatchOn, FormFields: "Extension name"}}
	s.Hints, s.HintChannels = HintsOn, []snowflake.ID{hintChan, hintForum, hintChan2}
	sh.set.Set(s)
	sh.cat.set(ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader"), ext(thirdPkg, "Third Source"),
		ext(fourthPkg, "Fourth Source"))
	sh.gh.put(appID, hintItems()...)
	h := &hintsHarness{syncHarness: sh, rest: &discordtest.Rest{}, logs: &logtest.Buffer{}}
	h.client = discordtest.Client(h.rest)
	h.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: owner}})
	for _, r := range []snowflake.ID{staffRole, exemptRole, plainRole} {
		h.client.Caches.AddRole(discord.Role{ID: r, GuildID: discordtest.GuildID})
	}
	h.addThread(hintThread, hintChan, discord.ChannelTypeGuildPublicThread, "Question")
	h.addThread(hintPost, hintForum, discord.ChannelTypeGuildPublicThread, "Example Scans won't load")
	h.addThread(hintPost2, hintForum, discord.ChannelTypeGuildPublicThread, "Help")
	h.build()
	for range 4 { // the backfill, two items a page
		h.run(syncEvery)
	}
	h.catalog(0)
	if got := h.open(scansPkg); got != "3: example-org/app#5 example-org/app#2 example-org/app#1" {
		t.Fatalf("catalog: Example Scans = %q", got)
	}
	return h
}

// build makes the module on the harness's database, as a start of the bot does: its in-memory
// limits empty, its catalog map not built yet.
func (h *hintsHarness) build() {
	// exemptRole is a group's assigned to github.hint_exempt besides Staff.
	acc := accesstest.New(h.t, accesstest.InScope([]snowflake.ID{staffRole}, ScopeHintExempt, exemptRole), declarations())
	dc := Discord{Access: acc, REST: h.rest, Caches: h.client.Caches, Members: h}
	h.m = New(Deps{
		Settings: h.set, Pool: h.pool, GuildID: testGuild, Client: h.c, Token: "tok", Catalog: h.cat, Issues: extissues.New(),
		Updates: h.updates, Discord: dc, Would: &h.would, Now: h.clk.Now, Log: slog.New(slog.NewTextHandler(h.logs, nil)),
	})
	h.m.perPage, h.m.minPerPage = 2, 1
}

// restart builds a new module and its catalog map, as a restart of the bot does.
func (h *hintsHarness) restart() {
	h.build()
	h.catalog(0)
}

// waits are the limits of the settings as they are now.
func (h *hintsHarness) waits() hintWaits {
	s := h.set.Current()
	return h.m.hintWaits(&s)
}

// change applies f to the live settings.
func (h *hintsHarness) change(f func(s *Settings)) {
	s := h.set.Current()
	f(&s)
	h.set.Set(s)
}

func (h *hintsHarness) addThread(id, parent snowflake.ID, typ discord.ChannelType, name string) {
	h.t.Helper()
	var th discord.GuildThread
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":%q}`,
		id, typ, discordtest.GuildID, parent, name), &th); err != nil {
		h.t.Fatal(err)
	}
	h.client.Caches.AddChannel(th)
}

// hintMsg is a member's message.
func hintMsg(id, ch, author snowflake.ID, content string, roles ...snowflake.ID) discord.Message {
	return discord.Message{
		ID: id, ChannelID: ch, Content: content, Author: discord.User{ID: author, Username: "someone"},
		Member: &discord.Member{RoleIDs: roles},
	}
}

// step runs the chain step on msg and checks it passed.
func (h *hintsHarness) step(msg discord.Message) {
	h.t.Helper()
	v, err := h.m.OnMessage(h.ctx, &core.Message{Event: discordtest.GuildMessage(h.client, msg)})
	if v != core.Pass || err != nil {
		h.t.Fatalf("OnMessage = %v, %v", v, err)
	}
}

// post runs the step on msg and then the queued work, the queue's workers not running.
func (h *hintsHarness) post(msg discord.Message) {
	h.t.Helper()
	h.step(msg)
	h.flush()
}

// flush runs what the reply queue holds, as Drain does, and makes a new queue for later work.
func (h *hintsHarness) flush() {
	h.t.Helper()
	if err := h.m.queue.Drain(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	h.m.queue = actionq.New(replyConfig(nil), h.clk.Now, h.m.log)
}

// hints are the issues each hint sent in ch showed, as "owner/name#n" lines, one entry per
// CreateMessage call that went through.
func (h *hintsHarness) hints(ch snowflake.ID) [][]string {
	var out [][]string
	for _, c := range h.rest.Created() {
		if c.ChannelID == ch {
			out = append(out, hintLines(c.Message))
		}
	}
	return out
}

// sentHint is the message of the first hint sent in ch.
func (h *hintsHarness) sentHint(ch snowflake.ID) snowflake.ID {
	h.t.Helper()
	n := 0
	for _, c := range h.rest.Created() {
		if c.Method == discordtest.MethodCreateMessage {
			n++
		}
		if c.ChannelID == ch && hintLines(c.Message) != nil {
			return snowflake.ID(n)
		}
	}
	h.t.Fatalf("no hint in %d", ch)
	return 0
}

// healthFigure is the value of m's health figure labelled label, "" without one.
func healthFigure(m *Module, label string) string {
	h := m.Health(context.Background())
	return healthtest.Figure(&h, label)
}

// hintLines are a hint's issues as "owner/name#n", or nil for a message that isn't a hint.
func hintLines(mc *discord.MessageCreate) []string {
	if len(mc.Embeds) != 1 || !strings.HasPrefix(mc.Embeds[0].Title, hintTitleText) {
		return nil
	}
	var out []string
	for l := range strings.SplitSeq(strings.TrimSuffix(mc.Embeds[0].Description, openNote), "\n") {
		_, ref, _ := strings.Cut(l, "[") // after the extension's name, with two
		ref, _, _ = strings.Cut(ref, "]")
		out = append(out, strings.ReplaceAll(ref, `\`, ""))
	}
	return out
}

// threadRows are the stored hint rows of thread, as "pkg@message".
func (h *hintsHarness) threadRows(thread snowflake.ID) []string {
	h.t.Helper()
	rows, err := h.pool.Query(h.ctx, `SELECT pkg, message_id FROM github_hint_threads WHERE guild_id = $1 AND thread_id = $2
		ORDER BY pkg`, testGuild, int64(thread))
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var pkg string
		var msg int64
		if err := rows.Scan(&pkg, &msg); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s@%d", pkg, msg))
	}
	return out
}

func lines(s ...string) []string { return s }

// TestHintsStepNeverCallsDiscord is the seam test of ADR 0014 §2 for hints: with no jobs
// started, the chain step makes no REST call and no GitHub request on any path (a text channel,
// a forum post's starter, a thread with its stored limits read, an uncached thread, a claimed
// message, staff, an exempt role, a message pointing at an issue, an unlisted channel, a bot),
// and always passes. After the window Drain sends the queued hints, which the test checks.
func TestHintsStepNeverCallsDiscord(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	hst := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuildMessages, Inline: true},
		slog.New(slog.DiscardHandler))
	step := refsStep{h.m}
	if err := hst.Register(claimer{}, step); err != nil {
		t.Fatal(err)
	}
	if err := hst.Chain(claimer{}, step); err != nil {
		t.Fatal(err)
	}
	if err := hst.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	fromBot := hintMsg(9, hintChan2, 1215000000000000301, "Example Scans is broken")
	fromBot.Author.Bot = true
	sentBefore := len(h.gh.requests())

	done := h.rest.Forbid(t)
	for _, m := range []discord.Message{
		hintMsg(1, hintChan, member, "Example Scans is broken"),
		hintMsg(hintPost, hintPost, otherMember, "it won't open"),                    // a forum post's starter: its name read
		hintMsg(3, hintThread, 1215000000000000302, "Other Reader times out"),        // a thread: stored limits read
		hintMsg(4, hintUncached, 1215000000000000303, "Example Scans is broken"),     // uncached: unlisted
		hintMsg(5, hintChan2, 1215000000000000304, "claim: Example Scans is broken"), // claimed earlier
		hintMsg(6, hintChan2, owner, "Example Scans is broken"),                      // staff
		hintMsg(7, hintChan2, 1215000000000000305, "Example Scans is broken", exemptRole),
		hintMsg(8, hintChan2, 1215000000000000306, "Example Scans is broken, see #2"), // points at an issue
		hintMsg(10, hintUnlisted, 1215000000000000307, "Example Scans is broken"),
		fromBot,
	} {
		hst.OnEvent(discordtest.GuildMessage(h.client, m))
	}
	done()

	if calls := h.rest.Calls(); len(calls) != 0 {
		t.Fatalf("REST calls in the chain = %+v", calls)
	}
	if got := h.requestsSince(sentBefore); len(got) != 0 {
		t.Fatalf("GitHub requests in the chain = %v", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := hst.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.m.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	scans := lines("example-org/app#5", "example-org/app#2", "example-org/app#1")
	want := map[snowflake.ID][]string{hintChan: scans, hintPost: scans, hintThread: lines("example-org/app#3")}
	replyTo := map[snowflake.ID]snowflake.ID{hintChan: 1, hintPost: hintPost, hintThread: 3}
	created := h.rest.Created()
	if len(created) != len(want) {
		t.Fatalf("hints = %+v", created)
	}
	for _, c := range created {
		if got := hintLines(c.Message); !slices.Equal(got, want[c.ChannelID]) {
			t.Errorf("hint in %d = %v, want %v", c.ChannelID, got, want[c.ChannelID])
		}
		ref := c.Message.MessageReference
		if ref == nil || ref.MessageID == nil || *ref.MessageID != replyTo[c.ChannelID] {
			t.Errorf("hint in %d refers to %+v, want message %d", c.ChannelID, ref, replyTo[c.ChannelID])
		}
		if am := c.Message.AllowedMentions; am == nil || len(am.Parse) != 0 || am.RepliedUser {
			t.Errorf("hint in %d mentions %+v", c.ChannelID, am)
		}
	}
	if got := h.threadRows(hintThread); len(got) != 1 || !strings.HasPrefix(got[0], readerPkg+"@") {
		t.Errorf("thread rows = %v", got)
	}
	if got := h.threadRows(hintPost); len(got) != 1 || !strings.HasPrefix(got[0], scansPkg+"@") {
		t.Errorf("forum post rows = %v", got)
	}
}

// TestSkipLabels: an open issue with a label of skip_labels, in any case, is tied to no extension:
// not in the hint, OpenIssues (/ext), the snapshot's extension (an auto response's line) or their
// counts; /issue search and references still find it. A changed setting shows in the next
// catalog run, from the stored labels: no GitHub request, no catalog read.
func TestSkipLabels(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.gh.put(appID,
		ghItem{number: 8, title: "New: Web of Example Scans", labels: []string{"bug", "New Extension"}, updated: at(8)},
		ghItem{number: 9, title: "Which one?", body: formBody("Example Scans"), labels: []string{"question"}, updated: at(9)},
		ghItem{number: 10, title: "Example Scans, unlabelled", labels: []string{}, updated: at(10)},
	)
	for range 3 {
		h.run(pollEvery)
	}
	id, author := snowflake.ID(0), snowflake.ID(1215000000000000400)
	check := func(name string, count int, top ...string) {
		t.Helper()
		want := fmt.Sprintf("%d: %s", count, strings.Join(top, " "))
		if got := h.open(scansPkg); got != want {
			t.Errorf("%s: OpenIssues = %q, want %q", name, got, want)
		}
		if e, ok := h.m.issues.Current().Extension(scansPkg); issuesText(e.Issues, ok) != want {
			t.Errorf("%s: Extension = %q, want %q", name, issuesText(e.Issues, ok), want)
		}
		id++
		author++
		h.clk.Advance(24 * time.Hour) // past every hint limit
		before := len(h.hints(hintChan))
		h.post(hintMsg(id, hintChan, author, "Example Scans is broken"))
		if got := h.hints(hintChan)[before:]; len(got) != 1 || !slices.Equal(got[0], top) {
			t.Errorf("%s: hint = %v, want %v", name, got, top)
		}
	}
	h.catalog(catalogFloor)
	check("none left out", 6, "example-org/app#10", "example-org/app#9", "example-org/app#8")

	set := func(labels string) {
		s := h.set.Current()
		s.Repositories = slices.Clone(s.Repositories)
		s.Repositories[0].SkipLabels = labels
		h.set.Set(s)
	}
	// The checks move the clock past catalogEvery: read the catalog now, so the runs below have
	// the setting as their only reason.
	h.catalog(0)
	requests, reads := len(h.gh.requests()), h.cat.count()
	set("NEW extension | Question")
	h.catalog(catalogTick)
	if n := h.cat.count(); n != reads {
		t.Errorf("catalog reads = %d, want %d", n, reads)
	}
	check("two left out", 4, "example-org/app#10", "example-org/app#5", "example-org/app#2")

	s := h.set.Current()
	mc, found, err := h.m.answer(h.ctx, h.pool, &s, s.Repositories[0], "web of example", []string{stateOpen})
	if err != nil || !found || !strings.Contains(mc.Embeds[0].Description, "/issues/8)") {
		t.Errorf("/issue search = %+v, %v, %v; want #8", mc, found, err)
	}
	if it, ok, err := h.m.Lookup(h.ctx, appRepo, 8); !ok || err != nil || it.Item.Number != 8 {
		t.Errorf("Lookup(8) = %+v, %v, %v", it, ok, err)
	}

	h.catalog(0)
	reads = h.cat.count()
	set("")
	h.catalog(catalogTick)
	if n := h.cat.count(); n != reads {
		t.Errorf("catalog reads after clearing = %d, want %d", n, reads)
	}
	check("none left out again", 6, "example-org/app#10", "example-org/app#9", "example-org/app#8")
	if got := h.requestsSince(requests); len(got) != 0 {
		t.Errorf("GitHub requests = %v, want none", got)
	}
}

// TestHintsWho: which messages get a hint (§9 steps 1, 2 and the exempt members), each case on
// fresh in-memory limits and its own channel or thread.
func TestHintsWho(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.addThread(9031, hintForum, discord.ChannelTypeGuildPublicThread, "Example Scans won't load")
	h.addThread(9032, hintChan, discord.ChannelTypeGuildPublicThread, "Example Scans")
	h.addThread(9033, hintForum, discord.ChannelTypeGuildPublicThread, "Other Reader and Third Source")
	scans := lines("example-org/app#5", "example-org/app#2", "example-org/app#1")
	tests := []struct {
		name string
		msg  discord.Message
		want []string
	}{
		{"named", hintMsg(1, hintChan, member, "Example Scans is broken"), scans},
		{"form-field issue and title issue, newest first", hintMsg(2, hintChan, member, "examplescans!"), scans},
		{
			"two extensions, at most 3 in all", hintMsg(3, hintChan, member, "Other Reader and Third Source fail"),
			lines("example-org/app#4", "example-org/app#3"),
		},
		{
			"two extensions cut to 3 issues", hintMsg(4, hintChan, member, "Example Scans and Fourth Source fail"),
			lines("example-org/app#6", "example-org/app#5", "example-org/app#2"),
		},
		{"three extensions: a list, no hint", hintMsg(5, hintChan, member, "Example Scans, Other Reader, Third Source"), nil},
		{"nothing named", hintMsg(6, hintChan, member, "the app crashes"), nil},
		{"forum starter with its thread name", hintMsg(9031, 9031, member, "help please"), scans},
		{"forum post's later message: name not read", hintMsg(7, 9031, member, "help please"), nil},
		{"text-channel thread: name not read", hintMsg(8, 9032, member, "help please"), nil},
		{
			"text-channel thread: its messages read", hintMsg(9, 9032, member, "Other Reader times out"),
			lines("example-org/app#3"),
		},
		{"name and message: three extensions", hintMsg(9033, 9033, member, "and Example Scans too"), nil},
		{"the owner is staff", hintMsg(11, hintChan, owner, "Example Scans is broken"), nil},
		{"a staff role", hintMsg(12, hintChan, member, "Example Scans is broken", staffRole), nil},
		{"an exempt role", hintMsg(13, hintChan, member, "Example Scans is broken", plainRole, exemptRole), nil},
		{"another role is hinted", hintMsg(14, hintChan, member, "Example Scans is broken", plainRole), scans},
		{"an uncached role: in no scope, hinted", hintMsg(15, hintChan, member, "Example Scans is broken", uncachedRole), scans},
		{"skipped text isn't read", hintMsg(16, hintChan, member, "`Example Scans` > quoted\n||Example Scans||"), nil},
	}
	for _, tt := range tests {
		h.m.hintLimits = newHintLimits()
		before := len(h.rest.Created())
		h.post(tt.msg)
		var got []string
		if c := h.rest.Created()[before:]; len(c) == 1 {
			got = hintLines(c[0].Message)
		} else if len(c) > 1 {
			t.Fatalf("%s: %d messages", tt.name, len(c))
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: hint = %v, want %v", tt.name, got, tt.want)
		}
	}
	if v := healthFigure(h.m, "Member roles unknown"); v == "0" || v == "" {
		t.Errorf("Member roles unknown = %q, want the uncached role's", v)
	}
}

// TestHintsClaimed: a message an earlier step claimed gets no hint and takes no limit.
func TestHintsClaimed(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	msg := hintMsg(1, hintChan, member, "Example Scans is broken")
	v, err := h.m.OnMessage(h.ctx, &core.Message{Event: discordtest.GuildMessage(h.client, msg), Claimed: "claimer"})
	if v != core.Pass || err != nil {
		t.Fatalf("OnMessage = %v, %v", v, err)
	}
	h.flush()
	if got := h.rest.Created(); len(got) != 0 {
		t.Fatalf("claimed: %+v", got)
	}
	h.post(hintMsg(2, hintChan, member, "Example Scans is broken")) // no limit was taken
	if got := len(h.hints(hintChan)); got != 1 {
		t.Errorf("%d hints, want 1", got)
	}
}

// TestPointsAtIssue: a message pointing at an issue gets no hint (§9 step 4): a reference of a
// configured repository, held by the index or not, and a GitHub issue or pull request link of
// any repository, in the raw content (inside code or a quote too); not an unconfigured
// repository's reference, or a reference inside code.
func TestPointsAtIssue(t *testing.T) {
	t.Parallel()
	repos := newRefRepos([]Repository{{Repo: appRepo, Alias: "app"}, {Repo: "example-org/extensions"}}, nil)
	for _, tt := range []struct {
		content string
		want    bool
	}{
		{"Example Scans, see #123", true},
		{"Example Scans, see app#123", true},
		{"Example Scans, see example-org/app#999999", true}, // not held by the index
		{"Example Scans, see example-org/extensions#4", true},
		{"Example Scans, see Example-Org/App#4", true},
		{"https://github.com/other-org/other/issues/12 Example Scans", true},
		{"Example Scans https://github.com/other-org/other/pull/12", true},
		{"<https://GitHub.com/other-org/other.js/issues/1>", true},
		{"```\nhttps://github.com/x/y/issues/1\n``` Example Scans", true},
		{"> https://github.com/x/y/pull/1\nExample Scans broken", true},
		{"`https://github.com/x/y/issues/1`", true},
		{"other-org/other#1 Example Scans", false}, // an unconfigured repository
		{"`#123` Example Scans", false},            // a reference inside code
		{"> #123\nExample Scans", false},           // a reference inside a quote
		{"https://github.com/other-org/other Example Scans", false},
		{"https://github.com/other-org/other/issues Example Scans", false},
		{"https://example.com/x/y/issues/1 Example Scans", false},
		{"Example Scans is broken", false},
	} {
		if got := pointsAtIssue(tt.content, repos); got != tt.want {
			t.Errorf("pointsAtIssue(%q) = %v, want %v", tt.content, got, tt.want)
		}
	}
}

// TestHintsSkipPointing: in the module, a message pointing at an issue gets no hint, while one
// naming an unconfigured repository's issue does.
func TestHintsSkipPointing(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	for i, content := range []string{
		"Example Scans broken, #1",
		"Example Scans broken, app#99999",
		"Example Scans broken, example-org/app#3",
		"Example Scans broken, https://github.com/other-org/other/issues/9",
		"Example Scans broken, https://github.com/other-org/other/pull/9",
		"Example Scans broken ```https://github.com/x/y/issues/1```",
		"> https://github.com/x/y/issues/1\nExample Scans broken",
	} {
		h.post(hintMsg(snowflake.ID(i+1), hintChan, snowflake.ID(1215000000000000400+i), content))
	}
	if got := h.rest.Created(); len(got) != 0 {
		t.Fatalf("hints = %+v", got)
	}
	h.post(hintMsg(20, hintChan, member, "Example Scans broken, other-org/other#1"))
	if got := len(h.hints(hintChan)); got != 1 {
		t.Errorf("unconfigured repository: %d hints, want 1", got)
	}
}

// TestHintsWithReferences: in a channel in both lists, a message with a reference gets the
// reference reply alone.
func TestHintsWithReferences(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	s := h.set.Current()
	s.References, s.ReferenceChannels = true, []snowflake.ID{hintChan}
	h.set.Set(s)
	h.post(hintMsg(1, hintChan, member, "Example Scans: #3"))
	c := h.rest.Created()
	if len(c) != 1 || hintLines(c[0].Message) != nil || len(c[0].Message.Embeds) != 1 ||
		!strings.HasPrefix(c[0].Message.Embeds[0].Title, "#3 ") {
		t.Fatalf("replies = %+v", c)
	}
}

// openPkgs are pkgs hinted with an open issue.
func openPkgs(pkgs ...string) []hintPkg {
	out := make([]hintPkg, len(pkgs))
	for i, p := range pkgs {
		out[i] = hintPkg{p, true}
	}
	return out
}

// defaultWaits are the default settings' limits.
func defaultWaits() hintWaits {
	s := DefaultSettings()
	return (&Module{}).hintWaits(&s)
}

// TestHintLimits applies the default limits on a pinned clock: 10 s per member across channels, a
// member's extension once per 6 h, a channel's once per 2 minutes outside threads, whoever asks. Of
// two extensions the one held back drops out alone.
func TestHintLimits(t *testing.T) {
	t.Parallel()
	l, w := newHintLimits(), defaultWaits()
	const a, b, c = "a.pkg", "b.pkg", "c.pkg"
	const third, fourth snowflake.ID = 1215000000000000501, 1215000000000000502
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, s := range []struct {
		name   string
		after  time.Duration
		ch     snowflake.ID
		author snowflake.ID
		thread bool
		pkgs   []string
		want   []string // what mayAdmit leaves; admitted when not empty
	}{
		{"first", 0, hintChan, member, false, []string{a}, []string{a}},
		{"another member, another extension, at once", 0, hintChan, otherMember, false, []string{b}, []string{b}},
		{"another member, the channel's extension", time.Second, hintChan, third, false, []string{a}, nil},
		{"one of two held back by the channel", 0, hintChan, third, false, []string{a, c}, []string{c}},
		{"the extension in another channel", 0, hintChan2, fourth, false, []string{a}, []string{a}},
		{"the member's wait, in another channel", 9*time.Second - time.Millisecond, hintChan2, member, false, []string{b}, nil},
		{"the member's wait, in a thread", 0, hintThread, member, true, []string{b}, nil},
		{"the member's wait over", time.Millisecond, hintChan2, member, false, []string{b}, []string{b}},
		{"a thread has no channel limit", time.Minute, hintThread, third, true, []string{a}, []string{a}},
		{"nor counts for one", 0, hintThread, otherMember, true, []string{a}, []string{a}},
		{"the channel's extension at 2 minutes", 50 * time.Second, hintChan, 1215000000000000503, false, []string{a}, []string{a}},
		{"one of two held back by the member's 6 h", 3 * time.Minute, hintChan, member, false, []string{a, c}, []string{c}},
		{"the member's extension within 6 h", time.Hour, hintChan2, member, false, []string{a}, nil},
		{"the member's extension after 6 h", 5 * time.Hour, hintChan2, member, false, []string{a}, []string{a}},
	} {
		now = now.Add(s.after)
		got := l.mayAdmit(s.ch, s.author, openPkgs(s.pkgs...), s.thread, w, now)
		if !slices.Equal(got, openPkgs(s.want...)) {
			t.Errorf("%s: mayAdmit = %v, want %v", s.name, got, s.want)
		}
		if len(got) > 0 && !l.admit(s.ch, s.author, got, s.thread, w, now) {
			t.Errorf("%s: not admitted", s.name)
		}
	}
}

// TestHintLimitsUnsent: a hint unsent gives back what it took and nothing a later or another hint
// took; a refused one changes nothing.
func TestHintLimitsUnsent(t *testing.T) {
	t.Parallel()
	l, w := newHintLimits(), defaultWaits()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(3 * time.Minute)
	if !l.admit(hintChan, member, openPkgs("a"), false, w, t0) || !l.admit(hintChan, member, openPkgs("b", "c"), false, w, t1) {
		t.Fatal("not admitted")
	}
	// Refused whole: "b" is the channel's still.
	if l.admit(hintChan, otherMember, openPkgs("b", "d"), false, w, t1) {
		t.Error("admitted an extension within the channel's wait")
	}
	if len(l.members.at) != 1 || len(l.memberPkgs.at) != 3 || len(l.channelPkgs.at) != 3 {
		t.Errorf("a refused hint left %v, %v, %v", l.members.at, l.memberPkgs.at, l.channelPkgs.at)
	}
	l.unsent(hintChan, member, openPkgs("a"), false, t1) // not when "a" was taken
	l.unsent(hintChan, member, openPkgs("b", "c"), false, t1)
	if !l.members.at[member].last.Equal(t0) || len(l.memberPkgs.at) != 1 || len(l.channelPkgs.at) != 1 {
		t.Errorf("after unsent: %v, %v, %v", l.members.at, l.memberPkgs.at, l.channelPkgs.at)
	}
	if got := l.mayAdmit(hintChan, member, openPkgs("a", "b", "c"), false, w, t1); !slices.Equal(got, openPkgs("b", "c")) {
		t.Errorf("mayAdmit after unsent = %v", got)
	}
}

// TestHintLimitsLive: a changed wait holds for the hints already given, shorter or longer; 0 is no
// limit, each alone.
func TestHintLimitsLive(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	now := t0.Add(5 * time.Second)
	for _, tt := range []struct {
		name   string
		ch     snowflake.ID
		author snowflake.ID
		pkg    string
		set    func(w *hintWaits, d time.Duration)
	}{
		{"member", hintChan2, member, "other", func(w *hintWaits, d time.Duration) { w.member = d }},
		{"member and extension", hintChan2, member, "p", func(w *hintWaits, d time.Duration) { w.memberPkg = d }},
		{"channel and extension", hintChan, otherMember, "p", func(w *hintWaits, d time.Duration) { w.channelPkg = d }},
	} {
		l := newHintLimits()
		var w hintWaits // no limit but the one set
		if !l.admit(hintChan, member, openPkgs("p"), false, w, t0) {
			t.Fatalf("%s: not admitted", tt.name)
		}
		for _, d := range []struct {
			wait time.Duration
			ok   bool
		}{{0, true}, {time.Hour, false}, {5 * time.Second, true}, {6 * time.Second, false}, {0, true}} {
			tt.set(&w, d.wait)
			if got := l.mayAdmit(tt.ch, tt.author, openPkgs(tt.pkg), false, w, now); (len(got) == 1) != d.ok {
				t.Errorf("%s, wait %v: mayAdmit = %v, want admitted %v", tt.name, d.wait, got, d.ok)
			}
		}
	}
}

// TestHintLimitsUnsentRestores: a hint unsent brings back the hint before it, so a wait raised
// meanwhile finds it; of two in flight, whichever is given back first, neither comes back.
func TestHintLimitsUnsentRestores(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	short := hintWaits{member: time.Minute, memberPkg: time.Minute, channelPkg: time.Minute}
	admit := func(l *hintLimits, at time.Time) {
		t.Helper()
		if !l.admit(hintChan, member, openPkgs("p"), false, short, at) {
			t.Fatalf("not admitted at %v", at)
		}
	}
	unsent := func(l *hintLimits, at time.Time) { l.unsent(hintChan, member, openPkgs("p"), false, at) }
	t1, t2 := t0.Add(time.Hour), t0.Add(2*time.Hour)

	l := newHintLimits()
	admit(l, t0)
	admit(l, t1)
	unsent(l, t1)
	for name, w := range map[string]hintWaits{
		"member": {member: 6 * time.Hour}, "member and extension": {memberPkg: 6 * time.Hour}, "channel and extension": {channelPkg: 6 * time.Hour},
	} {
		if got := l.mayAdmit(hintChan, member, openPkgs("p"), false, w, t1); len(got) != 0 {
			t.Errorf("%s: the hint at t0 forgotten", name)
		}
	}
	for _, order := range [][]time.Time{{t1, t2}, {t2, t1}} {
		l := newHintLimits()
		admit(l, t1)
		admit(l, t2)
		unsent(l, order[0])
		unsent(l, order[1])
		if len(l.members.at)+len(l.memberPkgs.at)+len(l.channelPkgs.at) != 0 {
			t.Errorf("both unsent, %v first: %v, %v, %v left", order[0], l.members.at, l.memberPkgs.at, l.channelPkgs.at)
		}
	}
}

// TestHintLimitsNoWaitSameInstant: with no wait, a message whose clock reading is just before another's
// (members in two channels run at once) isn't refused.
func TestHintLimitsNoWaitSameInstant(t *testing.T) {
	t.Parallel()
	l := newHintLimits()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, now := range []time.Time{t0, t0.Add(-time.Microsecond)} {
		if !l.admit(hintChan, member, openPkgs("p"), false, hintWaits{}, now) {
			t.Errorf("refused at %v", now)
		}
	}
}

// TestHintLimitsBounds: each map stays within its bound, none of its entries expired. A hint is
// admitted however full: a new entry drops the oldest tenth, so the next sweep comes only after as
// many new entries, and the newer ones still hold.
func TestHintLimitsBounds(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	const wait = 7 * 24 * time.Hour
	id := func(i int) snowflake.ID { return snowflake.ID(1 + i) }
	for _, tt := range []struct {
		name  string
		wait  hintWaits // the map under test waits, the others don't
		bound int
		size  func(l *hintLimits) int
		hint  func(i int) (ch, author snowflake.ID, pkg string, thread bool) // each a new entry of the map
	}{
		{
			"members",
			hintWaits{member: wait},
			maxHintMembers, func(l *hintLimits) int { return len(l.members.at) },
			func(i int) (snowflake.ID, snowflake.ID, string, bool) { return hintThread, id(i), "p", true },
		},
		{
			"member's extensions",
			hintWaits{memberPkg: wait},
			maxHintMemberPkgs, func(l *hintLimits) int { return len(l.memberPkgs.at) },
			func(i int) (snowflake.ID, snowflake.ID, string, bool) {
				return hintThread, member, fmt.Sprintf("pkg.%d", i), true
			},
		},
		{
			"channel's extensions",
			hintWaits{channelPkg: wait},
			maxHintChannelPkgs, func(l *hintLimits) int { return len(l.channelPkgs.at) },
			func(i int) (snowflake.ID, snowflake.ID, string, bool) {
				return id(i % 25), member, fmt.Sprintf("pkg.%d", i), false
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l := newHintLimits()
			when := func(i int) time.Time { return t0.Add(time.Duration(i) * time.Second) }
			held := func(i, now int) bool {
				ch, author, pkg, thread := tt.hint(i)
				return len(l.mayAdmit(ch, author, openPkgs(pkg), thread, tt.wait, when(now))) == 0
			}
			sweeps, n := 0, 0
			total := 2*tt.bound + 1
			for i := range total {
				if held(i, i) || tt.size(l) != n {
					t.Fatalf("hint %d: refused, or mayAdmit changed the map (%d entries, had %d)", i, tt.size(l), n)
				}
				ch, author, pkg, thread := tt.hint(i)
				if !l.admit(ch, author, openPkgs(pkg), thread, tt.wait, when(i)) {
					t.Fatalf("hint %d refused", i)
				}
				if tt.size(l) <= n {
					sweeps++
				}
				if n = tt.size(l); n > tt.bound {
					t.Fatalf("hint %d: %d entries, bound %d", i, n, tt.bound)
				}
				if i == tt.bound && (held(tt.bound/hintDropShare-1, i) || !held(tt.bound/hintDropShare, i)) {
					t.Error("the first sweep didn't drop the oldest tenth alone")
				}
			}
			if want := hintDropShare + 1; sweeps != want {
				t.Errorf("%d sweeps for %d hints past the bound, want %d", sweeps, total-tt.bound, want)
			}
		})
	}
}

// TestHintsLeaveRoomForReferences: more hints at once than the reply queue holds take half of it; a
// reference after them is still answered.
func TestHintsLeaveRoomForReferences(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.change(func(s *Settings) {
		s.HintWaitChannelPkg = 0
		s.References, s.ReferenceChannels = true, []snowflake.ID{hintChan2}
	})
	for i := range replyQueueSize + 10 {
		h.step(hintMsg(snowflake.ID(1+i), hintChan, snowflake.ID(1215000000000002000+i), "Third Source is broken"))
	}
	h.step(hintMsg(500, hintChan2, member, "see #3"))
	h.flush()
	if got := len(h.hints(hintChan)); got != replyQueueSize/2 {
		t.Errorf("%d hints, want %d", got, replyQueueSize/2)
	}
	if got := len(h.hints(hintChan2)); got != 1 {
		t.Errorf("%d replies to the reference, want 1", got)
	}
}

// TestHintLimitsAfterTrial: would-be hints count against each other, and none against a hint once
// hints are on; the hints given while on do.
func TestHintLimitsAfterTrial(t *testing.T) {
	t.Parallel()
	l, on := newHintLimits(), defaultWaits()
	trial := on
	trial.trial = true
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	if !l.admit(hintChan, member, openPkgs("p"), false, trial, t0) || l.admit(hintChan, member, openPkgs("p"), false, trial, t0) {
		t.Fatal("trial: want the first admitted and the second refused")
	}
	if !l.admit(hintChan, member, openPkgs("p"), false, on, t0) {
		t.Error("on: a would-be hint counted")
	}
	if l.admit(hintChan, member, openPkgs("p"), false, on, t0) {
		t.Error("on: the hint given didn't count")
	}
}

// TestHintsMemberAndChannelLimits: the settings' limits in the module on a pinned clock, a change
// applied to the hints already given.
func TestHintsMemberAndChannelLimits(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintChan, member, "Example Scans is broken"))
	h.post(hintMsg(2, hintChan, otherMember, "Example Scans and Other Reader")) // the channel had the first
	if got := h.hints(hintChan); len(got) != 2 || !slices.Equal(got[1], lines("example-org/app#3")) {
		t.Fatalf("hints in the channel = %v", got)
	}
	h.post(hintMsg(3, hintChan2, member, "Third Source is broken")) // the member's 10 s
	h.clk.Advance(10 * time.Second)
	h.post(hintMsg(4, hintChan2, member, "Example Scans again")) // the member's 6 h
	if got := h.hints(hintChan2); len(got) != 0 {
		t.Fatalf("hints in the second channel = %v", got)
	}
	h.change(func(s *Settings) { s.HintWaitMemberPkg = 10 * time.Second })
	h.post(hintMsg(5, hintChan2, member, "Example Scans again"))
	if got := len(h.hints(hintChan2)); got != 1 {
		t.Errorf("shorter wait: %d hints, want 1", got)
	}
	// A restart forgets them.
	h.restart()
	h.post(hintMsg(6, hintChan2, member, "Example Scans again"))
	if got := len(h.hints(hintChan2)); got != 2 {
		t.Errorf("after a restart: %d hints, want 2", got)
	}
}

// TestHintsTrialThenOn: a member who got a would-be hint in trial gets the real one once hints are on.
func TestHintsTrialThenOn(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.change(func(s *Settings) { s.Hints = HintsTrial })
	h.post(hintMsg(1, hintChan, member, "Example Scans is broken"))
	h.change(func(s *Settings) { s.Hints = HintsOn })
	h.post(hintMsg(2, hintChan, member, "Example Scans is broken"))
	h.post(hintMsg(3, hintChan, member, "Example Scans is broken"))
	if got := h.hints(hintChan); len(got) != 1 || strings.Count(h.logs.String(), `msg="would hint"`) != 1 {
		t.Errorf("hints = %v, logs = %s", got, h.logs.String())
	}
}

// TestHintsThreadLimits: in a thread, each extension once and at most 3 hints, stored, so they
// hold across restarts, also once staff deleted the hints. Several members, so the member limits
// don't apply.
func TestHintsThreadLimits(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintThread, 1215000000000000601, "Example Scans is broken"))
	h.post(hintMsg(2, hintThread, 1215000000000000602, "Example Scans is broken"))        // hinted in the thread already
	h.post(hintMsg(3, hintThread, 1215000000000000603, "Example Scans and Other Reader")) // Other Reader alone
	if got := h.hints(hintThread); len(got) != 2 || !slices.Equal(got[1], lines("example-org/app#3")) {
		t.Fatalf("hints = %v", got)
	}
	if err := h.rest.DeleteMessage(hintThread, h.sentHint(hintThread)); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.post(hintMsg(10, hintThread, 1215000000000000610, "Example Scans is broken")) // deleted, but given
	h.post(hintMsg(4, hintThread, 1215000000000000604, "Other Reader is broken"))   // stored: not again
	h.post(hintMsg(5, hintThread, 1215000000000000605, "Third Source is broken"))   // the third
	h.restart()
	h.post(hintMsg(6, hintThread, 1215000000000000606, "Fourth Source is broken")) // the thread has 3
	got := h.hints(hintThread)
	if len(got) != 3 || !slices.Equal(got[2], lines("example-org/app#4")) {
		t.Fatalf("hints = %v", got)
	}
	if rows := h.threadRows(hintThread); len(rows) != 3 {
		t.Errorf("rows = %v", rows)
	}
	// Another thread isn't affected.
	h.post(hintMsg(7, hintThread+100, 1215000000000000607, "Fourth Source is broken")) // uncached: unlisted
	h.addThread(9041, hintChan, discord.ChannelTypeGuildPublicThread, "t")
	h.post(hintMsg(8, 9041, 1215000000000000608, "Fourth Source is broken"))
	if len(h.hints(9041)) != 1 {
		t.Errorf("other thread %v", h.hints(9041))
	}
}

// componentsOnly is the module's components alone, so the host runs them without its jobs.
type componentsOnly struct{ m *Module }

func (componentsOnly) Name() string                           { return "github" }
func (c componentsOnly) Components(r handler.Router)          { c.m.Components(r) }
func (c componentsOnly) ComponentCaps() map[string]core.CapID { return c.m.ComponentCaps() }

// TestOldHintButton: the Dismiss button of a hint an older version sent answers Expired., to the presser
// alone, and does nothing.
func TestOldHintButton(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	m := New(Deps{
		Settings: core.Fixed(DefaultSettings()), GuildID: testGuild, Token: "tok", Issues: extissues.New(),
		Discord: Discord{Access: testAccess(t), REST: r, Caches: c.Caches}, Would: &shadowlogtest.Log{}, Now: time.Now,
		Log: slog.New(slog.DiscardHandler),
	})
	hst := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuilds, Inline: true,
		Access: hostAccess(t), Members: c.Caches,
	}, slog.New(slog.DiscardHandler))
	if err := hst.Register(componentsOnly{m}); err != nil {
		t.Fatal(err)
	}
	if err := hst.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := hst.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	id := fmt.Sprintf("/github/dismiss/%d/%d", member, hintThread)
	ev, got := discordtest.Interaction(c, fmt.Sprintf(`{"type":3,"id":"1","application_id":"2","token":"t",
		"guild_id":"%[1]d","channel_id":"%[2]d","channel":%[3]s,
		"member":{"user":{"id":"%[4]d","username":"someone"},"roles":[],"permissions":"0"},
		"message":{"id":"5","channel_id":"%[2]d","type":19,"content":"","timestamp":"2026-12-12T00:00:00Z",
			"author":{"id":"1","username":"kei-kun","bot":true},
			"components":[{"type":1,"components":[{"type":2,"style":2,"label":"Dismiss","custom_id":%[5]q}]}]},
		"data":{"component_type":2,"custom_id":%[5]q}}`,
		discordtest.GuildID, hintThread, channelJSON(hintThread, discord.ChannelTypeGuildPublicThread, hintChan), member, id))
	hst.OnEvent(ev)
	all := got.All()
	if len(all) != 1 || all[0].Type != discord.InteractionResponseTypeCreateMessage {
		t.Fatalf("responses = %+v, want one message", all)
	}
	if mc, ok := all[0].Data.(discord.MessageCreate); !ok || mc.Content != "Expired." || !ephemeral(mc) {
		t.Errorf("answer %+v", all[0].Data)
	}
	if calls := r.Calls(); len(calls) != 0 {
		t.Errorf("REST calls = %+v", calls)
	}
}

// TestHintsNameExtensions: the hint names the extensions whose issues it shows, not every one the
// message names, and each issue's when they are two; both spellings find them.
func TestHintsNameExtensions(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.cat.set(ext(scansPkg, "Example Scans", "Example Mirror"), ext(readerPkg, "Other Reader"), ext(thirdPkg, "Third Source"),
		ext("example.quiet", "Quiet Comics"))
	h.catalog(catalogEvery)
	h.addThread(9051, hintChan, discord.ChannelTypeGuildPublicThread, "t")
	const ref = "[example-org/app#%d](https://github.com/example-org/app/issues/%[1]d) "
	third := fmt.Sprintf(ref, 4) + "Third Source login"
	other := fmt.Sprintf(ref, 3) + "Other Reader timeout"
	for i, tt := range []struct {
		ch                snowflake.ID
		text, title, body string
	}{
		{hintChan, "other reader1.4.2 and third sources", "Open issues with Other Reader", other}, // Source has one spelling
		{hintChan, "Third Source and Other Reader", "Open issues with Third Source and Other Reader", "Third Source: " + third + "\nOther Reader: " + other},
		{hintChan, "Third Source and Quiet Comic", "Open issues with Third Source", third}, // no issue names the second
		{hintChan, "is example mirror down", "Open issues with Example Scans", ""},
		{hintChan, "examplescan1.4.2", "Open issues with Example Scans", ""},
		{9051, "Other Reader", "Open issues with Other Reader", other},
		{9051, "Third Source and Other Reader", "Open issues with Third Source", third}, // the second hinted there before
	} {
		h.m.hintLimits = newHintLimits()
		before := len(h.rest.Created())
		h.post(hintMsg(snowflake.ID(100+i), tt.ch, member, tt.text))
		c := h.rest.Created()[before:]
		if len(c) != 1 || len(c[0].Message.Embeds) != 1 {
			t.Fatalf("%q: %d messages", tt.text, len(c))
		}
		if e := c[0].Message.Embeds[0]; e.Title != tt.title || (tt.body != "" && e.Description != tt.body+openNote) {
			t.Errorf("%q: title %q, body %q; want %q, %q", tt.text, e.Title, e.Description, tt.title, tt.body+openNote)
		}
	}
}

// TestHintsThreadQueuedTwice: two messages in a thread naming the same extension before the
// first hint is sent: the second is refused by the worker's own read of the stored limits.
func TestHintsThreadQueuedTwice(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.step(hintMsg(1, hintThread, 1215000000000000701, "Example Scans is broken"))
	h.step(hintMsg(2, hintThread, 1215000000000000702, "Example Scans is broken"))
	h.flush()
	if got := len(h.hints(hintThread)); got != 1 {
		t.Errorf("%d hints, want 1", got)
	}
	if rows := h.threadRows(hintThread); len(rows) != 1 {
		t.Errorf("rows = %v", rows)
	}
}

// TestHintsTrial: trial posts and stores nothing, takes the in-memory limits, logs each
// would-be hint and counts them in health.
func TestHintsTrial(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	s := h.set.Current()
	s.Hints = HintsTrial
	h.set.Set(s)
	if f := healthFigure(h.m, "Would hint"); f != "0" {
		t.Errorf("Would hint = %q", f)
	}
	h.post(hintMsg(1, hintThread, 1215000000000000801, "Example Scans is broken"))
	h.post(hintMsg(2, hintChan, 1215000000000000802, "Other Reader is broken"))
	h.post(hintMsg(3, hintChan, 1215000000000000803, "Other Reader is broken")) // the channel within 2 minutes
	if got := h.rest.Calls(); len(got) != 0 {
		t.Fatalf("calls = %+v", got)
	}
	if rows := h.threadRows(hintThread); len(rows) != 0 {
		t.Errorf("rows = %v", rows)
	}
	if got := h.m.queue.Stats(); got.Bytes != 0 {
		t.Errorf("queued: %+v", got)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, `level=INFO msg="would hint" module=github channel=9011 message=1 issues="example-org/app#5 example-org/app#2 example-org/app#1"`) ||
		strings.Count(logs, `msg="would hint"`) != 2 {
		t.Errorf("logs = %s", logs)
	}
	if got := h.would.Take(); len(got) != 2 || got[0].Kind != shadowlog.KindHint || got[0].Channel != hintThread || got[0].Content != "Example Scans is broken" ||
		len(got[0].Detail.Links) != 3 || got[0].Detail.Links[0].Text != "example-org/app#5" {
		t.Errorf("shadow log %+v", got)
	}
	if got := healthFigure(h.m, "Would hint"); got != "2" {
		t.Errorf("Would hint = %q, want 2", got)
	}
	if got := healthFigure(h.m, "Sent"); got != "0" {
		t.Errorf("Hints sent = %q", got)
	}
}

// TestHintsUnknownReferencedMessage: a hint refused because the member's message is gone is
// sent once more without the reference and stored with the message that went out; no other
// refusal is retried, and a failed hint stores nothing and gives its limits back.
func TestHintsUnknownReferencedMessage(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	gone := discordtest.ErrUnknownReference
	h.rest.FailWhere(discordtest.MethodCreateMessage, gone, func(c discordtest.Call) bool {
		return c.ChannelID == hintThread && c.Message.MessageReference != nil
	})
	h.post(hintMsg(500, hintThread, member, "Example Scans is broken")) // the fake numbers sent messages from 1
	calls := h.rest.Created()
	if len(calls) != 2 || calls[0].Message.MessageReference == nil || calls[1].Message.MessageReference != nil {
		t.Fatalf("calls = %+v", calls)
	}
	if !reflect.DeepEqual(calls[0].Message.Embeds, calls[1].Message.Embeds) || calls[1].Message.AllowedMentions == nil {
		t.Errorf("the retry differs: %+v", calls[1].Message)
	}
	if rows := h.threadRows(hintThread); len(rows) != 1 || rows[0] != scansPkg+"@1" { // the hint, not message 500
		t.Errorf("rows = %v", rows)
	}
	if got := healthFigure(h.m, "Sent"); got != "1" {
		t.Errorf("Hints sent = %q", got)
	}

	h.rest.FailWhere(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusInternalServerError, 0),
		func(c discordtest.Call) bool { return c.ChannelID == hintChan })
	before := len(h.rest.Calls())
	h.post(hintMsg(2, hintChan, otherMember, "Example Scans is broken"))
	if got := len(h.rest.Calls()) - before; got != 1 {
		t.Errorf("a 500: %d calls, want 1", got)
	}
	if !strings.Contains(h.logs.String(), `msg="action failed" module=github action=hints`) {
		t.Errorf("logs = %s", h.logs.String())
	}
	if got := h.m.hintLimits.mayAdmit(hintChan, otherMember, openPkgs(scansPkg), false, h.waits(), h.clk.Now()); len(got) != 1 {
		t.Error("a failed hint kept its limits")
	}
}

// TestHintsMissingPermissions: a hint refused with 50013 pauses the channel with the health
// line while hints run; the step then queues nothing there.
func TestHintsMissingPermissions(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.rest.FailWhere(discordtest.MethodCreateMessage,
		discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction), func(discordtest.Call) bool { return true })
	h.post(hintMsg(1, hintChan, member, "Example Scans is broken"))
	if got := h.m.Health(h.ctx); got.Worst() != core.StateDegraded || !strings.Contains(healthtest.Problems(&got), "channel 9001: Missing permissions") {
		t.Errorf("health = %+v", got)
	}
	h.clk.Advance(DefaultSettings().HintWaitChannelPkg)
	h.step(hintMsg(2, hintChan, otherMember, "Other Reader is broken"))
	if got := h.m.queue.Stats(); got.Bytes != 0 {
		t.Errorf("queued in a paused channel: %+v", got)
	}
	s := h.set.Current()
	s.Hints = HintsOff
	h.set.Set(s)
	if got := h.m.Health(h.ctx); strings.Contains(healthtest.Problems(&got), "Missing permissions") {
		t.Errorf("hints off: health = %+v", got)
	}
}

// TestHintsOffBeforeRun: hints turned off (or to trial) or a stale hint by the time the worker
// runs send nothing and give the limits back. Since G3a the stale hint is expired by the queue
// (here at Drain's start), never run, the limits given back by its Drop.
func TestHintsOffBeforeRun(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(h *hintsHarness){
		"off":   func(h *hintsHarness) { s := h.set.Current(); s.Hints = HintsOff; h.set.Set(s) },
		"trial": func(h *hintsHarness) { s := h.set.Current(); s.Hints = HintsTrial; h.set.Set(s) },
		"stale": func(h *hintsHarness) { h.clk.Advance(replyMaxAge + time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHintsHarness(t)
			h.step(hintMsg(1, hintThread, member, "Example Scans is broken"))
			change(h)
			q := h.m.queue
			h.flush()
			if want := int64(btoi(name == "stale")); q.Stats().Expired != want {
				t.Errorf("expired = %d, want %d", q.Stats().Expired, want)
			}
			if got := h.rest.Calls(); len(got) != 0 {
				t.Errorf("calls = %+v", got)
			}
			if rows := h.threadRows(hintThread); len(rows) != 0 {
				t.Errorf("rows = %v", rows)
			}
			if got := h.m.hintLimits.mayAdmit(hintThread, member, openPkgs(scansPkg), true, h.waits(), h.clk.Now()); len(got) != 1 {
				t.Error("limits kept")
			}
		})
	}
}

// TestPickIssues: each issue once, newest first across extensions, at most 3; hintedPkgs names
// the extensions shown and the repository of each one's first issue.
func TestPickIssues(t *testing.T) {
	t.Parallel()
	m := extissues.NewSnapshot(extissues.NewCatalog([]extmatch.Extension{
		ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader"), ext(thirdPkg, "Third Source"),
	}, nil), true)
	for _, it := range []extissues.Issue{
		{Key: appRepo, Repo: "Example-Org/App", Number: 1, Title: "Example Scans", Updated: at(1)},
		{Key: appRepo, Repo: "Example-Org/App", Number: 2, Title: "Example Scans, Other Reader", Updated: at(5)},
		{Key: "example-org/other", Repo: "example-org/other", Number: 3, Title: "Other Reader", Updated: at(3)},
		{Key: appRepo, Repo: "Example-Org/App", Number: 4, Title: "Example Scans", Updated: at(4)},
	} {
		m.Add(&it, "")
	}
	got := pickIssues(m, []string{readerPkg, scansPkg})
	nums := make([]int, 0, len(got))
	for _, h := range got {
		nums = append(nums, h.issue.Number)
	}
	if !slices.Equal(nums, []int{2, 4, 3}) {
		t.Fatalf("issues = %v", nums)
	}
	if got[0].issue.URL != "https://github.com/Example-Org/App/issues/2" || !slices.Equal(got[0].pkgs, []string{readerPkg, scansPkg}) ||
		!slices.Equal(got[0].names, []string{"Other Reader", "Example Scans"}) {
		t.Errorf("first = %+v", got[0])
	}
	pkgs, repos := hintedPkgs(got)
	if !slices.Equal(pkgs, openPkgs(readerPkg, scansPkg)) || !slices.Equal(repos, []string{appRepo, appRepo}) {
		t.Errorf("hinted = %v, %v", pkgs, repos)
	}
	if got := pickIssues(m, []string{thirdPkg, "unknown"}); len(got) != 0 {
		t.Errorf("no issues: %+v", got)
	}
	if got := hintText("hello `Example Scans`", "Example Scans won't load"); got != "Example Scans won't load\nhello  " {
		t.Errorf("hintText = %q", got)
	}
}

// memoryModule is a module without a database, hints in state hints in hintChan and hintThread under it,
// one open issue about Example Scans published.
func memoryModule(tb testing.TB, hints HintMode) (*Module, *bot.Client, *shadowlogtest.Log) {
	tb.Helper()
	s := DefaultSettings()
	s.Repositories = []Repository{{Repo: appRepo, Match: MatchOn}}
	s.Hints, s.HintChannels = hints, []snowflake.ID{hintChan}
	c := discordtest.Client(&discordtest.Rest{})
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: owner}})
	var th discord.GuildThread
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":"t"}`,
		hintThread, discord.ChannelTypeGuildPublicThread, discordtest.GuildID, hintChan), &th); err != nil {
		tb.Fatal(err)
	}
	c.Caches.AddChannel(th)
	would := &shadowlogtest.Log{}
	m := New(Deps{
		Settings: core.Fixed(s), GuildID: testGuild, Token: "tok", Issues: extissues.New(),
		Discord: Discord{Access: testAccess(tb), Caches: c.Caches}, Would: would, Now: time.Now,
		Log: slog.New(slog.DiscardHandler),
	})
	snap := extissues.NewSnapshot(extissues.NewCatalog([]extmatch.Extension{ext(scansPkg, "Example Scans")}, nil), true)
	snap.Add(&extissues.Issue{Key: appRepo, Repo: appRepo, Number: 1, Title: "Example Scans", Updated: at(1)}, "")
	m.issues.Publish(snap)
	return m, c, would
}

// TestHintsHungDatabase: with a pool that never answers, the step's read of a thread's stored
// limits gives up at db.HandlerTimeout, the step passes with the error and queues nothing.
func TestHintsHungDatabase(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, c, _ := memoryModule(t, HintsOn)
		m.stepDB = hungDB{}
		msg := hintMsg(1, hintThread, member, "Example Scans is broken")
		start := time.Now()
		v, err := m.OnMessage(t.Context(), &core.Message{Event: discordtest.GuildMessage(c, msg)})
		if v != core.Pass || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("OnMessage = %v, %v", v, err)
		}
		if waited := time.Since(start); waited != db.HandlerTimeout {
			t.Errorf("waited %v, want %v", waited, db.HandlerTimeout)
		}
		if got := m.queue.Stats(); got.Bytes != 0 || got.Dropped != 0 {
			t.Errorf("queued: %+v", got)
		}
	})
}

// TestHintsFailedSendInThread: a hint whose send fails in a thread stores nothing, so the next
// message naming the extension there is hinted, and its row holds the hint's own ID.
func TestHintsFailedSendInThread(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	var failed atomic.Bool
	h.rest.FailWhere(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusInternalServerError, 0),
		func(discordtest.Call) bool { return failed.CompareAndSwap(false, true) })
	h.post(hintMsg(500, hintThread, member, "Example Scans is broken"))
	if rows := h.threadRows(hintThread); len(rows) != 0 {
		t.Fatalf("rows after a failed send = %v", rows)
	}
	h.post(hintMsg(501, hintThread, otherMember, "Example Scans is broken"))
	if got := h.rest.Created(); len(got) != 2 || hintLines(got[1].Message) == nil {
		t.Fatalf("calls = %+v", got)
	}
	if rows := h.threadRows(hintThread); len(rows) != 1 || rows[0] != scansPkg+"@1" {
		t.Errorf("rows = %v", rows)
	}
}

// TestHintsWorkerThreadTotal: a thread at 2 hints with two more queued, for two other
// extensions, before either is sent: the worker's own read lets only one go out.
func TestHintsWorkerThreadTotal(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(501, hintThread, 1215000000000000901, "Example Scans is broken"))
	h.post(hintMsg(502, hintThread, 1215000000000000902, "Other Reader is broken"))
	h.step(hintMsg(503, hintThread, 1215000000000000903, "Third Source is broken"))
	h.step(hintMsg(504, hintThread, 1215000000000000904, "Fourth Source is broken"))
	h.flush()
	got := h.hints(hintThread)
	if len(got) != 3 || !slices.Equal(got[2], lines("example-org/app#4")) {
		t.Errorf("hints = %v", got)
	}
	if rows := h.threadRows(hintThread); len(rows) != 3 {
		t.Errorf("rows = %v", rows)
	}
	// The one not sent gave its limits back.
	if got := h.m.hintLimits.mayAdmit(hintThread, 1215000000000000904, openPkgs(fourthPkg), true, h.waits(), h.clk.Now()); len(got) != 1 {
		t.Error("the refused hint kept its limits")
	}
}

// TestHintsWorkerPaused: two hints queued in one thread; the first is refused with 50013, so the
// worker sends nothing for the second.
func TestHintsWorkerPaused(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.rest.FailWhere(discordtest.MethodCreateMessage,
		discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction), func(discordtest.Call) bool { return true })
	h.step(hintMsg(501, hintThread, 1215000000000000911, "Example Scans is broken"))
	h.step(hintMsg(502, hintThread, 1215000000000000912, "Other Reader is broken"))
	h.flush()
	if got := h.rest.Calls(); len(got) != 1 {
		t.Errorf("calls = %+v", got)
	}
	if got := h.m.hintLimits.mayAdmit(hintThread, 1215000000000000912, openPkgs(readerPkg), true, h.waits(), h.clk.Now()); len(got) != 1 {
		t.Error("the paused hint kept its limits")
	}
}

// TestHintsDropped: a hint the queue drops (closed at shutdown here; a full queue runs the same
// Drop) gives its limits back.
func TestHintsDropped(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	if err := h.m.queue.Drain(h.ctx); err != nil { // closed: Enqueue drops from now on
		t.Fatal(err)
	}
	h.step(hintMsg(501, hintChan, member, "Example Scans is broken"))
	if got := h.m.queue.Stats(); got.Dropped != 1 {
		t.Fatalf("queue = %+v", got)
	}
	if got := h.m.hintLimits.mayAdmit(hintChan, member, openPkgs(scansPkg), false, h.waits(), h.clk.Now()); len(got) != 1 {
		t.Error("a dropped hint kept its limits")
	}
	if got := h.rest.Calls(); len(got) != 0 {
		t.Errorf("calls = %+v", got)
	}
}

// TestHintsForumNamePointsAtIssue: a forum post whose name already points at an issue gets no
// hint for its starter.
func TestHintsForumNamePointsAtIssue(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.addThread(9051, hintForum, discord.ChannelTypeGuildPublicThread, "Example Scans broken, #3")
	h.addThread(9052, hintForum, discord.ChannelTypeGuildPublicThread, "Example Scans broken")
	h.post(hintMsg(9051, 9051, member, "it won't load"))
	h.post(hintMsg(9052, 9052, otherMember, "it won't load"))
	if len(h.hints(9051)) != 0 || len(h.hints(9052)) != 1 {
		t.Errorf("hints %v, %v", h.hints(9051), h.hints(9052))
	}
}

// TestShadowNoDiscordWrite: in module Shadow (ADR 0020 §1) references and hints (on, behaving as
// trial) are logged as would-be replies: no Discord call, nothing stored, nothing queued. Health
// counts them and names no silent switch (the host shows the mode); On with hints trial names
// github.hints, unless no repository is set (Health reads Off).
func TestShadowNoDiscordWrite(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	s := h.set.Current()
	s.References, s.ReferenceChannels = true, []snowflake.ID{hintChan}
	h.set.Set(s)
	h.m.EnterShadow()
	done := h.rest.Forbid(t)
	h.post(hintMsg(1, hintChan, member, "see #3"))
	h.post(hintMsg(2, hintThread, 1215000000000000802, "Example Scans is broken"))
	done()
	if got := h.rest.Calls(); len(got) != 0 {
		t.Fatalf("calls = %+v", got)
	}
	if rows := h.threadRows(hintThread); len(rows) != 0 {
		t.Errorf("rows = %v", rows)
	}
	if got := h.m.queue.Stats(); got.Bytes != 0 {
		t.Errorf("queued: %+v", got)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, `msg="would reply" module=github channel=9001 message=1 refs=example-org/app#3`) ||
		!strings.Contains(logs, `msg="would hint" module=github channel=9011 message=2`) {
		t.Errorf("logs = %s", logs)
	}
	if got := h.would.Take(); len(got) != 2 || got[1].Kind != shadowlog.KindHint || !reflect.DeepEqual(got[0], shadowlog.Entry{
		Kind: shadowlog.KindReference, Channel: hintChan, Message: 1, Content: "see #3", Users: []snowflake.ID{member},
		Detail: shadowlog.Detail{Links: []shadowlog.Link{{Text: "example-org/app#3", URL: got[0].Detail.Links[0].URL}}},
	}) || got[0].Detail.Links[0].URL == "" {
		t.Errorf("shadow log %+v", got)
	}
	health := h.m.Health(h.ctx)
	if healthFigure(h.m, "Would reply") != "1" || healthFigure(h.m, "Would hint") == "None yet" || len(health.Silent) != 0 {
		t.Errorf("health = %+v", health)
	}

	h.build() // On
	s.Hints = HintsTrial
	h.set.Set(s)
	if got := h.m.Health(h.ctx).Silent; !slices.Equal(got, []string{"github.hints"}) {
		t.Errorf("On, hints trial: silent %q", got)
	}
	s.Repositories = nil
	h.set.Set(s)
	if got := h.m.Health(h.ctx); healthtest.Figure(&got, "Repositories") != "None" ||
		healthtest.Problems(&got) != "Issue hints: No repository with extension issues. Turn on Extension issues" || len(got.Silent) != 0 {
		t.Errorf("On, hints trial, no repositories: %+v", got)
	}
	s.Hints = HintsOn
	h.set.Set(s)
	if got := h.m.Health(h.ctx).Silent; len(got) != 0 {
		t.Errorf("On, hints on: silent %q", got)
	}
}
