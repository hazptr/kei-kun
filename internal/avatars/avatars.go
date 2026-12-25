// Package avatars fetches members' avatars and custom emoji for the cards (docs/cards.md): from Discord's
// CDN through one outbound client, small PNGs only, a few at a time, each card waiting avatarWait at
// most; what isn't there by then is left to the card, which draws a letter or a name instead. A shared
// package: main builds one Fetcher for every feature that draws, so its bounds hold for all of them.
package avatars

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
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/hazptr/kei-kun/internal/addrfilter"
	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/outbound"
)

const (
	// avatarHost is the one host fetched from.
	avatarHost = "cdn.discordapp.com"
	// emojiPath begins an emoji's path.
	emojiPath = "emojis/"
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

// NewHTTPClient is the fetcher's outbound client: Discord's CDN on port 443, the
// default filter, the host resolved first, no redirects.
func NewHTTPClient() *http.Client {
	return outbound.NewClient(outbound.Options{
		Hosts: []string{avatarHost}, Port443: true, Filter: addrfilter.New(addrfilter.Options{}), ResolveFirst: true,
	})
}

// doer is the HTTP client pictures are fetched through: NewHTTPClient's in production.
type doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// avatarKey is an avatar or emoji at a size: its path on the CDN and the side in pixels it is drawn
// from.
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

// Fetcher fetches avatars and emoji and keeps them. Create it with New; it is safe for concurrent use.
type Fetcher struct {
	client    doer
	userAgent string
	now       func() time.Time
	log       *slog.Logger
	path      *regexp.Regexp
	slots     *semaphore.Weighted

	mu    sync.Mutex
	kept  map[avatarKey]*list.Element // of *keptAvatar
	used  *list.List                  // the last used first
	bytes int64
	// coming are the avatars being fetched, each closed when that ends.
	coming map[avatarKey]chan struct{}
}

// New returns a fetcher over client (NewHTTPClient), version going in its User-Agent.
func New(client doer, version string, now func() time.Time, log *slog.Logger) *Fetcher {
	return &Fetcher{
		client: client, userAgent: "kei-kun/" + version, now: now, log: log.With(slog.String("module", "avatars")),
		path:  regexp.MustCompile(`^((avatars/\d+|guilds/\d+/users/\d+/avatars)/[A-Za-z0-9_]+|` + emojiPath + `\d+)$`),
		slots: semaphore.NewWeighted(maxAvatarFetches),
		kept:  map[avatarKey]*list.Element{}, used: list.New(), coming: map[avatarKey]chan struct{}{},
	}
}

// Get returns the pictures at paths as squares of px pixels, in order: avatars (people.Person's path)
// cropped to one, custom emoji ("emojis/<id>") whole in it, on nothing. nil for "" (no avatar of their
// own), and for one that failed or didn't come within avatarWait.
func (f *Fetcher) Get(ctx context.Context, paths []string, px int) []*image.RGBA {
	out := make([]*image.RGBA, len(paths))
	ctx, cancel := context.WithTimeout(ctx, avatarWait)
	defer cancel()
	var wg sync.WaitGroup
	for i, p := range paths {
		if p == "" {
			continue
		}
		k := avatarKey{path: p, px: px}
		if img, ok := f.load(k); ok {
			out[i] = img
			continue
		}
		wg.Go(func() { out[i] = f.fetch(ctx, k) })
	}
	wg.Wait() // each ends by ctx's deadline
	return out
}

// fetch downloads and keeps k's avatar, or waits for the card already doing so; nil when it can't,
// which is kept for avatarRetry too, so a slow or missing one doesn't hold up the next card. One
// that ran out of time waiting its turn says nothing about the avatar and isn't kept.
func (f *Fetcher) fetch(ctx context.Context, k avatarKey) *image.RGBA {
	waited := false
	for {
		img, ok, coming := f.claim(k)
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
	defer f.unclaim(k)
	if !f.slots.TryAcquire(1) {
		waited = true
		if f.slots.Acquire(ctx, 1) != nil { // ctx's end
			return nil
		}
	}
	defer f.slots.Release(1)
	img, err := f.download(ctx, k)
	switch {
	case err == nil:
		f.keep(&keptAvatar{key: k, img: img, until: f.now().Add(avatarKept)})
	case errors.Is(err, context.Canceled): // the card itself was given up
	case waited && errors.Is(err, context.DeadlineExceeded):
	default:
		f.log.WarnContext(ctx, "fetch avatar", slog.String("path", k.path), slog.Any("err", err))
		f.keep(&keptAvatar{key: k, until: f.now().Add(avatarRetry)})
	}
	return img
}

// claim returns k's kept avatar as load does; without one, the end of the fetch under way, or nil
// when there is none: the caller then fetches it, and calls unclaim after keeping it.
func (f *Fetcher) claim(k avatarKey) (img *image.RGBA, ok bool, coming <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if img, ok := f.loadLocked(k); ok {
		return img, true, nil
	}
	if c, ok := f.coming[k]; ok {
		return nil, false, c
	}
	f.coming[k] = make(chan struct{})
	return nil, false, nil
}

// unclaim ends the fetch of k, letting the cards waiting for it go on.
func (f *Fetcher) unclaim(k avatarKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.coming[k])
	delete(f.coming, k)
}

// download fetches and decodes one avatar; the caller holds a slot. The CDN serves an animated
// one's first frame as a PNG.
func (f *Fetcher) download(ctx context.Context, k avatarKey) (*image.RGBA, error) {
	if !f.path.MatchString(k.path) {
		return nil, errors.New("not an avatar's or emoji's path")
	}
	u := url.URL{Scheme: "https", Host: avatarHost, Path: "/" + k.path + ".png", RawQuery: "size=" + strconv.Itoa(servedSize(k.px))}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("avatar request: %w", err)
	}
	req.Header.Set("User-Agent", f.userAgent)
	resp, err := f.client.Do(req)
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
	decode := card.DecodeAvatar
	if strings.HasPrefix(k.path, emojiPath) {
		decode = card.DecodeEmoji
	}
	img, err := decode(ctx, b, k.px)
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
func (f *Fetcher) load(k avatarKey) (*image.RGBA, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadLocked(k)
}

// loadLocked is load; f.mu is held.
func (f *Fetcher) loadLocked(k avatarKey) (*image.RGBA, bool) {
	e, ok := f.kept[k]
	if !ok {
		return nil, false
	}
	kept := entryOf(e)
	if !f.now().Before(kept.until) {
		f.drop(e)
		return nil, false
	}
	f.used.MoveToFront(e)
	return kept.img, true
}

// keep stores an avatar in place of an earlier one and drops the ones unused longest until all
// fit maxAvatarCache.
func (f *Fetcher) keep(k *keptAvatar) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e, ok := f.kept[k.key]; ok {
		f.drop(e)
	}
	f.kept[k.key] = f.used.PushFront(k)
	f.bytes += k.size()
	for f.bytes > maxAvatarCache {
		f.drop(f.used.Back())
	}
}

// drop removes an entry; f.mu is held.
func (f *Fetcher) drop(e *list.Element) {
	k := entryOf(e)
	f.used.Remove(e)
	delete(f.kept, k.key)
	f.bytes -= k.size()
}

func entryOf(e *list.Element) *keptAvatar {
	return e.Value.(*keptAvatar) //nolint:errcheck,forcetypeassert // the list holds nothing else
}
