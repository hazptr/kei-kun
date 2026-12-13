package logpost_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// gatedRest holds the message with content "hold" until gate is closed, after saying so on
// started; every other call goes straight to the fake.
type gatedRest struct {
	*discordtest.Rest
	started, gate chan struct{}
}

func (g *gatedRest) CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	if mc.Content == "hold" {
		g.started <- struct{}{}
		<-g.gate
	}
	return g.Rest.CreateMessage(channelID, mc, opts...)
}

// sentLabels names each message sent: its content, or its embeds' titles joined by "+".
func sentLabels(r *discordtest.Rest) []string {
	var out []string
	for _, c := range r.Created() {
		if c.Message.Content != "" {
			out = append(out, c.Message.Content)
			continue
		}
		titles := make([]string, 0, len(c.Message.Embeds))
		for i := range c.Message.Embeds {
			titles = append(titles, c.Message.Embeds[i].Title)
		}
		out = append(out, strings.Join(titles, "+"))
	}
	return out
}

func titled(title string) logpost.Post {
	return logpost.Post{Embeds: []discord.Embed{{Title: title}}}
}

func first(title string) logpost.Post {
	p := titled(title)
	p.First = true
	return p
}

// TestFirstOrder: a First post goes ahead of the waiting posts, behind the message being sent
// and behind earlier First posts, and is never coalesced; the others keep their order and
// coalescing.
func TestFirstOrder(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	g := &gatedRest{Rest: r, started: make(chan struct{}, 1), gate: make(chan struct{})}
	p := logpost.New(g, fixedClock, slog.New(slog.DiscardHandler))
	jobCtx, cancelJob := context.WithCancel(t.Context())
	jobDone := make(chan struct{})
	go func() {
		defer close(jobDone)
		_ = p.Jobs()[0].Run(jobCtx)
	}()
	defer func() {
		cancelJob()
		<-jobDone
	}()

	p.Enqueue(t.Context(), 5, logpost.Post{Content: "hold"})
	<-g.started // "hold" is in flight
	p.Enqueue(t.Context(), 5, titled("e1"))
	p.Enqueue(t.Context(), 5, titled("e2"))
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "c"})
	p.Enqueue(t.Context(), 5, first("f1"))
	p.Enqueue(t.Context(), 5, titled("e3"))
	p.Enqueue(t.Context(), 5, first("f2"))
	p.Enqueue(t.Context(), 7, first("other channel"))
	close(g.gate)
	if err := p.Close(t.Context()); err != nil {
		t.Fatalf("Close = %v", err)
	}
	want := []string{"hold", "other channel", "f1", "f2", "e1+e2", "c", "e3"}
	got := sentLabels(r)
	// Channels send concurrently: compare channel 5's order on its own.
	var five []string
	for i, c := range r.Created() {
		if c.ChannelID == 5 {
			five = append(five, got[i])
		}
	}
	if !slices.Equal(five, slices.Delete(slices.Clone(want), 1, 2)) || len(got) != len(want) {
		t.Errorf("sent %q (channel 5: %q), want %q", got, five, want)
	}
}

