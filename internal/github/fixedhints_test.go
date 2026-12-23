package github

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
)

// list sets where pkg is listed.
func (f *fakeCatalog) list(pkg string, in ...extindex.Listing) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listed == nil {
		f.listed = map[string][]extindex.Listing{}
	}
	f.listed[pkg] = in
}

// listing is version code of a package, seen at at, the check before it a minute earlier.
func listing(url string, code int64, at time.Time) extindex.Listing {
	return extindex.Listing{URL: url, Code: code, Version: fmt.Sprintf("1.6.%d", code), At: at, Since: at.Add(-time.Minute)}
}

// fixedText is what the published snapshot holds of pkg's fixed issues, as "version #n #n …"; "" for none.
func (h *hintsHarness) fixedText(pkg string) string {
	e, _ := h.m.issues.Current().Extension(pkg)
	out := e.Version
	for _, i := range e.Fixed {
		out += fmt.Sprintf(" #%d", i.Number)
	}
	return out
}

// newerCase is a package's listings and what they say of an issue closed at the test's time.
type newerCase struct {
	name string
	in   []extindex.Listing
	want string
}

// newerCases are the listings of a package whose issue was closed at closed.
func newerCases(closed time.Time) []newerCase {
	after := closed.Add
	span := func(since, at time.Duration) extindex.Listing {
		l := listing(extRepo, 8, after(at))
		l.Since = after(since)
		return l
	}
	unknown := func(at time.Duration) extindex.Listing {
		l := listing(extRepo, 8, after(at))
		l.Since = time.Time{}
		return l
	}
	first := func(l extindex.Listing, at time.Duration) extindex.Listing {
		l.Added = after(at)
		return l
	}
	return []newerCase{
		{"the package new since the closing", []extindex.Listing{first(listing(extRepo, 8, after(20*time.Minute)), 20*time.Minute)}, ""},
		{"its second version", []extindex.Listing{first(listing(extRepo, 8, after(48*time.Hour)), 20*time.Minute)}, ""},
		{"the package new before the closing", []extindex.Listing{first(listing(extRepo, 8, after(20*time.Minute)), -20*time.Minute)}, "1.6.8"},
		{"new in one of two repositories", []extindex.Listing{listing(extRepo, 8, after(5*time.Minute)), first(listing(extRepo2, 8, after(9*time.Minute)), 9*time.Minute)}, "1.6.8"},
		{"published after", []extindex.Listing{listing(extRepo, 8, after(20*time.Minute))}, "1.6.8"},
		{"published before", []extindex.Listing{listing(extRepo, 8, after(-20*time.Minute))}, ""},
		{"seen at the closing", []extindex.Listing{listing(extRepo, 8, closed)}, ""},
		{"not published since the seed", []extindex.Listing{{URL: extRepo, Code: 8, Version: "1.6.8"}}, ""},
		{"removed", nil, ""},
		{"a check across the closing", []extindex.Listing{span(-10*time.Minute, 5*time.Minute)}, "1.6.8"},
		{"a long gap across the closing", []extindex.Listing{span(-10*time.Minute, 6*time.Minute)}, ""},
		{"a long gap, an hour after", []extindex.Listing{span(-10*time.Hour, time.Hour)}, "1.6.8"},
		{"an unknown gap", []extindex.Listing{unknown(59 * time.Minute)}, ""},
		{"an unknown gap, an hour after", []extindex.Listing{unknown(time.Hour)}, "1.6.8"},
		{"two repositories, one version", []extindex.Listing{listing(extRepo, 8, after(5*time.Minute)), listing(extRepo2, 8, after(9*time.Minute))}, "1.6.8"},
		{"two repositories, two versions", []extindex.Listing{listing(extRepo, 8, after(5*time.Minute)), listing(extRepo2, 9, after(9*time.Minute))}, ""},
		{"two repositories, one before", []extindex.Listing{listing(extRepo, 8, after(5*time.Minute)), listing(extRepo2, 8, after(-time.Hour))}, ""},
	}
}

