package emoji

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// The hot list recorded through a VPN exit on 2026-12-22 (testdata/7tv/search-hot-week): an
// empty search under TRENDING_WEEKLY, 5 per page, gzipped, with its rate-limit headers. An NSFW
// copy of "Clap" and a private copy of "huh" are spliced in under other IDs.

const (
	hotFirstID = "01F5VW2TKR0003RCV2Z6JBHCST" // catKISS
	hotNSFWID  = "01F6NE9AER000CKKT9BSDYGT0K"
	hotPrivID  = "01H94RXK8G000A3085VTM7A7MF"
)

// hotWeekIDs are the recorded list's emotes an answer keeps, in order.
var hotWeekIDs = []string{ //nolint:gochecknoglobals // test data, never written
	hotFirstID, "01GY6AM3T000092DZSHC04S3AZ", "01H94RXK8G000A3085VTM7A7ME", "01F6NE9AER000CKKT9BSDYGT0J", "01EZPG1FN80001SNAW00ADK2DY",
}

// recordedHot is the recorded hot answer.
func recordedHot(t *testing.T) served {
	t.Helper()
	return served{body: fixture(t, "search-hot-week.json.gz"), header: headerFixture(t, "search-hot-week.headers")}
}

// withHot serves the recorded hot answer for every sort but TOP_ALL_TIME, the recorded "cat"
// search for that.
func (e *env) withHot() *fake7TV {
	e.t.Helper()
	f := e.with7TV()
	hot, cat := recordedHot(e.t), recordedSearch(e.t)
	f.set(func(f *fake7TV) {
		f.search = func(vars map[string]any) served {
			if vars["sort"] == sortTopAllTime {
				return cat
			}
			return hot
		}
	})
	return f
}