// TestFirstPastBounds: First posts are admitted with the channel at 1000 posts and at 16 MiB, up
// to 4 waiting; the fifth is dropped with reason "first lane full"; the lane doesn't take the
// other posts' room, and sending gives its bytes back.
func TestFirstPastBounds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		fill func(p *logpost.Poster)
		full string
	}{
		{
			name: "count",
			fill: func(p *logpost.Poster) {
				for range 1000 {
					p.Enqueue(t.Context(), 5, logpost.Post{Content: "x"})
				}
			},
			full: "queue full",
		},
		{
			name: "bytes",
			fill: func(p *logpost.Poster) {
				big := strings.Repeat("x", logpost.MaxQueueBytes)
				p.Enqueue(t.Context(), 5, filePost(big, logpost.MaxQueueBytes-1024))
			},
			full: "queue size limit",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &discordtest.Rest{}
			p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
			tt.fill(p)
			filled := logpost.QueuedBytes(p, 5)
			p.Enqueue(t.Context(), 5, logpost.Post{Content: "over", Embeds: embeds(5)})
			if h := p.Health(t.Context()); field(h, "Dropped posts") != "1" || h.Detail != "dropping posts: "+tt.full {
				t.Fatalf("filled: %+v, want the next post dropped (%s)", h, tt.full)
			}
			var lane int
			for _, f := range []string{"f1", "f2", "f3", "f4"} {
				post := first(f)
				post.Embeds[0].Description = strings.Repeat("d", 4096)
				lane += logpost.Size(post)
				p.Enqueue(t.Context(), 5, post)
			}
			if h := p.Health(t.Context()); field(h, "Dropped posts") != "1" {
				t.Fatalf("after 4 First posts: %+v, want them admitted", h)
			}
			if got := logpost.QueuedBytes(p, 5); got != filled+lane {
				t.Errorf("queued %d bytes, want %d plus the lane's %d", got, filled, lane)
			}
			p.Enqueue(t.Context(), 5, first("f5"))
			if h := p.Health(t.Context()); field(h, "Dropped posts") != "2" || h.Detail != "dropping posts: first lane full" {
				t.Errorf("the fifth First post: %+v, want it dropped (first lane full)", h)
			}
			// The lane takes nothing from the other posts' bounds: still full, not fuller.
			p.Enqueue(t.Context(), 5, logpost.Post{Content: "over again", Embeds: embeds(5)})
			if h := p.Health(t.Context()); field(h, "Dropped posts") != "3" || h.Detail != "dropping posts: "+tt.full {
				t.Errorf("an ordinary post with the lane full: %+v, want %s", h, tt.full)
			}
			p.Flush(t.Context())
			if got := sentLabels(r); len(got) < 4 || !slices.Equal(got[:4], []string{"f1", "f2", "f3", "f4"}) {
				t.Errorf("sent %q…, want the First posts first", got[:min(len(got), 5)])
			}
			if got := logpost.QueuedBytes(p, 5); got != 0 {
				t.Errorf("after sending, %d bytes queued", got)
			}
			// Sent, the lane has room again.
			p.Enqueue(t.Context(), 5, first("again"))
			if h := p.Health(t.Context()); field(h, "Dropped posts") != "3" || field(h, "Queued posts") != "1" {
				t.Errorf("a First post after sending: %+v", h)
			}
		})
	}
}

// firstSized is a First post of embeds only, about n bytes by the queue's count.
func firstSized(title string, n int) logpost.Post {
	p := first(title)
	p.Embeds[0].Description = strings.Repeat("d", n-logpost.Size(p))
	return p
}

// TestFirstOnTopOfBounds: the lane sits on top of the bounds: with 4 First posts waiting, the
// channel still takes ordinary posts up to its full count and bytes.
func TestFirstOnTopOfBounds(t *testing.T) {
	t.Parallel()
	t.Run("count", func(t *testing.T) {
		t.Parallel()
		p := logpost.New(&discordtest.Rest{}, fixedClock, slog.New(slog.DiscardHandler))
		for range 999 {
			p.Enqueue(t.Context(), 5, logpost.Post{Content: "x"})
		}
		for i := range 4 {
			p.Enqueue(t.Context(), 5, first(string(rune('a'+i))))
		}
		p.Enqueue(t.Context(), 5, logpost.Post{Content: "1000th"})
		if h := p.Health(t.Context()); field(h, "Dropped posts") != "0" || field(h, "Queued posts") != "1004" {
			t.Errorf("the 1000th ordinary post with the lane full: %+v, want it admitted", h)
		}
		p.Enqueue(t.Context(), 5, logpost.Post{Content: "1001st"})
		if h := p.Health(t.Context()); field(h, "Dropped posts") != "1" || h.Detail != "dropping posts: queue full" {
			t.Errorf("the 1001st: %+v, want it dropped", h)
		}
	})
	t.Run("bytes", func(t *testing.T) {
		t.Parallel()
		p := logpost.New(&discordtest.Rest{}, fixedClock, slog.New(slog.DiscardHandler))
		big := strings.Repeat("x", logpost.MaxQueueBytes)
		p.Enqueue(t.Context(), 5, filePost(big, logpost.MaxQueueBytes-(8<<10)))
		for i := range 4 { // 80 KiB, more than the 8 KiB left
			p.Enqueue(t.Context(), 5, firstSized(string(rune('a'+i)), 20<<10))
		}
		p.Enqueue(t.Context(), 5, filePost(big, 4<<10))
		if h := p.Health(t.Context()); field(h, "Dropped posts") != "0" || field(h, "Queued posts") != "6" {
			t.Errorf("an ordinary post within the bytes left, the lane full: %+v, want it admitted", h)
		}
		p.Enqueue(t.Context(), 5, filePost(big, 8<<10))
		if h := p.Health(t.Context()); field(h, "Dropped posts") != "1" || h.Detail != "dropping posts: queue size limit" {
			t.Errorf("one past the bytes left: %+v, want it dropped", h)
		}
	})
}

