package github

import (
	"encoding/json"
	"fmt"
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
	"github.com/hazptr/kei-kun/internal/healthtest"
)

const botID snowflake.ID = 1215000000000000299

// fakeSelf is the bot's identity.
type fakeSelf struct{}

func (fakeSelf) ID() snowflake.ID { return botID }

// allChannels turns reference_scope to all with nothing listed, and caches the bot as a member who
// holds the module's permissions server-wide.
func (h *refsHarness) allChannels() {
	h.t.Helper()
	s := h.set.Current()
	s.ReferenceScope, s.ReferenceChannels = ReferencesAll, nil
	h.set.set(s)
	h.m.discord.Self = fakeSelf{}
	h.client.Caches.AddRole(discord.Role{
		ID: testGuild, GuildID: testGuild, Permissions: Permissions | discord.PermissionConnect,
	})
	h.client.Caches.AddMember(discord.Member{User: discord.User{ID: botID}, GuildID: testGuild})
}

// channel caches a channel of type typ under parent (0 none), deny denied to everyone there.
func (h *refsHarness) channel(id snowflake.ID, typ discord.ChannelType, parent snowflake.ID, deny discord.Permissions, locked bool) {
	h.t.Helper()
	raw := fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":"c",
		"permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"}],
		"thread_metadata":{"locked":%t,"archive_timestamp":"2026-12-12T00:00:00Z"}}`,
		id, typ, testGuild, parent, testGuild, deny, locked)
	var ch discord.UnmarshalChannel
	if err := json.Unmarshal(raw, &ch); err != nil {
		h.t.Fatal(err)
	}
	gc, ok := ch.Channel.(discord.GuildChannel)
	if !ok {
		h.t.Fatalf("%T is no guild channel", ch.Channel)
	}
	h.client.Caches.AddChannel(gc)
}

// TestReferencesAllChannels: with reference_scope all, references are answered in channels nobody
// listed, cached or not, and in threads and forum posts; where the cached permissions don't let the
// bot reply, nothing is requested, counted, logged or reported.
func TestReferencesAllChannels(t *testing.T) {
	t.Parallel()
	const (
		none   discord.Permissions = 0
		send                       = discord.PermissionSendMessages
		thread                     = discord.PermissionSendMessagesInThreads
	)
	const parent snowflake.ID = 8100
	tests := []struct {
		name     string
		typ      discord.ChannelType
		deny     discord.Permissions // in the channel, or in the thread's parent
		inThread bool
		locked   bool
		want     bool
	}{
		{"text", discord.ChannelTypeGuildText, none, false, false, true},
		{"announcement", discord.ChannelTypeGuildNews, none, false, false, true},
		{"voice chat", discord.ChannelTypeGuildVoice, none, false, false, true},
		{"thread", discord.ChannelTypeGuildText, none, true, false, true},
		{"forum post", discord.ChannelTypeGuildForum, none, true, false, true},
		{"forum post, only posting denied", discord.ChannelTypeGuildForum, send, true, false, true},
		{"text, threads denied", discord.ChannelTypeGuildText, thread, false, false, true},
		{"read-only", discord.ChannelTypeGuildText, send, false, false, false},
		{"private", discord.ChannelTypeGuildText, discord.PermissionViewChannel, false, false, false},
		{"no embeds", discord.ChannelTypeGuildText, discord.PermissionEmbedLinks, false, false, false},
		{"no history", discord.ChannelTypeGuildText, discord.PermissionReadMessageHistory, false, false, false},
		{"voice without connect", discord.ChannelTypeGuildVoice, discord.PermissionConnect, false, false, false},
		{"forum post, threads denied", discord.ChannelTypeGuildForum, thread, true, false, false},
		{"locked thread", discord.ChannelTypeGuildText, none, true, true, false},
	}
	h := newRefsHarness(t)
	h.allChannels()
	h.start()
	for i, tt := range tests {
		ch := parent + snowflake.ID(2*i)
		h.channel(ch, tt.typ, 0, tt.deny, false)
		if tt.inThread {
			h.channel(ch+1, discord.ChannelTypeGuildPublicThread, ch, 0, tt.locked)
			ch++
		}
		author := member + snowflake.ID(1000+i)
		h.post(ch, ch, author, "see #1")
		if got := len(h.replies(ch)) == 1; got != tt.want {
			t.Errorf("%s: replied %v, want %v", tt.name, got, tt.want)
		}
		if held := !h.m.replies.ready(ch, h.clk.now()); held != tt.want {
			t.Errorf("%s: the channel's limit taken: %v, want %v", tt.name, held, tt.want)
		}
	}
	h.post(1, uncachedThread, member, "#2") // the cache can't tell: Discord decides
	if got := h.replies(uncachedThread); len(got) != 1 {
		t.Errorf("uncached channel: %v, want a reply", got)
	}
	if logs := h.logs.String(); strings.Contains(logs, "level=WARN") || strings.Contains(logs, "level=ERROR") {
		t.Errorf("logs = %s", logs)
	}
	if got := h.m.Health(h.ctx); got.Worst() != core.StateOK {
		t.Errorf("health = %s", healthtest.Problems(&got))
	}
}

// TestReferencesAllRefused: with reference_scope all, a refusal the cache didn't foresee pauses the
// channel for its hour, one request in all, and health stays OK; it shows once the channel is one
// staff picked, for references or for hints.
func TestReferencesAllRefused(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.allChannels()
	h.start()
	h.rest.Fail(discordtest.MethodCreateMessage, restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction, ""))
	for i := range snowflake.ID(5) {
		h.post(i+1, unlisted, member+i, fmt.Sprintf("#%d", i+1))
		h.clk.add(time.Minute)
	}
	if got := len(h.rest.Created()); got != 1 {
		t.Errorf("%d requests, want 1", got)
	}
	if got := h.m.Health(h.ctx); got.Worst() != core.StateOK {
		t.Errorf("health = %s", healthtest.Problems(&got))
	}
	all := h.set.Current()
	for name, change := range map[string]func(*Settings){
		"selected": func(s *Settings) {
			s.ReferenceScope, s.ReferenceChannels = ReferencesSelected, []snowflake.ID{unlisted}
		},
		"hints": func(s *Settings) { s.Hints, s.HintChannels = HintsOn, []snowflake.ID{unlisted} },
	} {
		s := all
		change(&s)
		h.set.set(s)
		if got := h.m.Health(h.ctx); !strings.Contains(healthtest.Problems(&got), "channel 8020: Missing permissions") {
			t.Errorf("%s: health = %s, want the paused channel", name, healthtest.Problems(&got))
		}
	}
}

// TestReferencesAllLockedThread: a bot with Manage Threads replies in a locked thread.
func TestReferencesAllLockedThread(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.allChannels()
	h.client.Caches.AddRole(discord.Role{ID: testGuild, GuildID: testGuild, Permissions: Permissions | discord.PermissionManageThreads})
	h.channel(8100, discord.ChannelTypeGuildText, 0, 0, false)
	h.channel(8101, discord.ChannelTypeGuildPublicThread, 8100, 0, true)
	h.start()
	h.post(1, 8101, member, "#1")
	if got := h.replies(8101); len(got) != 1 {
		t.Errorf("replies = %v, want one", got)
	}
}

// TestReferencesAllBotNotCached: while the bot's own member isn't cached its permissions can't be
// told, so the reply goes out and Discord decides.
func TestReferencesAllBotNotCached(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.allChannels()
	h.channel(8100, discord.ChannelTypeGuildText, 0, discord.PermissionSendMessages, false)
	h.client.Caches.RemoveMember(testGuild, botID)
	h.start()
	h.post(1, 8100, member, "#1")
	if got := h.replies(8100); len(got) != 1 {
		t.Errorf("replies = %v, want one", got)
	}
}

// TestReferencesSelectedClosedChannel: a picked channel the bot may not send in is still tried and
// reported, though the cache could tell: staff picked it.
func TestReferencesSelectedClosedChannel(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.allChannels()
	s := h.set.Current()
	s.ReferenceScope, s.ReferenceChannels = ReferencesSelected, []snowflake.ID{8100}
	h.set.set(s)
	h.channel(8100, discord.ChannelTypeGuildText, 0, discord.PermissionSendMessages, false)
	h.rest.Fail(discordtest.MethodCreateMessage, restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction, ""))
	h.start()
	h.post(1, 8100, member, "#1")
	if got := len(h.rest.Created()); got != 1 {
		t.Errorf("%d requests, want 1", got)
	}
	if got := h.m.Health(h.ctx); !strings.Contains(healthtest.Problems(&got), "channel 8100: Missing permissions") {
		t.Errorf("health = %s, want the channel", healthtest.Problems(&got))
	}
}

// TestReferencesAllKeepsList: the list stays in the settings with all, and counts again with selected.
func TestReferencesAllKeepsList(t *testing.T) {
	t.Parallel()
	s := DefaultSettings()
	s.ReferenceChannels = []snowflake.ID{refsA}
	tests := []struct {
		scope      ReferenceScope
		ch, parent snowflake.ID
		want       bool
	}{
		{ReferencesSelected, refsA, 0, true},
		{ReferencesSelected, refsThread, refsA, true},
		{ReferencesSelected, refsB, 0, false},
		{ReferencesSelected, refsThread, refsB, false},
		{ReferencesAll, refsB, 0, true},
		{ReferencesAll, refsThread, refsB, true},
	}
	for _, tt := range tests {
		s.ReferenceScope = tt.scope
		if got := s.referencesIn(tt.ch, tt.parent); got != tt.want {
			t.Errorf("%s: referencesIn(%d, %d) = %v, want %v", tt.scope, tt.ch, tt.parent, got, tt.want)
		}
	}
}

// TestReferencesAllNoReferenceCost: with every channel in scope, a message without a reference
// allocates nothing in the references' step.
func TestReferencesAllNoReferenceCost(t *testing.T) { //nolint:paralleltest // counts allocations: a parallel test's would count
	h := newRefsHarness(t)
	h.allChannels()
	s := h.set.Current()
	msg := &core.Message{Event: discordtest.GuildMessage(h.client, discord.Message{
		ID: 1, ChannelID: unlisted, Content: strings.Repeat("an ordinary message ", 50),
		Author: discord.User{ID: member}, Member: &discord.Member{},
	})}
	if got := testing.AllocsPerRun(100, func() {
		if err := h.m.onReferences(h.ctx, &s, msg); err != nil {
			t.Error(err)
		}
	}); got != 0 {
		t.Errorf("%v allocations, want none", got)
	}
}

// TestRefLimitsBusyServer: 100 000 messages a day, every one with 3 references, in its own channel
// and by its own member, at three times the day's even rate, stay within the limits' maps: none is
// refused for room.
func TestRefLimitsBusyServer(t *testing.T) {
	t.Parallel()
	const perDay, peak = 100_000, 3
	l, replies := newRefLimits(), &replyLimit{}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	refs := []refKey{{appRepo, 1}, {appRepo, 2}, {appRepo, 3}}
	for i := range snowflake.ID(20_000) { // an hour and a half
		if got, ok := l.admit(i+1, i+1, slices.Clone(refs), false, now, replies); !ok || len(got) != len(refs) {
			t.Fatalf("message %d: %v %v; %d references, %d members held", i, got, ok, len(l.refs), len(l.members))
		}
		now = now.Add(24 * time.Hour / perDay / peak)
	}
	if len(l.refs) > maxRefEntries || len(l.members) > maxMembers || len(replies.last) > maxLimited {
		t.Errorf("%d references, %d members, %d channels held", len(l.refs), len(l.members), len(replies.last))
	}
}
