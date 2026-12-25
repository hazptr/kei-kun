package emoji

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// The 7TV answers recorded through a VPN exit on 2026-12-21 (testdata/7tv): a search for "cat"
// (3 per page, gzipped, with its rate-limit headers), the emote "Cat" (animated; its 4x files
// are all over 256 KiB, so an add takes 3x AVIF), an NSFW emote, an unknown ID (null), an ID
// 7TV can't parse (a GraphQL error) and a search refused by 7TV's rate limit (HTTP 200 with a
// RATE_LIMIT_EXCEEDED error carrying the budget's headers). The private and deleted emotes are
// "Cat" with that flag set under another ID.

const (
	catID     = "01F72M0M2800025C1Q6GVC52P0"
	nsfwID    = "01KK2NC0BQCGGVPB0GWH52HQ4R"
	privateID = "01F72M0M2800025C1Q6GVC52P1"
	deletedID = "01F72M0M2800025C1Q6GVC52P2"
	missingID = "01F00000000000000000000000"
	bttvA     = "566ca04265dbbdab32ec054a"
)

// fixture is a recorded file.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "7tv", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// headerFixture is a recorded answer's headers (the status line skipped).
func headerFixture(t *testing.T, name string) http.Header {
	t.Helper()
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(fixture(t, name))))
	if _, err := r.ReadLine(); err != nil {
		t.Fatal(err)
	}
	h, err := r.ReadMIMEHeader()
	if err != nil {
		t.Fatal(err)
	}
	return http.Header(h)
}

// recordedSearch is the recorded search answer: gzipped, with its headers.
func recordedSearch(t *testing.T) served {
	t.Helper()
	return served{body: fixture(t, "search-cat.json.gz"), header: headerFixture(t, "search-cat.headers")}
}

