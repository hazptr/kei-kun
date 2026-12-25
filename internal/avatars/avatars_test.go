package avatars

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazptr/kei-kun/internal/card"
)

func newTest(cdn *fakeCDN, now func() time.Time) *Fetcher {
	return New(cdn, "test", now, slog.New(slog.DiscardHandler))
}

// TestAvatarsKept: an avatar is fetched once at each size and kept until it expires; a failed one
// is left alone for a minute.
func TestAvatarsKept(t *testing.T) {
	t.Parallel()
	clk, cdn := newClock(), &fakeCDN{}
	a := newTest(cdn, clk.now)
	get := func(path string, px int) bool { return a.Get(t.Context(), []string{path}, px)[0] != nil }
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

// TestAsked: the smallest size the CDN has for what is drawn is asked for. An avatar fills its square; an
// emoji is whole in it, with nothing around it.
func TestAsked(t *testing.T) {
	t.Parallel()
	cdn := &fakeCDN{serve: func(*http.Request) (*http.Response, error) { return pngAnswer(widePNG()), nil }}
	a := newTest(cdn, newClock().now)
	corner := func(path string, px int) uint8 { return a.Get(t.Context(), []string{path}, px)[0].Pix[3] }
	if corner("guilds/1/users/2/avatars/a_1", card.AvatarPx) != 0xff {
		t.Error("an avatar doesn't fill its square")
	}
	if corner("emojis/77", 64) != 0 {
		t.Error("an emoji is cropped")
	}
	want := []string{
		"https://cdn.discordapp.com/guilds/1/users/2/avatars/a_1.png?size=256", "https://cdn.discordapp.com/emojis/77.png?size=64",
	}
	if got := cdn.asked(); !slices.Equal(got, want) {
		t.Errorf("asked for %q, want %q", got, want)
	}
}

// widePNG is a one-colour picture twice as wide as high.
func widePNG() []byte { return onePNG(64, 32) }

// TestAvatarsRefused: a path that is no avatar's is never asked for; a status other than 200, a
// body too large, and what isn't a small PNG are no avatar.
func TestAvatarsRefused(t *testing.T) {
	t.Parallel()
	cdn := &fakeCDN{}
	a := newTest(cdn, newClock().now)
	for _, p := range []string{"", "avatars/1/../../x", "avatars/x/aa", "emojis/", "emojis/x", "emojis/1/2", "avatars/1/a?b", "/avatars/1/aa", "guilds/1/avatars/aa"} {
		if a.Get(t.Context(), []string{p}, 64)[0] != nil || len(cdn.asked()) != 0 {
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
		if a.Get(t.Context(), []string{fmt.Sprintf("guilds/1/users/2/avatars/a%d", i)}, 64)[0] != nil {
			t.Errorf("answer %d gave an avatar", i)
		}
		if len(cdn.asked()) != 1 {
			t.Errorf("answer %d not asked for", i)
		}
	}
}

// TestFileLimit: a picture's file may have maxAvatarBytes and not one more, whether or not the CDN says
// how many it has.
func TestFileLimit(t *testing.T) {
	t.Parallel()
	cdn := &fakeCDN{}
	a := newTest(cdn, newClock().now)
	file := make([]byte, maxAvatarBytes+1)
	copy(file, plainPNG(64)) // a decoder stops where the picture ends
	for i, c := range []struct {
		size  int
		known bool
		want  bool
	}{{maxAvatarBytes, true, true}, {maxAvatarBytes, false, true}, {maxAvatarBytes + 1, true, false}, {maxAvatarBytes + 1, false, false}} {
		cdn.serve = func(*http.Request) (*http.Response, error) {
			resp := pngAnswer(file[:c.size])
			if !c.known {
				resp.ContentLength = -1
			}
			return resp, nil
		}
		if got := a.Get(t.Context(), []string{fmt.Sprintf("avatars/%d/aa", i)}, 64)[0] != nil; got != c.want {
			t.Errorf("%d bytes, length known %v: picture %v, want %v", c.size, c.known, got, c.want)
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
		a := newTest(cdn, time.Now)
		paths := make([]string, 0, 12)
		for i := range 11 {
			paths = append(paths, fmt.Sprintf("avatars/%d/aa", i))
		}
		paths = append(paths, "avatars/11/slow")
		start := time.Now()
		got := a.Get(t.Context(), paths, 64)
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
		if a.Get(ctx, []string{"avatars/20/slow"}, 64)[0] != nil {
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
		a := newTest(cdn, time.Now)
		paths := make([]string, 10)
		for i := range paths {
			paths[i] = fmt.Sprintf("avatars/%d/aa", i)
		}
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				for i, img := range a.Get(t.Context(), paths, 64) {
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
		wg.Go(func() { a.Get(ctx, []string{"avatars/20/aa"}, 64) })
		synctest.Wait()
		wg.Go(func() {
			if a.Get(t.Context(), []string{"avatars/20/aa"}, 64)[0] == nil {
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
		a := newTest(cdn, time.Now)
		kept := func(path string) bool {
			_, ok := a.load(avatarKey{path, 64})
			return ok
		}
		slow := make([]string, maxAvatarFetches)
		for i := range slow {
			slow[i] = fmt.Sprintf("avatars/%d/slow", i)
		}
		var wg sync.WaitGroup
		wg.Go(func() { a.Get(t.Context(), slow, 64) })
		synctest.Wait()
		time.Sleep(200 * time.Millisecond) // the slots come free with 200 ms left
		if a.Get(t.Context(), []string{"avatars/20/aa"}, 64)[0] != nil {
			t.Error("an avatar in no time")
		}
		wg.Wait()
		if len(cdn.asked()) != maxAvatarFetches+1 || kept("avatars/20/aa") {
			t.Error("the queued avatar wasn't asked for late, or is kept as failed")
		}
		if !kept(slow[0]) {
			t.Error("a slow avatar isn't left alone")
		}
		wg.Go(func() { a.Get(t.Context(), []string{"avatars/20/aa"}, 64) })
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
	a := newTest(&fakeCDN{}, newClock().now)
	first := avatarKey{"avatars/0/aa", card.AvatarPx}
	for i := range 200 {
		a.Get(t.Context(), []string{first.path, fmt.Sprintf("avatars/%d/aa", i)}, card.AvatarPx)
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

// clock is a manual clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeCDN answers avatar requests: with serve when set, else a plain avatar.
type fakeCDN struct {
	mu    sync.Mutex
	urls  []string
	serve func(r *http.Request) (*http.Response, error)
}

func (f *fakeCDN) Do(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.urls = append(f.urls, r.URL.String())
	serve := f.serve
	f.mu.Unlock()
	if serve != nil {
		return serve(r)
	}
	return pngAnswer(plainPNG(64)), nil
}

// asked returns the URLs asked for since the last call.
func (f *fakeCDN) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.urls
	f.urls = nil
	return out
}

func pngAnswer(b []byte) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b)), ContentLength: int64(len(b))}
}

// plainPNG is a one-colour square of side px.
func plainPNG(px int) []byte { return onePNG(px, px) }

func onePNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Rect, image.NewUniform(color.RGBA{R: 200, G: 80, B: 40, A: 255}), image.Point{}, draw.Src)
	var b bytes.Buffer
	_ = png.Encode(&b, img) // into memory
	return b.Bytes()
}
