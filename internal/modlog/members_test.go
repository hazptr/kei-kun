package modlog

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/testdb"
)

func TestJoinAndLeave(t *testing.T) {
	t.Parallel()
	oldUser := discord.User{ID: snowflake.New(time.Date(2020, 5, 1, 0, 0, 0, 0, time.UTC)), Username: authorName}
	created := oldUser.ID.Time()
	joined := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	accountField := fmt.Sprintf("<t:%d:f> (<t:%d:R>)", created.Unix(), created.Unix())
	tests := []struct {
		name  string
		cfg   func(c *Config)
		event func(c *bot.Client) bot.Event
		want  func() []post
	}{
		{
			name: "join",
			event: func(c *bot.Client) bot.Event {
				return discordtest.MemberJoin(c, guildID, discord.Member{User: oldUser})
			},
			want: func() []post {
				return []post{{channel: membersLog, embeds: []discord.Embed{discord.NewEmbed().
					WithTitle("Member joined").
					WithColor(colorGreen).
					WithDescription(fmt.Sprintf("<@%d> %s (`%d`)", oldUser.ID, authorEscaped, oldUser.ID)).
					WithThumbnail(oldUser.EffectiveAvatarURL()).
					AddField("Account created", accountField, false)}}}
			},
		},
		{
			name: "join, bot",
			event: func(c *bot.Client) bot.Event {
				u := oldUser
				u.Bot = true
				return discordtest.MemberJoin(c, guildID, discord.Member{User: u})
			},
			want: func() []post {
				return []post{{channel: membersLog, embeds: []discord.Embed{discord.NewEmbed().
					WithTitle("Member joined").
					WithColor(colorGreen).
					WithDescription(fmt.Sprintf("<@%d> %s (`%d`)", oldUser.ID, authorEscaped, oldUser.ID)).
					WithThumbnail(oldUser.EffectiveAvatarURL()).
					AddField("Account created", accountField, false).
					AddField("Bot", "yes", true)}}}
			},
		},
		{
			name: "join, member log off",
			cfg:  func(c *Config) { c.Channels.Members = 0 },
			event: func(c *bot.Client) bot.Event {
				return discordtest.MemberJoin(c, guildID, discord.Member{User: oldUser})
			},
			want: func() []post { return nil },
		},
		{
			name: "leave, cached member",
			event: func(c *bot.Client) bot.Event {
				return discordtest.MemberLeave(c, guildID, oldUser, discord.Member{
					User: oldUser, JoinedAt: &joined, RoleIDs: []snowflake.ID{roleA, roleB},
				})
			},
			want: func() []post {
				return []post{{channel: membersLog, embeds: []discord.Embed{discord.NewEmbed().
					WithTitle("Member left").
					WithColor(colorGrey).
					WithDescription(fmt.Sprintf("<@%d> %s (`%d`)", oldUser.ID, authorEscaped, oldUser.ID)).
					WithThumbnail(oldUser.EffectiveAvatarURL()).
					AddField("Joined", fmt.Sprintf("<t:%d:f> (<t:%d:R>)", joined.Unix(), joined.Unix()), false).
					AddField("Roles", fmt.Sprintf("<@&%d> <@&%d>", roleA, roleB), false)}}}
			},
		},
		{
			name:  "leave, uncached member",
			event: func(c *bot.Client) bot.Event { return discordtest.MemberLeave(c, guildID, oldUser, discord.Member{}) },
			want: func() []post {
				return []post{{channel: membersLog, embeds: []discord.Embed{discord.NewEmbed().
					WithTitle("Member left").
					WithColor(colorGrey).
					WithDescription(fmt.Sprintf("<@%d> %s (`%d`)", oldUser.ID, authorEscaped, oldUser.ID)).
					WithThumbnail(oldUser.EffectiveAvatarURL())}}}
			},
		},
		{
			name:  "leave, member log off",
			cfg:   func(c *Config) { c.Channels.Members = 0 },
			event: func(c *bot.Client) bot.Event { return discordtest.MemberLeave(c, guildID, oldUser, discord.Member{}) },
			want:  func() []post { return nil },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			if tt.cfg != nil {
				tt.cfg(&cfg)
			}
			h := newHarness(t, cfg)
			h.svc.OnEvent(tt.event(h.client))
			checkPosts(t, h, tt.want())
			if n := h.logs.errors(); n != 0 {
				t.Errorf("%d error logs", n)
			}
		})
	}
}

