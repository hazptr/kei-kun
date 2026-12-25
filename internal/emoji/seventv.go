package emoji

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// The 7TV source (ADR 0022 §8): the anonymous v4 GraphQL API for search and emote(id) reads. One
// request per identical search at a time (singleflight), typed searches cached 10 minutes and
// the hot lists (an empty query, by period) an hour (256 entries, least recently used out),
// searching paused while the search budget is at its reserve, and every 7TV request held by a
// failure backoff of 30 s doubling to 10 minutes.

const (
	// sevenTVAPI is the GraphQL endpoint, the one 7TV API URL the fetcher posts to.
	sevenTVAPI = "https://7tv.io/v4/gql"
	// apiTimeout bounds one API call; autocompleteBudget an autocomplete's wait for a search.
	apiTimeout         = 5 * time.Second
	autocompleteBudget = 1500 * time.Millisecond
	// maxJSON caps an API answer, counted decompressed.
	maxJSON = 1 << 20
	// searchReserve is the search budget kept back: at this many remaining or fewer, searching
	// stops until the budget's reset.
	searchReserve = 10
	// maxSearchPause bounds a pause the budget's reset asks for.
	maxSearchPause = 10 * time.Minute
	// searchCacheSize bounds the search cache; searchCacheTTL is a typed search's lifetime in it,
	// hotCacheTTL a hot list's (an empty query: the lists move over hours).
	searchCacheSize = 256
	searchCacheTTL  = 10 * time.Minute
	hotCacheTTL     = time.Hour
	// minSourceBackoff and maxSourceBackoff bound the failure backoff, doubling between them.
	minSourceBackoff = 30 * time.Second
	maxSourceBackoff = 10 * time.Minute
	// pausedHealthAfter is how long a search pause runs before health shows it.
	pausedHealthAfter = time.Minute
	// maxQuery is the longest search text, in characters (the command option's limit).
	maxQuery = MaxQuery
	// rateLimitCode is the GraphQL error code of 7TV's rate limit, answered with HTTP 200.
	rateLimitCode = "RATE_LIMIT_EXCEEDED"
	// idParseError begins the GraphQL error of an ID 7TV can't parse.
	idParseError = `Failed to parse "Id"`
)

// The 7TV errors the callers tell apart.
var (
	// errSourceDown is the 7TV backoff running: nothing is asked of 7TV.
	errSourceDown = errors.New("7tv: backing off")
	// errSearchPaused is the search budget at its reserve: no search is sent.
	errSearchPaused = errors.New("7tv: search budget at its reserve")
	// errNotAvailable is an emote 7TV doesn't serve: deleted, private, NSFW or unknown.
	errNotAvailable = errors.New("7tv: emote not available")
	// errSourceFailed is an answer that didn't read (a GraphQL error, a body over the cap).
	errSourceFailed = errors.New("7tv: answer refused")
)

// The GraphQL documents: a search page under a sort and one emote. NSFW emotes are filtered by
// 7TV and again here.
const (
	emoteFields = `id defaultName deleted flags { animated nsfw private } ` +
		`images { url mime size width height scale }`
	searchDoc = `query Search($query: String!, $page: Int!, $perPage: Int!, $sort: SortBy!) { emotes { ` +
		`search(query: $query, page: $page, perPage: $perPage, ` +
		`sort: {sortBy: $sort, order: DESCENDING}, filters: {nsfw: false}) { ` +
		`pageCount items { ` + emoteFields + ` } } } }`
	emoteDoc = `query Emote($id: Id!) { emotes { emote(id: $id) { ` + emoteFields + ` } } }`
)

// The 7TV sorts a search sends (v4's SortBy): a typed query by adds of all time, a hot list by
// its period's.
const (
	sortTopAllTime      = "TOP_ALL_TIME"
	sortTrendingDaily   = "TRENDING_DAILY"
	sortTrendingWeekly  = "TRENDING_WEEKLY"
	sortTrendingMonthly = "TRENDING_MONTHLY"
)

