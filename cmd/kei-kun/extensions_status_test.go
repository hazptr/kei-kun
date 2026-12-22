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
	"github.com/hazptr/kei-kun/internal/extannounce"
	"github.com/hazptr/kei-kun/internal/extannounce/extannouncetest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/status"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestExtensionsStatusRows: ten failing repositories with the longest names and errors, ten
// waiting channels, every character one escaping doubles, and every host counter at its largest
// still give extensions and extannounce /status rows that /status doesn't cut, each ending its
// fields with "and N more" (ADR 0010 §10, ADR 0017 §7).
func TestExtensionsStatusRows(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := extindex.DefaultSettings()
	a := extannounce.Settings{Enabled: true}
	const guild = 42
	for i := range 10 {
		u := fmt.Sprintf("https://r%d.example/index.json", i)
		s.Repositories = append(s.Repositories, extindex.Repository{URL: u, Link: extindex.LinkNone})
		a.Routes = append(a.Routes, extannounce.Route{URL: u, Channel: snowflake.ID(1<<63 - 1 - i)})
		extindextest.Failing(t, pool, guild, u, extindextest.Feed{
			Failures: 1 << 30, LastError: strings.Repeat("_", 200), NextAt: now.Add(6 * time.Hour),
			RepoName:   strings.Repeat("*", 100),
			BadEntries: `{"entries":20000,"pkg":20000,"code":20000,"duplicate":20000,"content":20000,"source":1073741824}`,
		})
		// Each repository's channel waiting on its next post.
		extannouncetest.Waiting(t, pool, guild, int64(i+1), u, now.Add(time.Hour), 1<<30, "not a text or announcement channel")
	}
	clock := func() time.Time { return now }
	log := slog.New(slog.DiscardHandler)
	idx := extindex.New(core.Fixed(s), nil, pool, guild, nil, clock, log)
	ann := extannounce.New(core.Fixed(a), pool, guild, idx, nil, nil, nil, clock, log)
	host := core.HostStats{
		Handled: math.MaxInt64, Errors: math.MaxInt64, Panics: math.MaxInt64, Queued: math.MaxInt64,
		Dropped: math.MaxInt64, Discarded: math.MaxInt64, JobRestarts: math.MaxInt64,
	}
	e := status.Embed(i18ntest.Catalog(t).Printer(), "v", now, 0, []core.ModuleHealth{
		{Module: extindex.Name, Health: idx.Health(t.Context()), Host: host},
		{Module: extannounce.Name, Health: ann.Health(t.Context()), Host: host},
	}, nil)
	for _, name := range []string{extindex.Name, extannounce.Name} {
		var value string
		for _, f := range e.Fields {
			if f.Name == name {
				value = f.Value
			}
		}
		if value == "" {
			t.Fatalf("no %s field in %+v", name, e.Fields)
		}
		if n := utf8.RuneCountInString(value); n > 1024 || strings.HasSuffix(value, "…") {
			t.Errorf("%s row cut by /status (%d runes):\n%s", name, n, value)
		}
		if !strings.Contains(value, " more\n") || !strings.Contains(value, "Job restarts: ") {
			t.Errorf("%s row =\n%s", name, value)
		}
	}
}