// TestNewerVersion: the version to name is the one listed now, if it came out after the closing by ADR 0027
// §1's order.
func TestNewerVersion(t *testing.T) {
	t.Parallel()
	closed := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	for _, tt := range newerCases(closed) {
		if got, ok := newerVersion(tt.in, closed, longestSpan(5*time.Minute)); got != tt.want || ok != (tt.want != "") {
			t.Errorf("%s = %q, %v; want %q", tt.name, got, ok, tt.want)
		}
	}
}

// TestCatalogFixed: which closed issues the snapshot lists, whatever they were closed as, with the
// version listed now and not that of the fix.
func TestCatalogFixed(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	closed := h.clk.now().Add(-2 * time.Hour)
	h.cat.list(readerPkg, listing(extRepo, 9, closed.Add(20*time.Minute)))
	h.cat.list(thirdPkg, listing(extRepo, 4, closed.Add(20*time.Minute)))
	h.gh.put(appID,
		ghItem{number: 20, title: "Other Reader 403", state: "closed", reason: "completed", updated: closed},
		ghItem{number: 21, title: "Blank", body: formBody("Other Reader"), state: "closed", reason: "completed", updated: closed.Add(time.Minute)},
		ghItem{number: 22, title: "Other Reader no", state: "closed", reason: "not_planned", updated: closed},
		ghItem{number: 23, title: "Other Reader twice", state: "closed", reason: "duplicate", updated: closed},
		ghItem{number: 24, title: "Other Reader pull", pr: true, state: "closed", reason: "completed", updated: closed},
		ghItem{number: 25, title: "Third Source label", state: "closed", reason: "completed", labels: []string{"Meta"}, updated: closed},
		ghItem{number: 26, title: "Fourth Source, unpublished", state: "closed", reason: "completed", updated: closed},
	)
	h.change(func(s *Settings) { s.Repositories[0].SkipLabels = "meta" })
	sync := func() {
		t.Helper()
		for range 6 { // two items a page
			h.run(pollEvery)
		}
		h.catalog(catalogEvery)
	}
	want := func(what, reader, third, fourth string) {
		t.Helper()
		if r, th, f := h.fixedText(readerPkg), h.fixedText(thirdPkg), h.fixedText(fourthPkg); r != reader || th != third || f != fourth {
			t.Errorf("%s: fixed = %q, %q, %q; want %q, %q, %q", what, r, th, f, reader, third, fourth)
		}
	}
	sync()
	want("closed", "1.6.9 #21 #20", "", "")
	if got := h.open(readerPkg); got != "1: example-org/app#3" {
		t.Errorf("open = %q", got)
	}

	// Two versions later, the fourth's first, and a label taken off.
	h.cat.list(readerPkg, listing(extRepo, 11, h.clk.now()))
	h.cat.list(fourthPkg, listing(extRepo, 2, h.clk.now()))
	h.change(func(s *Settings) { s.Repositories[0].SkipLabels = "" })
	h.catalog(catalogEvery)
	want("published", "1.6.11 #21 #20", "1.6.4 #25", "1.6.2 #26")

	// A request fulfilled: the extension is new since, at its first version and at its second.
	for _, code := range []int64{2, 3} {
		l := listing(extRepo, code, h.clk.now())
		l.Added = closed.Add(time.Hour)
		h.cat.list(fourthPkg, l)
		h.catalog(catalogEvery)
		want("requested", "1.6.11 #21 #20", "1.6.4 #25", "")
	}
	h.cat.list(fourthPkg, listing(extRepo, 2, h.clk.now()))
	h.catalog(catalogEvery)

	h.gh.edit(appID, func(r *ghRepo) { r.items[21].state, r.items[21].updated = "open", h.clk.now() })
	sync()
	want("reopened", "1.6.11 #20", "1.6.4 #25", "1.6.2 #26")
	if got := h.open(readerPkg); got != "2: example-org/app#21 example-org/app#3" {
		t.Errorf("open after reopening = %q", got)
	}

	h.cat.list(readerPkg)
	h.catalog(catalogEvery)
	want("removed", "", "1.6.4 #25", "1.6.2 #26")
}

