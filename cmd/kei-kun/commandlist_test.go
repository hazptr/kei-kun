package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/cmdsync"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/emoji"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/quotes"
	"github.com/hazptr/kei-kun/internal/reports"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/updates"
)

const (
	listStaff snowflake.ID = 1215000000000000021
	listMods  snowflake.ID = 1215000000000000022
)

// listSettings are the settings the commands Discord should have depend on, which a test changes.
type listSettings struct {
	access  *settingstest.Live[access.Settings]
	emoji   *settingstest.Live[emoji.Settings]
	exts    *settingstest.Live[extindex.Settings]
	github  *settingstest.Live[github.Settings]
	filing  *settingstest.Live[filing.Settings]
	quotes  *settingstest.Live[quotes.Settings]
	reports *settingstest.Live[reports.Settings]
	updates *settingstest.Live[updates.Settings]
}

// listHost builds the bot over a set that offers every command, with Staff's and Moderators' roles, both
// with Manage Messages.
func listHost(t *testing.T) (builtHost, *listSettings, *bot.Client) {
	t.Helper()
	m := base()
	m["GITHUB_TOKEN"] = "g"
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	cfg.CLISocket = "" // none
	doc := access.SettingsSpec(discordtest.GuildID).Default()
	doc.StaffRoles, doc.ModeratorRoles = []snowflake.ID{listStaff}, []snowflake.ID{listMods}
	em := emoji.DefaultSettings()
	em.VoteChannel = 7
	exts := extindex.DefaultSettings()
	exts.Repositories = []extindex.Repository{{URL: "https://repo.example.org/index.json", Link: extindex.LinkNone}}
	gh := github.DefaultSettings()
	gh.Search, gh.Repositories = true, []github.Repository{{Repo: "example-org/app"}}
	file := filing.DefaultSettings()
	file.Mode, file.Forms = filing.ModeOn, []filing.FormRef{{Form: "example-org/app/bug.yml"}}
	live := &listSettings{
		access: settingstest.NewLive(doc), emoji: settingstest.NewLive(em), exts: settingstest.NewLive(exts),
		github: settingstest.NewLive(gh), filing: settingstest.NewLive(file), quotes: settingstest.NewLive(quotes.DefaultSettings()),
		reports: settingstest.NewLive(reports.Settings{Channel: 7}), updates: settingstest.NewLive(updates.Settings{Channel: 7}),
	}
	set := defaultSettings(t)
	set.access.src, set.emoji.src, set.extensions.src, set.github.src = live.access, live.emoji, live.exts, live.github
	set.filing.src, set.quotes.src, set.reports.src, set.updates.src = live.filing, live.quotes, live.reports, live.updates
	client := discordtest.Client(&discordtest.Rest{})
	for id, p := range map[snowflake.ID]discord.Permissions{
		discordtest.GuildID: discord.PermissionSendMessages, listStaff: discord.PermissionManageMessages,
		listMods: discord.PermissionManageMessages | discord.PermissionKickMembers,
	} {
		client.Caches.AddRole(discord.Role{ID: id, GuildID: discordtest.GuildID, Permissions: p})
	}
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, testdb.Pool(t), i18ntest.Catalog(t),
		client, readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	return built, live, client
}

// commandPathsOf are the paths of cmds.
func commandPathsOf(cmds []discord.ApplicationCommandCreate) []string {
	var out []string
	for _, c := range cmds {
		path, n := "/"+c.CommandName(), len(out)
		if c, ok := c.(discord.SlashCommandCreate); ok {
			for _, o := range c.Options {
				if sub, ok := o.(discord.ApplicationCommandOptionSubCommand); ok {
					out = append(out, path+"/"+sub.Name)
				}
			}
		}
		if len(out) == n {
			out = append(out, path)
		}
	}
	return out
}

// TestGroupCommandsHidden: the seven commands a group alone opens are hidden by Manage Messages, which
// Staff's and Moderators' roles have; /tags, some of it public, stays visible. One role without a
// listed permission leaves its commands visible, no role hides them from all but administrators.
func TestGroupCommandsHidden(t *testing.T) {
	t.Parallel()
	built, live, client := listHost(t)
	seven := []string{"warn", "note", "reason", "case", "history", "xp", "status"}
	check := func(what string, want map[string]discord.Permissions) {
		t.Helper()
		for _, c := range built.sync.Commands() {
			if !slices.Contains(append([]string{"tags", "tag"}, seven...), c.CommandName()) {
				continue
			}
			got := memberPermissions(t, c)
			if w, hidden := want[c.CommandName()]; hidden != (got != nil) || hidden && *got != w {
				t.Errorf("%s: /%s shown to %v, want %v (hidden %v)", what, c.CommandName(), got, w, hidden)
			}
		}
	}
	all := func(p discord.Permissions) map[string]discord.Permissions {
		out := map[string]discord.Permissions{}
		for _, name := range seven {
			out[name] = p
		}
		return out
	}
	check("both roles have it", all(discord.PermissionManageMessages))
	client.Caches.AddRole(discord.Role{ID: listStaff, GuildID: discordtest.GuildID})
	check("staff have none", map[string]discord.Permissions{"warn": discord.PermissionManageMessages, "note": discord.PermissionManageMessages})
	client.Caches.AddRole(discord.Role{ID: listStaff, GuildID: discordtest.GuildID, Permissions: discord.PermissionManageMessages})
	doc := live.access.Current()
	doc.Grants = []access.GrantRecord{{Capability: "status.view", Roles: []snowflake.ID{discordtest.GuildID}}}
	live.access.Set(doc)
	want := all(discord.PermissionManageMessages)
	delete(want, "status")
	check("everyone may use /status", want)
	live.access.Set(access.SettingsSpec(discordtest.GuildID).Default())
	check("no role", all(0))
}