func TestJoinNewAccount(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	u := discord.User{ID: snowflake.New(clock().Add(-time.Hour)), Username: "fresh"}
	created := u.ID.Time()

	h.svc.OnEvent(discordtest.MemberJoin(h.client, guildID, discord.Member{User: u}))

	checkPosts(t, h, []post{{channel: membersLog, embeds: []discord.Embed{discord.NewEmbed().
		WithTitle("Member joined").
		WithColor(colorOrange).
		WithDescription(fmt.Sprintf("<@%d> fresh (`%d`)", u.ID, u.ID)).
		WithThumbnail(u.EffectiveAvatarURL()).
		AddField("Account created", fmt.Sprintf("<t:%d:f> (<t:%d:R>)", created.Unix(), created.Unix()), false).
		AddField("New account", "Under 7 days old", false)}}})
}

func TestMemberUpdate(t *testing.T) {
	t.Parallel()
	user := discord.User{ID: authorID, Username: authorName}
	avatar := "a_0123456789abcdef"
	who := fmt.Sprintf("<@%d> %s (`%d`)", authorID, authorEscaped, authorID)
	nickEmbed := discord.NewEmbed().WithTitle("Nickname changed").WithColor(colorBlue).WithDescription(who).
		AddField("Before", "*(none)*", true).AddField("After", `new\_nick`, true)
	rolesEmbed := discord.NewEmbed().WithTitle("Roles changed").WithColor(colorBlue).WithDescription(who).
		AddField("Added", fmt.Sprintf("<@&%d>", roleC), false).AddField("Removed", fmt.Sprintf("<@&%d>", roleA), false)
	withAvatar := discord.Member{User: user, Avatar: &avatar, GuildID: guildID}
	avatarEmbed := discord.NewEmbed().WithTitle("Server avatar changed").WithColor(colorBlue).WithDescription(who).
		WithThumbnail(*withAvatar.AvatarURL())
	tests := []struct {
		name     string
		cfg      func(c *Config)
		old, cur discord.Member
		want     []discord.Embed
	}{
		{
			name: "not cached",
			old:  discord.Member{},
			cur:  discord.Member{User: user, Nick: strPtr("new_nick")},
		},
		{
			name: "nothing logged changed",
			old:  discord.Member{User: user, Nick: strPtr(""), RoleIDs: []snowflake.ID{roleA}},
			cur:  discord.Member{User: user, RoleIDs: []snowflake.ID{roleA}, Pending: true},
		},
		{
			name: "nickname",
			old:  discord.Member{User: user},
			cur:  discord.Member{User: user, Nick: strPtr("new_nick")},
			want: []discord.Embed{nickEmbed},
		},
		{
			name: "roles",
			old:  discord.Member{User: user, RoleIDs: []snowflake.ID{roleA, roleB}},
			cur:  discord.Member{User: user, RoleIDs: []snowflake.ID{roleB, roleC}},
			want: []discord.Embed{rolesEmbed},
		},
		{
			name: "avatar set",
			old:  discord.Member{User: user},
			cur:  discord.Member{User: user, Avatar: &avatar},
			want: []discord.Embed{avatarEmbed},
		},
		{
			name: "avatar removed",
			old:  discord.Member{User: user, Avatar: &avatar},
			cur:  discord.Member{User: user},
			want: []discord.Embed{discord.NewEmbed().WithTitle("Server avatar changed").WithColor(colorBlue).
				WithDescription(who).AddField("After", "*(removed)*", false)},
		},
		{
			name: "all at once, one post",
			old:  discord.Member{User: user, RoleIDs: []snowflake.ID{roleA}},
			cur:  discord.Member{User: user, Nick: strPtr("new_nick"), RoleIDs: []snowflake.ID{roleC}, Avatar: &avatar},
			want: []discord.Embed{nickEmbed, rolesEmbed, avatarEmbed},
		},
		{
			name: "member update log off",
			cfg:  func(c *Config) { c.Channels.MemberUpdates = 0 },
			old:  discord.Member{User: user},
			cur:  discord.Member{User: user, Nick: strPtr("new_nick")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			if tt.cfg != nil {
				tt.cfg(&cfg)
			}
			h := newHarness(t, cfg)
			h.svc.OnEvent(discordtest.MemberUpdate(h.client, guildID, tt.old, tt.cur))
			var want []post
			if tt.want != nil {
				want = []post{{channel: updatesLog, embeds: tt.want}}
			}
			checkPosts(t, h, want)
		})
	}
}

func TestMemberPostFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.rest.Fail(discordtest.MethodCreateMessage, errPost)
	h.svc.OnEvent(discordtest.MemberJoin(h.client, guildID, discord.Member{User: discord.User{ID: authorID}}))
	if n := h.logs.errors(); n != 1 {
		t.Errorf("%d error logs, want the post failure once", n)
	}
}

func TestAudit(t *testing.T) {
	t.Parallel()
	target := authorID
	entryAt := sentAt(100)
	until := entryAt.Add(time.Hour)
	timeoutTo := func(v string) []discord.AuditLogChange {
		return []discord.AuditLogChange{{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: json.RawMessage(v)}}
	}
	untilJSON, err := json.Marshal(until)
	if err != nil {
		t.Fatal(err)
	}
	pastJSON, err := json.Marshal(entryAt.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	member := fmt.Sprintf("<@%d> %s (`%d`)", target, authorEscaped, target)
	bare := fmt.Sprintf("<@%d> (`%d`)", target, target)
	embed := func(title string, color int, who, reason string) discord.Embed {
		return discord.NewEmbed().WithTitle(title).WithColor(color).
			AddField("Member", who, false).
			AddField("Moderator", fmt.Sprintf("<@%d>", moderatorID), true).
			AddField("Reason", reason, false)
	}
	tests := []struct {
		name      string
		cfg       func(c *Config)
		cached    bool // target in the member cache
		left      bool // target left just before the entry
		action    discord.AuditLogEvent
		changes   []discord.AuditLogChange
		reason    *string
		noTarget  bool
		moderator snowflake.ID
		want      []discord.Embed
		wantErrs  int // error-level log records
	}{
		{
			name: "ban, member cached", cached: true, action: discord.AuditLogEventMemberBanAdd, reason: strPtr("spam"),
			want: []discord.Embed{embed("Member banned", colorRed, member, "spam")},
		},
		{
			// The ban emptied the member cache; the name comes from the leave before it.
			name: "ban, member left", left: true, action: discord.AuditLogEventMemberBanAdd, reason: strPtr("spam"),
			want: []discord.Embed{embed("Member banned", colorRed, member, "spam")},
		},
		{
			name: "ban, member neither cached nor left", action: discord.AuditLogEventMemberBanAdd, reason: strPtr("spam"),
			want: []discord.Embed{embed("Member banned", colorRed, bare, "spam")},
		},
		{
			name: "unban", action: discord.AuditLogEventMemberBanRemove,
			want: []discord.Embed{embed("Member unbanned", colorGreen, bare, "*(no reason)*")},
		},
		{
			name: "kick", cached: true, action: discord.AuditLogEventMemberKick, reason: strPtr("rude"),
			want: []discord.Embed{embed("Member kicked", colorOrange, member, "rude")},
		},
		{
			name: "kick, member left", left: true, action: discord.AuditLogEventMemberKick, reason: strPtr("rude"),
			want: []discord.Embed{embed("Member kicked", colorOrange, member, "rude")},
		},
		{
			name: "timeout", cached: true, action: discord.AuditLogEventMemberUpdate, changes: timeoutTo(string(untilJSON)),
			want: []discord.Embed{embed("Member timed out", colorOrange, member, "*(no reason)*").
				AddField("Until", fmt.Sprintf("<t:%d:f> (<t:%d:R>)", until.Unix(), until.Unix()), true)},
		},
		{
			name: "timeout cleared", cached: true, action: discord.AuditLogEventMemberUpdate, changes: timeoutTo("null"),
			want: []discord.Embed{embed("Timeout removed", colorGreen, member, "*(no reason)*")},
		},
		{
			name: "timeout set in the past", cached: true, action: discord.AuditLogEventMemberUpdate, changes: timeoutTo(string(pastJSON)),
			want: []discord.Embed{embed("Timeout removed", colorGreen, member, "*(no reason)*")},
		},
		{
			name: "member update without a timeout change", action: discord.AuditLogEventMemberUpdate,
			changes: []discord.AuditLogChange{{Key: discord.AuditLogChangeKeyNick, NewValue: json.RawMessage(`"x"`)}},
		},
		{name: "other entry", action: discord.AuditLogEventChannelCreate},
		{name: "no target", action: discord.AuditLogEventMemberBanAdd, noTarget: true},
		// The acting module (anti-spam, the mod commands) opens and posts its own case: the bot's own
		// entries are skipped, so no action shows twice (ADR 0003 "one case per action").
		{name: "ban by the bot", action: discord.AuditLogEventMemberBanAdd, moderator: discordtest.SelfID},
		{name: "unban by the bot", action: discord.AuditLogEventMemberBanRemove, moderator: discordtest.SelfID},
		{name: "kick by the bot", action: discord.AuditLogEventMemberKick, moderator: discordtest.SelfID},
		{
			name: "timeout by the bot", action: discord.AuditLogEventMemberUpdate, changes: timeoutTo(string(untilJSON)),
			moderator: discordtest.SelfID,
		},
		{name: "timeout removed by the bot", action: discord.AuditLogEventMemberUpdate, changes: timeoutTo("null"), moderator: discordtest.SelfID},
		{name: "mod log off", cfg: func(c *Config) { c.Channels.Mod = 0 }, action: discord.AuditLogEventMemberBanAdd},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			if tt.cfg != nil {
				tt.cfg(&cfg)
			}
			if tt.left {
				cfg.Channels.Members = 0 // the leave's own post is TestJoinAndLeave's
			}
			h := newHarness(t, cfg)
			if tt.cached {
				h.client.Caches.AddMember(discord.Member{User: discord.User{ID: target, Username: authorName}, GuildID: guildID})
			}
			// Discord has the user, so a fetch would find the name: the bare posts show none happened.
			h.rest.SetUser(discord.User{ID: target, Username: authorName})
			if tt.left {
				h.svc.OnEvent(discordtest.MemberLeave(h.client, guildID, discord.User{ID: target, Username: authorName}, discord.Member{}))
			}
			entry := discord.AuditLogEntry{
				ID: snowflake.New(entryAt), ActionType: tt.action, UserID: moderatorID, Reason: tt.reason, Changes: tt.changes,
			}
			if tt.moderator != 0 {
				entry.UserID = tt.moderator
			}
			if !tt.noTarget {
				entry.TargetID = &target
			}

			h.svc.m.parkWait = 0 // a parked entry posts on the next settle
			h.svc.OnEvent(discordtest.AuditLogEntry(h.client, guildID, entry))
			h.svc.m.settle(t.Context())
			h.svc.posts.Flush(t.Context())

			var want []post
			if tt.want != nil {
				want = []post{{channel: modLog, embeds: tt.want}}
			}
			checkPosts(t, h, want)
			for _, c := range h.rest.Calls() {
				if c.Method != discordtest.MethodCreateMessage {
					t.Errorf("REST call %+v, want only log posts", c)
				}
			}
			if n := h.logs.errors(); n != tt.wantErrs {
				t.Errorf("error logs = %d, want %d", n, tt.wantErrs)
			}
		})
	}
}