// TestCatalogFixedAbout: a fixed issue is about what its form answer names when that is one extension, else the
// one to three its title names, as for fixed replies; an open one still counts for every name in either.
func TestCatalogFixedAbout(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	closed := h.clk.now().Add(-2 * time.Hour)
	for i, p := range []string{scansPkg, readerPkg, thirdPkg, fourthPkg} {
		h.cat.list(p, listing(extRepo, int64(i+1), closed.Add(20*time.Minute)))
	}
	h.gh.put(appID,
		ghItem{number: 20, title: "Same captcha as Example Scans", body: formBody("Other Reader"), state: "closed", reason: "completed", updated: closed},
		ghItem{number: 21, title: "Example Scans, Other Reader, Third Source, Fourth Source", state: "closed", reason: "completed", updated: closed},
		ghItem{number: 22, title: "Third Source", body: formBody("Other Reader and Fourth Source"), state: "closed", reason: "completed", updated: closed},
		ghItem{number: 23, title: "Same captcha as Third Source", body: formBody("Other Reader"), state: "open", updated: closed},
	)
	for range 6 {
		h.run(pollEvery)
	}
	h.catalog(catalogEvery)
	for pkg, want := range map[string]string{scansPkg: "", readerPkg: "1.6.2 #20", thirdPkg: "1.6.3 #22", fourthPkg: ""} {
		if got := h.fixedText(pkg); got != want {
			t.Errorf("%s: fixed = %q, want %q", pkg, got, want)
		}
	}
	for _, pkg := range []string{readerPkg, thirdPkg} {
		if got := h.open(pkg); !strings.Contains(got, "example-org/app#23") {
			t.Errorf("%s: open = %q, want #23 in it", pkg, got)
		}
	}
}

// TestCatalogFixedDays: an issue shows for hint_fixed_days after its closing, not at them; a changed setting
// rebuilds the map at the next run, and with 0, or hints off, there is none, nor a read of what is listed.
func TestCatalogFixedDays(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	closed := h.clk.now().Add(-time.Hour)
	h.cat.list(readerPkg, listing(extRepo, 9, closed.Add(time.Minute)))
	h.gh.put(appID, ghItem{number: 20, title: "Other Reader 403", state: "closed", reason: "completed", updated: closed})
	h.run(pollEvery)
	h.run(pollEvery)
	want := func(what, want string) {
		t.Helper()
		if got := h.fixedText(readerPkg); got != want {
			t.Errorf("%s: fixed = %q, want %q", what, got, want)
		}
	}
	at := func(d time.Duration) time.Duration { return closed.Add(d).Sub(h.clk.now()) }
	const week = 7 * 24 * time.Hour
	h.catalog(at(week - time.Second))
	want("a second before the edge", "1.6.9 #20")
	h.catalog(at(week + catalogEvery)) // the next read
	want("past the edge", "")

	reads := h.cat.count()
	h.change(func(s *Settings) { s.HintFixedDays = 8 })
	h.catalog(catalogTick)
	want("8 days", "1.6.9 #20")
	h.change(func(s *Settings) { s.HintFixedDays = 0 })
	h.cat.mu.Lock()
	h.cat.logErr = errors.New("unreadable") // a read of what is listed would fail the run
	h.cat.mu.Unlock()
	h.catalog(catalogTick)
	want("0 days", "")
	h.change(func(s *Settings) { s.HintFixedDays, s.Hints = 30, HintsOff })
	h.catalog(catalogTick)
	want("hints off", "")
	if n := h.cat.count(); n != reads {
		t.Errorf("catalog reads = %d, want %d", n, reads)
	}
	h.change(func(s *Settings) { s.Hints = HintsTrial })
	h.clk.add(catalogTick)
	if err := h.m.catalogRun(h.ctx); err == nil {
		t.Error("what is listed can't be read: want an error")
	}
	want("a failed read keeps the map", "")
}

