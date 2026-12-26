package antispam

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

const (
	dmBanText = "You wrote in a channel that only spam bots use, so you were banned. If you didn't write there, someone " +
		"else may be using your account: change your password, turn on two-factor authentication and remove apps you don't know " +
		"under Authorized Apps."
	dmSoftbanText = "so you were removed from the server. You can join again. If you didn't write there,"
)

const (
	botRole  = snowflake.ID(1215000000000000035) // the bot's, with Ban Members
	highRole = snowflake.ID(1215000000000000036) // above it
)

// letBotBan caches the bot with Ban Members, below highRole.
func letBotBan(c *bot.Client) {
	c.Caches.AddRole(discord.Role{ID: guildID, GuildID: guildID}) // @everyone
	c.Caches.AddRole(discord.Role{ID: botRole, GuildID: guildID, Position: 5, Permissions: discord.PermissionBanMembers})
	c.Caches.AddRole(discord.Role{ID: highRole, GuildID: guildID, Position: 6})
	c.Caches.AddMember(discord.Member{GuildID: guildID, User: discord.User{ID: discordtest.SelfID}, RoleIDs: []snowflake.ID{botRole}})
}

// caseDMs are the DM states of the cases, "" for none.
func (h *harness) caseDMs(tb testing.TB) []string {
	tb.Helper()
	rows, err := h.db.Query(tb.Context(), `SELECT coalesce(dm, '') FROM cases ORDER BY id`)
	if err != nil {
		tb.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			tb.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		tb.Fatal(err)
	}
	return out
}

// TestHoneypotDM: who is told, what, and that it goes before the ban, which follows whatever became
// of the DM. The case has the result.
func TestHoneypotDM(t *testing.T) {
	t.Parallel()
	const (
		open, send, ban = discordtest.MethodCreateDMChannel, discordtest.MethodCreateMessage, discordtest.MethodAddBan
		getBan, unban   = discordtest.MethodGetBan, discordtest.MethodDeleteBan
	)
	above := message(1, honeypotCh, spamText)
	above.Member = &discord.Member{RoleIDs: []snowflake.ID{highRole}}
	softban := func(c *Config) { c.HoneypotAction = ActionSoftban }
	tests := []struct {
		name    string
		cfg     func(*Config)
		prepare func(h *harness)
		msg     discord.Message
		calls   []string // up to the ban
		title   string
		text    string   // in the DM
		dms     []string // of the cases
	}{
		{name: "ban", calls: []string{open, send, ban}, title: "Ban · Server\\_1", text: dmBanText, dms: []string{"sent"}},
		{name: "softban", cfg: softban, calls: []string{getBan, open, send, ban, unban}, title: "Softban · Server\\_1", text: dmSoftbanText, dms: []string{"sent"}},
		{name: "off", cfg: func(c *Config) { c.HoneypotDM = false }, calls: []string{ban}, dms: []string{""}},
		{name: "shadow", cfg: func(c *Config) { c.Shadow = true }},
		{name: "banned already", cfg: softban, prepare: func(h *harness) { h.rest.SetBan(userID, "by hand") }, calls: []string{getBan}},
		{name: "DM fails", prepare: func(h *harness) { h.rest.Fail(open, errors.New("503")) }, calls: []string{open, ban}, dms: []string{"failed"}},
		{name: "ban refused", prepare: func(h *harness) { h.rest.Fail(ban, discordtest.RESTError(403, 0)) }, calls: []string{open, send, ban}, title: "Ban · Server\\_1", text: dmBanText},
		// The ban is tried all the same: here Discord lets it through, so there is a case to look at.
		{name: "member above the bot", msg: above, calls: []string{ban}, dms: []string{"skipped"}},
		{
			name: "bot without Ban Members", calls: []string{ban}, dms: []string{"skipped"},
			prepare: func(h *harness) { h.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: guildID, Position: 5}) },
		},
		{
			name: "bot not cached", calls: []string{ban}, dms: []string{"skipped"},
			prepare: func(h *harness) { h.client.Caches.RemoveMember(guildID, discordtest.SelfID) },
		},
		{name: "member above the bot, ban refused", msg: above, prepare: func(h *harness) { h.rest.Fail(ban, discordtest.RESTError(403, 0)) }, calls: []string{ban}},
		{
			name: "app's owner not in the server",
			msg:  appMessage(1, honeypotCh, spamText, userID, userInstalled()), calls: []string{discordtest.MethodGetMember, ban}, dms: []string{""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			cfg.HoneypotDM = true
			if tt.cfg != nil {
				tt.cfg(&cfg)
			}
			h := newHarness(t, cfg)
			h.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guildID, OwnerID: ownerID, Name: "Server_1"}})
			letBotBan(h.client)
			if tt.prepare != nil {
				tt.prepare(h)
			}
			msg := tt.msg
			if msg.ID == 0 {
				msg = message(1, honeypotCh, spamText)
			}
			h.send(msg)

			got := slices.DeleteFunc(h.rest.Calls(), func(c discordtest.Call) bool {
				return c.ChannelID == alertCh || c.Method == discordtest.MethodDeleteMessage
			})
			var methods []string
			for i := range got {
				methods = append(methods, got[i].Method)
				if got[i].Method != send {
					continue
				}
				e := got[i].Message.Embeds
				if got[i].ChannelID != userID || len(e) != 1 || e[0].Title != tt.title || !strings.Contains(e[0].Description, tt.text) {
					t.Errorf("DM to %d: %+v, want %q, %q", got[i].ChannelID, e, tt.title, tt.text)
				}
			}
			if !slices.Equal(methods, tt.calls) {
				t.Errorf("calls %v, want %v", methods, tt.calls)
			}
			if dms := h.caseDMs(t); !slices.Equal(dms, tt.dms) {
				t.Errorf("DMs of the cases %q, want %q", dms, tt.dms)
			}
		})
	}
}