// periodSort is the sort a hot list of period p sends; false for an unknown period.
func periodSort(p Period) (string, bool) {
	switch p {
	case PeriodDay:
		return sortTrendingDaily, true
	case PeriodWeek:
		return sortTrendingWeekly, true
	case PeriodMonth:
		return sortTrendingMonthly, true
	case PeriodAll:
		return sortTopAllTime, true
	}
	return "", false
}

// searchSort is the sort for query: the hot list of period p when query folds to empty, else
// TOP_ALL_TIME (a trending sort ranks a query loosely). p must be known.
func searchSort(query string, p Period) string {
	if foldQuery(query) != "" {
		return sortTopAllTime
	}
	sort, _ := periodSort(p) // the callers pass a known period
	return sort
}

// gqlImage is one of an emote's files with its byte size.
type gqlImage struct {
	URL    string `json:"url"`
	Mime   string `json:"mime"`
	Size   int    `json:"size"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Scale  int    `json:"scale"`
}

// gqlEmote is a 7TV emote as the API answers it.
type gqlEmote struct {
	ID          string `json:"id"`
	DefaultName string `json:"defaultName"`
	Deleted     bool   `json:"deleted"`
	Flags       struct {
		Animated bool `json:"animated"`
		NSFW     bool `json:"nsfw"`
		Private  bool `json:"private"`
	} `json:"flags"`
	Images []gqlImage `json:"images"`
}

// available reports whether the emote may be added or offered: not deleted, private or NSFW.
func (e *gqlEmote) available() bool { return !e.Deleted && !e.Flags.Private && !e.Flags.NSFW }

// gqlError is one GraphQL error; 7TV's rate limit carries its budget headers in extensions.
type gqlError struct {
	Message    string `json:"message"`
	Extensions struct {
		Code    string            `json:"code"`
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
	} `json:"extensions"`
}

// attrs are e in the log: not its message, which may quote what a member searched for.
func (e *gqlError) attrs() []any {
	return []any{slog.String("code", e.Extensions.Code), slog.Int("status", e.Extensions.Status)}
}

type searchData struct {
	Emotes struct {
		Search struct {
			PageCount int        `json:"pageCount"`
			Items     []gqlEmote `json:"items"`
		} `json:"search"`
	} `json:"emotes"`
}

type emoteData struct {
	Emotes struct {
		Emote *gqlEmote `json:"emote"`
	} `json:"emotes"`
}

// searchItem is one search result as the cache keeps it: the emote and its chosen rendition.
type searchItem struct {
	ID       string
	Name     string
	Animated bool
	// Px and Size are the chosen rendition's (the largest that fits, else the smallest);
	// Fits is false when none is at most 256 KiB.
	Px, Size int
	Fits     bool
}

// searchResult is one page of results.
type searchResult struct {
	Items     []searchItem
	PageCount int
}

// sevenTV is the 7TV client over the module's fetcher.
type sevenTV struct {
	fetch  *fetcher
	now    func() time.Time
	log    *slog.Logger
	flight singleflight.Group

	mu    sync.Mutex
	cache *searchCache
	// pausedUntil is the search budget's pause, pausedSince when the running pause began.
	pausedUntil, pausedSince time.Time
	backoff                  sourceBackoff
}

// sourceBackoff is the failure backoff: its end, when the first failure of the run was, the
// last wait (doubled by the next failure) and the last failure's class.
type sourceBackoff struct {
	until, since time.Time
	step         time.Duration
	class        string
}

func newSevenTV(f *fetcher, now func() time.Time, log *slog.Logger) *sevenTV {
	return &sevenTV{fetch: f, now: now, log: log, cache: newSearchCache(searchCacheSize)}
}

// down reports whether the backoff runs.
func (s *sevenTV) down() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backoff.until.After(s.now())
}

// status is the backoff's and the search pause's state for health and the dashboard.
type sourceStatus struct {
	DownUntil, DownSince time.Time
	PausedUntil          time.Time
	PausedSince          time.Time
}

func (s *sevenTV) status() sourceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var st sourceStatus
	if s.backoff.until.After(now) {
		st.DownUntil, st.DownSince = s.backoff.until, s.backoff.since
	}
	if s.pausedUntil.After(now) {
		st.PausedUntil, st.PausedSince = s.pausedUntil, s.pausedSince
	}
	return st
}

// fail starts or extends the backoff after a failure of class: 30 s, doubling up to 10 minutes,
// at least wait (a 429's Retry-After). A failure while the backoff runs (a request sent before it
// began) doesn't double it: it only stretches the end to wait from now.
func (s *sevenTV) fail(ctx context.Context, class string, wait time.Duration) {
	s.mu.Lock()
	now := s.now()
	b := &s.backoff
	if b.until.After(now) {
		if until := now.Add(min(wait, maxSourceBackoff)); until.After(b.until) {
			b.until = until
		}
	} else {
		b.step = min(max(b.step*2, minSourceBackoff), maxSourceBackoff)
		b.until = now.Add(min(max(b.step, wait), maxSourceBackoff))
	}
	if b.since.IsZero() {
		b.since = now
	}
	b.class = class
	until := b.until
	s.mu.Unlock()
	s.log.WarnContext(ctx, "7tv backing off", slog.String("class", class), slog.Time("until", until))
}

// succeed clears the backoff.
func (s *sevenTV) succeed() {
	s.mu.Lock()
	s.backoff = sourceBackoff{}
	s.mu.Unlock()
}

// budget reads the search budget from headers (or a rate-limit error's copy): at the reserve or
// below, searching pauses until the reset.
func (s *sevenTV) budget(get func(string) string) {
	remaining, err := strconv.Atoi(strings.TrimSpace(get("x-ratelimit-search-remaining")))
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if remaining > searchReserve {
		s.pausedSince = time.Time{}
		return
	}
	reset, ok := seconds(get("x-ratelimit-search-reset"))
	wait := time.Duration(min(reset, maxSearchPause.Seconds()) * float64(time.Second))
	if !ok || wait <= 0 {
		wait = minSourceBackoff
	}
	if !s.pausedUntil.After(now) && s.pausedSince.IsZero() {
		s.pausedSince = now
	}
	if until := now.Add(wait); until.After(s.pausedUntil) {
		s.pausedUntil = until
	}
}

// searchPaused reports whether the budget's pause runs.
func (s *sevenTV) searchPaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pausedUntil.After(s.now())
}

// emote reads one emote by ID (§3): errNotAvailable for one deleted, private, NSFW or
// unknown, errSourceDown while the backoff runs. Not held by a search pause.
func (s *sevenTV) emote(ctx context.Context, id string) (gqlEmote, error) {
	if s.down() {
		return gqlEmote{}, errSourceDown
	}
	vars := map[string]any{"id": id}
	var data emoteData
	gerrs, err := s.query(ctx, emoteDoc, vars, &data)
	switch {
	case err != nil:
		return gqlEmote{}, err
	case len(gerrs) > 0:
		// An ID 7TV can't parse is a GraphQL error; any other error is 7TV failing.
		if strings.HasPrefix(gerrs[0].Message, idParseError) {
			return gqlEmote{}, errNotAvailable
		}
		s.log.WarnContext(ctx, "7tv emote refused", gerrs[0].attrs()...)
		return gqlEmote{}, errSourceFailed
	case data.Emotes.Emote == nil:
		// An unknown ID is null.
		return gqlEmote{}, errNotAvailable
	}
	e := *data.Emotes.Emote
	if !e.available() || !sevenTVID().MatchString(e.ID) {
		return gqlEmote{}, errNotAvailable
	}
	return e, nil
}

// search answers one page of a search under sort (searchSort), from the cache when it holds it
// fresh: an hour for an empty query (a hot list), 10 minutes for a typed one. Identical searches
// share one request, which runs on its own apiTimeout whoever waits on it; ctx bounds only the
// wait (autocomplete's budget). errSearchPaused while the budget's pause runs, errSourceDown
// while the backoff does; both serve the cache.
func (s *sevenTV) search(ctx context.Context, query, sort string, page, perPage int) (searchResult, error) {
	query = foldQuery(query)
	key := sort + "/" + strconv.Itoa(page) + "/" + strconv.Itoa(perPage) + "/" + query
	if r, ok := s.cached(key); ok {
		return r, nil
	}
	switch {
	case s.down():
		return searchResult{}, errSourceDown
	case s.searchPaused():
		return searchResult{}, errSearchPaused
	}
	ch := s.flight.DoChan(key, func() (any, error) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), apiTimeout)
		defer cancel()
		return s.fetchSearch(rctx, key, query, sort, page, perPage)
	})
	select {
	case <-ctx.Done():
		return searchResult{}, fmt.Errorf("7tv search: %w", ctx.Err())
	case r := <-ch:
		if r.Err != nil {
			return searchResult{}, r.Err
		}
		res, _ := r.Val.(searchResult) // fetchSearch returns only searchResult
		return res, nil
	}
}

// fetchSearch sends a search and caches its page: the items 7TV serves (deleted, private and
// NSFW ones left out) with their chosen renditions.
func (s *sevenTV) fetchSearch(ctx context.Context, key, query, sort string, page, perPage int) (searchResult, error) {
	// The flight before this one may have ended after the caller looked in the cache.
	if r, ok := s.cached(key); ok {
		return r, nil
	}
	if s.searchPaused() {
		return searchResult{}, errSearchPaused
	}
	vars := map[string]any{"query": query, "page": page, "perPage": perPage, "sort": sort}
	var data searchData
	gerrs, err := s.query(ctx, searchDoc, vars, &data)
	if err != nil {
		return searchResult{}, err
	}
	if len(gerrs) > 0 {
		s.log.WarnContext(ctx, "7tv search refused", gerrs[0].attrs()...)
		return searchResult{}, errSourceFailed
	}
	sr := data.Emotes.Search
	out := searchResult{PageCount: sr.PageCount, Items: make([]searchItem, 0, len(sr.Items))}
	for i := range sr.Items {
		e := &sr.Items[i]
		if !e.available() || !sevenTVID().MatchString(e.ID) {
			continue
		}
		out.Items = append(out.Items, itemOf(e))
	}
	ttl := searchCacheTTL
	if query == "" {
		ttl = hotCacheTTL
	}
	s.mu.Lock()
	s.cache.put(key, out, s.now(), ttl)
	s.mu.Unlock()
	return out, nil
}

// itemOf is e with its chosen rendition: the largest that fits, else the smallest listed.
func itemOf(e *gqlEmote) searchItem {
	it := searchItem{ID: e.ID, Name: e.DefaultName, Animated: e.Flags.Animated}
	all := sevenTVRenditions(e)
	for _, r := range all {
		if r.Size <= maxImage {
			it.Px, it.Size, it.Fits = r.Px, r.Size, true
			return it
		}
	}
	if len(all) > 0 {
		last := all[len(all)-1]
		it.Px, it.Size = last.Px, last.Size
	}
	return it
}

// cached is the cache's fresh entry for key.
func (s *sevenTV) cached(key string) (searchResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cache.get(key, s.now())
}

// query posts one GraphQL document and decodes its data into out. It returns the GraphQL
// errors; a rate-limit error on a search pauses searching by the headers it carries and is
// errSearchPaused (on an emote read, which the search budget doesn't count, errSourceFailed).
// A 429, a 5xx, a timeout or a failed connection starts the backoff (errSourceDown after it);
// any answer read clears it.
func (s *sevenTV) query(ctx context.Context, doc string, vars map[string]any, out any) ([]gqlError, error) {
	body, err := json.Marshal(map[string]any{"query": doc, "variables": vars})
	if err != nil {
		return nil, fmt.Errorf("7tv query: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	ans, err := s.fetch.api(ctx, body)
	if err != nil {
		class, wait, down := failureClass(err)
		if !down {
			s.log.WarnContext(ctx, "7tv answer", slog.Any("err", err))
			return nil, errSourceFailed
		}
		s.fail(ctx, class, wait)
		return nil, fmt.Errorf("%w: %w", errSourceDown, err)
	}
	s.succeed()
	if doc == searchDoc {
		s.budget(ans.header.Get)
	}
	var a struct {
		Data   json.RawMessage `json:"data"`
		Errors []gqlError      `json:"errors"`
	}
	if err := json.Unmarshal(ans.body, &a); err != nil {
		s.log.WarnContext(ctx, "7tv answer", slog.Any("err", err))
		return nil, errSourceFailed
	}
	for i := range a.Errors {
		e := &a.Errors[i]
		if e.Extensions.Code != rateLimitCode && e.Extensions.Status != http.StatusTooManyRequests {
			continue
		}
		if doc != searchDoc {
			s.log.WarnContext(ctx, "7tv emote read rate limited")
			return nil, errSourceFailed
		}
		// Rate limited (HTTP 200): none left, whatever the copy of the headers says; the pause
		// runs to their reset.
		h := e.Extensions.Headers
		s.budget(func(k string) string {
			if k == "x-ratelimit-search-remaining" {
				return "0"
			}
			return h[k]
		})
		return nil, errSearchPaused
	}
	if len(a.Data) > 0 && string(a.Data) != "null" {
		if err := json.Unmarshal(a.Data, out); err != nil {
			s.log.WarnContext(ctx, "7tv answer", slog.Any("err", err))
			return nil, errSourceFailed
		}
	}
	return a.Errors, nil
}

// failureClass sorts a failed API call: a 429 (its Retry-After), a 5xx, a timeout or a failed
// connection starts the backoff (down); any other answer (a 4xx, a body over the cap or
// unreadable, a refused URL) doesn't.
func failureClass(err error) (class string, wait time.Duration, down bool) {
	var se *fetchStatusError
	switch {
	case errors.As(err, &se) && se.code == http.StatusTooManyRequests:
		return "rate limited", se.retryAfter, true
	case errors.As(err, &se) && se.code >= http.StatusInternalServerError:
		return "HTTP " + strconv.Itoa(se.code), 0, true
	case errors.As(err, &se), errors.Is(err, errFetchURL), errors.Is(err, errFetchTooLarge),
		errors.Is(err, errFetchBody), errors.Is(err, errFetchSlot), errors.Is(err, context.Canceled):
		return "", 0, false
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", 0, true
	default:
		return "connection", 0, true
	}
}

// foldQuery is a search text as the cache and 7TV take it: trimmed, inner white space one
// space, lower case, at most maxQuery characters.
func foldQuery(q string) string {
	q = strings.ToLower(strings.Join(strings.Fields(q), " "))
	if r := []rune(q); len(r) > maxQuery {
		q = string(r[:maxQuery])
	}
	return q
}

// searchCache is a least-recently-used cache of search pages, each kept for the lifetime it was
// put with. Not safe for concurrent use: sevenTV's mutex guards it.
type searchCache struct {
	size  int
	order *list.List // front: most recently used; values *cacheEntry
	byKey map[string]*list.Element
}

type cacheEntry struct {
	key   string
	res   searchResult
	until time.Time
}

func newSearchCache(size int) *searchCache {
	return &searchCache{size: size, order: list.New(), byKey: map[string]*list.Element{}}
}

// get is key's entry while its lifetime runs, marking it used.
func (c *searchCache) get(key string, now time.Time) (searchResult, bool) {
	el, ok := c.byKey[key]
	if !ok {
		return searchResult{}, false
	}
	e, _ := el.Value.(*cacheEntry) // only *cacheEntry goes in
	if !now.Before(e.until) {
		c.order.Remove(el)
		delete(c.byKey, key)
		return searchResult{}, false
	}
	c.order.MoveToFront(el)
	return e.res, true
}

// put stores key's page for ttl, dropping the least recently used entry past size.
func (c *searchCache) put(key string, res searchResult, now time.Time, ttl time.Duration) {
	if el, ok := c.byKey[key]; ok {
		c.order.Remove(el)
	}
	c.byKey[key] = c.order.PushFront(&cacheEntry{key: key, res: res, until: now.Add(ttl)})
	for c.order.Len() > c.size {
		last := c.order.Back()
		e, _ := last.Value.(*cacheEntry) // only *cacheEntry goes in
		c.order.Remove(last)
		delete(c.byKey, e.key)
	}
}