// TestCatalogFixedEdge: exactly hint_fixed_days after its closing an issue is out.
func TestCatalogFixedEdge(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	closed := h.clk.now()
	h.gh.put(appID, ghItem{number: 20, title: "Other Reader 403", state: "closed", reason: "completed", updated: closed})
	h.run(pollEvery)
	h.run(pollEvery)
	for _, tt := range []struct {
		cutoff time.Time
		want   int
	}{{closed.Add(-time.Second), 1}, {closed, 0}} {
		got, err := fixedIssues(h.ctx, h.pool, testGuild, appRepo, tt.cutoff, 10)
		if err != nil || len(got) != tt.want {
			t.Errorf("closed after %v = %+v, %v; want %d", tt.cutoff, got, err, tt.want)
		}
	}
}

// TestPickFixed: open issues first, then fixed ones by closing, 3 in all; an issue of two extensions once,
// with each one's version.
func TestPickFixed(t *testing.T) {
	t.Parallel()
	s := extissues.NewSnapshot(extissues.NewCatalog(catalogFixture(), nil), true)
	versions := map[string]string{scansPkg: "1.6.1", readerPkg: "1.6.2"}
	pick := func() string {
		picked := pickIssues(s, []string{scansPkg, readerPkg})
		out := make([]string, 0, len(picked))
		for _, h := range picked {
			out = append(out, fmt.Sprintf("#%d %s %s", h.issue.Number, strings.Join(h.names, "+"), strings.Join(h.versions, "+")))
		}
		return strings.Join(out, "; ")
	}
	fixed := func(n int, title string, closed time.Time) {
		about := map[string]string{}
		for _, p := range named(s, title, "") {
			about[p] = versions[p]
		}
		s.AddFixed(&extissues.Issue{Key: appRepo, Repo: appRepo, Number: n, Title: title, Closed: closed}, about)
	}
	open := func(n int, updated time.Time) {
		s.Add(&extissues.Issue{Key: appRepo, Repo: appRepo, Number: n, Title: "Other Reader", Updated: updated}, "")
	}
	fixed(1, "Example Scans", at(90))
	fixed(2, "Example Scans, Other Reader", at(95))
	fixed(3, "Other Reader", at(80))
	fixed(4, "Other Reader", at(70))
	if got, want := pick(), "#2 Example Scans+Other Reader 1.6.1+1.6.2; #1 Example Scans 1.6.1; #3 Other Reader 1.6.2"; got != want {
		t.Errorf("fixed = %q, want %q", got, want)
	}
	open(5, at(1))
	open(6, at(2))
	if got, want := pick(), "#6 Other Reader ; #5 Other Reader ; #2 Example Scans+Other Reader 1.6.1+1.6.2"; got != want {
		t.Errorf("two open = %q, want %q", got, want)
	}
	open(7, at(3))
	if got, want := pick(), "#7 Other Reader ; #6 Other Reader ; #5 Other Reader "; got != want {
		t.Errorf("three open = %q, want %q", got, want)
	}
}

// fixedHint is the harness with Other Reader's only open issue, #3, closed and its extension out since.
func fixedHint(t *testing.T) *hintsHarness {
	t.Helper()
	h := newHintsHarness(t)
	h.gh.edit(appID, func(r *ghRepo) {
		it := r.items[3]
		it.state, it.reason, it.updated = "closed", "completed", h.clk.now()
	})
	h.run(pollEvery)
	h.cat.list(readerPkg, listing(extRepo, 9, h.clk.now()))
	h.catalog(catalogEvery)
	return h
}

