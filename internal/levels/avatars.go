package levels

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/hazptr/kei-kun/internal/addrfilter"
	"github.com/hazptr/kei-kun/internal/levels/internal/card"
	"github.com/hazptr/kei-kun/internal/outbound"
)

// The cards' avatars (ADR 0015's amendment of 2026-12-22): fetched from Discord's CDN through one
// outbound client, small PNGs only, a few at a time, each card waiting avatarWait at most; what
// isn't there by then is drawn as an initial.

const (
	// avatarHost is the one host fetched from.
	avatarHost = "cdn.discordapp.com"
	// avatarWait is how long one card waits for all its avatars.
	avatarWait = 1500 * time.Millisecond
	// maxAvatarBytes caps one avatar's file: a 256-pixel PNG is under 200 KiB.
	maxAvatarBytes = 512 << 10
	// maxAvatarFetches is how many are fetched and decoded at once, over all cards.
	maxAvatarFetches = 8
	// maxAvatarCache caps the decoded avatars kept: about 500 of a leaderboard's or 65 of a rank
	// card's.
	maxAvatarCache = 8 << 20
	// avatarKept is how long an avatar is kept: its path names its content, so this only frees
	// the ones not used again.
	avatarKept = time.Hour
	// avatarRetry is how long a failed one is left alone.
	avatarRetry = time.Minute
	// noAvatarSize is what a kept failure counts for in the cache's cap.
	noAvatarSize = 256
)

// NewHTTPClient is the module's outbound client, for avatars: Discord's CDN on port 443, the
// default filter, the host resolved first, no redirects.
func NewHTTPClient() *http.Client {
	return outbound.NewClient(outbound.Options{
		Hosts: []string{avatarHost}, Port443: true, Filter: addrfilter.New(addrfilter.Options{}), ResolveFirst: true,
	})
}

// httpDoer is the HTTP client avatars are fetched through: NewHTTPClient's in production.
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// avatarKey is an avatar at a size: its path on the CDN (people.Person's) and the side in pixels
// it is drawn from.
type avatarKey struct {
	path string
	px   int
}

// keptAvatar is a fetched avatar, nil for a failure, until a time.
type keptAvatar struct {
	key   avatarKey
	img   *image.RGBA
	until time.Time
}

func (k *keptAvatar) size() int64 {
	if k.img == nil {
		return noAvatarSize
	}
	return int64(len(k.img.Pix))
}

// avatars fetches avatars and keeps them. Create it with newAvatars; it is safe for concurrent
// use.
type avatars struct {
	client    httpDoer
	userAgent string
	now       func() time.Time
	log       *slog.Logger
	path      *regexp.Regexp
	slots     *semaphore.Weighted
	// withTimeout starts a card's wait (context.WithTimeout), so tests end it themselves.
	withTimeout func(context.Context, time.Duration) (context.Context, context.CancelFunc)

	mu    sync.Mutex
	kept  map[avatarKey]*list.Element // of *keptAvatar
	used  *list.List                  // the last used first
	bytes int64
	// coming are the avatars being fetched, each closed when that ends.
	coming map[avatarKey]chan struct{}
}

func newAvatars(client httpDoer, version string, now func() time.Time, log *slog.Logger) *avatars {
	return &avatars{
		client: client, userAgent: "kei-kun/" + version, now: now, log: log,
		path:  regexp.MustCompile(`^(avatars/\d+|guilds/\d+/users/\d+/avatars)/[A-Za-z0-9_]+$`),
		slots: semaphore.NewWeighted(maxAvatarFetches), withTimeout: context.WithTimeout,
		kept: map[avatarKey]*list.Element{}, used: list.New(), coming: map[avatarKey]chan struct{}{},
	}
}

// get returns the avatars at paths as squares of px pixels, in order; nil for "" (no avatar of
// their own), and for one that failed or didn't come within avatarWait.
func (a *avatars) get(ctx context.Context, paths []string, px int) []*image.RGBA {
	out := make([]*image.RGBA, len(paths))
	ctx, cancel := a.withTimeout(ctx, avatarWait)
	defer cancel()
	var wg sync.WaitGroup
	for i, p := range paths {
		if p == "" {
			continue
		}
		k := avatarKey{path: p, px: px}
		if img, ok := a.load(k); ok {
			out[i] = img
			continue
		}
		wg.Go(func() { out[i] = a.fetch(ctx, k) })
	}
	wg.Wait() // each ends by ctx's deadline
	return out
}

