package main

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extlookup"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// answering is a feature with commands and buttons.
type answering interface {
	core.Module
	core.Commander
	core.Interactive
}

// noJobs is a feature's commands and buttons alone, so nothing of it runs in the background.
type noJobs struct{ m answering }

func (n noJobs) Name() string                         { return n.m.Name() }
func (n noJobs) Components(r handler.Router)          { n.m.Components(r) }
func (n noJobs) ComponentCaps() map[string]core.CapID { return n.m.ComponentCaps() }

// Commands are the feature's, with drawTime to answer.
func (n noJobs) Commands() []core.Command {
	cmds := n.m.Commands()
	for i := range cmds {
		cmds[i].Timeout = drawTime
	}
	return cmds
}

// drawTime is what a busy server's cards get, which are drawn two at a time: under -race on a busy
// host the last waits longer than the bot's own limits.
const drawTime = 5 * time.Minute

// TestPublicAnswersBusyServer: /rank, /leaderboard, /issue search and /ext all answering in public,
// asked by many members at once in many channels: at any moment a channel gets one post whichever the
// command, each member gets one, and everyone else their answer privately with the button.
func TestPublicAnswersBusyServer(t *testing.T) {
	t.Parallel()
	const (
		members, channels, rounds = 32, 4, 4
		repo                      = "https://repo.example.org/index.min.json"
	)
	pool, r := testdb.Pool(t), &discordtest.Rest{}
	client := discordtest.Client(r)
	guild := discordtest.GuildID
	member := func(i int) snowflake.ID { return snowflake.ID(1_215_000_000_000_020_000 + i) }
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO xp (guild_id, user_id, xp, messages) SELECT $1, $2::bigint + i, 300 + i, 9 FROM generate_series(0, $3 - 1) i`,
		db.ID64(guild), db.ID64(member(0)), members)
	exec(`INSERT INTO github_repos (guild_id, repo, repo_id, full_name, checked_at) VALUES ($1, 'example-org/app', 7, 'example-org/app', now())`, db.ID64(guild))
	exec(`INSERT INTO github_items (guild_id, repo, number, is_pr, title, state, created_at, updated_at)
		VALUES ($1, 'example-org/app', 12, false, 'Crash on start', 'open', now(), now())`, db.ID64(guild))
	extindextest.Feeds(t, pool, guild, repo)
	extindextest.Store(t, pool, guild, repo, time.Now(), nil, extindex.Package{
		Pkg: "org.test.en.example", Name: "Example", Version: "1.4.1", Code: 1, Langs: []string{"en"}, Content: extindex.ContentSafe,
	})

	var ns atomic.Int64
	ns.Store(time.Unix(1_766_000_000, 0).UnixNano())
	now := func() time.Time { return time.Unix(0, ns.Load()) }
	log := slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	pick := i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(core.Shared{Locale: "en"}))
	posts := postheretest.With(t, client, pick, nil, now)
	acc := accesstest.New(t, accesstest.Roles(nil, nil), accesstest.Declaring("levels", levels.Capabilities(), levels.Scopes()))
	ppl, err := people.New(people.Deps{Log: log, Now: now, GuildID: guild, Members: client.Caches, REST: client.Rest})
	if err != nil {
		t.Fatal(err)
	}
	lv := levels.DefaultSettings()
	lv.RankAnswers, lv.LeaderboardAnswers = posthere.Public, posthere.Public
	gh := github.DefaultSettings()
	gh.Repositories, gh.SearchAnswers = []github.Repository{{Repo: "example-org/app", Match: github.MatchOff}}, posthere.Public
	ex := extindex.DefaultSettings()
	ex.Repositories = []extindex.Repository{{URL: repo, Link: extindex.LinkAPK}}
	idx := extindex.New(core.Fixed(ex), nil, pool, guild, nil, now, log)

	cards := newCardParts(guild, pool, log)
	h := host.New(host.Config{
		GuildID: guild, Locales: pick, Intents: gateway.IntentGuilds, Inline: true, Access: acc, Members: client.Caches,
	}, log)
	if err := h.Register(
		noJobs{levels.New(levels.Deps{
			Settings: core.Fixed(lv), Shared: core.Fixed(core.Shared{Locale: "en"}), Access: acc, Pool: pool, GuildID: guild,
			Caches: client.Caches, REST: client.Rest, Self: client, Locales: pick, Would: &shadowlogtest.Log{}, People: ppl,
			Draw: cards.draw, Avatars: cards.avatars, Look: cards.look, PostHere: posts, CardTimeout: drawTime, Now: now, Log: log,
			Fixed: func(context.Context, snowflake.ID) (int, error) { return 0, nil },
		})},
		noJobs{github.New(github.Deps{
			Settings: core.Fixed(gh), Pool: pool, GuildID: guild, Token: "tok", Issues: extissues.New(),
			Discord: github.Discord{PostHere: posts}, Would: &shadowlogtest.Log{}, Now: now, Log: log,
		})},
		noJobs{extlookup.New(extlookup.Deps{
			Settings: core.Fixed(extlookup.Settings{Answers: posthere.Public}), Index: idx, Pool: pool, Issues: extissues.New(),
			PostHere: posts, Now: now, Log: log,
		})},
	); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})

	commands := []string{
		`{"type":1,"id":"4","name":"rank"}`,
		`{"type":1,"id":"5","name":"leaderboard"}`,
		`{"type":1,"id":"6","name":"issue","options":[{"type":1,"name":"search","options":[{"type":3,"name":"query","value":"crash"}]}]}`,
		`{"type":1,"id":"7","name":"ext","options":[{"type":3,"name":"name","value":"example"}]}`,
	}
	for round := range rounds {
		var (
			mu     sync.Mutex
			public = map[snowflake.ID]int{}
			by     = map[snowflake.ID]int{}
			wg     sync.WaitGroup
		)
		for i := range members {
			ch, m := snowflake.ID(1+i%channels), member(i)
			data := commands[(i/channels+round)%len(commands)]
			ev, got := discordtest.Slash(client, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d",
				"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},"app_permissions":"%d","locale":"en-US",
				"member":{"user":{"id":"%d","username":"user"},"roles":[],"joined_at":"2026-01-01T00:00:00Z","permissions":"%d"},"data":%s}`,
				guild, ch, guild, postheretest.CanWrite, m, postheretest.CanWrite, data))
			wg.Go(func() {
				h.OnEvent(ev)
				all := got.All()
				if len(all) != 1 {
					t.Errorf("%s: %d responses", data, len(all))
					return
				}
				mc, _ := all[0].Data.(discord.MessageCreate)
				if strings.Contains(mc.Content, "Error") || strings.Contains(mc.Content, "Off.") {
					t.Errorf("%s answered %q", data, mc.Content)
				}
				if mc.Flags.Has(discord.MessageFlagEphemeral) {
					// A card's button comes with the card, by an edit.
					if all[0].Type == discord.InteractionResponseTypeCreateMessage && postheretest.Button(mc.Components) == "" {
						t.Errorf("%s answered privately without the button: %+v", data, mc)
					}
					return
				}
				mu.Lock()
				defer mu.Unlock()
				public[ch]++
				by[m]++
			})
		}
		wg.Wait()
		if len(public) != channels {
			t.Errorf("round %d: posts in %d channels, want all %d", round, len(public), channels)
		}
		for ch, n := range public {
			if n != 1 {
				t.Errorf("round %d: %d posts in channel %d, want 1", round, n, ch)
			}
		}
		ns.Add(int64(15 * time.Second))
	}
	edits := r.Edits()
	private := 0
	for i := range edits {
		if edits[i].Components != nil && postheretest.Button(*edits[i].Components) != "" {
			private++
		}
	}
	if cards := members * rounds / 2; len(edits) != cards || private < cards-channels*rounds || private > cards {
		t.Errorf("%d cards, %d with the button; want %d, all but the public ones with it", len(edits), private, cards)
	}
}

