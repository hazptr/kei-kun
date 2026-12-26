package cases_test

import (
	"errors"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/cases/casestest"
)

// TestCreateUnknownSource: a case is only opened from one of the sources.
func TestCreateUnknownSource(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, src := range []string{"Antispam", "mod"} {
		if _, err := e.svc.Create(t.Context(), e.pool, cases.New{GuildID: 1, Action: "warn", TargetID: 5, ModeratorID: 6, Source: src}); !errors.Is(err, cases.ErrUnknownSource) {
			t.Errorf("source %q: error %v, want ErrUnknownSource", src, err)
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
