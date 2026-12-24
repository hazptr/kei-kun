package cases_test

import (
	"errors"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/cases/casestest"
	"github.com/hazptr/kei-kun/internal/db"
)

func dur(d time.Duration) *time.Duration { return &d }

func (e env) countRecent(tb testing.TB, q db.DBTX, guildID, targetID snowflake.ID, source string, window time.Duration) int {
	tb.Helper()
	n, err := e.svc.CountRecent(tb.Context(), q, guildID, targetID, source, window)
	if err != nil {
		tb.Fatal(err)
	}
	return n
}

func TestCountRecentWindow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const day = 24 * time.Hour
	for i, tc := range []struct {
		name    string
		opened  time.Duration // ago
		expires *time.Duration
		want    int
	}{
		{"opened within", 23 * time.Hour, nil, 1},
		{"opened before", 25 * time.Hour, nil, 0},
		{"expires later", 30 * day, dur(time.Hour), 1},
		{"expired within", 3 * day, dur(-23 * time.Hour), 1},
		{"expired before", 3 * day, dur(-25 * time.Hour), 0},
		{"expired before, opened within", time.Hour, dur(-25 * time.Hour), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			target := snowflake.ID(100 + i)
			c := e.create(t, cases.New{GuildID: 1, Action: "timeout", TargetID: target, ModeratorID: 6, Source: cases.SourceAntispam})
			casestest.Age(t, e.pool, c.ID, tc.opened, tc.expires)
			if got := e.countRecent(t, e.pool, 1, target, cases.SourceAntispam, day); got != tc.want {
				t.Errorf("count %d, want %d", got, tc.want)
			}
		})
	}
}

// TestCountRecentEdge runs in one transaction, so now() is one instant for the update and the
// count: a case ending exactly window ago is out, one microsecond later is in.
func TestCountRecentEdge(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const window = 15 * time.Minute
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	var guild snowflake.ID
	open := func(target snowflake.ID, opened time.Duration, expires *time.Duration) {
		c, err := e.svc.Create(t.Context(), tx, cases.New{GuildID: guild, Action: "warn", TargetID: target, ModeratorID: 6, Source: cases.SourceAntispam})
		if err != nil {
			t.Fatal(err)
		}
		casestest.Age(t, tx, c.ID, opened, expires)
	}
	const year = 365 * 24 * time.Hour // escalation_window's maximum
	for _, w := range []time.Duration{window, year} {
		guild = snowflake.ID(w) // one guild per window, so the rows don't mix
		open(10, w, nil)
		open(11, w-time.Microsecond, nil)
		open(12, w+time.Hour, dur(-w))
		open(13, w+time.Hour, dur(-w+time.Microsecond))
		for target, want := range map[snowflake.ID]int{10: 0, 11: 1, 12: 0, 13: 1} {
			if got := e.countRecent(t, tx, guild, target, cases.SourceAntispam, w); got != want {
				t.Errorf("window %v, member %d: count %d, want %d", w, target, got, want)
			}
		}
	}
}

