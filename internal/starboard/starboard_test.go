package starboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestHealth: every state of the report, against testdata/health.golden.
func TestHealth(t *testing.T) {
	t.Parallel()
	var cases []healthtest.Case
	add := func(name string, change func(e *env)) {
		e := newEnv(t)
		change(e)
		cases = append(cases, healthtest.Case{Name: name, Health: e.m.Health(t.Context())})
	}
	add("nothing yet", func(*env) {})
	add("one up", func(e *env) {
		m := e.message(general, nil)
		e.stars(&m, 3)
		e.after(lookAfter)
	})
	add("no channel", func(e *env) { e.set.Change(func(s *Settings) { s.Channel = 0 }) })
	add("channel deleted", func(e *env) { e.set.Change(func(s *Settings) { s.Channel = uncached }) })
	add("can't send", func(e *env) {
		addChannel[discord.GuildTextChannel](t, e.client.Caches, board, 0, "best-of", overwrites(overwriteJSON(botRole, 0, discord.PermissionSendMessages)))
	})
	add("refused", func(e *env) { e.m.refused.Store(uint64(board)) })
	add("refused in an earlier channel", func(e *env) { e.m.refused.Store(uint64(general)) })
	add("limit reached, stars dropped", func(e *env) {
		for range maxHourly + 1 {
			e.m.hourly.take(e.clk.Now())
		}
		e.m.looks.dropped = 12
	})
	add("many wait", func(e *env) {
		for i := range 3 {
			e.m.looks.note(snowflake.ID(i+1), general, true, false, e.clk.Now(), 0)
		}
		e.clk.Advance(behindAfter + time.Second)
	})
	shut := func(e *env, extra string) {
		e.up(general, nil)
		e.up(forumPost, nil)
		addChannel[discord.GuildTextChannel](t, e.client.Caches, general, 0, "general", extra)
		e.after(sweepEvery)
	}
	add("channel closed", func(e *env) { shut(e, `,"nsfw":true`) })
	add("channel hidden", func(e *env) { shut(e, `,"flags":131072`) })
	add("before the server is cached", func(e *env) { e.client.Caches.RemoveGuild(discordtest.GuildID) })
	add("no database", func(e *env) { e.pool.Close() })
	healthtest.Golden(t, cases)
}

// TestJobs: the module on its own jobs: a star is looked at without anybody waking it.
func TestJobs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	looks := e.m.Jobs()[0]
	go func() { done <- looks.Run(ctx) }()
	m := e.message(general, nil)
	e.rest.SetReactions(m.ID, star, discord.MessageReactionTypeNormal, users(fan, 3)...)
	e.m.looks.note(m.ID, general, true, false, e.clk.Now(), 0)
	e.m.woken.Signal()
	for deadline := time.Now().Add(20 * time.Second); len(e.rest.Created()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never posted")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// TestSettings: the bounds of the settings.
func TestSettings(t *testing.T) {
	t.Parallel()
	many := make([]snowflake.ID, maxIgnored+1)
	for i := range many {
		many[i] = snowflake.ID(i + 1)
	}
	for _, tt := range []struct {
		name string
		s    Settings
		ok   bool
	}{
		{"defaults", DefaultSettings(), true},
		{"least", Settings{Needed: 1}, true},
		{"most", Settings{Needed: 50, Ignored: many[:maxIgnored]}, true},
		{"none needed", Settings{Needed: 0}, false},
		{"too many needed", Settings{Needed: 51}, false},
		{"too many ignored", Settings{Needed: 5, Ignored: many}, false},
	} {
		if err := tt.s.Validate(); (err == nil) != tt.ok {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

// TestLeftOut: the page names the channels left out, and of those only the ones the viewer sees; nothing of a
// starboard they can't see.
func TestLeftOut(t *testing.T) {
	t.Parallel()
	c := discordtest.Client(&discordtest.Rest{})
	seed(t, c.Caches, time.Now())
	page := NewPage(PageDeps{GuildID: discordtest.GuildID, Caches: c.Caches, Self: c})
	member := core.Member{UserID: fan}
	staff := core.Member{UserID: fan, RoleIDs: []snowflake.ID{staffRole}}
	admin := core.Member{UserID: fan, Permissions: discord.PermissionAdministrator}
	for _, tt := range []struct {
		name  string
		mem   core.Member
		query string
		want  []snowflake.ID
		code  int
	}{
		{"a member", member, "?channel=" + board.String(), []snowflake.ID{adults, deaf}, 0},
		{"staff", staff, "?channel=" + board.String(), []snowflake.ID{staffRoom, adults, deaf}, 0},
		{"an admin", admin, "?channel=" + board.String(), []snowflake.ID{staffRoom, adults, deaf}, 0},
		{"a staff starboard", staff, "?channel=" + staffRoom.String(), []snowflake.ID{adults, deaf}, 0},
		{"one the viewer can't see", member, "?channel=" + staffRoom.String(), nil, 0},
		{"a deleted one", admin, "?channel=" + uncached.String(), nil, 0},
		{"none", admin, "", nil, 0},
		{"not an ID", admin, "?channel=x", nil, http.StatusBadRequest},
		{"another parameter", admin, "?guild=5", nil, http.StatusBadRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := webapi.WithViewer(t.Context(), webapi.Viewer{UserID: tt.mem.UserID, Member: tt.mem})
			out, err := page.leftOut(httptest.NewRequestWithContext(ctx, http.MethodGet, PathLeftOut+tt.query, http.NoBody))
			if tt.code != 0 {
				we, ok := errors.AsType[*webapi.Error](err)
				if !ok || we.Status != tt.code {
					t.Fatalf("err %v, want %d", err, tt.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := make([]snowflake.ID, 0, len(out.Channels))
			for _, ch := range out.Channels {
				got = append(got, ch.ID)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("left out %v, want %v", got, tt.want)
			}
			if raw, err := json.Marshal(out); err != nil || len(tt.want) == 0 && string(raw) != `{"channels":[]}` {
				t.Errorf("%s %v", raw, err)
			}
		})
	}
	if s, err := webapi.Collect(page); err != nil || len(s.Endpoints) != 1 {
		t.Errorf("section %+v %v", s, err)
	}
}
