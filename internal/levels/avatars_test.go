package levels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazptr/kei-kun/internal/levels/internal/card"
)

func newTestAvatars(cdn *fakeCDN, now func() time.Time) *avatars {
	return newAvatars(cdn, "test", now, slog.New(slog.DiscardHandler))
}

// TestAvatarsKept: an avatar is fetched once at each size and kept until it expires; a failed one
// is left alone for a minute.
func TestAvatarsKept(t *testing.T) {
	t.Parallel()
	clk, cdn := newClock(), &fakeCDN{}
	a := newTestAvatars(cdn, clk.now)
	get := func(path string, px int) bool { return a.get(t.Context(), []string{path}, px)[0] != nil }
	for range 2 {
		if !get("avatars/1/aa", card.AvatarPx) {
			t.Fatal("no avatar")
		}
	}
	if n := len(cdn.asked()); n != 1 {
		t.Errorf("%d fetches of one avatar, want 1", n)
	}
	if !get("avatars/1/aa", card.BoardAvatarPx) || len(cdn.asked()) != 1 {
		t.Error("another size not fetched")
	}
	clk.add(avatarKept)
	if !get("avatars/1/aa", card.AvatarPx) || len(cdn.asked()) != 1 {
		t.Error("an expired avatar not fetched again")
	}

	cdn.serve = func(*http.Request) (*http.Response, error) { return nil, errors.New("down") }
	for range 2 {
		if get("avatars/2/bb", card.AvatarPx) {
			t.Error("an avatar from a CDN that is down")
		}
	}
	if n := len(cdn.asked()); n != 1 {
		t.Errorf("%d tries of a failing avatar, want 1", n)
	}
	cdn.serve = nil
	clk.add(avatarRetry)
	if !get("avatars/2/bb", card.AvatarPx) {
		t.Error("not tried again after a minute")
	}
}

// TestAvatarsRefused: a path that is no avatar's is never asked for; a status other than 200, a
// body too large, and what isn't a small PNG are no avatar.
func TestAvatarsRefused(t *testing.T) {
	t.Parallel()
	cdn := &fakeCDN{}
	a := newTestAvatars(cdn, newClock().now)
	for _, p := range []string{"", "avatars/1/../../x", "avatars/x/aa", "emojis/1", "avatars/1/a?b", "/avatars/1/aa", "guilds/1/avatars/aa"} {
		if a.get(t.Context(), []string{p}, 64)[0] != nil || len(cdn.asked()) != 0 {
			t.Errorf("%q asked for", p)
		}
	}
	for i, answer := range []func() *http.Response{
		func() *http.Response {
			return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: http.NoBody}
		},
		func() *http.Response { return pngAnswer(make([]byte, maxAvatarBytes+1)) },
		func() *http.Response {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, ContentLength: -1, Body: io.NopCloser(io.LimitReader(zeros{}, 1<<30))}
		},
		func() *http.Response { return pngAnswer([]byte("GIF89a")) },
		func() *http.Response { return pngAnswer(plainPNG(600)) },
		func() *http.Response { b := plainPNG(64); return pngAnswer(b[:len(b)/2]) },
	} {
		cdn.serve = func(*http.Request) (*http.Response, error) { return answer(), nil }
		if a.get(t.Context(), []string{fmt.Sprintf("guilds/1/users/2/avatars/a%d", i)}, 64)[0] != nil {
			t.Errorf("answer %d gave an avatar", i)
		}
		if len(cdn.asked()) != 1 {
			t.Errorf("answer %d not asked for", i)
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

// TestAvatarsWait: a page waits for slow avatars together, avatarWait at most, and keeps those
// that came; no more than maxAvatarFetches are asked for at once. A card given up leaves no
// failure behind.
func TestAvatarsWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var inFlight, most atomic.Int64
		cdn := &fakeCDN{serve: func(r *http.Request) (*http.Response, error) {
			n := inFlight.Add(1)
			defer inFlight.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			wait := 10 * time.Millisecond
			if bytes.Contains([]byte(r.URL.Path), []byte("slow")) {
				wait = time.Hour
			}
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-time.After(wait):
				return pngAnswer(plainPNG(16)), nil
			}
		}}
		a := newTestAvatars(cdn, time.Now)
		paths := make([]string, 0, 12)
		for i := range 11 {
			paths = append(paths, fmt.Sprintf("avatars/%d/aa", i))
		}
		paths = append(paths, "avatars/11/slow")
		start := time.Now()
		got := a.get(t.Context(), paths, 64)
		if d := time.Since(start); d != avatarWait {
			t.Errorf("waited %v, want %v", d, avatarWait)
		}
		for i, img := range got {
			if (img != nil) != (i != 11) {
				t.Errorf("avatar %d: %v", i, img != nil)
			}
		}
		if n := most.Load(); n != maxAvatarFetches {
			t.Errorf("%d at once, want %d", n, maxAvatarFetches)
		}

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Millisecond, cancel)
		if a.get(ctx, []string{"avatars/20/slow"}, 64)[0] != nil {
			t.Error("an avatar of a card given up")
		}
		if _, ok := a.load(avatarKey{"avatars/20/slow", 64}); ok {
			t.Error("a card given up left a failure")
		}
	})
}