// emoteVariant is the recorded "Cat" under id with one flag set ("private", "deleted").
func emoteVariant(t *testing.T, id, flag string) []byte {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(fixture(t, "emote-cat.json"), &v); err != nil {
		t.Fatal(err)
	}
	data, _ := v["data"].(map[string]any)
	emotes, _ := data["emotes"].(map[string]any)
	e, _ := emotes["emote"].(map[string]any)
	flags, ok := e["flags"].(map[string]any)
	if !ok {
		t.Fatal("no flags in the recorded emote")
	}
	e["id"] = id
	if flag == "deleted" {
		e["deleted"] = true
	} else {
		flags[flag] = true
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// gqlRequest is a GraphQL body as the fake reads it.
type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

// fake7TV answers the 7TV API: emotes by ID (the recorded unknown answer for any other) and
// searches by search (the recorded one when nil). It records the requests.
type fake7TV struct {
	mu       sync.Mutex
	emotes   map[string]served
	search   func(vars map[string]any) served
	requests []gqlRequest
}

func newFake7TV(t *testing.T) *fake7TV {
	t.Helper()
	rec := recordedSearch(t)
	return &fake7TV{
		emotes: map[string]served{
			catID:     {body: fixture(t, "emote-cat.json")},
			nsfwID:    {body: fixture(t, "emote-nsfw.json")},
			privateID: {body: emoteVariant(t, privateID, "private")},
			deletedID: {body: emoteVariant(t, deletedID, "deleted")},
			missingID: {body: fixture(t, "emote-missing.json")},
		},
		search: func(map[string]any) served { return rec },
	}
}

func (f *fake7TV) answer(body []byte) served {
	var q gqlRequest
	if err := json.Unmarshal(body, &q); err != nil {
		return served{status: http.StatusBadRequest}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, q)
	if id, ok := q.Variables["id"].(string); ok {
		if s, ok := f.emotes[id]; ok {
			return s
		}
		return f.emotes[missingID]
	}
	return f.search(q.Variables)
}

func (f *fake7TV) set(fn func(f *fake7TV)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// searches and reads count the requests of each kind.
func (f *fake7TV) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, q := range f.requests {
		if strings.HasPrefix(q.Query, "query "+kind) {
			n++
		}
	}
	return n
}

// with7TV serves the fake on e's 7TV API.
func (e *env) with7TV() *fake7TV {
	e.t.Helper()
	f := newFake7TV(e.t)
	e.http.mu.Lock()
	e.http.gql = f.answer
	e.http.mu.Unlock()
	return f
}

// TestSearchRecorded: the recorded gzipped answer decodes to its three emotes with the
// rendition an add would take; the request is the documented one (sort, the NSFW filter, the
// page and its size); the budget's 96 remaining pause nothing.
func TestSearchRecorded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.with7TV()
	res, err := e.m.seven.search(t.Context(), "  CAT ", sortTopAllTime, 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if res.PageCount != 100 || len(res.Items) != 3 {
		t.Fatalf("result %+v", res)
	}
	want := searchItem{ID: catID, Name: "Cat", Animated: true, Px: 96, Size: 195257, Fits: true}
	if res.Items[0] != want {
		t.Errorf("first %+v, want %+v", res.Items[0], want)
	}
	if it := res.Items[2]; it.Animated || !it.Fits || it.Px != 128 {
		t.Errorf("static %+v", it)
	}
	q := f.requests[0]
	if q.Variables["query"] != "cat" || q.Variables["page"] != float64(1) || q.Variables["perPage"] != float64(3) ||
		!strings.Contains(q.Query, "sort: {sortBy: $sort, order: DESCENDING}") || q.Variables["sort"] != sortTopAllTime || !strings.Contains(q.Query, "nsfw: false") {
		t.Errorf("request %+v", q)
	}
	if e.m.seven.searchPaused() || e.m.seven.down() {
		t.Error("paused after a good answer")
	}
}

// TestSizeChoiceRecorded: the renditions of the recorded emotes, by pixel size then format;
// "Cat"'s 4x WebP, AVIF and GIF and 3x WebP are listed over 256 KiB, so its first fitting file
// is 3x AVIF; an animated emote's _static files are never taken.
func TestSizeChoiceRecorded(t *testing.T) {
	t.Parallel()
	var a struct {
		Data emoteData `json:"data"`
	}
	if err := json.Unmarshal(fixture(t, "emote-cat.json"), &a); err != nil {
		t.Fatal(err)
	}
	em := a.Data.Emotes.Emote
	names := make([]string, 0, len(em.Images))
	for _, r := range sevenTVRenditions(em) {
		names = append(names, r.URL[strings.LastIndex(r.URL, "/")+1:])
	}
	want := []string{"4x.webp", "4x.avif", "4x.gif", "3x.webp", "3x.avif", "3x.gif", "2x.webp", "2x.avif", "2x.gif", "1x.webp", "1x.avif", "1x.gif"}
	if !slices.Equal(names, want) {
		t.Errorf("order %v, want %v", names, want)
	}
	got := fitting(sevenTVRenditions(em))
	if len(got) != maxRenditions || !strings.HasSuffix(got[0], "/3x.avif") || !strings.HasSuffix(got[1], "/2x.webp") {
		t.Errorf("fitting %v", got)
	}
	// Static: WebP → PNG → AVIF within a size.
	static := &gqlEmote{ID: catID, Images: []gqlImage{
		{URL: "https://cdn.7tv.app/emote/" + catID + "/4x.avif", Mime: "image/avif", Size: 10, Width: 128, Height: 128},
		{URL: "https://cdn.7tv.app/emote/" + catID + "/4x.png", Mime: "image/png", Size: 10, Width: 128, Height: 128},
		{URL: "https://cdn.7tv.app/emote/" + catID + "/4x.webp", Mime: "image/webp", Size: maxImage + 1, Width: 128, Height: 128},
		{URL: "https://cdn.7tv.app/emote/" + catID + "/4x.gif", Mime: "image/gif", Size: 10, Width: 128, Height: 128},
		{URL: "https://cdn.7tv.app/emote/OTHER0000000000000000000000/4x.png", Mime: "image/png", Size: 10, Width: 128, Height: 128},
		{URL: "https://evil.test/emote/" + catID + "/4x.png", Mime: "image/png", Size: 10, Width: 128, Height: 128},
		{URL: "https://cdn.7tv.app/emote/" + catID + "/8x.png", Mime: "image/png", Size: 10, Width: 256, Height: 256},
	}}
	if got := fitting(sevenTVRenditions(static)); len(got) != 2 || !strings.HasSuffix(got[0], "4x.png") || !strings.HasSuffix(got[1], "4x.avif") {
		t.Errorf("static fitting %v", got)
	}
}

// TestSearchCacheAndFlight: concurrent identical searches send one request; the same search
// later is the cache's until 10 minutes pass; a different page is its own entry; the least
// recently used of 257 entries goes.
func TestSearchCacheAndFlight(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.now})
	f := e.with7TV()
	hold := make(chan struct{})
	rec := recordedSearch(t)
	f.set(func(f *fake7TV) {
		f.search = func(map[string]any) served { s := rec; s.hold = hold; return s }
	})
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := e.m.seven.search(t.Context(), "cat", sortTopAllTime, 1, 3); err != nil {
				t.Error(err)
			}
		})
	}
	<-e.http.started
	close(hold)
	wg.Wait()
	if n := f.count("Search"); n != 1 {
		t.Errorf("%d searches for 5 callers", n)
	}
	if _, err := e.m.seven.search(t.Context(), "Cat", sortTopAllTime, 1, 3); err != nil || f.count("Search") != 1 {
		t.Errorf("cached: %v, %d searches", err, f.count("Search"))
	}
	// A flight that starts just after the one before it ended: the cache's too.
	if r, err := e.m.seven.fetchSearch(t.Context(), sortTopAllTime+"/1/3/cat", "cat", sortTopAllTime, 1, 3); err != nil || len(r.Items) == 0 || f.count("Search") != 1 {
		t.Errorf("late flight: %v, %d items, %d searches", err, len(r.Items), f.count("Search"))
	}
	if _, err := e.m.seven.search(t.Context(), "cat", sortTopAllTime, 2, 3); err != nil || f.count("Search") != 2 {
		t.Errorf("page 2: %v, %d searches", err, f.count("Search"))
	}
	c.advance(searchCacheTTL)
	if _, err := e.m.seven.search(t.Context(), "cat", sortTopAllTime, 1, 3); err != nil || f.count("Search") != 3 {
		t.Errorf("expired: %v, %d searches", err, f.count("Search"))
	}
	lru := newSearchCache(searchCacheSize)
	now := c.now()
	for i := range searchCacheSize + 1 {
		lru.put(itoa(i), searchResult{}, now, searchCacheTTL)
		if i == 0 {
			continue
		}
		if _, ok := lru.get("0", now); !ok && i < searchCacheSize {
			t.Fatalf("entry 0 gone at %d", i)
		}
	}
	if _, ok := lru.get("1", now); ok || lru.len() != searchCacheSize {
		t.Errorf("least recently used kept, %d entries", lru.len())
	}
}