// TestFirstAccountingReturned: sending First posts gives back their count and bytes in the
// lane's own accounting, so the ordinary bounds afterwards are exactly as before.
func TestFirstAccountingReturned(t *testing.T) {
	t.Parallel()
	p := logpost.New(&discordtest.Rest{}, fixedClock, slog.New(slog.DiscardHandler))
	for i := range 4 {
		p.Enqueue(t.Context(), 5, firstSized(string(rune('a'+i)), 20<<10))
	}
	p.Flush(t.Context())

	big := strings.Repeat("x", logpost.MaxQueueBytes)
	p.Enqueue(t.Context(), 5, filePost(big, logpost.MaxQueueBytes-(8<<10)))
	p.Enqueue(t.Context(), 5, filePost(big, 16<<10))
	if h := p.Health(t.Context()); field(h, "Dropped posts") != "1" || h.Detail != "dropping posts: queue size limit" {
		t.Errorf("a post past 16 MiB after the lane was sent: %+v, want it dropped", h)
	}
	p.Flush(t.Context())
	for range 1001 {
		p.Enqueue(t.Context(), 5, logpost.Post{Content: "x"})
	}
	if h := p.Health(t.Context()); field(h, "Dropped posts") != "2" || field(h, "Queued posts") != "1000" {
		t.Errorf("1001 posts after the lane was sent: %+v, want 1000 queued and one dropped", h)
	}
}

// TestFirstSizeCap: a First post is text only and at most 32 KiB; one with a file or larger is
// dropped, counted, with its reason.
func TestFirstSizeCap(t *testing.T) {
	t.Parallel()
	p := logpost.New(&discordtest.Rest{}, fixedClock, slog.New(slog.DiscardHandler))
	at := logpost.Post{Content: strings.Repeat("c", logpost.MaxFirstBytes-logpost.PostOverhead), First: true}
	if n := logpost.Size(at); n != logpost.MaxFirstBytes {
		t.Fatalf("size %d, want %d", n, logpost.MaxFirstBytes)
	}
	p.Enqueue(t.Context(), 5, at)
	if h := p.Health(t.Context()); field(h, "Dropped posts") != "0" || field(h, "Queued posts") != "1" {
		t.Errorf("a First post of exactly 32 KiB: %+v, want it admitted", h)
	}
	over := at
	over.Content += "c"
	p.Enqueue(t.Context(), 5, over)
	if h := p.Health(t.Context()); field(h, "Dropped posts") != "1" || h.Detail != "dropping posts: first post too large" {
		t.Errorf("one byte over: %+v", h)
	}
	withFile := first("f")
	withFile.Files = []*discord.File{discord.NewFile("a.txt", "", strings.NewReader("x"))}
	p.Enqueue(t.Context(), 5, withFile)
	if h := p.Health(t.Context()); field(h, "Dropped posts") != "2" || h.Detail != "dropping posts: first post with files" {
		t.Errorf("with a file: %+v", h)
	}
}