// texts are the hints sent in ch, title and body.
func (h *hintsHarness) texts(ch snowflake.ID) []string {
	var out []string
	for _, c := range h.rest.Created() {
		if c.ChannelID == ch && len(c.Message.Embeds) == 1 {
			out = append(out, c.Message.Embeds[0].Title+"\n"+c.Message.Embeds[0].Description)
		}
	}
	return out
}

const fixedHintText = "Recently fixed: Other Reader\n[example-org/app#3](https://github.com/example-org/app/issues/3) Other Reader timeout\n" +
	"Make sure you're on **Other Reader 1.6.9** or newer."

// TestFixedHint: a fixed issue is hinted under the limits of the others: the waits, a thread's once per
// extension and its dismissal; an exempt member and a message with an issue get none.
func TestFixedHint(t *testing.T) {
	t.Parallel()
	h := fixedHint(t)
	h.post(hintMsg(1, hintChan, owner, "Other Reader times out")) // staff
	h.post(hintMsg(2, hintChan, member, "Other Reader times out, #1"))
	if got := h.texts(hintChan); len(got) != 0 {
		t.Fatalf("staff, or pointing at an issue: hints = %q", got)
	}
	h.post(hintMsg(3, hintChan, member, "Other Reader times out"))
	h.post(hintMsg(4, hintChan, otherMember, "Other Reader times out")) // the channel's wait
	if got := h.texts(hintChan); !slices.Equal(got, []string{fixedHintText}) {
		t.Errorf("hints = %q, want %q", got, fixedHintText)
	}

	const user, user2, user3 snowflake.ID = 1215000000000000601, 1215000000000000602, 1215000000000000603
	h.post(hintMsg(5, hintThread, user, "Other Reader times out"))
	h.post(hintMsg(6, hintThread, user2, "Other Reader times out"))
	if got := h.texts(hintThread); !slices.Equal(got, []string{fixedHintText}) {
		t.Fatalf("hints in the thread = %q, want one", got)
	}
	if got := h.threadRows(hintThread); len(got) != 1 || !strings.HasPrefix(got[0], readerPkg+"@") {
		t.Errorf("thread rows = %v", got)
	}

	id := h.rest.Created()[len(h.rest.Created())-1]
	h.press(user, nil, hintThread, true, snowflake.ID(len(h.rest.Created())), hintButton(t, id.Message).CustomID)
	h.restart() // the waits forgotten: only what is stored holds
	h.post(hintMsg(7, hintThread, user3, "Example Scans is broken"))
	if got := h.texts(hintThread); len(got) != 1 {
		t.Errorf("hints after the dismissal = %q", got[1:])
	}
}

// TestFixedHintBoth: with an open issue the fixed one comes after it, the version last.
func TestFixedHintBoth(t *testing.T) {
	t.Parallel()
	h := fixedHint(t)
	h.post(hintMsg(1, hintChan, member, "Third Source and Other Reader time out"))
	want := "Open issues with Third Source\nThird Source: [example-org/app#4](https://github.com/example-org/app/issues/4) Third Source login\n\n" +
		"**Recently fixed**\nOther Reader: [example-org/app#3](https://github.com/example-org/app/issues/3) Other Reader timeout\n" +
		"Make sure you're on **Other Reader 1.6.9** or newer."
	if got := h.texts(hintChan); !slices.Equal(got, []string{want}) {
		t.Errorf("hints = %q, want %q", got, want)
	}
}

// TestFixedHintTrial: in Shadow a fixed issue is logged as an open one is, and nothing sent.
func TestFixedHintTrial(t *testing.T) {
	t.Parallel()
	h := fixedHint(t)
	h.change(func(s *Settings) { s.Hints = HintsTrial })
	h.post(hintMsg(1, hintChan, member, "Other Reader times out"))
	if got := h.rest.Created(); len(got) != 0 {
		t.Errorf("sent %+v", got)
	}
	const name = "example-org/app#3 (fixed: Other Reader 1.6.9)"
	if got := h.logs.String(); !strings.Contains(got, `msg="would hint"`) || !strings.Contains(got, `issues="`+name+`"`) {
		t.Errorf("log = %s", got)
	}
	if got := h.would.Take(); len(got) != 1 || len(got[0].Detail.Links) != 1 || got[0].Detail.Links[0].Text != name ||
		got[0].Detail.Links[0].URL != "https://github.com/example-org/app/issues/3" {
		t.Errorf("shadow log = %+v", got)
	}
	if got := healthFigure(h.m, "Would hint"); !strings.HasPrefix(got, name+" <") {
		t.Errorf("Would hint = %q", got)
	}
}