// TestSearchBudget: an answer with 10 searches remaining pauses searching for its reset: the
// next search sends nothing (the cache still answers, emote reads still go), and searching
// resumes when the reset passes. The recorded rate-limit answer pauses by the reset it carries.
func TestSearchBudget(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.now})
	f := e.with7TV()
	low := recordedSearch(t)
	low.header = low.header.Clone()
	low.header.Set("X-Ratelimit-Search-Remaining", "10")
	low.header.Set("X-Ratelimit-Search-Reset", "30")
	f.set(func(f *fake7TV) { f.search = func(map[string]any) served { return low } })
	if _, err := e.m.seven.search(t.Context(), "cat", sortTopAllTime, 1, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.seven.search(t.Context(), "pepe", sortTopAllTime, 1, 3); !errors.Is(err, errSearchPaused) {
		t.Errorf("at the reserve: %v", err)
	}
	if _, err := e.m.seven.search(t.Context(), "cat", sortTopAllTime, 1, 3); err != nil {
		t.Errorf("cache during the pause: %v", err)
	}
	if _, err := e.m.seven.emote(t.Context(), catID); err != nil {
		t.Errorf("emote read during the pause: %v", err)
	}
	if f.count("Search") != 1 {
		t.Errorf("%d searches", f.count("Search"))
	}
	c.advance(29 * time.Second)
	if _, err := e.m.seven.search(t.Context(), "pepe", sortTopAllTime, 1, 3); !errors.Is(err, errSearchPaused) {
		t.Errorf("before the reset: %v", err)
	}
	c.advance(time.Second)
	if _, err := e.m.seven.search(t.Context(), "pepe", sortTopAllTime, 1, 3); err != nil || f.count("Search") != 2 {
		t.Errorf("after the reset: %v, %d searches", err, f.count("Search"))
	}

	limited := served{body: fixture(t, "search-ratelimited.json.gz"), header: headerFixture(t, "search-ratelimited.headers")}
	f.set(func(f *fake7TV) { f.search = func(map[string]any) served { return limited } })
	c.advance(time.Minute)
	if _, err := e.m.seven.search(t.Context(), "zz", sortTopAllTime, 1, 3); !errors.Is(err, errSearchPaused) {
		t.Fatalf("rate limited: %v", err)
	}
	if st := e.m.seven.status(); !st.PausedUntil.Equal(c.now().Add(13*time.Second)) || !st.DownUntil.IsZero() {
		t.Errorf("status %+v", st)
	}
}