func TestCountRecentFilters(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const window = time.Hour
	antispam := func(guild, target snowflake.ID) {
		e.create(t, cases.New{GuildID: guild, Action: "warn", TargetID: target, ModeratorID: 6, Source: cases.SourceAntispam})
	}
	antispam(1, 5)
	antispam(1, 5)
	antispam(1, 7)                                                                                              // another member
	antispam(2, 5)                                                                                              // another guild
	e.create(t, cases.New{GuildID: 1, Action: "warn", TargetID: 5, ModeratorID: 6})                             // a moderator's /warn
	e.create(t, cases.New{GuildID: 1, Action: "timeout", TargetID: 5, ModeratorID: 6, Source: cases.SourceBot}) // a moderator's /timeout
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO cases (guild_id, number, action, target_id, moderator_id, source, audit_entry_id)
VALUES (1, 100, 'ban', 5, 8, 'audit', 1)`); err != nil {
		t.Fatal(err)
	}
	// An undone case still counts.
	undone := e.create(t, cases.New{GuildID: 1, Action: "timeout", TargetID: 5, ModeratorID: 6, Source: cases.SourceAntispam})
	if _, err := e.pool.Exec(t.Context(), `UPDATE cases SET active = false WHERE id = $1`, undone.ID); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		guild, target snowflake.ID
		source        string
		want          int
	}{
		{1, 5, cases.SourceAntispam, 3},
		{1, 5, cases.SourceBot, 2},
		{1, 5, cases.SourceAudit, 1},
		{1, 7, cases.SourceAntispam, 1},
		{2, 5, cases.SourceAntispam, 1},
		{2, 7, cases.SourceAntispam, 0},
		{3, 5, cases.SourceAntispam, 0},
	} {
		if got := e.countRecent(t, e.pool, tc.guild, tc.target, tc.source, window); got != tc.want {
			t.Errorf("guild %d member %d source %q: count %d, want %d", tc.guild, tc.target, tc.source, got, tc.want)
		}
	}
}

func TestCountRecentRefuses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, w := range []time.Duration{time.Microsecond - 1, 0, -time.Minute} {
		if _, err := e.svc.CountRecent(t.Context(), e.pool, 1, 5, cases.SourceAntispam, w); err == nil {
			t.Errorf("window %v: no error", w)
		}
	}
	if _, err := e.svc.CountRecent(t.Context(), e.pool, 1, 5, cases.SourceAntispam, time.Microsecond); err != nil {
		t.Errorf("window 1µs: %v", err)
	}
	for _, src := range []string{"", "Antispam", "mod"} {
		if _, err := e.svc.CountRecent(t.Context(), e.pool, 1, 5, src, time.Hour); !errors.Is(err, cases.ErrUnknownSource) {
			t.Errorf("source %q: error %v, want ErrUnknownSource", src, err)
		}
		if src == "" {
			continue // Create's default, SourceBot
		}
		if _, err := e.svc.Create(t.Context(), e.pool, cases.New{GuildID: 1, Action: "warn", TargetID: 5, ModeratorID: 6, Source: src}); !errors.Is(err, cases.ErrUnknownSource) {
			t.Errorf("create with source %q: error %v, want ErrUnknownSource", src, err)
		}
	}
}

// TestLastWithin: the member's newest case of the action from any source, by the database's clock; one
// exactly the window ago is out. In one transaction, so now() is one instant.
func TestLastWithin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	open := func(guild, target snowflake.ID, action, source string, opened time.Duration) time.Time {
		c, err := e.svc.Create(t.Context(), tx, cases.New{GuildID: guild, Action: action, TargetID: target, ModeratorID: 6, Source: source})
		if err != nil {
			t.Fatal(err)
		}
		casestest.Age(t, tx, c.ID, opened, nil)
		if c, _, err = e.svc.ByID(t.Context(), tx, c.ID); err != nil {
			t.Fatal(err)
		}
		return c.CreatedAt
	}
	check := func(what string, target snowflake.ID, action string, want time.Time) {
		t.Helper()
		at, ok, err := e.svc.LastWithin(t.Context(), tx, 1, target, action, time.Minute)
		if err != nil || ok != !want.IsZero() || !at.Equal(want) {
			t.Errorf("%s: %v, %v, %v; want %v", what, at, ok, err, want)
		}
	}
	check("none", 10, "warn", time.Time{})
	open(1, 10, "warn", cases.SourceBot, time.Minute)
	open(1, 10, "kick", cases.SourceBot, 0)
	open(1, 11, "warn", cases.SourceBot, 0)
	open(2, 10, "warn", cases.SourceBot, 0)
	check("a minute ago, another action, member or server", 10, "warn", time.Time{})
	newest := open(1, 10, "warn", cases.SourceAntispam, time.Second)
	open(1, 10, "warn", cases.SourceDashboard, time.Minute-time.Microsecond)
	check("two within the window", 10, "warn", newest)
	if _, _, err := e.svc.LastWithin(t.Context(), e.pool, 1, 10, "warn", 0); err != nil {
		t.Error(err)
	}
}
