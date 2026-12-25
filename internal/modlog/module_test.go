package modlog

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestMessageEventsKeepOrder sends each message's create, edit and delete back to back through
// a host with real shards. Keyed by channel, they reach the cache in gateway order, so every
// edit finds the created text and every delete the edited one. With slice 1's unordered
// listeners an edit or delete could overtake its create and log "not cached" (review item 3).
func TestMessageEventsKeepOrder(t *testing.T) {
	t.Parallel()
	const n = 40
	pool := testdb.Pool(t)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	log := slog.New(slog.DiscardHandler)
	posts := logpost.New(r, clock, log)
	cfg := baseConfig()
	m := New(Deps{
		Settings: core.Fixed(cfg.Channels.in(Settings{CacheTTL: cfg.CacheTTL})), Shared: cfg.Channels.shared(), DB: pool,
		Posts: posts, Caches: c.Caches, Self: c, Native: nativeCases(false), Now: clock, Log: log,
	})
	h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: guildID, Intents: gateway.IntentGuildMessages | gateway.IntentGuildMembers |
		gateway.IntentGuildModeration}, log)
	if err := h.Register(listener{m: m}); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	edited := sentAt(100)
	for i := 1; i <= n; i++ {
		h.OnEvent(discordtest.GuildMessage(c, message(i, chanA, fmt.Sprintf("old %d", i))))
		cur := message(i, chanA, fmt.Sprintf("new %d", i))
		cur.EditedTimestamp = &edited
		h.OnEvent(discordtest.GuildMessageUpdate(c, cur, discord.Message{}))
		h.OnEvent(discordtest.GuildMessageDelete(c, guildID, chanA, messageID(i)))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := h.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	posts.Flush(t.Context())

	var got []string
	for _, call := range r.Created() {
		for _, e := range call.Message.Embeds {
			switch e.Title {
			case "Message edited":
				got = append(got, "edit "+e.Fields[0].Value)
			case "Message deleted":
				got = append(got, "delete "+e.Description[strings.LastIndex(e.Description, "\n")+1:])
			}
		}
	}
	var want []string
	for i := 1; i <= n; i++ {
		want = append(want, fmt.Sprintf("edit old %d", i), fmt.Sprintf("delete new %d", i))
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("logs out of order:\n got %q\nwant %q", got, want)
	}
}

func TestListenKeys(t *testing.T) {
	t.Parallel()
	m := New(Deps{Settings: core.Fixed(Settings{}), Shared: core.Fixed(core.Shared{}), Now: clock, Log: slog.New(slog.DiscardHandler)})
	s := &core.Subscriptions{}
	m.Listen(s)
	user := discord.User{ID: authorID}
	target := authorID
	msg := &events.GenericGuildMessage{ChannelID: chanA}
	tests := []struct {
		ev   bot.Event
		want snowflake.ID
		key  bool
	}{
		{&events.GuildMessageCreate{GenericGuildMessage: msg}, chanA, true},
		{&events.GuildMessageUpdate{GenericGuildMessage: msg}, chanA, true},
		{&events.GuildMessageDelete{GenericGuildMessage: msg}, chanA, true},
		{&gwext.GuildMessageDeleteBulk{ChannelID: chanA}, chanA, true},
		{&events.GuildMemberJoin{GenericGuildMember: &events.GenericGuildMember{Member: discord.Member{User: user}}}, authorID, true},
		{&events.GuildMemberLeave{User: user}, authorID, true},
		{&events.GuildMemberUpdate{GenericGuildMember: &events.GenericGuildMember{Member: discord.Member{User: user}}}, authorID, true},
		{&events.GuildAuditLogEntryCreate{AuditLogEntry: discord.AuditLogEntry{TargetID: &target}}, authorID, true},
	}
	subs := s.List()
	if len(subs) != len(tests) {
		t.Fatalf("%d subscriptions, want %d", len(subs), len(tests))
	}
	for i, tt := range tests {
		sub := subs[i]
		if sub.Event != reflect.TypeOf(tt.ev) {
			t.Errorf("subscription %d is for %v, want %T", i, sub.Event, tt.ev)
			continue
		}
		if (sub.Key != nil) != tt.key {
			t.Errorf("%T keyed: %v, want %v", tt.ev, sub.Key != nil, tt.key)
			continue
		}
		if sub.Key != nil {
			if k := sub.Key(tt.ev); k != tt.want {
				t.Errorf("%T key = %d, want %d", tt.ev, k, tt.want)
			}
		}
	}
	if k := subs[len(subs)-1].Key(&events.GuildAuditLogEntryCreate{}); k != 0 {
		t.Errorf("audit entry without a target keyed %d, want 0", k)
	}
}

func TestHealth(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	m := h.svc.m
	fresh := m.Health(t.Context())
	h.create(message(1, chanA, "a"))
	h.create(message(2, chanA, "b"))
	if _, err := h.db.Exec(t.Context(), `ANALYZE message_cache`); err != nil {
		t.Fatal(err)
	}
	counted := m.Health(t.Context())
	own, shared := m.settings, m.shared
	m.settings = core.Fixed(Settings{})
	modLogOnly := m.Health(t.Context())
	m.shared = core.Fixed(core.Shared{})
	noChannel := m.Health(t.Context())
	m.settings, m.shared = own, shared
	h.breakCache(t)
	healthtest.Golden(t, append([]healthtest.Case{
		{Name: "the mod log alone", Health: modLogOnly},
		{Name: "no log channel", Health: noChannel},
		{Name: "before ANALYZE", Health: fresh},
		{Name: "counted", Health: counted},
		{Name: "no cache table", Health: m.Health(t.Context())},
	}, copyHealth(t)...))
}