// TestBackoff: a 5xx, a 429, a timeout and a failed connection each start the backoff, 30 s
// doubling to 10 minutes (a 429's Retry-After when longer); while it runs nothing is sent, the
// emote read and the search fail at once; the next answer clears it. A 4xx and an answer over
// the cap start none.
func TestBackoff(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.now})
	f := e.with7TV()
	answer := func(s served) { f.set(func(f *fake7TV) { f.emotes[catID] = s }) }
	fails := []struct {
		s    served
		wait time.Duration
	}{
		{served{status: http.StatusBadGateway}, 30 * time.Second},
		{served{err: context.DeadlineExceeded}, time.Minute},
		{served{err: errors.New("connection refused")}, 2 * time.Minute},
		{served{status: http.StatusTooManyRequests, header: http.Header{"Retry-After": {"500"}}}, 500 * time.Second},
		{served{status: http.StatusServiceUnavailable}, 8 * time.Minute},
		{served{status: http.StatusServiceUnavailable}, 10 * time.Minute},
		{served{status: http.StatusServiceUnavailable}, 10 * time.Minute},
	}
	for i, fl := range fails {
		answer(fl.s)
		before := e.http.apiPosts()
		if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceDown) {
			t.Fatalf("failure %d: %v", i, err)
		}
		if st := e.m.seven.status(); !st.DownUntil.Equal(c.now().Add(fl.wait)) {
			t.Errorf("failure %d: until %v, want +%v", i, st.DownUntil.Sub(c.now()), fl.wait)
		}
		if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceDown) {
			t.Errorf("during the backoff: %v", err)
		}
		if _, err := e.m.seven.search(t.Context(), "x"+itoa(i), sortTopAllTime, 1, 3); !errors.Is(err, errSourceDown) {
			t.Errorf("search during the backoff: %v", err)
		}
		if n := e.http.apiPosts() - before; n != 1 {
			t.Errorf("failure %d: %d requests", i, n)
		}
		c.advance(fl.wait)
	}
	answer(served{body: fixture(t, "emote-cat.json")})
	if _, err := e.m.seven.emote(t.Context(), catID); err != nil {
		t.Fatal(err)
	}
	answer(served{status: http.StatusBadGateway})
	if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceDown) {
		t.Fatal(err)
	}
	if st := e.m.seven.status(); !st.DownUntil.Equal(c.now().Add(30 * time.Second)) {
		t.Errorf("after a success the backoff starts at 30 s again: %v", st.DownUntil.Sub(c.now()))
	}
	c.advance(30 * time.Second)
	for _, s := range []served{{status: http.StatusForbidden}, {body: bytes.Repeat([]byte(" "), maxJSON+1)}} {
		answer(s)
		if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceFailed) || e.m.seven.down() {
			t.Errorf("%d: %v, down %v", s.status, err, e.m.seven.down())
		}
	}
}

