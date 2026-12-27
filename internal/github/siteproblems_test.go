package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const (
	day     = 24 * time.Hour
	siteTag = "Site Down"
	gonePkg = "example.gone"
)

// remove makes pkg an extension removed at at.
func (f *fakeCatalog) remove(at time.Time, pkg string, names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.goneAt == nil {
		f.goneAt = map[string]time.Time{}
	}
	f.exts = slices.DeleteFunc(slices.Clone(f.exts), func(e extmatch.Extension) bool { return e.Pkg == pkg })
	f.gone, f.goneAt[pkg] = append(f.gone, ext(pkg, names...)), at
}

func (f *fakeCatalog) failRemoved(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.goneErr = err
}

func (f *fakeCatalog) removedReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.goneReads
}

// siteHarness is the hints harness with site_labels set, whose clock's time is the tests' now.
func siteHarness(t *testing.T) *hintsHarness {
	t.Helper()
	h := newHintsHarness(t)
	h.change(func(s *Settings) { s.Repositories[0].SiteLabels = "site down | Site Error" })
	return h
}

// stored is issue n of example-org/app with labels, opened 30 days ago and open.
func (h *hintsHarness) stored(n int, title string, labels ...string) storedItem {
	now := h.clk.Now()
	return storedItem{Number: n, Title: title, State: "open", Labels: labels, Created: now.Add(-30 * day), Updated: now.Add(-time.Hour)}
}

// closedAs is it closed for reason ago before now.
func (h *hintsHarness) closedAs(it storedItem, reason string, ago time.Duration) storedItem {
	at := h.clk.Now().Add(-ago)
	it.State, it.StateReason, it.Closed, it.Updated = "closed", reason, &at, at
	return it
}

// index stores items as the sync job does and builds the map with the catalog read again.
func (h *hintsHarness) index(items ...storedItem) {
	h.t.Helper()
	for i := range items {
		if items[i].Labels == nil {
			items[i].Labels = []string{}
		}
	}
	if _, err := upsertItems(h.ctx, h.pool, testGuild, appRepo, appID, items); err != nil {
		h.t.Fatal(err)
	}
	h.m.catalog.Store(nil)
	h.catalog(0)
}

// ask posts content by a new member in ch, past every wait, and returns the hint it got, "" for none.
func (h *hintsHarness) ask(ch snowflake.ID, content string) string {
	h.t.Helper()
	h.clk.Advance(8 * time.Minute) // past a channel's wait
	n := snowflake.ID(len(h.rest.Created()))
	before := len(h.texts(ch))
	h.post(hintMsg(500+n, ch, snowflake.ID(uint64(1215000000000001000)+uint64(h.clk.Now().Unix()%1e6)), content))
	got := h.texts(ch)[before:]
	if len(got) == 0 {
		return ""
	}
	return got[0]
}

func hintLink(n int) string {
	return fmt.Sprintf("[example-org/app#%d](https://github.com/example-org/app/issues/%d)", n, n)
}

const siteNote = "\n\nReported as a problem with the site, not the extension. No need to report it again."

// numbers are issues as "#n #n …".
func numbers(issues []extissues.Issue) string {
	out := make([]string, len(issues))
	for i := range issues {
		out[i] = fmt.Sprintf("#%d", issues[i].Number)
	}
	return strings.Join(out, " ")
}

func (h *hintsHarness) site(pkg string) string {
	e, _ := h.m.issues.Current().Extension(pkg)
	return numbers(e.Site)
}

