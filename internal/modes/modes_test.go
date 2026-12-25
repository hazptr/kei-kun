package modes_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/modes"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const guild = snowflake.ID(1215000000000000001)

// TestRuns: SaveRuns records each module's run per guild, and a module saved again in the same
// mode, built the same, keeps its first start; a change of mode or of built starts it anew.
func TestRuns(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	if runs, err := modes.Runs(t.Context(), pool, guild); err != nil || len(runs) != 0 {
		t.Fatalf("no runs: %v, %v", runs, err)
	}
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	save := func(runs ...modes.Run) {
		t.Helper()
		if err := modes.SaveRuns(t.Context(), pool, guild, runs); err != nil {
			t.Fatal(err)
		}
	}
	save(
		modes.Run{Module: "antispam", Mode: core.ModeShadow, Built: true, StartedAt: t0},
		modes.Run{Module: "tags", Mode: core.ModeOn, Built: true, StartedAt: t0},
		modes.Run{Module: "levels", Mode: core.ModeOn, Built: false, StartedAt: t0},
	)
	if err := modes.SaveRuns(t.Context(), pool, guild+1, []modes.Run{{Module: "antispam", Mode: core.ModeOn, Built: true, StartedAt: t0}}); err != nil {
		t.Fatal(err)
	}
	save(
		modes.Run{Module: "antispam", Mode: core.ModeShadow, Built: true, StartedAt: t1}, // same: kept
		modes.Run{Module: "tags", Mode: core.ModeOff, Built: false, StartedAt: t1},       // mode changed
		modes.Run{Module: "levels", Mode: core.ModeOn, Built: true, StartedAt: t1},       // built changed
	)
	runs, err := modes.Runs(t.Context(), pool, guild)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]modes.Run{
		"antispam": {Module: "antispam", Mode: core.ModeShadow, Built: true, StartedAt: t0},
		"tags":     {Module: "tags", Mode: core.ModeOff, Built: false, StartedAt: t1},
		"levels":   {Module: "levels", Mode: core.ModeOn, Built: true, StartedAt: t1},
	}
	if len(runs) != len(want) {
		t.Fatalf("runs = %+v", runs)
	}
	for name, w := range want {
		r := runs[name]
		if r.Module != w.Module || r.Mode != w.Mode || r.Built != w.Built || !r.StartedAt.Equal(w.StartedAt) {
			t.Errorf("%s = %+v, want %+v", name, r, w)
		}
	}
	if err := modes.SaveRuns(t.Context(), pool, guild, []modes.Run{{Module: "x", Mode: "loud"}}); err == nil {
		t.Error("a mode the table doesn't take saved")
	}
}

// TestNeedsResume: a module resumes after a run that wasn't built (Off or Down) or none.
func TestNeedsResume(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		last modes.Run
		ok   bool
		want bool
	}{
		{modes.Run{}, false, true},
		{modes.Run{Mode: core.ModeOff}, true, true},
		{modes.Run{Mode: core.ModeOn}, true, true},
		{modes.Run{Mode: core.ModeOn, Built: true}, true, false},
		{modes.Run{Mode: core.ModeShadow, Built: true}, true, false},
	} {
		if got := modes.NeedsResume(tt.last, tt.ok); got != tt.want {
			t.Errorf("NeedsResume(%+v, %v) = %v", tt.last, tt.ok, got)
		}
	}
}

// recordingClient is a rest.Client recording the method of each request it sends; a response
// reads as an empty object.
type recordingClient struct {
	rest.Client
	mu   sync.Mutex
	sent []string
}

func (c *recordingClient) Do(endpoint *rest.CompiledEndpoint, _, rsBody any, _ ...rest.RequestOpt) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, endpoint.Endpoint.Method)
	if rsBody == nil {
		return nil
	}
	return json.Unmarshal([]byte("{}"), rsBody)
}

// TestShadowREST: the Shadow client sends reads through the inner client and refuses every
// write with ErrShadow, sending nothing.
func TestShadowREST(t *testing.T) {
	t.Parallel()
	inner := &recordingClient{}
	r := modes.ShadowREST(inner, slog.New(slog.DiscardHandler))
	if _, err := r.GetMember(guild, 2); err != nil {
		t.Errorf("read: %v", err)
	}
	writes := map[string]error{
		"create message": func() error { _, err := r.CreateMessage(3, discord.MessageCreate{Content: "x"}); return err }(),
		"delete message": r.DeleteMessage(3, 4),
		"ban":            r.AddBan(guild, 2, 0),
		"remove member":  r.RemoveMember(guild, 2),
		"add role":       r.AddMemberRole(guild, 2, 5),
		"update member": func() error {
			_, err := r.UpdateMember(guild, 2, discord.MemberUpdate{})
			return err
		}(),
	}
	for name, err := range writes {
		if !errors.Is(err, modes.ErrShadow) {
			t.Errorf("%s: %v, want ErrShadow", name, err)
		}
	}
	if !slices.Equal(inner.sent, []string{http.MethodGet}) {
		t.Errorf("sent %q, want the read only", inner.sent)
	}
}