// TestFirstStillRefused: a cancelled context and a closed Poster drop a First post like any other.
func TestFirstStillRefused(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	p.Enqueue(cancelled, 5, first("cancelled"))
	if h := p.Health(t.Context()); h.Detail != "dropping posts: context cancelled" {
		t.Errorf("cancelled: %+v", h)
	}
	if err := p.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.Enqueue(t.Context(), 5, first("closed"))
	if h := p.Health(t.Context()); field(h, "Dropped posts") != "2" || h.Detail != "dropping posts: closed" ||
		h.State != core.StateDegraded || len(r.Created()) != 0 {
		t.Errorf("closed: %+v, sent %d", h, len(r.Created()))
	}
}

// TestFirstAllowList: only logpost and the files in its allow-list set First, as a composite
// literal's key (First:), by assignment (.First =) or through a pointer (&x.First); every
// allow-listed file exists.
func TestFirstAllowList(t *testing.T) {
	t.Parallel()
	// The files outside logpost that may set Post.First: the notices of dropped protected work
	// (ADR 0014, G5 and G17), each with the slice that added it. A new writer is a reviewed
	// change to this list.
	allowed := map[string]string{
		"internal/antispam/dropnotice.go": "G5b, anti-spam's notice of dropped actions",
		"internal/modlog/dropnotice.go":   "G17, modlog's notice of missed events",
	}
	const repo = "../.."
	for f, why := range allowed {
		if _, err := os.Stat(filepath.Join(repo, f)); err != nil {
			t.Errorf("allow-listed %s (%s): %v", f, why, err)
		}
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repo, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch rel {
			case ".git", "web", "private-docs", "internal/logpost":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || allowed[rel] != "" {
			return nil
		}
		actionq := strings.HasPrefix(rel, "internal/actionq/") // where PauseConfig is unqualified
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		// actionq.PauseConfig literals (their types elided inside a slice or map of them too) and
		// their keys, whose First is a route's first pause.
		pauses := map[ast.Node]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			var at token.Pos
			switch n := n.(type) {
			case *ast.CompositeLit:
				if pauseConfig(n.Type, actionq) || n.Type == nil && pauses[n] {
					for _, e := range n.Elts {
						pauses[e] = true
					}
				}
				if pauseConfig(elemType(n.Type), actionq) {
					for _, e := range n.Elts {
						if kv, ok := e.(*ast.KeyValueExpr); ok {
							e = kv.Value
						}
						pauses[e] = true
					}
				}
			case *ast.KeyValueExpr:
				if id, ok := n.Key.(*ast.Ident); ok && id.Name == "First" && !pauses[n] {
					at = n.Pos()
				}
			case *ast.UnaryExpr:
				if s, ok := n.X.(*ast.SelectorExpr); ok && n.Op == token.AND && s.Sel.Name == "First" {
					at = n.Pos()
				}
			case *ast.AssignStmt:
				for _, l := range n.Lhs {
					if s, ok := l.(*ast.SelectorExpr); ok && s.Sel.Name == "First" {
						at = n.Pos()
					}
				}
			}
			if at.IsValid() {
				t.Errorf("%s sets First outside logpost and its allow-list", fset.Position(at))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
}

// elemType is the element type of a slice, array or map type, nil for any other.
func elemType(typ ast.Expr) ast.Expr {
	switch typ := typ.(type) {
	case *ast.ArrayType:
		return typ.Elt
	case *ast.MapType:
		return typ.Value
	}
	return nil
}

// pauseConfig reports whether a composite literal's type is actionq.PauseConfig (ADR 0014 G3),
// whose First is a route's first pause, not Post.First; set it only in such a literal (a nil
// type is none). The bare PauseConfig counts only inside actionq (inActionq).
func pauseConfig(typ ast.Expr, inActionq bool) bool {
	switch typ := typ.(type) {
	case *ast.Ident:
		return inActionq && typ.Name == "PauseConfig"
	case *ast.SelectorExpr:
		x, ok := typ.X.(*ast.Ident)
		return ok && x.Name == "actionq" && typ.Sel.Name == "PauseConfig"
	}
	return false
}