// TestSiteOpen: an open issue with a site label, in any case, shows as a site problem, and still counts as an
// open issue; an ignored label wins, a pull request never counts, and a corrected label moves the issue within
// a minute.
func TestSiteOpen(t *testing.T) {
	t.Parallel()
	h := siteHarness(t)
	h.change(func(s *Settings) { s.Repositories[0].SkipLabels = "Request" })
	h.gh.edit(appID, func(r *ghRepo) {
		r.items[3].labels, r.items[3].updated = []string{"bug", "SITE down"}, h.clk.Now()
		r.items[4].labels, r.items[4].updated = []string{siteTag, "request"}, h.clk.Now()
	})
	h.run(pollEvery)
	h.catalog(catalogFloor)
	if got, want := h.ask(hintChan, "Other Reader is broken"), "Site problem: Other Reader\n"+hintLink(3)+" Other Reader timeout"+siteNote; got != want {
		t.Errorf("labelled: %q, want %q", got, want)
	}
	if got := h.ask(hintChan, "Third Source is broken"); got != "" {
		t.Errorf("ignored too: %q, want none", got)
	}
	if got := h.open(readerPkg); got != "1: example-org/app#3" {
		t.Errorf("open = %q", got)
	}
	h.gh.edit(appID, func(r *ghRepo) { r.items[3].labels, r.items[3].updated = []string{"bug"}, h.clk.Now() })
	h.run(pollEvery)
	h.catalog(catalogFloor)
	if got, want := h.ask(hintChan, "Other Reader is broken"), "Open issues with Other Reader\n"+hintLink(3)+" Other Reader timeout"+openNote; got != want {
		t.Errorf("corrected: %q, want %q", got, want)
	}
}

// TestSiteClosed: which closed issues of a listed extension are site problems.
func TestSiteClosed(t *testing.T) {
	t.Parallel()
	h := siteHarness(t)
	h.change(func(s *Settings) { s.Repositories[0].SkipLabels = "Request" })
	const twinPkg = "example.twin"
	h.cat.set(ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader"), ext(thirdPkg, "Third Source"), ext(fourthPkg, "Fourth Source"),
		ext(twinPkg, "Third Source", "Third Mirror"))
	now := h.clk.Now()
	old := listing(extRepo, 4, now.Add(-20*day))
	const title = "Other Reader 502"
	base := func(title string) storedItem { return h.closedAs(h.stored(20, title, siteTag), "not_planned", 2*day) }
	with := func(f func(it *storedItem)) storedItem {
		it := base(title)
		f(&it)
		return it
	}
	for _, tt := range []struct {
		name   string
		item   storedItem
		listed []extindex.Listing // of every extension
		pkg    string
		want   bool
	}{
		{"closed as not planned", base(title), []extindex.Listing{old}, readerPkg, true},
		{"a second within 7 days", h.closedAs(base(title), "not_planned", 7*day-time.Second), []extindex.Listing{old}, readerPkg, true},
		{"7 days ago", h.closedAs(base(title), "not_planned", 7*day), []extindex.Listing{old}, readerPkg, false},
		{"completed", h.closedAs(base(title), "completed", 2*day), []extindex.Listing{old}, readerPkg, false},
		{"a duplicate", h.closedAs(base(title), "duplicate", 2*day), []extindex.Listing{old}, readerPkg, false},
		{"no reason", h.closedAs(base(title), "", 2*day), []extindex.Listing{old}, readerPkg, false},
		{"a pull request", with(func(it *storedItem) { it.IsPR = true }), []extindex.Listing{old}, readerPkg, false},
		{"another label", with(func(it *storedItem) { it.Labels = []string{"bug"} }), []extindex.Listing{old}, readerPkg, false},
		{"an ignored label too", with(func(it *storedItem) { it.Labels = []string{siteTag, "request"} }), []extindex.Listing{old}, readerPkg, false},
		{"the other label's case", with(func(it *storedItem) { it.Labels = []string{"SITE ERROR"} }), []extindex.Listing{old}, readerPkg, true},
		{"a version since", base(title), []extindex.Listing{listing(extRepo, 5, now.Add(-day))}, readerPkg, false},
		{"a version since in one of two", base(title), []extindex.Listing{old, listing(extRepo2, 5, now.Add(-day))}, readerPkg, false},
		{"no known version date", base(title), []extindex.Listing{{URL: extRepo, Code: 4}}, readerPkg, true},
		{"listed nowhere now", base(title), nil, readerPkg, false},
		{"the form answer decides", with(func(it *storedItem) { it.Title, it.FormValue = "Example Scans too", "Other Reader" }), []extindex.Listing{old}, scansPkg, false},
		{"four named", base("Example Scans, Other Reader, Third Mirror, Fourth Source"), []extindex.Listing{old}, readerPkg, false},
		{"one of two that share a name", base("Third Mirror 502"), []extindex.Listing{old}, twinPkg, false},
		{"both that share a name", base("Third Source 502"), []extindex.Listing{old}, twinPkg, true},
	} {
		for _, p := range []string{scansPkg, readerPkg, thirdPkg, fourthPkg, twinPkg} {
			h.cat.list(p, tt.listed...)
		}
		// Hand it over whatever is stored: the row as the case has it.
		if _, err := h.pool.Exec(h.ctx, "DELETE FROM github_items WHERE number = 20"); err != nil {
			t.Fatal(err)
		}
		h.index(tt.item)
		if got := h.site(tt.pkg) != ""; got != tt.want {
			t.Errorf("%s: a site problem %v, want %v", tt.name, got, tt.want)
		}
		if h.open(readerPkg) != "1: example-org/app#3" {
			t.Errorf("%s: open = %q", tt.name, h.open(readerPkg))
		}
	}
}