// TestOfferedCommands: each command a setting leaves with nothing to do goes from Discord's list while
// it does, its route kept, and comes back, with one registration each; a setting that has nothing to do with it
// brings none.
func TestOfferedCommands(t *testing.T) {
	t.Parallel()
	built, live, client := listHost(t)
	report := []string{"/report", "/" + reports.CmdReport}
	tests := []struct {
		name  string
		off   func()
		on    func()
		paths []string
	}{
		{
			"vote channel", func() { live.emoji.Change(func(s *emoji.Settings) { s.VoteChannel = 0 }) },
			func() { live.emoji.Change(func(s *emoji.Settings) { s.VoteChannel = 7 }) },
			[]string{"/suggest-emoji"},
		},
		{
			"7TV", func() { live.emoji.Change(func(s *emoji.Settings) { s.SevenTV = false }) },
			func() { live.emoji.Change(func(s *emoji.Settings) { s.SevenTV = true }) },
			[]string{"/emoji/7tv"},
		},
		{
			"reports channel", func() { live.reports.Change(func(s *reports.Settings) { s.Channel = 0 }) },
			func() { live.reports.Change(func(s *reports.Settings) { s.Channel = 7 }) }, report,
		},
		{
			"updates channel", func() { live.updates.Change(func(s *updates.Settings) { s.Channel = 0 }) },
			func() { live.updates.Change(func(s *updates.Settings) { s.Channel = 7 }) },
			[]string{"/update/new", "/update/edit", "/update/end"},
		},
		{"extension repositories", func() { live.exts.Set(extindex.DefaultSettings()) }, func() {
			live.exts.Change(func(s *extindex.Settings) {
				s.Repositories = []extindex.Repository{{URL: "https://repo.example.org/index.json", Link: extindex.LinkNone}}
			})
		}, []string{"/ext"}},
		{
			"issue search", func() { live.github.Change(func(s *github.Settings) { s.Search = false }) },
			func() { live.github.Change(func(s *github.Settings) { s.Search = true }) },
			[]string{"/issue/search"},
		},
		{"issue repositories", func() { live.github.Change(func(s *github.Settings) { s.Repositories = nil }) }, func() {
			live.github.Change(func(s *github.Settings) { s.Repositories = []github.Repository{{Repo: "example-org/app"}} })
		}, []string{"/issue/search"}},
		{
			"issue filing", func() { live.filing.Change(func(s *filing.Settings) { s.Mode = filing.ModeOff }) },
			func() { live.filing.Change(func(s *filing.Settings) { s.Mode = filing.ModeTrusted }) },
			[]string{"/issue/new"},
		},
		{"issue forms", func() { live.filing.Change(func(s *filing.Settings) { s.Forms = nil }) }, func() {
			live.filing.Change(func(s *filing.Settings) { s.Forms = []filing.FormRef{{Form: "example-org/app/bug.yml"}} })
		}, []string{"/issue/new", "/issue/mine"}},
		{"all of /issue", func() {
			live.github.Change(func(s *github.Settings) { s.Search = false })
			live.filing.Change(func(s *filing.Settings) { s.Forms = nil })
		}, func() {
			live.github.Change(func(s *github.Settings) { s.Search = true })
			live.filing.Change(func(s *filing.Settings) { s.Forms = []filing.FormRef{{Form: "example-org/app/bug.yml"}} })
		}, []string{"/issue/search", "/issue/new", "/issue/mine"}},
	}
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		cs := cmdsync.New(r, discordtest.SelfID, discordtest.GuildID, built.host, testAccess(t, discordtest.GuildID), client.Caches,
			noReport{}, slog.New(slog.DiscardHandler))
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- cs.Jobs()[0].Run(ctx) }()
		synctest.Wait()
		all, n := commandPathsOf(r.GuildCommands(discordtest.GuildID)), 1
		check := func(what string, want []string) {
			t.Helper()
			time.Sleep(time.Minute)
			synctest.Wait()
			if got := commandPathsOf(r.GuildCommands(discordtest.GuildID)); !slices.Equal(got, want) || setGuildCommands(r) != n {
				t.Errorf("%s: %d registrations, want %d; registered %v, want %v", what, setGuildCommands(r), n, got, want)
			}
		}
		for _, tt := range tests {
			for _, p := range tt.paths {
				if _, mounted := built.host.CommandCap(p); !mounted || !slices.Contains(all, p) {
					t.Errorf("%s: %s isn't there", tt.name, p)
				}
			}
			tt.off()
			n++
			check(tt.name+" off", slices.DeleteFunc(slices.Clone(all), func(p string) bool { return slices.Contains(tt.paths, p) }))
			tt.on()
			n++
			check(tt.name+" on", all)
		}
		live.quotes.Change(func(s *quotes.Settings) { s.Exempt = []snowflake.ID{9} })
		live.emoji.Change(func(s *emoji.Settings) { s.BTTV, s.VoteChannel = false, 8 })
		live.reports.Change(func(s *reports.Settings) { s.Role = 9 })
		live.github.Change(func(s *github.Settings) { s.EmbedImage = !s.EmbedImage })
		check("other settings", all)
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}
