package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/quotes"
	"github.com/hazptr/kei-kun/internal/starboard"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// cachedMembers answers the guard's request for the member list with those cached, in one part.
type cachedMembers struct {
	caches cache.Caches
	guard  *binding.Guard
}

func (c *cachedMembers) RequestMembersWithFilter(_ context.Context, guild snowflake.ID, _ bool, keep func(discord.Member) bool) ([]discord.Member, error) {
	c.guard.OnEvent(&gwext.GuildMembersChunk{GuildID: guild, Nonce: "n", Count: 1})
	var list []discord.Member
	for m := range c.caches.Members(guild) {
		list = append(list, m)
	}
	for i := range list {
		keep(list[i])
	}
	return nil, nil
}

// TestQuoteOnStarboard: on the bot built for real, a quote with enough stars goes on the starboard as the quoted member's,
// and leaves it when they press Don't quote me: Quotes deletes the quote, and its deletion takes the post off.
func TestQuoteOnStarboard(t *testing.T) {
	t.Parallel()
	const (
		quoted, quoter = shadowMember, shadowMember + 1
		best           = snowflake.ID(1215000000000000042)
	)
	guild, now := discordtest.GuildID, time.Now()
	original, quote := snowflake.New(now.Add(-time.Hour)), snowflake.New(now.Add(-time.Minute))
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	cfg.CLISocket = "" // none

	r, logs, pool := &discordtest.Rest{}, &logtest.Log{}, testdb.Pool(t)
	c := discordtest.Client(r)
	joinGuild(c.Caches, guild, starboard.Permissions|quotes.Permissions)
	c.Caches.AddRole(discord.Role{ID: guild, GuildID: guild, Permissions: discord.PermissionViewChannel | discord.PermissionReadMessageHistory})
	for id, name := range map[snowflake.ID]string{quoted: "mira", quoter: "tomas", quoter + 1: "ines"} {
		c.Caches.AddMember(discord.Member{User: discord.User{ID: id, Username: name}, GuildID: guild, JoinedAt: new(now.AddDate(-1, 0, 0))})
	}
	c.Caches.AddChannel(textChannel(t, shadowChat))
	c.Caches.AddChannel(textChannel(t, best))
	r.SetMessage(discord.Message{ID: original, ChannelID: shadowChat, Content: "Finished at last", Author: discord.User{ID: quoted, Username: "mira"}})
	r.SetMessage(discord.Message{
		ID: quote, ChannelID: shadowChat, Type: discord.MessageTypeContextMenuCommand, Author: discord.User{ID: discordtest.SelfID, Bot: true},
		Attachments: []discord.Attachment{{Filename: "quote.png", ContentType: new("image/png"), Width: new(1200), URL: "https://cdn.discordapp.com/attachments/1/2/quote.png?ex=1"}},
	})
	r.SetReactions(quote, "⭐", discord.MessageReactionTypeNormal, discord.User{ID: quoted}, discord.User{ID: quoter}, discord.User{ID: quoter + 1})
	if _, err = pool.Exec(t.Context(), `INSERT INTO quotes (guild_id, message_id, channel_id, author_id, quoted_by, quote_id, state, since, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'up', now(), now())`,
		db.ID64(guild), db.ID64(original), db.ID64(shadowChat), db.ID64(quoted), db.ID64(quoter), db.ID64(quote)); err != nil {
		t.Fatal(err)
	}

	set := defaultSettings(t)
	set.modes = allModes(core.ModeOff)
	set.modes[quotes.Name], set.modes[starboard.Name] = core.ModeOn, core.ModeOn
	set.starboard = group[starboard.Settings]{src: core.Fixed(starboard.Settings{Channel: best, Reactions: starboard.ReactionsStar, Needed: 2})}
	members := &cachedMembers{caches: c.Caches}
	members.guard, err = binding.NewGuard(binding.GuardDeps{
		Log: slog.New(slog.DiscardHandler), Bound: guild, Store: noBinds{}, Check: privateCheck{}, Rest: noLeaves{}, Caches: c.Caches, Members: members,
	})
	if err != nil {
		t.Fatal(err)
	}
	members.guard.OnEvent(discordtest.GuildReady(c, guild))
	built, err := buildHost(t.Context(), cfg, guild, set, pool, i18ntest.Catalog(t), c, readyGateway{}, members.guard, nil, slog.New(logs), testOps())
	if err != nil {
		t.Fatal(err)
	}
	if err = built.host.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopHost(t, built.host, built.posts) })

	posts := func() []discord.Message {
		msgs, readErr := r.GetMessages(best, 0, 0, 0, 100)
		if readErr != nil {
			t.Error(readErr)
		}
		return msgs
	}
	built.host.OnEvent(discordtest.ReactionAdd(c, guild, shadowChat, quote, discord.Member{User: discord.User{ID: quoter}}, discord.PartialEmoji{Name: new("⭐")}))
	if !waitUpTo(30*time.Second, func() bool { return len(posts()) == 1 }) {
		t.Fatalf("not posted; errors %q", errorTexts(logs))
	}
	b, err := json.Marshal(posts()[0].Components)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"⭐ **2** · ", `"**mira**"`, `attachments/1/2/quote.png"`, "/" + quote.String() + `"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %s in the post %s", want, b)
		}
	}

	press, _ := discordtest.Interaction(c, fmt.Sprintf(`{"type":3,"id":"1","application_id":"2","token":"t","guild_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"chat"},"app_permissions":"0","locale":"en-US",
		"member":{"user":{"id":"%d","username":"mira"},"roles":[],"permissions":"0"},"data":{"component_type":2,"custom_id":"/quotes/refuse"},
		"message":{"id":"7","channel_id":"%d"}}`, guild, shadowChat, guild, quoted, shadowChat))
	built.host.OnEvent(press)
	if !waitUpTo(30*time.Second, func() bool { _, there := r.Message(quote); return !there }) {
		t.Fatalf("the quote is still there; errors %q", errorTexts(logs))
	}
	built.host.OnEvent(discordtest.GuildMessageDelete(c, guild, shadowChat, quote))
	if !waitUpTo(30*time.Second, func() bool { return len(posts()) == 0 }) {
		t.Fatalf("still on the starboard; errors %q", errorTexts(logs))
	}
}

// TestQuoteOfOff: while Quotes isn't built, no message is a quote.
func TestQuoteOfOff(t *testing.T) {
	t.Parallel()
	if original, err := quoteOf(built{module: standIn(quotes.Name, core.ModeOff, nil)})(t.Context(), 5); original != 0 || err != nil {
		t.Errorf("a quote of %d, %v", original, err)
	}
}
