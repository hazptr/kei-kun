package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestLogChannelsLive: the log channels are read as set now, with Logging Off, and with a setting
// beside them that doesn't read.
func TestLogChannelsLive(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	put(t, pool, testGuild, map[string]string{"modlog": `{"log_messages": "11"}`, "shared": `{"log_mod": "14"}`})
	set, _ := load(t, pool)
	logs := set.logChannels()
	if got := logs(); !slices.Equal(got, []snowflake.ID{14, 11}) {
		t.Errorf("log channels %v, want 14 and 11", got)
	}
	i := slices.IndexFunc(set.groups, func(g *settings.Group) bool { return g.Name() == "modlog" })
	if _, err := set.groups[i].Set(t.Context(), settings.Actor{Via: settings.ViaDashboard, UserID: 1}, settings.Patch{
		BaseVersion: 1, Values: map[string]json.RawMessage{"log_messages": json.RawMessage(`null`), "log_member_updates": json.RawMessage(`"13"`)},
	}); err != nil {
		t.Fatal(err)
	}
	if got := logs(); !slices.Equal(got, []snowflake.ID{14, 13}) {
		t.Errorf("log channels %v after a change, want 14 and 13", got)
	}
	setStored(t, pool, "modlog", `{"log_members": "12", "message_cache_ttl": "never"}`)
	set, _ = load(t, pool)
	if set.modlog.src != nil {
		t.Fatal("modlog valid")
	}
	if got := set.logChannels()(); !slices.Equal(got, []snowflake.ID{14, 12}) {
		t.Errorf("log channels %v with Logging down, want 14 and 12", got)
	}
	setStored(t, pool, "reports", `{"channel": "15"}`) // while Off
	set, _ = load(t, pool)
	if got := set.logChannels()(); !slices.Equal(got, []snowflake.ID{14, 12, 15}) {
		t.Errorf("log channels %v with a reports channel, want 14, 12 and 15", got)
	}
}

// TestLogChannelsThroughHost: on the host main builds, with Logging Off, its channels are kept clear
// of what other features do in a channel: no purge, no honeypot notice.
func TestLogChannelsThroughHost(t *testing.T) {
	t.Parallel()
	const honeypot = snowflake.ID(1215000000000000046)
	pool := testdb.Pool(t)
	put(t, pool, testGuild, map[string]string{
		"modlog":   fmt.Sprintf(`{"log_messages": "%d", "log_members": "%d"}`, shadowChat, honeypot),
		"antispam": fmt.Sprintf(`{"honeypot_channel": "%d"}`, honeypot),
	})
	set, _ := load(t, pool)
	s := startModesHost(t, map[string]core.Mode{"mod": core.ModeOn, "antispam": core.ModeOn}, set, func(c *bot.Client) {
		joinGuild(c.Caches, discordtest.GuildID, requiredPermissions())
		c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: shadowMember}})
		c.Caches.AddMember(discord.Member{User: discord.User{ID: shadowMember}, GuildID: discordtest.GuildID})
		for _, id := range []snowflake.ID{honeypot, shadowChat} {
			var ch discord.UnmarshalChannel
			if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":0,"guild_id":"%d","name":"log"}`, id, discordtest.GuildID), &ch); err != nil {
				t.Fatal(err)
			}
			text, ok := ch.Channel.(discord.GuildChannel)
			if !ok {
				t.Fatalf("%T", ch.Channel)
			}
			c.Caches.AddChannel(text)
		}
	})
	ev, got := discordtest.Slash(s.client, fmt.Sprintf(`{"type":2,"id":"%[1]d","application_id":"2","token":"t","guild_id":"%[2]d","channel_id":"%[3]d",
		"channel":{"id":"%[3]d","type":0,"guild_id":"%[2]d","name":"log","permissions":"8"},"member":{"user":{"id":"%[4]d","username":"x"},"roles":[],"permissions":"8"},
		"data":{"type":1,"id":"4","name":"purge","options":[{"type":4,"name":"count","value":1}]}}`,
		snowflake.New(time.Now()), discordtest.GuildID, shadowChat, shadowMember))
	s.h.OnEvent(ev)
	answered := func() bool {
		edits := s.rest.Edits()
		return len(edits) > 0 && edits[0].Content != nil && *edits[0].Content == "Log channel."
	}
	if !waitUpTo(30*time.Second, answered) {
		t.Errorf("/purge in a log channel: %+v %+v, want Log channel.", got.All(), s.rest.Edits())
	}
	refused := func() bool {
		for _, row := range s.h.Health(t.Context()) {
			if row.Module == "antispam" {
				return strings.Contains(healthtest.Text(&row.Health), "Honeypot is a log channel")
			}
		}
		return false
	}
	if !waitUpTo(30*time.Second, refused) {
		t.Error("the honeypot notice doesn't see its channel is a log channel")
	}
	stopHost(t, s.h, s.posts)
	for _, w := range s.writes() {
		// /purge's answer, and the commands at the start.
		if w.Method != discordtest.MethodUpdateInteractionResponse && w.Method != discordtest.MethodSetGuildCommands {
			t.Errorf("Discord write: %+v", w)
		}
	}
}
