package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestTagPrefix: the prefixes saved commands use, whatever else Tags' settings hold.
func TestTagPrefix(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, tags string // the stored document, "" none
		want       string
		reads      bool
	}{
		{"nothing stored", "", tags.DefaultSettings().Prefix, true},
		{"never saved", `{"reply_ping": false}`, tags.DefaultSettings().Prefix, true},
		{"emptied", `{"prefix": ""}`, "", true},
		{"set", `{"prefix": "? !!"}`, "? !!", true},
		{"no string", `{"prefix": 5}`, "", false},
		{"null", `{"prefix": null}`, "", false},
		{"another setting invalid", `{"prefix": "?", "cooldown": "never"}`, "?", true},
		{"never saved, another setting invalid", `{"cooldown": "never"}`, tags.DefaultSettings().Prefix, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			put(t, pool, testGuild, map[string]string{"tags": tt.tags})
			set, _ := load(t, pool, map[string]string{})
			if got, reads := set.tagPrefix()(); got != tt.want || reads != tt.reads {
				t.Errorf("prefix %q, reads %v; want %q, %v", got, reads, tt.want, tt.reads)
			}
		})
	}
	if got, reads := (botSettings{}).tagPrefix()(); got != tags.DefaultSettings().Prefix || !reads {
		t.Errorf("without the group: %q, %v", got, reads)
	}
}

// TestSavedCommandNames: the names a tag leaves to saved commands, item by item: what is wrong with one,
// or with another setting, frees no other. Live, with Moderation down too.
func TestSavedCommandNames(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, mod string
		want      []string
	}{
		{"nothing stored", "", nil},
		{"never saved", `{"native_cases": false}`, nil},
		{"valid", `{"saved_commands": [{"name": "calm", "command": "timeout", "duration": "1h", "reason": "", "roles": []}, {"name": "Quiet", "command": "timeout", "duration": "10m", "reason": "", "roles": []}]}`, []string{"calm", "Quiet"}},
		{
			"items that don't read", `{"saved_commands": [{"name": "calm", "command": "timeout", "duration": "long"}, {"name": 5, "duration": "1h"}, "x", {}, null, {"name": "Quiet"}]}`,
			[]string{"calm", "Quiet"},
		},
		{"another setting invalid", `{"native_cases": "maybe", "saved_commands": [{"name": "calm", "command": "timeout", "duration": "1h"}]}`, []string{"calm"}},
		{"no list", `{"saved_commands": {"name": "calm"}}`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			put(t, pool, testGuild, map[string]string{"mod": tt.mod})
			set, _ := load(t, pool, map[string]string{})
			if got := set.savedCommandNames()(); !slices.Equal(got, tt.want) {
				t.Errorf("names %q, want %q", got, tt.want)
			}
		})
	}
	pool := testdb.Pool(t)
	set, _ := load(t, pool, map[string]string{})
	names := set.savedCommandNames()
	i := slices.IndexFunc(set.groups, func(g *settings.Group) bool { return g.Name() == "mod" })
	if _, err := set.groups[i].Set(t.Context(), settings.Actor{Via: settings.ViaDashboard, UserID: 1}, settings.Patch{
		BaseVersion: set.groups[i].Snapshot().Version, Values: map[string]json.RawMessage{"saved_commands": json.RawMessage(`[{"name": "calm", "command": "timeout", "duration": "1h", "reason": "", "roles": []}]`)},
	}); err != nil {
		t.Fatal(err)
	}
	if got := names(); !slices.Equal(got, []string{"calm"}) {
		t.Errorf("names %q after a save, want calm", got)
	}
}