// TestSiteClosedEnds: a closed one ends 7 days on, and with its label off, at the next catalog read; opened
// again it is an open one.
func TestSiteClosedEnds(t *testing.T) {
	t.Parallel()
	h := siteHarness(t)
	h.cat.list(readerPkg, listing(extRepo, 4, h.clk.Now().Add(-20*day)))
	it := h.closedAs(h.stored(20, "Other Reader 502", siteTag), "not_planned", 7*day-time.Hour)
	h.index(it)
	if got := h.site(readerPkg); got != "#20" {
		t.Fatalf("site = %q", got)
	}
	h.catalog(time.Hour)
	if got := h.site(readerPkg); got != "" {
		t.Errorf("after 7 days = %q", got)
	}

	it = h.closedAs(it, "not_planned", day)
	h.index(it)
	it.Labels, it.Updated = []string{}, h.clk.Now()
	if _, err := upsertItems(h.ctx, h.pool, testGuild, appRepo, appID, []storedItem{it}); err != nil {
		t.Fatal(err)
	}
	h.catalog(catalogEvery)
	if got := h.site(readerPkg); got != "" {
		t.Errorf("label off = %q", got)
	}

	it.State, it.StateReason, it.Closed, it.Labels = "open", "reopened", nil, []string{siteTag}
	h.index(it)
	if got, open := h.site(readerPkg), h.open(readerPkg); got != "" || !strings.HasPrefix(open, "2:") {
		t.Errorf("reopened: site %q, open %q", got, open)
	}
}

