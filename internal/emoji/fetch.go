package emoji

import (
	"bytes"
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
	// maxRequests is how many fetches run at once (a weighted semaphore): adds, searches and
	// previews share them.
	maxRequests = 4
	// maxPreviews is how many of those previews may hold at once, so a page of previews leaves
	// the rest to the API calls and the adds (autocomplete's 1.5 s among them).
	maxPreviews = 2
	// maxPreview caps a preview image.
	maxPreview = 64 << 10
)

// The fetch errors the add core tells apart.
var (
	// errFetchURL is a URL outside the module's hosts and paths: never fetched.
	errFetchURL = errors.New("url not allowed")
	// errFetchTooLarge is a body over the cap.
	errFetchTooLarge = errors.New("over the size cap")
	// errFetchGone is a 404.
	errFetchGone = errors.New("not found")
	// errFetchSlot is no request slot free within the caller's time: nothing was sent.
	errFetchSlot = errors.New("no request slot")
	// errFetchBody is a body that didn't read: an encoding refused, a broken gzip stream.
	errFetchBody = errors.New("body unreadable")
)

// fetchStatusError is an answer other than 200 or 404; a 429's Retry-After with it.
type fetchStatusError struct {
	code       int
	retryAfter time.Duration
}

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
	// previews gates preview fetches before they take a slot.
	previews *semaphore.Weighted
}

func newFetcher(client httpDoer, version string) *fetcher {
	return &fetcher{
		client: client, userAgent: "kei-kun/" + version,
		slots: semaphore.NewWeighted(maxRequests), previews: semaphore.NewWeighted(maxPreviews),
	}
}

// attachmentPath matches a Discord attachment's path, a message's or an interaction's.
func attachmentPath() *regexp.Regexp {
	return regexp.MustCompile(`^/(ephemeral-)?attachments/\d+/\d+/[^/]+$`)
}

// imageURL checks a URL against the module's image sources: https, no port or user info, and per
// host its paths: a custom emoji's or an attachment's on Discord's CDN, an emote's file on 7TV's
// and BTTV's CDNs.
func imageURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawQuery != "" && !discordHost(u.Host) {
		return nil, errFetchURL
	}
	var ok bool
	switch {
	case discordHost(u.Host):
		ok = cdnPath().MatchString(u.Path) || attachmentPath().MatchString(u.Path)
	case u.Host == "cdn.7tv.app":
		m := sevenTVFile().FindStringSubmatch(u.Path)
		ok = len(m) == 2 && sevenTVID().MatchString(m[1])
	case u.Host == "cdn.betterttv.net":
		m := bttvFile().FindStringSubmatch(u.Path)
		ok = len(m) == 2 && bttvID().MatchString(m[1])
	}
	if !ok {
		return nil, errFetchURL
	}
	return u, nil
}

// discordHost reports one of Discord's two CDN hosts.
func discordHost(h string) bool { return h == "cdn.discordapp.com" || h == "media.discordapp.net" }

// image downloads rawURL, at most maxImage bytes, within imageTimeout and ctx.
func (f *fetcher) image(ctx context.Context, rawURL string) ([]byte, error) {
	return f.file(ctx, rawURL, maxImage)
}

// preview downloads a preview image, at most maxPreview bytes, holding one of the maxPreviews
// preview turns (waited for within ctx) as well as a request slot.
func (f *fetcher) preview(ctx context.Context, rawURL string) ([]byte, error) {
	if err := f.previews.Acquire(ctx, 1); err != nil {
		return nil, fmt.Errorf("%w: %w", errFetchSlot, err)
	}
	defer f.previews.Release(1)
	return f.file(ctx, rawURL, maxPreview)
}

// file downloads rawURL, at most limit bytes and no encoding, within imageTimeout and ctx. It
// waits for one of the fetcher's request slots within ctx.
func (f *fetcher) file(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	u, err := imageURL(rawURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	// imageURL checked the URL against the fixed hosts and their paths; the client checks the
	// host again and every address it dials.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody) //nolint:gosec // G704: hosts and paths fixed by imageURL
	if err != nil {
		return nil, errFetchURL
	}
	_, b, err := f.send(req, limit, false)
	if err != nil {
		return nil, fmt.Errorf("fetch image: %w", err)
	}
	return b, nil
}

// apiAnswer is a 200 answer of the 7TV API: its headers and its body, decompressed.
type apiAnswer struct {
	header http.Header
	body   []byte
}

// api posts a GraphQL body to the 7TV API, the one URL it may, and reads the answer: JSON, one
// gzip allowed, at most maxJSON bytes decompressed, within ctx.
func (f *fetcher) api(ctx context.Context, body []byte) (apiAnswer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sevenTVAPI, bytes.NewReader(body))
	if err != nil {
		return apiAnswer{}, errFetchURL
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
	h, b, err := f.send(req, maxJSON, true)
	if err != nil {
		return apiAnswer{}, fmt.Errorf("7tv api: %w", err)
	}
	return apiAnswer{header: h, body: b}, nil
}

// send sends req through one of the request slots, waited for within req's context, and reads
// the answer (readAnswer): its headers and body.
func (f *fetcher) send(req *http.Request, limit int64, gzipOK bool) (http.Header, []byte, error) {
	if err := f.slots.Acquire(req.Context(), 1); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errFetchSlot, err)
	}
	defer f.slots.Release(1)
	req.Header.Set("User-Agent", f.userAgent)
	resp, err := f.client.Do(req)
	if ue, ok := errors.AsType[*url.Error](err); ok {
		err = ue.Err // without the URL, which holds an attachment's file name
	}
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	b, err := readAnswer(resp, limit, gzipOK)
	return resp.Header, b, err
}

// readAnswer reads a 200 answer's body under limit: errFetchGone for a 404, a
// *fetchStatusError for any other status, errFetchTooLarge over the limit, errFetchBody for an
// encoding refused or a body that doesn't read.
func readAnswer(resp *http.Response, limit int64, gzipOK bool) ([]byte, error) {
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errFetchGone
	default:
		se := &fetchStatusError{code: resp.StatusCode}
		if resp.StatusCode == http.StatusTooManyRequests {
			if s, ok := seconds(resp.Header.Get("Retry-After")); ok {
				se.retryAfter = time.Duration(min(s, maxSourceBackoff.Seconds()) * float64(time.Second))
			}
		}
		return nil, se
	}
	b, err := outbound.Read(resp, limit, gzipOK)
	switch {
	case errors.Is(err, outbound.ErrTooLarge):
		return nil, errFetchTooLarge
	case err != nil:
		return nil, fmt.Errorf("%w: %w", errFetchBody, err)
	}
	return b, nil
}
