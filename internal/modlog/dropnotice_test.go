package modlog

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// newObserver builds the module for its drop notices only: no database (EventsDropped reads
// none), the mod log set to modLog, posts through a logpost on r.
func newObserver(tb testing.TB, r *discordtest.Rest, mod snowflake.ID) (*Module, *logpost.Poster, *logRecorder) {
	tb.Helper()
	c := discordtest.Client(r)
	logs := &logRecorder{}
	log := slog.New(logs)
	posts := logpost.New(r, clock, log)
	m := New(Deps{
		Settings: core.Fixed(Settings{}), Shared: core.Fixed(core.Shared{Logs: core.LogChannels{Mod: mod}}), Posts: posts,
		Caches: c.Caches, Self: c, Native: nativeCases(false), Now: clock, Log: log,
	})
	return m, posts, logs
}

// TestEventsDropped: a notice posts one message to the mod log, ahead of the posts waiting
// there: one embed, no content, no mentions, the span (left out with only a discard count), a
// line per type with a nonzero count, in the categories' order, and the discard line.
func TestEventsDropped(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	last := since.Add(3 * time.Minute)
	span := fmt.Sprintf("The bot couldn't keep up from <t:%d:f> to <t:%d:f>: these events are not in the logs. "+
		"The server's audit log has the moderation actions of that time.", since.Unix(), last.Unix())
	tests := []struct {
		name  string
		d     core.EventDrops
		title string
		lines []string
	}{
		{
			name: "period",
			d: core.EventDrops{Since: since, Last: last, Events: map[string]int64{
				"GuildAuditLogEntryCreate": 3, "GuildMemberLeave": 1, "GuildMessageDelete": 1200,
				"GuildMemberJoin": 0, "GuildMessageDeleteBulk": 2, "GuildMemberUpdate": 7, "GuildMemberJoined": 1,
			}},
			title: "1,214 events missed",
			lines: []string{
				span, "Message deletions: 1,200", "Bulk deletions: 2", "Member leaves: 1", "Member updates: 7",
				"Audit log entries: 3", "GuildMemberJoined: 1",
			},
		},
		{
			name:  "shutdown",
			d:     core.EventDrops{Since: since, Last: last, Events: map[string]int64{"GuildMemberJoin": 1}, Discarded: 40},
			title: "1 event missed",
			lines: []string{span, "Member joins: 1", "at least 40 events of any kind not handled at shutdown"},
		},
		{
			name:  "discard only",
			d:     core.EventDrops{Discarded: 1},
			title: "Events missed at shutdown",
			lines: []string{"at least 1 event of any kind not handled at shutdown"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &discordtest.Rest{}
			m, posts, logs := newObserver(t, r, modLog)
			posts.Enqueue(t.Context(), modLog, logpost.Post{Content: "waiting"})
			m.EventsDropped(t.Context(), tt.d)
			posts.Flush(t.Context())
			calls := r.Created()
			if len(calls) != 2 || calls[0].ChannelID != modLog || calls[1].Message.Content != "waiting" {
				t.Fatalf("calls %+v, want the notice to the mod log, then the waiting post", calls)
			}
			mc := calls[0].Message
			if mc.Content != "" || len(mc.Embeds) != 1 || mc.AllowedMentions == nil ||
				len(mc.AllowedMentions.Parse) != 0 || len(mc.AllowedMentions.Users) != 0 || len(mc.AllowedMentions.Roles) != 0 {
				t.Fatalf("message %+v, want one embed, no content, no mentions", mc)
			}
			e := mc.Embeds[0]
			if e.Title != tt.title || e.Description != strings.Join(tt.lines, "\n") || strings.Contains(e.Description, "<@") {
				t.Errorf("embed %q\n%s\nwant %q\n%s", e.Title, e.Description, tt.title, strings.Join(tt.lines, "\n"))
			}
			if n := len(logs.find(slog.LevelWarn, "events missed")); n != 1 {
				t.Errorf("%d warn lines, want 1", n)
			}
		})
	}
}