// TestAuditBeforeReady: until READY the bot's ID is 0, which must not match an entry without
// a user and drop its post.
func TestAuditBeforeReady(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	log := slog.New(slog.DiscardHandler)
	posts := logpost.New(r, clock, log)
	m := New(Deps{
		Settings: core.Fixed(baseConfig().Channels.in(Settings{CacheTTL: time.Hour})), Shared: baseConfig().Channels.shared(),
		DB: testdb.Pool(t), Posts: posts, Caches: c.Caches, Self: noSelf{}, Native: nativeCases(false), Now: clock, Log: log,
	})
	target := authorID
	entry := discord.AuditLogEntry{ID: snowflake.New(sentAt(100)), ActionType: discord.AuditLogEventMemberKick, TargetID: &target}
	if err := m.onAudit(t.Context(), discordtest.AuditLogEntry(c, guildID, entry)); err != nil {
		t.Fatal(err)
	}
	m.parkWait = 0
	m.settle(t.Context())
	posts.Flush(t.Context())
	if got := r.Created(); len(got) != 1 || got[0].ChannelID != modLog {
		t.Errorf("posts = %+v, want the kick in the mod log", got)
	}
}

// noSelf is the bot's identity before READY.
type noSelf struct{}

func (noSelf) ID() snowflake.ID { return 0 }

