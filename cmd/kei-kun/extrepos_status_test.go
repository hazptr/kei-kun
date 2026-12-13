package main

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extrepos"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/status"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestExtreposStatusRow: ten failing repositories with the longest names and errors, ten waiting
// channels, every character one escaping doubles, and every host counter at its largest still give a /status
// row that /status doesn't cut, ending its repositories with "and N more" (ADR 0010 §10).
func TestExtreposStatusRow(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := extrepos.DefaultSettings()
	s.Channel = 1
	const guild = 42
	for i := range 10 {
		u := fmt.Sprintf("https://r%d.example/index.json", i)
		s.Repositories = append(s.Repositories, extrepos.Repository{URL: u, Channel: snowflake.ID(1<<63 - 1 - i), Link: extrepos.LinkNone})
		_, err := pool.Exec(t.Context(), `INSERT INTO extrepo_feeds
			(guild_id, url, state, failures, last_error, next_at, repo_name, bad_entries)
			VALUES ($1, $2, 'invalid', $3, $4, $5, $6, $7)`,
			guild, u, 1<<30, strings.Repeat("_", 200), now.Add(6*time.Hour), strings.Repeat("*", 100),
			`{"entries":20000,"pkg":20000,"code":20000,"duplicate":20000,"content":20000,"source":1073741824}`)
		if err != nil {
			t.Fatal(err)
		}
		// Each repository's channel waiting on its next post.
		_, err = pool.Exec(t.Context(), `INSERT INTO extrepo_posts (guild_id, url, created_at, diff, next_at, attempts, last_error)
			VALUES ($1, $2, $3, '{"changes":[]}', $4, $5, 'not a text or announcement channel')`,
			guild, u, now, now.Add(time.Hour), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
	}
	m := extrepos.New(core.Fixed(s), pool, guild, nil, nil, nil, nil, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	host := core.HostStats{
		Handled: math.MaxInt64, Errors: math.MaxInt64, Panics: math.MaxInt64, Queued: math.MaxInt64,
		Dropped: math.MaxInt64, Discarded: math.MaxInt64, JobRestarts: math.MaxInt64,
	}
	e := status.Embed(i18ntest.Catalog(t).Printer(), "v", now, 0, []core.ModuleHealth{{Module: "extrepos", Health: m.Health(t.Context()), Host: host}})
	var value string
	for _, f := range e.Fields {
		if f.Name == "extrepos" {
			value = f.Value
		}
	}
	if value == "" {
		t.Fatalf("no extrepos field in %+v", e.Fields)
	}
	if n := utf8.RuneCountInString(value); n > 1024 || strings.HasSuffix(value, "…") {
		t.Errorf("row cut by /status (%d runes):\n%s", n, value)
	}
	if !strings.Contains(value, " more\n") || !strings.Contains(value, "Job restarts: ") {
		t.Errorf("row =\n%s", value)
	}
}