// TestAvatarsShared: cards opened together fetch each avatar once between them, however slow the
// CDN, and all get it; when the card fetching one is given up, another takes over.
func TestAvatarsShared(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cdn := &fakeCDN{serve: func(r *http.Request) (*http.Response, error) {
			return slowly(r, 400*time.Millisecond)
		}}
		a := newTestAvatars(cdn, time.Now)
		paths := make([]string, 10)
		for i := range paths {
			paths[i] = fmt.Sprintf("avatars/%d/aa", i)
		}
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				for i, img := range a.get(t.Context(), paths, 64) {
					if img == nil {
						t.Errorf("avatar %d missing", i)
					}
				}
			})
		}
		wg.Wait()
		if n := len(cdn.asked()); n != len(paths) {
			t.Errorf("%d requests for %d avatars", n, len(paths))
		}

		ctx, cancel := context.WithCancel(t.Context())
		wg.Go(func() { a.get(ctx, []string{"avatars/20/aa"}, 64) })
		synctest.Wait()
		wg.Go(func() {
			if a.get(t.Context(), []string{"avatars/20/aa"}, 64)[0] == nil {
				t.Error("missing after the card fetching it was given up")
			}
		})
		synctest.Wait()
		cancel()
		wg.Wait()
		if n := len(cdn.asked()); n != 2 {
			t.Errorf("%d requests, want the one given up and its own", n)
		}
		if len(a.coming) != 0 {
			t.Errorf("%d fetches left", len(a.coming))
		}
	})
}

// TestAvatarsQueued: an avatar that ran out of time in the queue, or right after it, isn't kept as
// failed; one that took all the time itself is.
func TestAvatarsQueued(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cdn := &fakeCDN{}
		cdn.serve = func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/slow.png") {
				return slowly(r, time.Hour)
			}
			return slowly(r, avatarWait-100*time.Millisecond)
		}
		a := newTestAvatars(cdn, time.Now)
		kept := func(path string) bool {
			_, ok := a.load(avatarKey{path, 64})
			return ok
		}
		slow := make([]string, maxAvatarFetches)
		for i := range slow {
			slow[i] = fmt.Sprintf("avatars/%d/slow", i)
		}
		var wg sync.WaitGroup
		wg.Go(func() { a.get(t.Context(), slow, 64) })
		synctest.Wait()
		time.Sleep(200 * time.Millisecond) // the slots come free with 200 ms left
		if a.get(t.Context(), []string{"avatars/20/aa"}, 64)[0] != nil {
			t.Error("an avatar in no time")
		}
		wg.Wait()
		if len(cdn.asked()) != maxAvatarFetches+1 || kept("avatars/20/aa") {
			t.Error("the queued avatar wasn't asked for late, or is kept as failed")
		}
		if !kept(slow[0]) {
			t.Error("a slow avatar isn't left alone")
		}
		wg.Go(func() { a.get(t.Context(), []string{"avatars/20/aa"}, 64) })
		wg.Wait()
		if img, _ := a.load(avatarKey{"avatars/20/aa", 64}); img == nil {
			t.Error("not fetched by the next card")
		}
	})
}

// slowly answers r with a plain avatar after d.
func slowly(r *http.Request, d time.Duration) (*http.Response, error) {
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-time.After(d):
		return pngAnswer(plainPNG(16)), nil
	}
}

// TestAvatarsBound: the kept avatars stay within maxAvatarCache, the ones unused longest dropped.
func TestAvatarsBound(t *testing.T) {
	t.Parallel()
	a := newTestAvatars(&fakeCDN{}, newClock().now)
	first := avatarKey{"avatars/0/aa", card.AvatarPx}
	for i := range 200 {
		a.get(t.Context(), []string{first.path, fmt.Sprintf("avatars/%d/aa", i)}, card.AvatarPx)
		if a.bytes > maxAvatarCache {
			t.Fatalf("%d bytes kept", a.bytes)
		}
	}
	size := int64(card.AvatarPx * card.AvatarPx * 4)
	if want := maxAvatarCache / size; int64(len(a.kept)) != want || int64(a.used.Len()) != want || a.bytes != want*size {
		t.Errorf("%d kept, %d listed, %d bytes; want %d", len(a.kept), a.used.Len(), a.bytes, want)
	}
	if _, ok := a.load(first); !ok {
		t.Error("the one always used was dropped")
	}
}