// reopen opens issue #3, Other Reader's, again.
func (h *hintsHarness) reopen() {
	h.gh.edit(appID, func(r *ghRepo) {
		it := r.items[3]
		it.state, it.reason, it.updated = "open", "", h.clk.now()
	})
	h.run(pollEvery)
	h.catalog(catalogEvery)
}

// TestFixedHintThenOpen: a hint with only fixed issues holds back its like, not the first one about an open
// issue: not for the member, nor in the thread, a restart between. That one then holds back both.
func TestFixedHintThenOpen(t *testing.T) {
	t.Parallel()
	for _, ch := range []snowflake.ID{hintChan, hintThread} {
		h := fixedHint(t)
		say := func(id snowflake.ID, want int) {
			t.Helper()
			h.clk.add(time.Minute) // past the member's own wait
			h.post(hintMsg(id, ch, member, "Other Reader times out"))
			if got := h.texts(ch); len(got) != want {
				t.Fatalf("channel %d, message %d: %d hints, want %d: %q", ch, id, len(got), want, got)
			}
		}
		say(1, 1)
		say(2, 1)
		h.reopen()
		say(3, 2)
		if got := h.texts(ch)[1]; !strings.HasPrefix(got, "Open issues with Other Reader\n") {
			t.Errorf("second hint = %q", got)
		}
		say(4, 2)
		h.gh.edit(appID, func(r *ghRepo) {
			it := r.items[3]
			it.state, it.reason, it.updated = "closed", "completed", h.clk.now()
		})
		h.run(pollEvery)
		h.cat.list(readerPkg, listing(extRepo, 10, h.clk.now()))
		h.catalog(catalogEvery)
		say(5, 2)
	}
}