// posts records what ShadowPoster passes on, by channel.
type posts struct {
	mu    sync.Mutex
	posts []snowflake.ID
	edits []snowflake.ID
}

func (p *posts) Enqueue(_ context.Context, ch snowflake.ID, _ logpost.Post) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts = append(p.posts, ch)
}

func (p *posts) EnqueueEdit(_ context.Context, ch snowflake.ID, _ logpost.Edit) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.edits = append(p.edits, ch)
}

func (p *posts) EditNow(ctx context.Context, ch, _ snowflake.ID, _ discord.MessageUpdate) error {
	p.EnqueueEdit(ctx, ch, logpost.Edit{})
	return nil
}

// sharedSource is a shared settings source whose mod log can change.
type sharedSource struct {
	mu  sync.Mutex
	mod snowflake.ID
}

func (s *sharedSource) Current() core.Shared {
	s.mu.Lock()
	defer s.mu.Unlock()
	return core.Shared{Logs: core.LogChannels{Mod: s.mod}}
}

func (s *sharedSource) set(mod snowflake.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mod = mod
}

// TestShadowPoster: posts and edits reach the mod log as shared names it at the call, and no
// other channel; with no mod log nothing passes.
func TestShadowPoster(t *testing.T) {
	t.Parallel()
	inner := &posts{}
	src := &sharedSource{mod: 5}
	p := modes.NewShadowPoster(inner, src, slog.New(slog.DiscardHandler))
	ctx := t.Context()
	p.Enqueue(ctx, 5, logpost.Post{})
	p.Enqueue(ctx, 9, logpost.Post{}) // the message log
	p.EnqueueEdit(ctx, 5, logpost.Edit{})
	p.EnqueueEdit(ctx, 6, logpost.Edit{})
	if err := p.EditNow(ctx, 5, 1, discord.MessageUpdate{}); err != nil {
		t.Error(err)
	}
	if err := p.EditNow(ctx, 9, 1, discord.MessageUpdate{}); !errors.Is(err, modes.ErrShadow) {
		t.Errorf("edit outside the mod log: %v, want ErrShadow", err)
	}
	src.set(6)
	p.Enqueue(ctx, 5, logpost.Post{})
	p.Enqueue(ctx, 6, logpost.Post{})
	src.set(0)
	p.Enqueue(ctx, 0, logpost.Post{})
	p.Enqueue(ctx, 6, logpost.Post{})
	if !slices.Equal(inner.posts, []snowflake.ID{5, 6}) || !slices.Equal(inner.edits, []snowflake.ID{5, 5}) {
		t.Errorf("passed posts %v, edits %v", inner.posts, inner.edits)
	}
}

// TestStartEmbed: one field per change, its module and old and new mode, with who saved it and
// when where known; at most 25 fields; every text from the catalog in en-XA.
func TestStartEmbed(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	changes := []modes.Change{
		{Module: "antispam", From: core.ModeOn, To: core.ModeShadow, By: 42, At: at},
		{Module: "tags", From: core.ModeOff, To: core.ModeOn, At: at},
		{Module: "levels", From: core.ModeOn, To: core.ModeOff},
	}
	e := modes.StartEmbed(i18ntest.Catalog(t).Printer(), changes)
	got := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		got = append(got, f.Name+": "+f.Value)
	}
	when := fmt.Sprintf("<t:%d:R>", at.Unix())
	want := []string{
		"antispam: On → Shadow · <@42> · " + when,
		"tags: Off → On · " + when,
		"levels: On → Off",
	}
	if e.Title != "Features changed" || !slices.Equal(got, want) {
		t.Errorf("embed %q: %q, want %q", e.Title, got, want)
	}

	many := make([]modes.Change, 30)
	for i := range many {
		many[i] = modes.Change{Module: "m", From: core.ModeOff, To: core.ModeOn}
	}
	if e := modes.StartEmbed(i18ntest.Catalog(t).Printer(), many); len(e.Fields) != 25 {
		t.Errorf("%d fields, want 25", len(e.Fields))
	}

	pseudo := modes.StartEmbed(i18ntest.Pseudo(t), changes)
	texts := make([]string, 0, 1+len(pseudo.Fields))
	texts = append(texts, pseudo.Title)
	for _, f := range pseudo.Fields {
		texts = append(texts, f.Value)
	}
	for _, s := range texts {
		if !strings.ContainsRune(s, '⟦') {
			t.Errorf("en-XA: %q not from the catalog", s)
		}
	}
}
