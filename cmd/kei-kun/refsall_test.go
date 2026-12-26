package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// everyChannel are settings with references answered in every channel, github alone on.
func everyChannel(tb testing.TB) botSettings {
	tb.Helper()
	set := defaultSettings(tb)
	set.modes = allModes(core.ModeOff)
	set.modes["github"] = core.ModeOn
	gs := github.DefaultSettings()
	gs.Repositories = []github.Repository{{Repo: "example-org/app", Match: github.MatchOn}}
	gs.References, gs.ReferenceScope = true, github.ReferencesAll
	set.github.src = core.Fixed(gs)
	return set
}

// botWith is a client whose caches hold the server and the bot in it with perms.
func botWith(perms discord.Permissions) *bot.Client {
	c := discordtest.Client(&discordtest.Rest{})
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: 9}})
	c.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: perms})
	c.Caches.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID})
	return c
}

// TestRepoModulesSelf: github gets the bot's identity, so with references in every channel its
// step passes over a channel closed to the bot. The step's database read, which comes after that
// check, fails here: only the open channel gets that far.
func TestRepoModulesSelf(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.GitHubToken = "tok"
	const open, closed snowflake.ID = 8100, 8101
	client := botWith(github.Permissions)
	for ch, deny := range map[snowflake.ID]discord.Permissions{open: 0, closed: discord.PermissionSendMessages} {
		var c discord.GuildTextChannel
		if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":0,"guild_id":"%d","name":"c",
			"permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"}]}`,
			ch, discordtest.GuildID, discordtest.GuildID, deny), &c); err != nil {
			t.Fatal(err)
		}
		client.Caches.AddChannel(c)
	}
	set := everyChannel(t)
	gh := githubModule(testFeatureBuild(t, set, client, nil), repoDeps(t, cfg, set, testdb.Pool(t), client, extissues.New()))
	if gh.step == nil {
		t.Fatal("github has no step")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	post := func(ch snowflake.ID) error {
		_, err := gh.step.OnMessage(ctx, &core.Message{Event: discordtest.GuildMessage(client, discord.Message{
			ID: ch, ChannelID: ch, Content: "#1", Author: discord.User{ID: ch}, Member: &discord.Member{},
		})})
		return err
	}
	if err := post(open); err == nil {
		t.Error("open channel: the step ended before its database read")
	}
	if err := post(closed); err != nil {
		t.Errorf("closed channel: %v, want it passed over", err)
	}
}

// TestReferencesAllMissingPermission: a permission of the replies the bot lacks in the whole
// server is one health problem, naming it, with references in every channel.
func TestReferencesAllMissingPermission(t *testing.T) {
	t.Parallel()
	for name, lacks := range map[string]discord.Permissions{
		"Send Messages":        discord.PermissionSendMessages,
		"Embed Links":          discord.PermissionEmbedLinks,
		"Read Message History": discord.PermissionReadMessageHistory,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, err := LoadConfig(env(base()))
			if err != nil {
				t.Fatal(err)
			}
			cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
			cfg.CLISocket = "" // none
			cfg.GitHubToken = "tok"
			built, err := buildHost(t.Context(), cfg, discordtest.GuildID, everyChannel(t), testdb.Pool(t), i18ntest.Catalog(t),
				botWith(github.Permissions.Remove(lacks)), readyGateway{}, boundGuard(t, discordtest.GuildID), pendingReset{},
				slog.New(slog.DiscardHandler), testOps())
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, row := range built.host.Health(t.Context()) {
				for _, p := range row.Health.Problems {
					if text := p.Text.English(); strings.Contains(strings.ToLower(text), "missing") {
						got = append(got, row.Module+": "+text)
					}
				}
			}
			if len(got) != 1 || !strings.HasPrefix(got[0], "permissions: ") || !strings.Contains(got[0], name) {
				t.Errorf("problems %q, want one naming %s", got, name)
			}
		})
	}
}