// TestSiteRemoved: which issues explain a removal.
func TestSiteRemoved(t *testing.T) {
	t.Parallel()
	h := siteHarness(t)
	h.change(func(s *Settings) { s.Repositories[0].SkipLabels = "Request" })
	const title = "Gone Comics is down"
	open := h.stored(20, title, siteTag)
	closed := func(reason string, ago time.Duration) storedItem { return h.closedAs(open, reason, ago) }
	with := func(f func(it *storedItem)) storedItem {
		it := open
		f(&it)
		return it
	}
	const longerPkg = "example.longer"
	h.cat.set(ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader"), ext(longerPkg, "Gone Comics-VF", "Gone Comics.to"))
	const ago = 10 * day // the removal
	for _, tt := range []struct {
		name    string
		item    storedItem
		removed time.Duration
		names   []string
		want    bool
	}{
		{"closed as completed with it", closed("completed", ago), ago, nil, true},
		{"closed as not planned", closed("not_planned", ago), ago, nil, true},
		{"closed after it", closed("completed", ago-3*day), ago, nil, true},
		{"closed 7 days before", closed("completed", ago+7*day), ago, nil, true},
		{"closed longer before", closed("completed", ago+7*day+time.Second), ago, nil, false},
		{"still open", open, ago, nil, true},
		{"opened after it", open, 31 * day, nil, false},
		{"a duplicate", closed("duplicate", ago), ago, nil, false},
		{"a pull request", with(func(it *storedItem) { it.IsPR = true }), ago, nil, false},
		{"another label", with(func(it *storedItem) { it.Labels = []string{"bug"} }), ago, nil, false},
		{"an ignored label too", with(func(it *storedItem) { it.Labels = append(it.Labels, "request") }), ago, nil, false},
		{"four named", with(func(it *storedItem) { it.Title = "Gone Comics, Gone One, Gone Two, Gone Three" }), ago, nil, false},
		{"90 days ago", with(func(it *storedItem) { it.Created = h.clk.Now().Add(-100 * day) }), 90 * day, nil, false},
		{"almost 90 days ago", with(func(it *storedItem) { it.Created = h.clk.Now().Add(-100 * day) }), 90*day - time.Second, nil, true},
		{"closed 97 days ago", with(func(it *storedItem) {
			*it = h.closedAs(*it, "completed", 97*day-2*time.Second)
			it.Created = h.clk.Now().Add(-100 * day)
		}), 90*day - time.Second, nil, true},
		{"a longer listed name", with(func(it *storedItem) { it.Title = "Gone Comics-VF: HTTP error 502" }), ago, nil, false},
		{"a longer listed source name", with(func(it *storedItem) { it.Title = "Gone Comics.to 502" }), ago, nil, false},
		{"both names", with(func(it *storedItem) { it.Title = "Gone Comics-VF works, Gone Comics doesn't" }), ago, nil, true},
		{"a longer listed one in the form", with(func(it *storedItem) { it.FormValue = "Gone Comics.to" }), ago, nil, false},
		{"another listed one in the form", with(func(it *storedItem) { it.FormValue = "Other Reader" }), ago, nil, false},
		{"two listed ones in the form", with(func(it *storedItem) { it.FormValue = "Example Scans, Other Reader" }), ago, nil, true},
		{"its name a listed one's", open, ago, []string{"Example Scans Comics", "Gone Comics"}, false},
		{"another name a listed one's", open, ago, []string{"Gone Comics", "Example Scans"}, true},
	} {
		h.cat.mu.Lock()
		h.cat.gone = nil
		h.cat.mu.Unlock()
		names := tt.names
		if names == nil {
			names = []string{"Gone Comics"}
		}
		h.cat.remove(h.clk.Now().Add(-tt.removed), gonePkg, names...)
		for i, n := range []string{"Gone One", "Gone Two", "Gone Three"} {
			h.cat.remove(h.clk.Now().Add(-ago), fmt.Sprintf("example.gone%d", i), n)
		}
		if _, err := h.pool.Exec(h.ctx, "DELETE FROM github_items WHERE number = 20"); err != nil {
			t.Fatal(err)
		}
		h.index(tt.item)
		if got := len(h.m.issues.RemovedWith(gonePkg)) > 0; got != tt.want {
			t.Errorf("%s: explained %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestSiteRemovedAmbiguous: a name so many listed extensions share that it names none is still theirs.
func TestSiteRemovedAmbiguous(t *testing.T) {
	t.Parallel()
	h := siteHarness(t)
	exts := make([]extmatch.Extension, 1, extmatch.MaxShared+2)
	exts[0] = ext(readerPkg, "Other Reader")
	for i := range extmatch.MaxShared + 1 {
		exts = append(exts, ext(fmt.Sprintf("example.shared%d", i), "Gone Comics"))
	}
	h.cat.set(exts...)
	h.cat.remove(h.clk.Now().Add(-day), gonePkg, "Gone Comics")
	h.index(h.stored(20, "Gone Comics is down", siteTag))
	if got := h.ask(hintChan, "Gone Comics doesn't load"); got != "" {
		t.Errorf("hint = %q, want none", got)
	}
}

// removedHarness is siteHarness with Gone Comics, removed ten days ago with #20, and Gone Reader, removed nine
// days ago with #21, and Gone Quietly, removed without an issue.
func removedHarness(t *testing.T) *hintsHarness {
	t.Helper()
	h := siteHarness(t)
	now := h.clk.Now()
	h.cat.remove(now.Add(-10*day), gonePkg, "Gone Comics")
	h.cat.remove(now.Add(-9*day), "example.gonereader", "Gone Reader")
	h.cat.remove(now.Add(-8*day), "example.quietly", "Gone Quietly")
	h.index(
		h.closedAs(h.stored(20, "Gone Comics shut down", siteTag), "completed", 10*day),
		h.closedAs(h.stored(21, "Gone Reader 502", siteTag), "completed", 9*day),
	)
	return h
}

// removedNote is what a hint says of the removal of pkg, called name.
func (h *hintsHarness) removedNote(name, pkg string) string {
	return "**" + name + "** was removed on <t:" + fmt.Sprint(h.cat.goneAt[pkg].Unix()) + ":D> because its site is down or broken."
}

// TestSiteRemovedHint: a message naming a removed extension gets its issue, the date and why, unless it names
// a listed one or a list; a removed one without an issue is never spoken of.
func TestSiteRemovedHint(t *testing.T) {
	t.Parallel()
	h := removedHarness(t)
	comics, reader := h.removedNote("Gone Comics", gonePkg), h.removedNote("Gone Reader", "example.gonereader")
	one := "Removed: Gone Comics\n" + hintLink(20) + " Gone Comics shut down\n\n" + comics
	for _, tt := range []struct{ name, content, want string }{
		{"one", "Where is Gone Comics?", one},
		{
			"two", "Gone Comics and Gone Reader are missing",
			"Removed: Gone Reader and Gone Comics\nGone Reader: " + hintLink(21) + " Gone Reader 502\nGone Comics: " + hintLink(20) +
				" Gone Comics shut down\n\n" + reader + "\n" + comics,
		},
		{"three", "Gone Comics, Gone Reader, Gone Quietly", ""},
		{"without an issue", "Gone Quietly is missing", ""},
		{"beside a listed one", "Gone Comics and Fourth Source don't work", "Open issues with Fourth Source\n" + hintLink(6) + " Fourth Source search" + openNote},
	} {
		if got := h.ask(hintChan, tt.content); got != tt.want {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, got, tt.want)
		}
	}
	// Listed again at the next catalog read, though its issue stays closed.
	h.cat.mu.Lock()
	h.cat.exts, h.cat.gone = append(slices.Clone(h.cat.exts), ext(gonePkg, "Gone Comics")), nil
	h.cat.mu.Unlock()
	h.catalog(catalogEvery)
	if got := h.ask(hintChan, "Where is Gone Comics?"); got != "" {
		t.Errorf("listed again: %q", got)
	}
}

// TestSiteRemovedIgnored: hint_ignore holds for a removed extension's name.
func TestSiteRemovedIgnored(t *testing.T) {
	t.Parallel()
	h := removedHarness(t)
	h.change(func(s *Settings) { s.HintIgnore = "Gone Comics" })
	h.catalog(catalogTick)
	if got := h.ask(hintChan, "Where is Gone Comics?"); got != "" {
		t.Errorf("ignored: %q", got)
	}
}

// TestSiteRemovedImage: an image naming a removed extension alone gets the hint; a listed one on the screen
// decides, and a text that names a removed one is no reason to read an image.
func TestSiteRemovedImage(t *testing.T) {
	t.Parallel()
	h := removedHarness(t)
	if h.image(hintMsg(1, hintChan, member, "Gone Comics?")) != nil {
		t.Error("text naming a removed one: image wanted")
	}
	if h.image(hintMsg(1, hintChan, member, "Gone Quietly?")) == nil {
		t.Error("text naming a removed one without an issue: image not wanted")
	}
	h.cat.set(append(slices.Clone(h.cat.exts), ext("example.quiet", "Quiet Comics"))...)
	h.catalog(catalogEvery)
	if h.image(hintMsg(1, hintChan, member, "Quiet Comics?")) != nil {
		t.Error("text naming a listed one without an issue: image wanted")
	}
	h = removedHarness(t)
	for i, tt := range []struct {
		lines []string
		want  bool
	}{
		{[]string{"Gone Comics", "HTTP error 502"}, true},
		{[]string{"Gone Comics", "Gone Reader"}, false},
		{[]string{"Gone Comics", "Example Scans", "Other Reader"}, false},
	} {
		h.clk.Advance(8 * time.Minute)
		get := h.screen(snowflake.ID(uint64(i)+1), hintChan, snowflake.ID(uint64(i)+1215000000000000700), "")
		if got := get(tt.lines...); got != tt.want {
			t.Errorf("%q: answered %v, want %v", tt.lines, got, tt.want)
		}
		h.flush()
	}
	if got := h.texts(hintChan); len(got) != 1 || !strings.HasPrefix(got[0], "Removed: Gone Comics\n") {
		t.Errorf("hints = %q", got)
	}
}

// TestSiteLimits: in a thread a closed site problem and a removed extension are stored as not open and nothing
// waits for them; an open site problem is stored as open and waited for.
func TestSiteLimits(t *testing.T) {
	t.Parallel()
	fh := newFixHarness(t)
	h := fh.hintsHarness
	fh.edit(func(s *Settings) {
		s.Hints, s.HintChannels = HintsOn, []snowflake.ID{hintChan}
		s.Repositories[0].SiteLabels = siteTag
	})
	now := h.clk.Now()
	h.cat.remove(now.Add(-day), gonePkg, "Gone Comics")
	h.cat.list(thirdPkg, listing(extRepo, 1, now.Add(-20*day)))
	third := h.stored(4, "Third Source 502", siteTag)
	third.Updated = now
	h.index(
		h.stored(20, "Gone Comics is down", siteTag), // still open: nothing more will come of it
		h.closedAs(third, "not_planned", 0), h.stored(21, "Quiet Comics 502", siteTag),
	)
	h.cat.set(append(slices.Clone(h.cat.exts), ext("example.quiet", "Quiet Comics"))...)
	h.index()
	open := func(thread snowflake.ID) string {
		t.Helper()
		var out string
		if err := h.pool.QueryRow(h.ctx, `SELECT coalesce(string_agg(pkg || ' ' || open, ', ' ORDER BY pkg), '')
			FROM github_hint_threads WHERE thread_id = $1`, int64(thread)).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	h.clk.Advance(time.Minute)
	fh.say(hintThread, fixA, "Third Source doesn't load")
	h.clk.Advance(time.Minute)
	fh.say(hintThread, fixB, "Gone Comics is gone")
	fh.wantMentions("closed or removed")
	h.clk.Advance(time.Minute)
	fh.say(hintThread, fixA, "Quiet Comics doesn't load")
	if got, want := open(hintThread), "example.gone false, example.quiet true, example.third false"; got != want {
		t.Errorf("stored = %q, want %q; hints %q", got, want, h.texts(hintThread))
	}
	got := fh.mentions()
	if len(got) != 1 || !strings.Contains(got[0], "21") {
		t.Errorf("waited for = %q, want #21 alone", got)
	}
}

// TestSiteShadow: what Shadow writes of each kind.
func TestSiteShadow(t *testing.T) {
	t.Parallel()
	h := removedHarness(t)
	h.change(func(s *Settings) { s.Hints = HintsTrial })
	h.index(h.stored(22, "Other Reader 502", siteTag))
	h.step(hintMsg(1, hintChan, member, "Gone Comics is gone"))
	h.step(hintMsg(2, hintChan, otherMember, "Other Reader is broken"))
	var got []string
	for _, e := range h.would.Take() {
		for _, l := range e.Detail.Links {
			got = append(got, l.Text)
		}
	}
	want := []string{"example-org/app#20 (removed: Gone Comics)", "example-org/app#3", "example-org/app#22 (site problem)"}
	if !slices.Equal(got, want) {
		t.Errorf("shadow log = %q, want %q", got, want)
	}
}

// TestSiteLabelsEmpty: with no site_labels nothing is read for them and no hint changes, whatever the issues'
// labels; setting them rebuilds the map at the next run from what is stored.
func TestSiteLabelsEmpty(t *testing.T) {
	t.Parallel()
	h := removedHarness(t)
	h.change(func(s *Settings) { s.Repositories[0].SiteLabels = "" })
	h.cat.list(readerPkg, listing(extRepo, 4, h.clk.Now().Add(-20*day)))
	reads := h.cat.removedReads()
	h.index(h.stored(6, "Fourth Source search", siteTag), h.closedAs(h.stored(22, "Other Reader 502", siteTag), "not_planned", day))
	if n := h.cat.removedReads(); n != reads {
		t.Errorf("removed extensions read %d times, want none", n-reads)
	}
	if got, want := h.ask(hintChan, "Fourth Source is broken"), "Open issues with Fourth Source\n"+hintLink(6)+" Fourth Source search"+openNote; got != want {
		t.Errorf("open = %q, want %q", got, want)
	}
	if got, want := h.ask(hintChan, "Other Reader is broken"), "Open issues with Other Reader\n"+hintLink(3)+" Other Reader timeout"+openNote; got != want {
		t.Errorf("closed = %q, want %q", got, want)
	}
	if got := h.ask(hintChan, "Gone Comics is gone"); got != "" {
		t.Errorf("removed = %q", got)
	}

	h.catalog(catalogEvery)
	catalogs, requests := h.cat.count(), len(h.gh.requests())
	h.change(func(s *Settings) { s.Repositories[0].SiteLabels, s.Hints = siteTag, HintsOff })
	h.catalog(catalogTick)
	if got := numbers(h.m.issues.RemovedWith(gonePkg)); got != "#20" {
		t.Errorf("set, hints off: removed with %q", got)
	}
	if n := h.cat.count(); n != catalogs || len(h.gh.requests()) != requests {
		t.Errorf("catalog reads %d, want %d; %d requests", n, catalogs, len(h.gh.requests())-requests)
	}
}

// TestSiteFails: a failed read of the removed extensions keeps the map and the reason to build it again.
func TestSiteFails(t *testing.T) {
	t.Parallel()
	h := removedHarness(t)
	h.change(func(s *Settings) { s.Repositories[0].SiteLabels = "" })
	h.catalog(catalogTick)
	h.cat.failRemoved(errors.New("no database"))
	h.change(func(s *Settings) { s.Repositories[0].SiteLabels = siteTag })
	before := h.m.issues.Current()
	h.clk.Advance(catalogTick)
	if err := h.m.catalogRun(h.ctx); err == nil {
		t.Error("no error")
	}
	if h.m.issues.Current() != before {
		t.Error("map replaced")
	}
	h.cat.failRemoved(nil)
	h.catalog(catalogTick)
	if got := numbers(h.m.issues.RemovedWith(gonePkg)); got != "#20" {
		t.Errorf("after: removed with %q", got)
	}
}

// TestPickSite: open issues, then site problems, the open ones first, then fixed ones, three in all.
func TestPickSite(t *testing.T) {
	t.Parallel()
	s := extissues.NewSnapshot(extissues.NewCatalog(catalogFixture(), nil), true)
	issue := func(n int, updated, closed time.Time, site bool) *extissues.Issue {
		return &extissues.Issue{Key: appRepo, Repo: appRepo, Number: n, Title: "Other Reader", Updated: updated, Closed: closed, Site: site}
	}
	pick := func() string {
		picked := pickIssues(s, []string{scansPkg, readerPkg})
		out := make([]string, len(picked))
		for i := range picked {
			out[i] = fmt.Sprintf("%d %v", picked[i].issue.Number, picked[i].open())
		}
		return strings.Join(out, ", ")
	}
	check := func(want string) {
		t.Helper()
		if got := pick(); got != want {
			t.Errorf("picked %q, want %q", got, want)
		}
	}
	s.AddFixed(issue(1, time.Time{}, at(90), false), map[string]string{readerPkg: "1.6.2"})
	s.AddSite(issue(2, time.Time{}, at(95), true), []string{readerPkg})
	check("2 false, 1 false")
	s.Add(issue(3, at(1), time.Time{}, true), "")
	check("3 true, 2 false, 1 false")
	s.Add(issue(4, at(0), time.Time{}, false), "")
	check("4 true, 3 true, 2 false")
	if pkgs, _ := hintedPkgs(pickIssues(s, []string{readerPkg})); !slices.Equal(pkgs, openPkgs(readerPkg)) {
		t.Errorf("counted as %+v", pkgs)
	}
}

// getLabels answers GET /labels.
func (h *hintsHarness) getLabels() Labels {
	h.t.Helper()
	s, err := webapi.Collect(h.m)
	if err != nil {
		h.t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == PathLabels && ep.Method == http.MethodGet })
	if i < 0 || s.Endpoints[i].Cap != capSettingsView {
		h.t.Fatalf("endpoint %d", i)
	}
	rec := httptest.NewRecorder()
	v := webapi.Viewer{Member: core.Member{UserID: owner, GuildOwnerID: owner}}
	if err := s.Endpoints[i].Serve(rec, httptest.NewRequestWithContext(webapi.WithViewer(h.ctx, v), http.MethodGet, "/x", http.NoBody)); err != nil {
		h.t.Fatal(err)
	}
	var out Labels
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// TestLabelsPage: a repository's labels, most used first, those a setting can't hold and another spelling of
// one left out, a pull request's not counted, at most 200.
func TestLabelsPage(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	pull := h.stored(30, "Pull", "for pulls")
	pull.IsPR = true
	h.index(pull, h.stored(31, "A", siteTag, "a|b", strings.Repeat("x", 51), "zero\u200bwidth"),
		h.closedAs(h.stored(32, "B", siteTag, "site down", " spaced "), "completed", day))
	want := Labels{Repositories: []RepositoryLabels{{Repo: appRepo, Labels: []string{"bug", siteTag, "spaced"}}}}
	if got := h.getLabels(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("labels = %+v, want %+v", got, want)
	}
	many := make([]string, maxOfferedLabels+5)
	for i := range many {
		many[i] = fmt.Sprintf("label %03d", i)
	}
	h.index(h.stored(33, "C", many...))
	if got := h.getLabels().Repositories[0].Labels; len(got) != maxOfferedLabels || got[0] != "bug" {
		t.Errorf("%d labels, first %q", len(got), got[0])
	}
}

// TestHintGroups: the groups' titles, headings and closing lines.
func TestHintGroups(t *testing.T) {
	t.Parallel()
	about := func(n int, site bool, names ...string) HintIssue {
		return HintIssue{Issue: extissues.Issue{Repo: "r/r", Number: n, Title: "T", Site: site}, Extensions: names}
	}
	fixed := about(3, false, "Example Scans")
	fixed.Versions = []string{"1.6.33"}
	gone := func(n int, names ...string) HintIssue {
		h := about(n, true, names...)
		for i := range names {
			h.Removed = append(h.Removed, time.Unix(int64(1000*(i+1)), 0))
		}
		return h
	}
	const note = "Reported as a problem with the site, not the extension. No need to report it again."
	for _, tt := range []struct {
		name        string
		issues      []HintIssue
		title, body string
	}{
		{"site alone", []HintIssue{about(1, true, "Example Scans"), about(2, true, "Example Scans")}, "Site problem: Example Scans", "r/r#1 T\nr/r#2 T\n\n" + note},
		{
			"every group",
			[]HintIssue{about(1, false, "Example Scans"), about(2, true, "Example Scans"), fixed},
			"Open issues with Example Scans",
			"r/r#1 T" + openNote + "\n\n**Site problem**\nr/r#2 T\n" + note + "\n\n**Recently fixed**\nr/r#3 T\nMake sure you're on **Example Scans 1.6.33** or newer.",
		},
		{
			"site and fixed",
			[]HintIssue{about(2, true, "Other Reader"), fixed},
			"Site problem: Other Reader",
			"Other Reader: r/r#2 T\n\n" + note + "\n\n**Recently fixed**\nExample Scans: r/r#3 T\nMake sure you're on **Example Scans 1.6.33** or newer.",
		},
		{
			"removed",
			[]HintIssue{gone(1, "*Star*")},
			`Removed: \*Star\*`,
			"r/r#1 T\n\n**\\*Star\\*** was removed on <t:1000:D> because its site is down or broken.",
		},
		{
			"two removed with one issue",
			[]HintIssue{gone(1, "Example Scans", "Other Reader"), gone(2, "Example Scans")},
			"Removed: Example Scans and Other Reader",
			"Example Scans and Other Reader: r/r#1 T\nExample Scans: r/r#2 T\n\n" +
				"**Example Scans** was removed on <t:1000:D> because its site is down or broken.\n" +
				"**Other Reader** was removed on <t:2000:D> because its site is down or broken.",
		},
	} {
		m := HintReply(1, tt.issues, false)
		if e := m.Embeds[0]; e.Title != tt.title || e.Description != tt.body {
			t.Errorf("%s: title %q, body\n%s\nwant %q\n%s", tt.name, e.Title, e.Description, tt.title, tt.body)
		}
	}
}

// longestSiteHints are the hints with a site problem, a removal and every group at their longest.
func longestSiteHints(issues []HintIssue) map[string]*discord.MessageCreate {
	site, gone, all := slices.Clone(issues), slices.Clone(issues), slices.Clone(issues)
	for i := range issues {
		site[i].Versions, gone[i].Versions = nil, nil
		site[i].Issue.Site = true
		gone[i].Removed = []time.Time{time.Unix(1<<40, 0), time.Unix(1<<40, 0)}
	}
	all[0].Versions, all[1].Versions, all[1].Issue.Site = nil, nil, true
	s, g, a := HintReply(1, site, true), HintReply(1, gone, true), HintReply(1, all, true)
	return map[string]*discord.MessageCreate{"site hint": &s, "removed hint": &g, "hint with every group": &a}
}
