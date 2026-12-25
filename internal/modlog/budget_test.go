package modlog

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// hungDB is a database that never answers: every statement, read or write, waits for its
// context to end and fails with its error. With answer set it answers every statement at once
// instead, with no rows, so a handler goes on to any later statement. It records each statement's
// deadline.
type hungDB struct {
	answer    bool
	mu        sync.Mutex
	deadlines []time.Time
}

func (d *hungDB) wait(ctx context.Context) error {
	dl, _ := ctx.Deadline()
	d.mu.Lock()
	d.deadlines = append(d.deadlines, dl)
	d.mu.Unlock()
	if d.answer {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func (d *hungDB) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, d.wait(ctx)
}

func (d *hungDB) Query(ctx context.Context, _ string, _ ...any) (pgx.Rows, error) {
	if err := d.wait(ctx); err != nil {
		return nil, err
	}
	return noRows{}, nil
}

func (d *hungDB) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	err := d.wait(ctx)
	if err == nil {
		err = pgx.ErrNoRows
	}
	return errRow{err: err}
}

func (d *hungDB) taken() []time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]time.Time(nil), d.deadlines...)
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

// noRows is an empty result.
type noRows struct{}

func (noRows) Close()                                       {}
func (noRows) Err() error                                   { return nil }
func (noRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (noRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (noRows) Next() bool                                   { return false }
func (noRows) Scan(...any) error                            { return pgx.ErrNoRows }
func (noRows) Values() ([]any, error)                       { return nil, nil }
func (noRows) RawValues() [][]byte                          { return nil }
func (noRows) Conn() *pgx.Conn                              { return nil }
func (noRows) TypeMap() *pgtype.Map                         { return nil }

// TestHandlersBoundedOnHungDatabase (ADR 0014 §3): with a database that never answers, every
// handler's statements, reads included (an edit's and a delete's cache lookup), end at
// db.HandlerTimeout rather than the host's handler timeout; the call returns its error, which
// the host counts and logs, and what it posts still goes out. With a database that answers at
// once, every statement a handler runs still has the one deadline, so a later statement on the
// handler's own context fails the test too. Time is the bubble's fake clock.
func TestHandlersBoundedOnHungDatabase(t *testing.T) {
	t.Parallel()
	const renamed = authorID + 100
	edited := func(m discord.Message, content string) discord.Message {
		at := clock()
		m.Content, m.EditedTimestamp = content, &at
		return m
	}
	nick := func(m discord.Member, n string) discord.Member { m.Nick = &n; return m }
	user := discord.User{ID: authorID, Username: authorName}
	cases := []struct {
		name  string
		ev    func(c *bot.Client) bot.Event
		posts int
	}{
		{"create", func(c *bot.Client) bot.Event {
			return discordtest.GuildMessage(c, message(1, chanA, "hello"))
		}, 0},
		{"edit", func(c *bot.Client) bot.Event {
			return discordtest.GuildMessageUpdate(c, edited(message(1, chanA, ""), "hello, edited"), discord.Message{})
		}, 1},
		{"delete", func(c *bot.Client) bot.Event {
			return discordtest.GuildMessageDelete(c, guildID, chanA, messageID(1))
		}, 1},
		{"bulk delete", func(c *bot.Client) bot.Event {
			return discordtest.BulkDelete(c, guildID, chanA, messageID(1), messageID(2))
		}, 1},
		{"join", func(c *bot.Client) bot.Event {
			return discordtest.MemberJoin(c, guildID, discord.Member{User: user})
		}, 1},
		{"leave", func(c *bot.Client) bot.Event {
			return discordtest.MemberLeave(c, guildID, user, discord.Member{User: user})
		}, 1},
		{"member update", func(c *bot.Client) bot.Event {
			m := discord.Member{User: discord.User{ID: renamed, Username: authorName}}
			return discordtest.MemberUpdate(c, guildID, nick(m, "old"), nick(m, "new"))
		}, 1},
		{"audit", func(c *bot.Client) bot.Event {
			c.Caches.AddMember(discord.Member{User: user, GuildID: guildID})
			target := authorID
			return discordtest.AuditLogEntry(c, guildID, discord.AuditLogEntry{
				ID: messageID(100), ActionType: discord.AuditLogEventMemberBanAdd, UserID: moderatorID, TargetID: &target,
			})
		}, 1},
	}

	// A new subscription fails here until a row sends it.
	subscribed, sent := map[reflect.Type]bool{}, map[reflect.Type]bool{}
	subs := &core.Subscriptions{}
	(&Module{}).Listen(subs)
	for _, sub := range subs.List() {
		subscribed[sub.Event] = true
	}
	c := discordtest.Client(&discordtest.Rest{})
	addChannels(t, c)
	for _, tc := range cases {
		sent[reflect.TypeOf(tc.ev(c))] = true
	}
	if !maps.Equal(subscribed, sent) {
		t.Fatalf("subscribed to %v, the test sends %v", subscribed, sent)
	}

	for _, tc := range cases {
		t.Run(tc.name+" answered", func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				fast := &hungDB{answer: true}
				r := &discordtest.Rest{}
				c := discordtest.Client(r)
				log := slog.New(&logRecorder{})
				posts := logpost.New(r, clock, log)
				addChannels(t, c)
				cfg := baseConfig()
				m := New(Deps{
					Settings: core.Fixed(cfg.Channels.in(Settings{IgnoredChannels: cfg.IgnoredChannels, CacheTTL: cfg.CacheTTL, LogTTL: cfg.LogTTL})),
					Shared:   cfg.Channels.shared(), DB: fast, Posts: posts, Caches: c.Caches, Self: c, Native: nativeCases(false),
					Now: clock, Log: log,
				})
				d := newDispatcher(t, guildID, m, posts, log)
				start := time.Now()
				d.OnEvent(tc.ev(c))
				taken := fast.taken()
				if len(taken) == 0 {
					t.Fatal("no statement ran")
				}
				for i, dl := range taken {
					if !dl.Equal(start.Add(db.HandlerTimeout)) {
						t.Errorf("statement %d deadline %v, want %v", i, dl, start.Add(db.HandlerTimeout))
					}
				}
			})
		})
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				hung := &hungDB{}
				r := &discordtest.Rest{}
				c := discordtest.Client(r)
				logs := &logRecorder{}
				log := slog.New(logs)
				posts := logpost.New(r, clock, log)
				addChannels(t, c)
				cfg := baseConfig()
				m := New(Deps{
					Settings: core.Fixed(cfg.Channels.in(Settings{IgnoredChannels: cfg.IgnoredChannels, CacheTTL: cfg.CacheTTL, LogTTL: cfg.LogTTL})),
					Shared:   cfg.Channels.shared(), DB: hung, Posts: posts, Caches: c.Caches, Self: c, Native: nativeCases(false),
					Now: clock, Log: log,
				})
				d := newDispatcher(t, guildID, m, posts, log)
				ev := tc.ev(c)

				start := time.Now()
				d.OnEvent(ev)
				if took := time.Since(start); took > db.HandlerTimeout {
					t.Errorf("handled in %v, want at most %v", took, db.HandlerTimeout)
				}
				taken := hung.taken()
				if len(taken) == 0 {
					t.Fatal("no statement ran")
				}
				for i, dl := range taken {
					if !dl.Equal(start.Add(db.HandlerTimeout)) {
						t.Errorf("statement %d deadline %v, want %v", i, dl, start.Add(db.HandlerTimeout))
					}
				}
				var st core.HostStats
				for _, mh := range d.host.Health(t.Context()) {
					if mh.Module == "modlog" {
						st = mh.Host
					}
				}
				if st.Handled != 1 || st.Errors != 1 {
					t.Errorf("host counted %d handled, %d errors; want 1, 1", st.Handled, st.Errors)
				}
				if n := logs.errors(); n != 1 || !failedOnDeadline(logs) {
					t.Errorf("%d error logs, want 1: handler failed with a deadline error", n)
				}
				if n := len(r.Created()); n != tc.posts {
					t.Errorf("posted %d messages, want %d", n, tc.posts)
				}
			})
		})
	}
}

// failedOnDeadline reports whether logs hold a "handler failed" record whose err is a deadline.
func failedOnDeadline(logs *logRecorder) bool {
	logs.mu.Lock()
	defer logs.mu.Unlock()
	for i := range logs.records {
		rec := logs.records[i]
		if rec.Message != "handler failed" {
			continue
		}
		found := false
		rec.Attrs(func(a slog.Attr) bool {
			if err, ok := a.Value.Any().(error); ok && a.Key == "err" && errors.Is(err, context.DeadlineExceeded) {
				found = true
			}
			return !found
		})
		if found {
			return true
		}
	}
	return false
}