func TestOtherGuildIgnored(t *testing.T) {
	t.Parallel()
	edited := sentAt(30)
	target := authorID
	user := discord.User{ID: authorID, Username: authorName}
	inOtherGuild := func(n int, content string) discord.Message {
		g := otherGuildID
		m := message(n, chanA, content)
		m.GuildID = &g
		m.EditedTimestamp = &edited
		return m
	}
	tests := []struct {
		name  string
		event func(c *bot.Client) bot.Event
	}{
		{"create", func(c *bot.Client) bot.Event { return discordtest.GuildMessage(c, inOtherGuild(1, "x")) }},
		{"edit", func(c *bot.Client) bot.Event {
			return discordtest.GuildMessageUpdate(c, inOtherGuild(1, "y"), discord.Message{})
		}},
		{"delete", func(c *bot.Client) bot.Event {
			return discordtest.GuildMessageDelete(c, otherGuildID, chanA, messageID(1))
		}},
		{"bulk delete", func(c *bot.Client) bot.Event { return discordtest.BulkDelete(c, otherGuildID, chanA, messageID(1)) }},
		{"join", func(c *bot.Client) bot.Event {
			return discordtest.MemberJoin(c, otherGuildID, discord.Member{User: user})
		}},
		{"leave", func(c *bot.Client) bot.Event { return discordtest.MemberLeave(c, otherGuildID, user, discord.Member{}) }},
		{"member update", func(c *bot.Client) bot.Event {
			return discordtest.MemberUpdate(c, otherGuildID, discord.Member{User: user}, discord.Member{User: user, Nick: strPtr("n")})
		}},
		{"audit", func(c *bot.Client) bot.Event {
			return discordtest.AuditLogEntry(c, otherGuildID, discord.AuditLogEntry{
				ID: messageID(9), ActionType: discord.AuditLogEventMemberBanAdd, TargetID: &target, UserID: moderatorID,
			})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			h.svc.OnEvent(tt.event(h.client))
			if calls := h.rest.Methods(); len(calls) != 0 {
				t.Errorf("REST calls = %v, want none", calls)
			}
			if rows := h.cached(t); len(rows) != 0 {
				t.Errorf("cached %+v, want nothing", rows)
			}
			if rows := memberEvents(t, h.db); len(rows) != 0 {
				t.Errorf("member events %+v, want none", rows)
			}
		})
	}
}

func TestPurge(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig()) // TTL one hour
	now := clock()
	ages := []time.Duration{3 * time.Hour, 10 * time.Minute, 2 * time.Hour, time.Minute}
	for i, age := range ages {
		m := message(i+1, chanA, "x")
		m.ID, m.CreatedAt = snowflake.New(now.Add(-age)), now.Add(-age) // the purge reads the age from the ID
		h.create(m)
	}
	logs := make(chan slog.Record, 10)
	h.logs.mu.Lock()
	h.logs.notify = logs
	h.logs.mu.Unlock()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.svc.RunPurge(ctx, time.Hour)
	}()
	r := waitLog(t, logs)
	cancel()
	<-done

	if r.Message != "purged message cache" || r.Level != slog.LevelInfo {
		t.Errorf("log = %s %q, want info purged message cache", r.Level, r.Message)
	}
	var rows int64
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "rows" {
			rows = a.Value.Int64()
		}
		return true
	})
	if rows != 2 {
		t.Errorf("logged rows = %d, want 2", rows)
	}
	got := h.cached(t)
	if len(got) != 2 || got[0].MessageID != int64(snowflake.New(now.Add(-ages[1]))) ||
		got[1].MessageID != int64(snowflake.New(now.Add(-ages[3]))) {
		t.Errorf("cache after purge = %+v, want messages 2 and 4", got)
	}
}

func TestPurgeFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.breakCache(t)
	logs := make(chan slog.Record, 10)
	h.logs.mu.Lock()
	h.logs.notify = logs
	h.logs.mu.Unlock()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.svc.RunPurge(ctx, time.Hour)
	}()
	r := waitLog(t, logs)
	cancel()
	<-done
	if r.Level != slog.LevelError {
		t.Errorf("log = %s %q, want an error", r.Level, r.Message)
	}
}

func TestPurgeAtShutdown(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	m := message(1, chanA, "x")
	m.ID, m.CreatedAt = snowflake.New(clock().Add(-3*time.Hour)), clock().Add(-3*time.Hour)
	h.create(m)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.svc.RunPurge(ctx, time.Hour) // returns at once

	if n := h.logs.errors(); n != 0 {
		t.Errorf("%d error logs during shutdown, want none", n)
	}
	if got := h.cached(t); len(got) != 1 {
		t.Errorf("cache = %+v, want the row untouched", got)
	}
}

// waitLog returns the next log record, failing the test if none comes within 30 seconds.
func waitLog(tb testing.TB, logs <-chan slog.Record) slog.Record {
	tb.Helper()
	ctx, cancel := context.WithTimeout(tb.Context(), 30*time.Second)
	defer cancel()
	select {
	case r := <-logs:
		return r
	case <-ctx.Done():
		tb.Fatal("no log record within 30 s")
		return slog.Record{}
	}
}