// TestBackoffConcurrent: requests failing together (sent before the backoff began) start it once:
// 30 s from the last failure, the step not doubled per request; a 429 among them stretches the
// end to its Retry-After. The next failure after the backoff doubles to 1 minute.
func TestBackoffConcurrent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		f := e.with7TV()
		f.set(func(f *fake7TV) { f.emotes[catID] = served{err: errors.New("connection refused"), delay: time.Second} })
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceDown) {
					t.Errorf("together: %v", err)
				}
			})
		}
		wg.Wait()
		if st := e.m.seven.status(); time.Until(st.DownUntil) != 30*time.Second || e.m.seven.backoff.step != 30*time.Second {
			t.Errorf("4 together: until +%v, step %v", time.Until(st.DownUntil), e.m.seven.backoff.step)
		}
		e.m.seven.fail(t.Context(), "rate limited", 100*time.Second)
		if st := e.m.seven.status(); time.Until(st.DownUntil) != 100*time.Second || e.m.seven.backoff.step != 30*time.Second {
			t.Errorf("a 429 during it: until +%v, step %v", time.Until(st.DownUntil), e.m.seven.backoff.step)
		}
		e.m.seven.fail(t.Context(), "timeout", 0)
		if st := e.m.seven.status(); time.Until(st.DownUntil) != 100*time.Second {
			t.Errorf("never shortened: until +%v", time.Until(st.DownUntil))
		}
		time.Sleep(100 * time.Second)
		if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceDown) {
			t.Fatal(err)
		}
		if st := e.m.seven.status(); time.Until(st.DownUntil) != time.Minute {
			t.Errorf("next run: until +%v, want 1m", time.Until(st.DownUntil))
		}
	})
}

// TestEmoteErrors: a GraphQL error other than an ID 7TV can't parse is 7TV failing, not Not
// available; 7TV's rate limit on an emote read (which the search budget doesn't count) fails the
// read and pauses no search. Neither starts the backoff.
func TestEmoteErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.with7TV()
	f.set(func(f *fake7TV) {
		f.emotes[catID] = served{body: []byte(`{"data":null,"errors":[{"message":"internal server error"}]}`)}
	})
	if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceFailed) {
		t.Errorf("transient: %v", err)
	}
	limited := served{body: fixture(t, "search-ratelimited.json.gz"), header: headerFixture(t, "search-ratelimited.headers")}
	f.set(func(f *fake7TV) { f.emotes[catID] = limited })
	if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceFailed) {
		t.Errorf("rate limited read: %v", err)
	}
	if e.m.seven.searchPaused() || e.m.seven.down() {
		t.Errorf("paused %v, down %v", e.m.seven.searchPaused(), e.m.seven.down())
	}
	if _, r := e.m.sevenTVEmote(t.Context(), catID); r.Kind != SourceUnavailable {
		t.Errorf("add's refusal %+v", r)
	}
}

