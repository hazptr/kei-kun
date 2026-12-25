package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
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
			set, _ := load(t, pool)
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
			set, _ := load(t, pool)
			if got := set.savedCommandNames()(); !slices.Equal(got, tt.want) {
				t.Errorf("names %q, want %q", got, tt.want)
			}
		})
	}
	pool := testdb.Pool(t)
	set, _ := load(t, pool)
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
					ID: snowflake.New(time.Now().Add(time.Duration(i) * time.Millisecond)), ChannelID: shadowChat, Content: m.content,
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

// modAPI is the dashboard's settings section over what pool stores, and the group mod.
func modAPI(t *testing.T, pool *pgxpool.Pool) (*settingsapi.API, *settings.Group) {
	t.Helper()
	set := registeredSettings(t, pool, core.ModeOn)
	cat, err := accessCatalog(i18ntest.Catalog(t), discordtest.GuildID)
	if err != nil {
		t.Fatal(err)
	}
	acc := access.New(cat, core.Fixed(access.Settings{}), nil, slog.New(slog.DiscardHandler))
	api, err := settingsSection(discordtest.GuildID, set, i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(settings.DefaultShared())), discordtest.Caches(), acc, noPeople{}, nil,
		func(context.Context) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	return api, set.groups[slices.IndexFunc(set.groups, func(g *settings.Group) bool { return g.Name() == "mod" })]
}

// callMod sends a request about the group mod to api as a viewer with caps; a refusal is the error.
func callMod(t *testing.T, api *settingsapi.API, caps []core.CapID, method, path, revision, body string) ([]byte, *webapi.Error) {
	t.Helper()
	s, err := webapi.Collect(api)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(e webapi.Endpoint) bool { return e.Method == method && e.Path == path })
	caps = slices.Sorted(slices.Values(caps))
	r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), webapi.Viewer{UserID: 502, Name: "staff", Caps: caps}), method, "/x", strings.NewReader(body))
	r.SetPathValue("group", "mod")
	r.SetPathValue("revision", revision)
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		var refused *webapi.Error
		if !errors.As(err, &refused) {
			t.Fatal(err)
		}
		return nil, refused
	}
	return rec.Body.Bytes(), nil
}

// TestSavedCommandsCapabilities: a change of the saved commands takes all five capabilities, a reset and
// a restore too, whatever it changes: a warning to a kick, or a warning's reason. The refusal names the first one
// missing.
func TestSavedCommandsCapabilities(t *testing.T) {
	t.Parallel()
	const (
		stored = `{"name": "spam", "command": "warn", "duration": "0", "reason": "x", "roles": []}`
		kick   = `{"name": "spam", "command": "kick", "duration": "0", "reason": "x", "roles": []}`
		reason = `{"name": "spam", "command": "warn", "duration": "0", "reason": "y", "roles": []}`
	)
	all := []core.CapID{settingsapi.CapGroup("mod"), settingsapi.CapProtected, mod.CapWarn, mod.CapTimeout, mod.CapKick}
	pool := testdb.Pool(t)
	put(t, pool, discordtest.GuildID, map[string]string{"mod": `{"saved_commands": [` + stored + `]}`})
	api, group := modAPI(t, pool)
	version := group.Snapshot().Version
	changes := map[string]string{
		"warn to kick": fmt.Sprintf(`{"baseVersion": %d, "values": {"saved_commands": [%s]}}`, version, kick),
		"a reason":     fmt.Sprintf(`{"baseVersion": %d, "values": {"saved_commands": [%s]}}`, version, reason),
		"reset":        fmt.Sprintf(`{"baseVersion": %d, "reset": ["saved_commands"]}`, version),
		"restore":      fmt.Sprintf(`{"baseVersion": %d, "values": {"native_cases": false}, "reset": ["saved_commands"]}`, version),
	}
	for i, missing := range all {
		caps := slices.Concat(all[:i], all[i+1:], []core.CapID{settingsapi.CapView})
		for what, body := range changes {
			_, err := callMod(t, api, caps, http.MethodPatch, settingsapi.PathGroup, "", body)
			var data webapi.MissingCapability
			if err != nil {
				data, _ = err.Data.(webapi.MissingCapability)
			}
			if err == nil || err.Status != http.StatusForbidden || data.Capability != string(missing) {
				t.Errorf("%s without %s: %v", what, missing, err)
			}
		}
	}
	if got := group.Snapshot().Version; got != version {
		t.Fatalf("version %d, want %d still", got, version)
	}
	if _, err := callMod(t, api, append(all, settingsapi.CapView), http.MethodPatch, settingsapi.PathGroup, "", changes["warn to kick"]); err != nil {
		t.Errorf("with all five: %v", err)
	}
	// Staff keep the group's other settings.
	body := fmt.Sprintf(`{"baseVersion": %d, "values": {"native_cases": false}}`, group.Snapshot().Version)
	if _, err := callMod(t, api, []core.CapID{settingsapi.CapView, settingsapi.CapGroup("mod")}, http.MethodPatch, settingsapi.PathGroup, "", body); err != nil {
		t.Errorf("another setting: %v", err)
	}
}

// TestSavedCommandsRestore: a revision from before an upgrade moved the list leaves a moved list as it is and names the
// old key as gone; on a server without one the list follows its default, empty.
func TestSavedCommandsRestore(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, before, after string
		lost                []string
	}{
		{
			"moved", `{"native_cases": false, "saved_timeouts": [{"name": "calm", "duration": "1h", "reason": "", "roles": []}]}`,
			`{"native_cases": false, "saved_commands": [{"name": "calm", "command": "timeout", "duration": "1h", "reason": "", "roles": []}]}`,
			[]string{"saved_commands", "saved_timeouts"},
		},
		{"never saved", `{"native_cases": false}`, `{"native_cases": false}`, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			put(t, pool, discordtest.GuildID, map[string]string{"mod": tt.before})
			upgraded(t, pool, discordtest.GuildID, "mod", tt.after)
			api, _ := modAPI(t, pool)
			body, refused := callMod(t, api, []core.CapID{settingsapi.CapView}, http.MethodGet, settingsapi.PathRevision, "1", "")
			if refused != nil {
				t.Fatal(refused)
			}
			var got settingsapi.Revision
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			_, held := got.Values["saved_commands"]
			if !slices.Equal(got.Lost, tt.lost) || held || string(got.Values["native_cases"]) != "false" {
				t.Errorf("revision %+v, want lost %q", got, tt.lost)
			}
		})
	}
}

// TestCLISavedCommands: the CLI knows the setting by its new name only.
func TestCLISavedCommands(t *testing.T) {
	t.Parallel()
	pool, get := cliDB(t)
	load(t, pool)
	if code, out, errOut := cli(t, get, "set", "mod", "saved_timeouts", "name=calm duration=1h"); code == 0 || !strings.Contains(out+errOut, "saved_timeouts") {
		t.Errorf("set saved_timeouts = %d, %q, %q", code, out, errOut)
	}
	if code, out, errOut := cli(t, get, "set", "mod", "saved_commands", "name=spam command=warn duration=0 reason='No spam' roles=''"); code != 0 {
		t.Errorf("set saved_commands = %d, %q, %q", code, out, errOut)
	}
}