// fetch downloads and keeps k's avatar, or waits for the card already doing so; nil when it can't,
// which is kept for avatarRetry too, so a slow or missing one doesn't hold up the next card. One
// that ran out of time waiting its turn says nothing about the avatar and isn't kept.
func (a *avatars) fetch(ctx context.Context, k avatarKey) *image.RGBA {
	waited := false
	for {
		img, ok, coming := a.claim(k)
		if ok {
			return img
		}
		if coming == nil {
			break
		}
		waited = true
		select {
		case <-coming:
		case <-ctx.Done():
			return nil
		}
	}
	defer a.unclaim(k)
	if !a.slots.TryAcquire(1) {
		waited = true
		if a.slots.Acquire(ctx, 1) != nil { // ctx's end
			return nil
		}
	}
	defer a.slots.Release(1)
	img, err := a.download(ctx, k)
	switch {
	case err == nil:
		a.keep(&keptAvatar{key: k, img: img, until: a.now().Add(avatarKept)})
	case errors.Is(err, context.Canceled): // the card itself was given up
	case waited && errors.Is(err, context.DeadlineExceeded):
	default:
		a.log.WarnContext(ctx, "fetch avatar", slog.String("path", k.path), slog.Any("err", err))
		a.keep(&keptAvatar{key: k, until: a.now().Add(avatarRetry)})
	}
	return img
}

// claim returns k's kept avatar as load does; without one, the end of the fetch under way, or nil
// when there is none: the caller then fetches it, and calls unclaim after keeping it.
func (a *avatars) claim(k avatarKey) (img *image.RGBA, ok bool, coming <-chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if img, ok := a.loadLocked(k); ok {
		return img, true, nil
	}
	if c, ok := a.coming[k]; ok {
		return nil, false, c
	}
	a.coming[k] = make(chan struct{})
	return nil, false, nil
}

// unclaim ends the fetch of k, letting the cards waiting for it go on.
func (a *avatars) unclaim(k avatarKey) {
	a.mu.Lock()
	defer a.mu.Unlock()
	close(a.coming[k])
	delete(a.coming, k)
}

// download fetches and decodes one avatar; the caller holds a slot. The CDN serves an animated
// one's first frame as a PNG.
func (a *avatars) download(ctx context.Context, k avatarKey) (*image.RGBA, error) {
	if !a.path.MatchString(k.path) {
		return nil, errors.New("not an avatar's path")
	}
	u := url.URL{Scheme: "https", Host: avatarHost, Path: "/" + k.path + ".png", RawQuery: "size=" + strconv.Itoa(servedSize(k.px))}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("avatar request: %w", err)
	}
	req.Header.Set("User-Agent", a.userAgent)
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get avatar: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("get avatar: HTTP %d", resp.StatusCode)
	}
	b, err := outbound.Read(resp, maxAvatarBytes, false)
	if err != nil {
		return nil, fmt.Errorf("read avatar: %w", err)
	}
	img, err := card.DecodeAvatar(ctx, b, k.px)
	if err != nil {
		return nil, fmt.Errorf("decode avatar: %w", err)
	}
	return img, nil
}

// servedSize is the smallest size the CDN serves (powers of two) with px pixels or more.
func servedSize(px int) int {
	n := 16
	for n < px {
		n *= 2
	}
	return n
}

// load returns k's kept avatar (nil: it failed lately) if there is one that hasn't expired.
func (a *avatars) load(k avatarKey) (*image.RGBA, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.loadLocked(k)
}

// loadLocked is load; a.mu is held.
func (a *avatars) loadLocked(k avatarKey) (*image.RGBA, bool) {
	e, ok := a.kept[k]
	if !ok {
		return nil, false
	}
	kept := entryOf(e)
	if !a.now().Before(kept.until) {
		a.drop(e)
		return nil, false
	}
	a.used.MoveToFront(e)
	return kept.img, true
}

// keep stores an avatar in place of an earlier one and drops the ones unused longest until all
// fit maxAvatarCache.
func (a *avatars) keep(k *keptAvatar) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e, ok := a.kept[k.key]; ok {
		a.drop(e)
	}
	a.kept[k.key] = a.used.PushFront(k)
	a.bytes += k.size()
	for a.bytes > maxAvatarCache {
		a.drop(a.used.Back())
	}
}

// drop removes an entry; a.mu is held.
func (a *avatars) drop(e *list.Element) {
	k := entryOf(e)
	a.used.Remove(e)
	delete(a.kept, k.key)
	a.bytes -= k.size()
}

func entryOf(e *list.Element) *keptAvatar {
	return e.Value.(*keptAvatar) //nolint:errcheck,forcetypeassert // the list holds nothing else
}
