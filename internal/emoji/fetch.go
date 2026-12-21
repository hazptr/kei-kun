package emoji

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/hazptr/kei-kun/internal/addrfilter"
	"github.com/hazptr/kei-kun/internal/outbound"
)

// The module's fetcher (ADR 0022 §8): one outbound client over a fixed host list, the paths
// checked per source, no redirects, every body capped, at most 4 requests at once.

const (
	// imageTimeout bounds one image download, also cut by what is left of the add's budget.
	imageTimeout = 10 * time.Second
	// maxRequests is how many fetches run at once (a weighted semaphore).
	maxRequests = 4
)

// The fetch errors the add core tells apart.
var (
	// errFetchURL is a URL outside the module's hosts and paths: never fetched.
	errFetchURL = errors.New("url not allowed")
	// errFetchTooLarge is a body over the cap.
	errFetchTooLarge = errors.New("over the size cap")
	// errFetchGone is a 404.
	errFetchGone = errors.New("not found")
)

// fetchStatusError is an answer other than 200 or 404.
type fetchStatusError struct{ code int }

func (e *fetchStatusError) Error() string { return fmt.Sprintf("HTTP %d", e.code) }

// Hosts are the hosts the module fetches from (§8): the 7TV API and CDN, BTTV's CDN and
// Discord's two CDN hosts. imageURL narrows each fetch to a source's hosts and paths.
func Hosts() []string {
	return []string{"7tv.io", "cdn.7tv.app", "cdn.betterttv.net", "cdn.discordapp.com", "media.discordapp.net"}
}

// NewHTTPClient is the module's outbound client: Hosts on port 443, the default filter, the
// host resolved first, no redirects.
func NewHTTPClient() *http.Client {
	return outbound.NewClient(outbound.Options{
		Hosts: Hosts(), Port443: true, Filter: addrfilter.New(addrfilter.Options{}), ResolveFirst: true,
	})
}

// httpDoer is the HTTP client the fetcher sends through: NewHTTPClient's in production.
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// fetcher downloads images through the module's client.
type fetcher struct {
	client    httpDoer
	userAgent string
	slots     *semaphore.Weighted
}

func newFetcher(client httpDoer, version string) *fetcher {
	return &fetcher{client: client, userAgent: "kei-kun/" + version, slots: semaphore.NewWeighted(maxRequests)}
}

// attachmentPath matches a Discord attachment's path, a message's or an interaction's.
func attachmentPath() *regexp.Regexp {
	return regexp.MustCompile(`^/(ephemeral-)?attachments/\d+/\d+/[^/]+$`)
}

// imageURL checks a URL against the module's image sources: https on Discord's CDN hosts, no
// port or user info, a custom emoji's or an attachment's path.
func imageURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return nil, errFetchURL
	}
	switch u.Host {
	case "cdn.discordapp.com", "media.discordapp.net":
	default:
		return nil, errFetchURL
	}
	if !cdnPath().MatchString(u.Path) && !attachmentPath().MatchString(u.Path) {
		return nil, errFetchURL
	}
	return u, nil
}

// image downloads rawURL, at most maxImage bytes, within imageTimeout and ctx. It waits for one
// of the fetcher's request slots within ctx.
func (f *fetcher) image(ctx context.Context, rawURL string) ([]byte, error) {
	u, err := imageURL(rawURL)
	if err != nil {
		return nil, err
	}
	if err = f.slots.Acquire(ctx, 1); err != nil {
		return nil, fmt.Errorf("fetch slot: %w", err)
	}
	defer f.slots.Release(1)
	ctx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, errFetchURL
	}
	req.Header.Set("User-Agent", f.userAgent)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch image: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errFetchGone
	default:
		return nil, &fetchStatusError{code: resp.StatusCode}
	}
	b, err := outbound.Read(resp, maxImage, false)
	if errors.Is(err, outbound.ErrTooLarge) {
		return nil, errFetchTooLarge
	}
	if err != nil {
		return nil, fmt.Errorf("fetch image: %w", err)
	}
	return b, nil
}