// TestHoneypotDMRaid: once the DMs' limit is reached, members are banned without one.
func TestHoneypotDMRaid(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.HoneypotDM = true
	h := newHarness(t, cfg)
	letBotBan(h.client)
	h.svc.m.cases = cases.NewService(h.svc.m.db, h.svc.m.shared, h.svc.posts[0], h.rest, clock, h.svc.m.log) // its limit stands still
	const members = 13
	for i := range members {
		h.send(messageFrom(i+1, userID+snowflake.ID(i), honeypotCh, spamText))
	}
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != members {
		t.Errorf("%d bans, want %d", n, members)
	}
	want := append(slices.Repeat([]string{"sent"}, 10), slices.Repeat([]string{"skipped"}, members-10)...)
	if got := h.caseDMs(t); !slices.Equal(got, want) {
		t.Errorf("DMs %q, want %q", got, want)
	}
}

// hungDMs is a DM service whose requests hang until their time is up.
type hungDMs struct{ nopCases }

func (hungDMs) SendDM(ctx context.Context, _ snowflake.ID, _ cases.DMClass, _ discord.Embed) cases.DM {
	<-ctx.Done()
	return cases.DMFailed
}

// TestHoneypotDMHangs: a DM that hangs holds up the ban for 2 s, no more.
func TestHoneypotDMHangs(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var banned time.Time
		r := &fakeREST{ban: func(context.Context) error {
			banned = time.Now()
			return nil
		}}
		m, _, client := fakeModuleClient(r, nil, time.Now)
		letBotBan(client)
		m.cases, m.locales = hungDMs{}, i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}
		cfg := Settings{HoneypotDM: true, HoneypotAction: ActionBan}
		who := sender{User: discord.User{ID: userID}}
		start := time.Now()
		out, err := m.honeypotAct(t.Context(), cfg, guildID, who, messageID(1), ActionBan, honeypotReason)
		if err != nil || out.caseID == 0 {
			t.Errorf("outcome %+v, %v; want a case", out, err)
		}
		if d := banned.Sub(start); d != 2*time.Second {
			t.Errorf("banned after %s, want 2s", d)
		}
	})
}