// TestThreadHintsFree: a thread's stored limits: each extension once, 3 hints; those with only fixed issues
// count against their like alone, those with an open one against both.
func TestThreadHintsFree(t *testing.T) {
	t.Parallel()
	open, fixed := hintPkg{"p", true}, hintPkg{"p", false}
	for _, tt := range []struct {
		name string
		th   threadHints
		want []hintPkg
	}{
		{"new", threadHints{}, []hintPkg{open, fixed}},
		{"another extension's", threadHints{pkgs: []string{"q"}, openPkgs: []string{"q"}, hints: 1, openHints: 1}, []hintPkg{open, fixed}},
		{"hinted fixed", threadHints{pkgs: []string{"p"}, hints: 1}, []hintPkg{open}},
		{"hinted open", threadHints{pkgs: []string{"p"}, openPkgs: []string{"p"}, hints: 1, openHints: 1}, nil},
		{"3 hints, 2 open", threadHints{hints: 3, openHints: 2}, []hintPkg{open}},
		{"3 open", threadHints{hints: 3, openHints: 3}, nil},
		{"dismissed", threadHints{dismissed: true}, nil},
	} {
		if got := tt.th.free([]hintPkg{open, fixed}); !slices.Equal(got, tt.want) {
			t.Errorf("%s: free = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestThreadHintsStored: what a thread's hints are stored as and read back.
func TestThreadHintsStored(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	add := func(msg snowflake.ID, pkgs ...hintPkg) {
		t.Helper()
		repos := slices.Repeat([]string{appRepo}, len(pkgs))
		if err := addThreadHints(h.ctx, h.pool, testGuild, hintThread, msg, h.clk.now(), pkgs, repos); err != nil {
			t.Fatal(err)
		}
	}
	add(1, hintPkg{"p", false})
	add(2, hintPkg{"p", true}, hintPkg{"q", false})
	add(3, hintPkg{"r", true})
	got, err := readThreadHints(h.ctx, h.pool, testGuild, hintThread)
	want := threadHints{pkgs: []string{"p", "p", "q", "r"}, openPkgs: []string{"p", "r"}, hints: 3, openHints: 2}
	if err != nil || !slices.Equal(got.pkgs, want.pkgs) || !slices.Equal(got.openPkgs, want.openPkgs) || got.hints != want.hints || got.openHints != want.openHints {
		t.Errorf("stored = %+v, %v; want %+v", got, err, want)
	}
}

// TestFixedHintLimits: a hint with only fixed issues takes the member's wait and those of its like, and
// gives them back when it went out to no one; one with an open issue holds back both.
func TestFixedHintLimits(t *testing.T) {
	t.Parallel()
	l, w := newHintLimits(), defaultWaits()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	fixed := []hintPkg{{"p", false}}
	if !l.admit(hintChan, member, fixed, false, w, now) {
		t.Fatal("not admitted")
	}
	later := now.Add(time.Minute)
	if got := l.mayAdmit(hintChan, otherMember, fixed, false, w, later); len(got) != 0 {
		t.Errorf("its like in the channel = %v", got)
	}
	if got := l.mayAdmit(hintChan, otherMember, openPkgs("p"), false, w, later); len(got) != 1 {
		t.Error("held back an open one in the channel")
	}
	if got := l.mayAdmit(hintChan, member, openPkgs("p"), false, w, now); len(got) != 0 {
		t.Error("the member's own wait didn't count")
	}
	l.unsent(hintChan, member, fixed, false, now)
	if got := l.mayAdmit(hintChan, member, fixed, false, w, now); len(got) != 1 {
		t.Error("after unsent: still held back")
	}
	if !l.admit(hintChan, member, openPkgs("p"), false, w, now) {
		t.Fatal("not admitted")
	}
	if got := l.mayAdmit(hintChan2, member, []hintPkg{{"p", false}, {"p", true}}, false, w, later); len(got) != 0 {
		t.Errorf("after one with an open issue = %v, want neither", got)
	}
}

// TestFixedHintNoMention: a thread waits for the open issues of a hint, not for the fixed: that one is out.
func TestFixedHintNoMention(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.edit(func(s *Settings) { s.Hints, s.HintChannels = HintsOn, []snowflake.ID{hintChan} })
	h.closeIssue(3, "completed", "pr")
	h.cat.list(readerPkg, listing(extRepo, 9, h.clk.now()))
	h.catalog(catalogEvery)
	h.say(hintThread, fixA, "Other Reader and Third Source don't load")
	got := h.texts(hintThread)
	if len(got) != 1 || !strings.Contains(got[0], "app#3") {
		t.Fatalf("hints = %q", got)
	}
	hint, _ := h.sentHint(hintThread)
	h.wantMentions("open one alone", fixRow(hintThread, 4, hint, 0, "-"))
}

// TestFixedHintOnlyNoMention: after a hint with fixed issues alone nothing waits.
func TestFixedHintOnlyNoMention(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.edit(func(s *Settings) { s.Hints, s.HintChannels = HintsOn, []snowflake.ID{hintChan} })
	h.closeIssue(3, "completed", "pr")
	h.cat.list(readerPkg, listing(extRepo, 9, h.clk.now()))
	h.catalog(catalogEvery)
	h.say(hintThread, fixA, "Other Reader doesn't load")
	if got := h.texts(hintThread); len(got) != 1 || !strings.HasPrefix(got[0], "Recently fixed: Other Reader") {
		t.Fatalf("hints = %q", got)
	}
	h.wantMentions("fixed ones alone")
}