// TestPreviewsLeaveSlots: previews hold at most maxPreviews of the request slots, so a page of
// slow previews leaves autocomplete's search room within its 1.5 s.
func TestPreviewsLeaveSlots(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.with7TV()
		var wg sync.WaitGroup
		for i := range 24 {
			id := catID[:len(catID)-2] + fmt.Sprintf("%02d", i)
			u := "https://cdn.7tv.app/emote/" + id + "/1x.avif"
			e.http.serve(u, served{body: avifImage("avif", "avif"), delay: 3 * time.Second})
			wg.Go(func() { _, _ = e.m.fetch.preview(context.WithoutCancel(t.Context()), u) })
		}
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), autocompleteBudget)
		defer cancel()
		if _, err := e.m.seven.search(ctx, "cat", sortTopAllTime, 1, maxChoices); err != nil {
			t.Errorf("search behind 24 previews: %v", err)
		}
		wg.Wait()
	})
}

// TestGzipOverCap: a gzipped answer small on the wire but over 1 MiB decompressed is refused,
// counted decompressed; a refused encoding too. Neither starts the backoff.
func TestGzipOverCap(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.with7TV()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(`{"data":{"emotes":{"emote":null}},"pad":"`))
	_, _ = zw.Write(bytes.Repeat([]byte("a"), maxJSON))
	_, _ = zw.Write([]byte(`"}`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() > 64<<10 {
		t.Fatalf("bomb %d bytes on the wire", buf.Len())
	}
	gz := http.Header{"Content-Encoding": {"gzip"}}
	f.set(func(f *fake7TV) { f.emotes[catID] = served{body: buf.Bytes(), header: gz} })
	if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceFailed) {
		t.Errorf("over the cap: %v", err)
	}
	f.set(func(f *fake7TV) {
		f.emotes[catID] = served{body: fixture(t, "emote-cat.json"), header: http.Header{"Content-Encoding": {"br"}}}
	})
	if _, err := e.m.seven.emote(t.Context(), catID); !errors.Is(err, errSourceFailed) {
		t.Errorf("brotli: %v", err)
	}
	if e.m.seven.down() {
		t.Error("backing off after a refused body")
	}
}

// TestEmoteRecorded: the recorded answers: "Cat" read; NSFW, private, deleted, unknown and an
// ID 7TV can't parse are Not available.
func TestEmoteRecorded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.with7TV()
	f.set(func(f *fake7TV) { f.emotes["0123456789abcdef01234567"] = served{body: fixture(t, "emote-badid.json")} })
	em, err := e.m.seven.emote(t.Context(), catID)
	if err != nil || em.DefaultName != "Cat" || !em.Flags.Animated || len(em.Images) != 24 {
		t.Fatalf("cat %+v %v", em, err)
	}
	for _, id := range []string{nsfwID, privateID, deletedID, missingID, "0123456789abcdef01234567"} {
		if _, err := e.m.seven.emote(t.Context(), id); !errors.Is(err, errNotAvailable) {
			t.Errorf("%s: %v", id, err)
		}
	}
}

// TestAutocompleteBudget: a search 7TV answers slowly is given up after 1.5 s with no choices;
// it runs on to its own 5 s and fills the cache, so the next keystroke answers from it.
func TestAutocompleteBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		f := e.with7TV()
		slow := recordedSearch(t)
		slow.delay = 3 * time.Second
		f.set(func(f *fake7TV) { f.search = func(map[string]any) served { return slow } })
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), autocompleteBudget)
		_, err := e.m.seven.search(ctx, "cat", sortTopAllTime, 1, maxChoices)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != autocompleteBudget {
			t.Errorf("slow search: %v after %v", err, time.Since(start))
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if _, err := e.m.seven.search(t.Context(), "cat", sortTopAllTime, 1, maxChoices); err != nil || f.count("Search") != 1 {
			t.Errorf("cached: %v, %d searches", err, f.count("Search"))
		}
		if e.m.seven.down() {
			t.Error("a caller's own budget started the backoff")
		}
	})
}

// len is the number of entries held.
func (c *searchCache) len() int { return c.order.Len() }