// TestPostHereWired: the bot built for real gives every feature the same poster: a press of one
// feature's button starts the cooldown of the others' in that channel, and posts in another.
func TestPostHereWired(t *testing.T) {
	t.Parallel()
	modes := map[string]core.Mode{"levels": core.ModeOn, "github": core.ModeOn, "extlookup": core.ModeOn, "tags": core.ModeOn, "emoji": core.ModeOn}
	s := startModesHost(t, modes, defaultSettings(t), nil)
	t.Cleanup(func() {
		if err := s.h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	press := func(module string, by, ch snowflake.ID) *discordtest.Responses {
		t.Helper()
		id := fmt.Sprintf("/%s/post/%s/0", module, base36(by))
		if module == "tags" {
			id = "/tags/post-list/" + base36(by) + "/0" // the others are about a tag
		}
		ev, got := postheretest.Press(t, s.client, &postheretest.Click{
			Message: discord.Message{ID: 9, Content: "From " + module, Components: []discord.LayoutComponent{
				discord.NewActionRow(discord.NewSecondaryButton("Post here", id)),
			}},
			By: by, Channel: ch, Perms: postheretest.CanWrite, App: postheretest.CanWrite,
		})
		s.h.OnEvent(ev)
		for range 2000 {
			if len(got.All()) > 0 {
				return got
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%s: the press was never answered", module)
		return nil
	}
	if text, err := postheretest.Refusal(press("levels", shadowMember, shadowChat)); err == nil {
		t.Fatalf("first press refused: %q", text)
	}
	for i, module := range []string{"levels", "github", "extlookup", "tags", "emoji"} {
		text, err := postheretest.Refusal(press(module, shadowMember+snowflake.ID(1+i), shadowChat))
		if err != nil || !strings.HasPrefix(text, "Too soon.") {
			t.Errorf("%s in the same channel: %q, %v, want the cooldown", module, text, err)
		}
	}
	for i, module := range []string{"github", "extlookup", "tags", "emoji"} {
		n := snowflake.ID(1 + i)
		if text, err := postheretest.Refusal(press(module, shadowMember+n, shadowChat+n)); err == nil {
			t.Errorf("%s elsewhere refused: %q", module, text)
		}
	}
}

// TestFixedBadgeWired: the bot built for real counts a member's fixed issues on their card with GitHub Off.
func TestFixedBadgeWired(t *testing.T) {
	t.Parallel()
	s := startModesHost(t, map[string]core.Mode{"levels": core.ModeOn}, defaultSettings(t), nil)
	t.Cleanup(func() {
		if err := s.h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	guild := discordtest.GuildID
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO xp (guild_id, user_id, xp, messages) VALUES ($1, $2, 300, 9)`, db.ID64(guild), db.ID64(shadowMember)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO github_filings (guild_id, number, draft_id, user_id, repo_id, repo, file, form, account_id, title,
			labels, assignees, issue_type, mark, repeat_hash, submitted_at, next_at, status, issue, finished_at, fixed_at, closing_asked)
		VALUES ($1, 1, 'd', $2, 1, 'a/b', 'f.yml', 'Form', 1, 'Title', '{}', '{}', '', decode(md5('1'), 'hex'), '', now(), now(), 'filed', 1, now(), now(), now())`,
		db.ID64(guild), db.ID64(shadowMember)); err != nil {
		t.Fatal(err)
	}
	ev, _ := discordtest.Slash(s.client, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},"app_permissions":"%d","locale":"en-US",
		"member":{"user":{"id":"%d","username":"user"},"roles":[],"joined_at":null,"permissions":"%d"},"data":{"type":1,"id":"4","name":"rank"}}`,
		guild, shadowChat, guild, postheretest.CanWrite, shadowMember, postheretest.CanWrite))
	s.h.OnEvent(ev)
	for range 6000 {
		if edits := s.rest.Edits(); len(edits) > 0 {
			if len(edits[0].Files) != 1 || !strings.Contains(edits[0].Files[0].Description, ", 1 fixed") {
				t.Errorf("answer = %+v, want a card with the badge", edits[0])
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("/rank was never answered")
}

// base36 is id as custom IDs carry it.
func base36(id snowflake.ID) string { return strconv.FormatUint(uint64(id), 36) }

// TestAnswersHelp: the four Answers settings say the same, and no number that could go stale: the
// cooldown is one for all of them.
func TestAnswersHelp(t *testing.T) {
	t.Parallel()
	const want = `"help":"Public: posted in the channel. Private during the cooldown."`
	if n := strings.Count(string(getGroups(t, "en")), want); n != 4 {
		t.Errorf("%d settings with %s, want 4", n, want)
	}
}