// TestEventsDroppedWithoutModLog: with the mod log unset nothing is posted, and the warn line
// still carries the span, the discard count and each type's count.
func TestEventsDroppedWithoutModLog(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	m, posts, logs := newObserver(t, r, 0)
	since := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	m.EventsDropped(t.Context(), core.EventDrops{
		Since: since, Last: since.Add(time.Minute), Discarded: 2,
		Events: map[string]int64{"GuildMessageDelete": 5, "GuildMemberLeave": 1, "GuildMemberJoin": 0},
	})
	posts.Flush(t.Context())
	if n := len(r.Calls()); n != 0 {
		t.Errorf("%d REST calls, want none", n)
	}
	recs := logs.find(slog.LevelWarn, "events missed")
	if len(recs) != 1 {
		t.Fatalf("%d warn lines, want 1", len(recs))
	}
	got := map[string]string{}
	var keys, grouped []string
	recs[0].Attrs(func(a slog.Attr) bool {
		keys = append(keys, a.Key)
		if a.Key != "events" {
			got[a.Key] = a.Value.String()
			return true
		}
		for _, e := range a.Value.Group() {
			grouped = append(grouped, e.Key)
			got["events."+e.Key] = e.Value.String()
		}
		return true
	})
	wantKeys := []string{"since", "last", "discarded", "events"}
	wantEvents := []string{"GuildMessageDelete", "GuildMemberLeave"}
	if !slices.Equal(keys, wantKeys) || !slices.Equal(grouped, wantEvents) || got["discarded"] != "2" ||
		got["events.GuildMessageDelete"] != "5" || got["events.GuildMemberLeave"] != "1" || got["since"] != since.String() {
		t.Errorf("attributes %v (keys %v, events %v), want keys %v and events %v with the counts", got, keys, grouped, wantKeys, wantEvents)
	}
}

// largestDrops is the largest notice: every type and an unknown one, each count and the
// discards at the largest int64.
func largestDrops() core.EventDrops {
	d := core.EventDrops{Since: clock(), Last: clock(), Discarded: math.MaxInt64, Events: map[string]int64{}}
	for _, name := range append(missedOrder(), "GuildSomethingNew") {
		d.Events[name] = math.MaxInt64
	}
	return d
}

// TestMissedEmbedTranslated: every text of the notice comes from the catalog (en-XA); the
// largest, in en-XA, stays within an embed's limits and logpost's 32 KiB for a First post
// (its size: the text plus 256 B per post and per embed), and in English is sent, not dropped
// as too large. Its title's sum holds at the largest int64.
func TestMissedEmbedTranslated(t *testing.T) {
	t.Parallel()
	p := i18ntest.Pseudo(t)
	e := MissedEmbed(largestDrops(), p.Text, clock())
	i18ntest.NoEnglish(t, e.Title, e.Description)
	if size := len(e.Title) + len(e.Description) + 2*256; size > 32<<10 {
		t.Errorf("the largest notice in en-XA is %d B, want at most logpost's 32 KiB for a First post", size)
	}
	if en := MissedEmbed(largestDrops(), core.Msg.English, clock()); en.Title != "9,223,372,036,854,775,807 events missed" {
		t.Errorf("title %q, want the sum held at the largest int64", en.Title)
	}
	r := &discordtest.Rest{}
	m, posts, _ := newObserver(t, r, modLog)
	m.EventsDropped(t.Context(), largestDrops())
	posts.Flush(t.Context())
	if n := len(r.Created()); n != 1 {
		t.Errorf("%d messages for the largest notice, want 1: logpost took it", n)
	}
	if n := len([]rune(e.Title)); n > 256 {
		t.Errorf("title of %d characters, want at most 256", n)
	}
	if n := len([]rune(e.Description)); n > maxDescription {
		t.Errorf("description of %d characters, want at most %d", n, maxDescription)
	}
}

// find returns the records with level and message msg.
func (l *logRecorder) find(level slog.Level, msg string) []slog.Record {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []slog.Record
	for i := range l.records {
		if l.records[i].Level == level && l.records[i].Message == msg {
			out = append(out, l.records[i])
		}
	}
	return out
}