// TestSavedCommandsThroughHost: on the host main builds, a tag, an alias and a two-word tag of a saved
// command's name never answer a typed call, whatever Moderation's mode; with it On, who holds a
// picked role times the member out, with Tags Off too.
func TestSavedCommandsThroughHost(t *testing.T) {
	t.Parallel()
	const (
		role   = snowflake.ID(1215000000000000071)
		target = snowflake.ID(1215000000000000072)
		saved  = `{"name": "calm", "command": "timeout", "duration": "1h", "reason": "", "roles": ["1215000000000000071"]}, {"name": "Chill", "command": "timeout", "duration": "1h", "reason": "", "roles": []},` +
			` {"name": "rule-10", "command": "timeout", "duration": "1h", "reason": "", "roles": []}`
		valid   = `{"saved_commands": [` + saved + `]}`
		invalid = `{"saved_commands": [` + saved + `, {"name": "bad", "command": "timeout", "duration": "long"}]}`
	)
	type said struct {
		content string
		helper  bool
		want    string // the channel's answer: "timeout", or the tag's text
	}
	names := []said{ // by a member without the role
		{"!calm <@1215000000000000072>", false, ""},
		{"!CALM", false, ""},
		{"!chill", false, ""},
		{"!other", false, "Other"},
		{"!rule 10", false, "Rules"},
		{"!rule-10", false, ""},
		{"!calm sub", false, ""},
	}
	for _, tt := range []struct {
		name string
		mod  string
		mode core.Mode
		tags core.Mode
		says []said
	}{
		{"Moderation On", valid, core.ModeOn, core.ModeOn, append(names, said{"!calm <@1215000000000000072>", true, "timeout"})},
		{"Moderation Off", valid, core.ModeOff, core.ModeOn, append(names, said{"!calm <@1215000000000000072>", true, ""})},
		{"Moderation down", invalid, core.ModeOn, core.ModeOn, append(names, said{"!calm <@1215000000000000072>", true, ""})},
		{"Tags Off", valid, core.ModeOn, core.ModeOff, []said{{"!calm <@1215000000000000072>", false, ""}, {"!calm <@1215000000000000072>", true, "timeout"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			put(t, pool, discordtest.GuildID, map[string]string{"mod": tt.mod, "tags": `{"cooldown": "0s"}`})
			s := startModesHost(t, map[string]core.Mode{"mod": tt.mode, "tags": tt.tags}, registeredSettings(t, pool, core.ModeOn), func(c *bot.Client) {
				c.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID})
				c.Caches.AddRole(discord.Role{ID: role, GuildID: discordtest.GuildID, Position: 1})
				c.Caches.AddRole(discord.Role{ID: role + 100, GuildID: discordtest.GuildID, Position: 5, Permissions: discord.PermissionModerateMembers})
				c.Caches.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID, Bot: true}, GuildID: discordtest.GuildID, RoleIDs: []snowflake.ID{role + 100}})
			})
			s.rest.SetMember(discord.Member{User: discord.User{ID: target}})
			if tt.tags == core.ModeOn {
				addTag(t, s, "calm", "Calm")
				addTag(t, s, "other", "Other")
				addTag(t, s, "rule", "Rules")
				addTag(t, s, "rule-10", "Ten")
				addTag(t, s, "calm-sub", "Sub")
				addAlias(t, s, "other", "chill")
			}
			var want []string
			for i, m := range tt.says {
				member := &discord.Member{}
				if m.helper {
					member.RoleIDs = []snowflake.ID{role}
				}
				s.h.OnEvent(discordtest.GuildMessage(s.client, discord.Message{
					ID: snowflake.New(time.Date(2026, 12, 1, 12, 0, i, 0, time.UTC)), ChannelID: shadowChat, Content: m.content,
					Author: discord.User{ID: shadowMember, Username: "someone"}, Member: member,
				}))
				if m.want != "" {
					want = append(want, m.want)
				}
			}
			stopHost(t, s.h, s.posts)
			var got []string
			for _, c := range s.writes() {
				switch {
				case c.Method == discordtest.MethodUpdateMember && c.UserID == target:
					got = append(got, "timeout")
				case c.Method == discordtest.MethodCreateMessage && c.ChannelID == shadowChat && len(c.Message.AllowedMentions.Users) == 0:
					got = append(got, c.Message.Content)
				}
			}
			slices.Sort(got) // two queues
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("answered %q, want %q", got, want)
			}
		})
	}
}

// addAlias gives the tag called name an alias, through the built module's cores.
func addAlias(t *testing.T, s *shadowHost, name, alias string) {
	t.Helper()
	var id int64
	if err := s.pool.QueryRow(t.Context(), `SELECT tag_id FROM tag_names WHERE name = $1`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, m := range s.h.Modules() {
		tm, ok := m.(*tags.Module)
		if !ok {
			continue
		}
		p, refusal, err := tm.PrepareAlias(t.Context(), tags.Actor{ID: shadowMember, Via: tags.ViaDashboard}, id, alias)
		if err != nil || refusal.ID != "" {
			t.Fatalf("prepare: %v %v", refusal, err)
		}
		if _, refusal, err := p.Run(t.Context()); err != nil || refusal.ID != "" {
			t.Fatalf("alias: %v %v", refusal, err)
		}
		tm.Reload(t.Context())
	}
}

// TestSettingCaps: every capability a setting takes besides its group's is one the access service
// knows, so a refusal names it (settings.Opts.Caps).
func TestSettingCaps(t *testing.T) {
	t.Parallel()
	declared := map[core.CapID]bool{}
	for _, m := range staticModules() {
		for _, c := range m.st.Capabilities {
			declared[c.ID] = true
		}
	}
	taken := 0
	for _, g := range registeredSettings(t, testdb.Pool(t), core.ModeOn).groups {
		for _, f := range g.Fields() {
			if len(f.Caps) == 0 {
				continue
			}
			taken++
			for _, c := range f.Caps {
				if !declared[c] {
					t.Errorf("%s.%s takes %s, which no module declares", g.Name(), f.Key, c)
				}
			}
		}
	}
	if taken == 0 {
		t.Error("no setting takes one")
	}
}
