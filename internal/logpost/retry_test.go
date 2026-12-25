package logpost_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// failingRest fails the first fails messages with err, and keeps each try's content and file.
type failingRest struct {
	discordtest.Rest

	fails int
	err   error
	tries []string
}

func (r *failingRest) CreateMessage(_ snowflake.ID, mc discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	try := mc.Content
	for _, f := range mc.Files {
		b, err := io.ReadAll(f.Reader)
		if err != nil {
			return nil, err
		}
		try += "+" + string(b)
	}
	r.tries = append(r.tries, try)
	if len(r.tries) <= r.fails {
		return nil, r.err
	}
	return &discord.Message{ID: 1}, nil
}

func status(code int) error { return &rest.Error{Response: &http.Response{StatusCode: code}} }

// TestTriedAgain: a post that fails for the moment goes out once more, its file whole and ahead of the next
// post; one Discord refuses, or that fails twice, is given up.
func TestTriedAgain(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		fails int
		err   error
		want  []string
	}{
		"5xx once":     {1, status(http.StatusBadGateway), []string{"a+file", "a+file", "b"}},
		"5xx twice":    {2, status(http.StatusBadGateway), []string{"a+file", "a+file", "b"}},
		"out of time":  {1, context.DeadlineExceeded, []string{"a+file", "a+file", "b"}},
		"refused":      {1, status(http.StatusForbidden), []string{"a+file", "b"}},
		"another kind": {1, errors.New("boom"), []string{"a+file", "b"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := &failingRest{fails: tt.fails, err: tt.err}
				p := logpost.New(r, time.Now, slog.New(slog.DiscardHandler))
				posted := 0
				p.Enqueue(t.Context(), 5, logpost.Post{
					Content: "a", Files: []*discord.File{discord.NewFile("a.txt", "", strings.NewReader("file"))},
					OnPosted: func(context.Context, snowflake.ID) { posted++ },
				})
				p.Enqueue(t.Context(), 5, logpost.Post{Content: "b"})
				p.Flush(t.Context())
				if !slices.Equal(r.tries, tt.want) {
					t.Errorf("tries %q, want %q", r.tries, tt.want)
				}
				sent := tt.fails == 1 && len(tt.want) == 3
				if (posted == 1) != sent {
					t.Errorf("OnPosted called %d times, want it %v", posted, sent)
				}
				failed := p.Health(t.Context()).Queues[0].Failed
				if (failed == 0) != sent {
					t.Errorf("%d failed", failed)
				}
			})
		})
	}
}

// lostAnswer is Discord taking the first message, its answer lost.
type lostAnswer struct {
	discordtest.Rest

	tries int
}

func (r *lostAnswer) CreateMessage(channel snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	r.tries++
	msg, err := r.Rest.CreateMessage(channel, mc, opts...)
	if r.tries == 1 {
		return nil, status(http.StatusBadGateway)
	}
	return msg, err
}

// TestTriedAgainOnce: a post whose first try landed without an answer shows once, its ID known; the next
// post, the same text, is one of its own.
func TestTriedAgainOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &lostAnswer{}
		p := logpost.New(r, time.Now, slog.New(slog.DiscardHandler))
		var posted []snowflake.ID
		for range 2 {
			p.Enqueue(t.Context(), 5, logpost.Post{
				Content: "a", OnPosted: func(_ context.Context, id snowflake.ID) { posted = append(posted, id) },
			})
		}
		p.Flush(t.Context())
		if r.tries != 3 || !slices.Equal(posted, []snowflake.ID{1, 2}) {
			t.Errorf("%d tries, messages %v; want 3 and two messages", r.tries, posted)
		}
	})
}

// limit is a global reset until a time.
type limit struct{ at atomic.Pointer[time.Time] }

func (l *limit) Until() time.Time {
	if at := l.at.Load(); at != nil && at.After(time.Now()) {
		return *at
	}
	return time.Time{}
}

// TestHeldByGlobal: while a global reset longer than a message's time holds, no post is sent or lost.
func TestHeldByGlobal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		p := logpost.New(r, time.Now, slog.New(slog.DiscardHandler))
		global := &limit{}
		until := time.Now().Add(5 * time.Minute)
		global.at.Store(&until)
		p.HoldBy(global)
		ctx, cancel := context.WithCancel(t.Context())
		go func() { _ = p.Jobs()[0].Run(ctx) }()
		for range 300 {
			p.Enqueue(ctx, 5, logpost.Post{Content: "a"})
		}
		time.Sleep(4 * time.Minute)
		if n := len(r.Calls()); n != 0 {
			t.Errorf("%d calls while the reset holds", n)
		}
		time.Sleep(2 * time.Minute)
		if n := len(r.Created()); n != 300 {
			t.Errorf("%d posts after it, want all 300", n)
		}

		// A shutdown doesn't wait it out.
		again := time.Now().Add(5 * time.Minute)
		global.at.Store(&again)
		p.Enqueue(ctx, 5, logpost.Post{Content: "late"})
		cancel()
		end, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		if err := p.Close(end); err == nil || !strings.Contains(err.Error(), "1 log posts discarded") {
			t.Errorf("Close = %v, want the post discarded", err)
		}
	})
}