// slowRest sends one message a second, like a log channel at its rate limit, and records when
// each was sent.
type slowRest struct {
	*discordtest.Rest
	mu   sync.Mutex
	sent []time.Time
}

func (s *slowRest) CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	ctx := discordtest.RequestContext(opts)
	select {
	case <-time.After(time.Second):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	s.sent = append(s.sent, time.Now())
	s.mu.Unlock()
	return s.Rest.CreateMessage(channelID, mc, opts...)
}

// dropping is a module whose message deletes never return (a database outage), told of its
// drops by modlog's EventsDropped.
type dropping struct {
	m       *Module
	release chan struct{}
}

func (d *dropping) Name() string { return "modlog" }

func (d *dropping) Listen(s *core.Subscriptions) {
	core.On(s, func(*events.GuildMessageDelete) snowflake.ID { return 1 },
		func(context.Context, *events.GuildMessageDelete) error {
			<-d.release
			return nil
		})
}

func (d *dropping) EventsDropped(ctx context.Context, e core.EventDrops) { d.m.EventsDropped(ctx, e) }

// TestEventsDroppedAtShutdown: at shutdown the host's notice is in logpost when Shutdown
// returns, and with the mod log sending one message a second and 50 posts waiting,
// logpost.Close sends it as the first message after the one in flight, inside its 5 s.
func TestEventsDroppedAtShutdown(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		c := discordtest.Client(r)
		log := slog.New(&logRecorder{})
		slow := &slowRest{Rest: r}
		posts := logpost.New(slow, time.Now, log)
		m := New(Deps{
			Settings: core.Fixed(Settings{}), Shared: core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}}), Posts: posts,
			Caches: c.Caches, Self: c, Native: nativeCases(false), Now: time.Now, Log: log,
		})
		jobCtx, stopJob := context.WithCancel(t.Context())
		jobDone := make(chan struct{})
		go func() {
			defer close(jobDone)
			_ = posts.Jobs()[0].Run(jobCtx) // returns nil at its context's end
		}()

		mod := &dropping{m: m, release: make(chan struct{})}
		h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: guildID, Intents: gateway.IntentGuildMessages, Shards: 1, MaxQueue: 1}, log)
		if err := h.Register(mod); err != nil {
			t.Fatal(err)
		}
		if err := h.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		for i := range 51 {
			posts.Enqueue(t.Context(), modLog, logpost.Post{Embeds: []discord.Embed{{Title: "case"}}, OnPosted: func(context.Context, snowflake.ID) {}})
			if i == 0 {
				synctest.Wait() // the first is in flight
			}
		}
		h.OnEvent(discordtest.GuildMessageDelete(c, guildID, chanA, 1)) // runs and waits
		synctest.Wait()
		h.OnEvent(discordtest.GuildMessageDelete(c, guildID, chanA, 2)) // queued
		h.OnEvent(discordtest.GuildMessageDelete(c, guildID, chanA, 3)) // dropped
		h.OnEvent(discordtest.GuildMessageDelete(c, guildID, chanA, 4)) // dropped

		close(mod.release)
		if err := h.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		sentBefore := len(r.Created()) // the next is in flight; the notice waits first behind it
		stopJob()
		<-jobDone
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		closed := time.Now()
		_ = posts.Close(ctx) // the posts left behind past the deadline are the point
		titles := make([]string, 0, len(r.Created()))
		for _, cr := range r.Created() {
			titles = append(titles, cr.Message.Embeds[0].Title)
		}
		at := sentBefore + 1
		if len(titles) <= at || titles[at] != "2 events missed" || slices.Contains(titles[:at], "2 events missed") {
			t.Fatalf("sent %q, want the notice as message %d, the first after the one in flight", titles, at+1)
		}
		slow.mu.Lock()
		noticeSent := slow.sent[at]
		slow.mu.Unlock()
		if took := noticeSent.Sub(closed); took > 2*time.Second {
			t.Errorf("the notice went out %v into Close, want within 2 s (behind one message)", took)
		}
		if took := time.Since(closed); took > 5*time.Second {
			t.Errorf("Close took %v, want its 5 s", took)
		}
	})
}