// sorts are the sorts the searches sent, in order.
func (f *fake7TV) sorts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, q := range f.requests {
		if s, ok := q.Variables["sort"].(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func itemIDs(items []searchItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// TestSearchHotRecorded: an empty query sends its sort with an empty query; the recorded answer
// decodes to its five emotes, the spliced NSFW and private ones left out.
func TestSearchHotRecorded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.withHot()
	res, err := e.m.seven.search(t.Context(), " ", sortTrendingWeekly, 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got := itemIDs(res.Items); !slices.Equal(got, hotWeekIDs) || res.PageCount != 100 {
		t.Errorf("items %v, %d pages", got, res.PageCount)
	}
	q := f.requests[0]
	if q.Variables["query"] != "" || q.Variables["sort"] != sortTrendingWeekly || q.Variables["perPage"] != float64(7) {
		t.Errorf("request %+v", q.Variables)
	}
	if e.m.seven.searchPaused() || e.m.seven.down() {
		t.Error("paused after a good answer")
	}
}

// TestHotCache: a hot page is the cache's for an hour (fresh at 59 minutes, gone at 60), a typed
// one for 10 minutes; each period is its own entry; a paused budget and a running backoff serve
// a cached hot page and refuse an uncached one.
func TestHotCache(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.Now})
	f := e.withHot()
	search := func(q, sort string, page int) error {
		_, err := e.m.seven.search(t.Context(), q, sort, page, SearchPageSize)
		return err
	}
	for _, sort := range []string{sortTrendingWeekly, sortTrendingDaily, sortTrendingMonthly, sortTopAllTime} {
		if err := search("", sort, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := search("cat", sortTopAllTime, 1); err != nil {
		t.Fatal(err)
	}
	if n := f.count("Search"); n != 5 {
		t.Fatalf("%d searches, want one per period and one typed", n)
	}
	c.Advance(searchCacheTTL)
	if err := search("cat", sortTopAllTime, 1); err != nil || f.count("Search") != 6 {
		t.Errorf("typed at 10 minutes: %v, %d searches", err, f.count("Search"))
	}
	c.Advance(hotCacheTTL - searchCacheTTL - time.Minute)
	if err := search("", sortTrendingWeekly, 1); err != nil || f.count("Search") != 6 {
		t.Errorf("hot at 59 minutes: %v, %d searches", err, f.count("Search"))
	}
	c.Advance(time.Minute)
	if err := search("", sortTrendingWeekly, 1); err != nil || f.count("Search") != 7 {
		t.Errorf("hot at 60 minutes: %v, %d searches", err, f.count("Search"))
	}

	// The budget at its reserve: the cached hot page served, an uncached one refused.
	low := recordedHot(t)
	low.header = low.header.Clone()
	low.header.Set("X-Ratelimit-Search-Remaining", "10")
	low.header.Set("X-Ratelimit-Search-Reset", "30")
	f.set(func(f *fake7TV) { f.search = func(map[string]any) served { return low } })
	if err := search("", sortTrendingWeekly, 2); err != nil {
		t.Fatal(err)
	}
	if err := search("", sortTrendingWeekly, 1); err != nil {
		t.Errorf("cached during the pause: %v", err)
	}
	if err := search("", sortTrendingWeekly, 3); !errors.Is(err, errSearchPaused) {
		t.Errorf("uncached during the pause: %v", err)
	}
	c.Advance(time.Minute)

	// A running backoff: the same.
	f.set(func(f *fake7TV) {
		f.search = func(map[string]any) served { return served{status: http.StatusBadGateway} }
	})
	if err := search("", sortTrendingDaily, 2); !errors.Is(err, errSourceDown) {
		t.Fatalf("5xx: %v", err)
	}
	if err := search("", sortTrendingWeekly, 1); err != nil {
		t.Errorf("cached during the backoff: %v", err)
	}
	if err := search("", sortTrendingDaily, 3); !errors.Is(err, errSourceDown) {
		t.Errorf("uncached during the backoff: %v", err)
	}
	if n := f.count("Search"); n != 9 {
		t.Errorf("%d searches", n)
	}
}

// TestHotRoute: no q is the week list; each period sends its sort; a period with a q and an
// unknown period are 400; a whitespace-only q is the hot list and takes a period. A hot item's
// preview goes through the shown set: served, then refused after 10 minutes though its page is
// still cached.
func TestHotRoute(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.Now})
	f := e.withHot()
	res := decode[SearchResults](t, e.get(PathSearch, CapAdd), http.StatusOK)
	if len(res.Items) != len(hotWeekIDs) || res.Items[0].ID != hotFirstID || res.Page != 1 || res.Pages != 100 {
		t.Fatalf("results %+v", res)
	}
	for _, p := range []string{"day", "week", "month", "all"} {
		decode[SearchResults](t, e.get(PathSearch+"?page=2&period="+p, CapAdd), http.StatusOK)
	}
	want := []string{sortTrendingWeekly, sortTrendingDaily, sortTrendingWeekly, sortTrendingMonthly, sortTopAllTime}
	if got := f.sorts(); !slices.Equal(got, want) {
		t.Errorf("sorts %v, want %v", got, want)
	}
	for _, q := range []string{"?q=cat&period=week", "?q=cat&period=", "?period=year", "?period=", "?period=WEEK"} {
		errorOf(t, e.get(PathSearch+q, CapAdd), http.StatusBadRequest, webapi.CodeBadRequest)
	}
	decode[SearchResults](t, e.get(PathSearch+"?q=%20%20&page=3", CapAdd), http.StatusOK)
	decode[SearchResults](t, e.get(PathSearch+"?q=%20&page=3&period=day", CapAdd), http.StatusOK)
	if got := f.sorts()[len(want):]; !slices.Equal(got, []string{sortTrendingWeekly, sortTrendingDaily}) {
		t.Errorf("whitespace q sorts %v", got)
	}
	for _, q := range f.requests {
		if q.Variables["query"] != "" {
			t.Errorf("hot request with query %q", q.Variables["query"])
		}
	}
	if rec := e.get(PathPreview+"/7tv/"+hotNSFWID, CapAdd); rec.Code != http.StatusNotFound {
		t.Errorf("spliced NSFW preview: %d", rec.Code)
	}
	file := "https://cdn.7tv.app/emote/" + hotFirstID + "/1x.webp"
	e.http.serve(file, served{body: webpImage(true, 900)})
	if rec := e.get(PathPreview+"/7tv/"+hotFirstID, CapAdd); rec.Code != http.StatusOK {
		t.Errorf("hot preview: %d", rec.Code)
	}
	c.Advance(shownTTL)
	if _, ok := e.m.seven.cached(sortTrendingWeekly + "/1/" + fmt.Sprint(SearchPageSize) + "/"); !ok {
		t.Fatal("hot page gone from the cache at 10 minutes")
	}
	if rec := e.get(PathPreview+"/7tv/"+hotFirstID, CapAdd); rec.Code != http.StatusNotFound {
		t.Errorf("hot preview after 10 minutes: %d", rec.Code)
	}
	// Served again from the cache, its items are shown again.
	decode[SearchResults](t, e.get(PathSearch, CapAdd), http.StatusOK)
	if rec := e.get(PathPreview+"/7tv/"+hotFirstID, CapAdd); rec.Code != http.StatusOK {
		t.Errorf("hot preview after the cached page: %d", rec.Code)
	}
}

// TestAutocompleteHot: an empty value offers the week list (page 1, 25 a page); a
// whitespace-only /emoji 7tv value is answered No results. with no request.
func TestAutocompleteHot(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	f := e.withHot()
	got := e.autocomplete("", permsAdd)
	ids := make([]string, 0, len(got))
	for _, ch := range got {
		s, ok := ch.(discord.AutocompleteChoiceString)
		if !ok {
			t.Fatalf("choice %+v", ch)
		}
		ids = append(ids, s.Value)
	}
	want := make([]string, 0, len(hotWeekIDs))
	for _, id := range hotWeekIDs {
		want = append(want, SevenTVValue(id))
	}
	if !slices.Equal(ids, want) || got[0].ChoiceName() != "catKISS · animated" {
		t.Errorf("choices %+v", got)
	}
	q := f.requests[0]
	if q.Variables["sort"] != sortTrendingWeekly || q.Variables["page"] != float64(1) || q.Variables["perPage"] != float64(maxChoices) {
		t.Errorf("request %+v", q.Variables)
	}
	e.autocomplete("  ", permsAdd)
	if n := f.count("Search"); n != 1 {
		t.Errorf("%d searches, the second from the cache", n)
	}
	posts := e.http.apiPosts()
	e.deferred(e.slash(sub7TV, permsAdd, opt(optEmote, "   ")))
	if got := e.lastEdit(); got != msgNoResults().English() || e.http.apiPosts() != posts {
		t.Errorf("whitespace value: %q, %d requests", got, e.http.apiPosts()-posts)
	}
}
