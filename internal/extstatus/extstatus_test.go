package extstatus_test

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const (
	scans  = "example.scans"
	reader = "example.reader"
	gone   = "example.gone" // not listed
	status = snowflake.ID(1215000000000000050)
)

func at(minutes int) time.Time {
	return time.Date(2026, 12, 13, 10, minutes, 0, 0, time.UTC)
}

// listed holds Example Scans, Other Reader, Sample Comics Plus (which four extensions are named) and an
// ignored Quiet Comics.
func listed() *extissues.Snapshot {
	plus := []string{"Sample Comics Plus"}
	exts := []extmatch.Extension{
		{Pkg: scans, Names: []string{"Example Scans"}},
		{Pkg: reader, Names: []string{"Other Reader"}},
		{Pkg: "example.a", Names: plus},
		{Pkg: "example.b", Names: plus},
		{Pkg: "example.c", Names: plus},
		{Pkg: "example.d", Names: plus},
	}
	return extissues.NewSnapshot(extissues.NewCatalog(exts, []string{"Quiet Comics"}), true)
}

func update(id string, minutes int, names ...extstatus.Name) extstatus.Update {
	return extstatus.Update{
		ID: id, Names: names, Short: "Use the site.", At: at(minutes), Channel: status,
		URL: "https://discord.com/channels/1/" + status.String() + "/" + id,
	}
}

func ext(pkg, name string) extstatus.Name { return extstatus.Name{Pkg: pkg, Name: name} }

func typed(name string) extstatus.Name { return extstatus.Name{Name: name} }

// text is named as "name(packages)=update", separated by spaces; an extension no longer listed has a * before it.
func text(named []extstatus.Named) string {
	out := make([]string, len(named))
	for i, n := range named {
		out[i] = strings.ReplaceAll(n.Name, " ", "") + "(" + strings.Join(n.Pkgs, ",") + ")="
		if n.Update != nil {
			out[i] += n.Update.ID
		}
		if !n.Listed {
			out[i] = "*" + out[i]
		}
	}
	return strings.Join(out, " ")
}

func TestFind(t *testing.T) {
	t.Parallel()
	s := extstatus.NewSnapshot([]extstatus.Update{
		update("1", 9, ext(scans, "Example Scans"), ext(reader, "Other Reader"), ext(gone, "Gone Manga")),
		update("2", 1, ext(scans, "Example Scans")),
		update("3", 2, ext(scans, "Example Scans")),
		update("4", 3, typed("Sample Comics"), typed("Quiet Comics")),
		update("5", 3, typed("Gone Manga"), typed("Old Toons")),
		update("6", 3, typed("Other Reader")), // listed by now
		update("7", 0, ext(scans, "Former Name")),
	})
	for in, want := range map[string]string{
		"Example Scans is down":            "ExampleScans(" + scans + ")=3", // the fewest extensions, then the newest
		"Other Reader is down":             "OtherReader(" + reader + ")=1", // its typed name isn't meant any more
		"Example Scans, Other Reader":      "ExampleScans(" + scans + ")=3 OtherReader(" + reader + ")=1",
		"Example Scans and Old Toons":      "ExampleScans(" + scans + ")=3", // a listed extension comes first
		"Gone Manga":                       "*GoneManga(" + gone + ")=5",
		"oldtoons, and Gone Manga":         "*OldToons()=5 *GoneManga(" + gone + ")=5",
		"Sample Comics":                    "*SampleComics()=4",
		"Sample Comics Plus":               "", // a longer listed name, though of too many
		"Quiet Comics":                     "", // ignored
		"Former Name":                      "", // of a listed extension
		"nothing here":                     "",
		"Sample Comics Plus Sample Comics": "*SampleComics()=4",
	} {
		if got := text(s.Find(listed(), in)); got != want {
			t.Errorf("Find(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"Ongoing • Example Scans (EN)": "ExampleScans(" + scans + ")=3",
		"Old Toons":                    "*OldToons()=5",
		"Read at Old Toons":            "",
		"Sample Comics Plus":           "",
		"Quiet Comics":                 "",
	} {
		if got := text(s.Screen(listed(), []string{"12:30", in})); got != want {
			t.Errorf("Screen(%q) = %q, want %q", in, got, want)
		}
	}
	if u, ok := s.Get("5"); !ok || u.ID != "5" {
		t.Errorf("Get = %+v, %v", u, ok)
	}
	if _, ok := s.Get("8"); ok {
		t.Error("an update that isn't up is there")
	}
}

// TestFindNone: without updates only the listed extensions are found, and nothing of an empty catalog.
func TestFindNone(t *testing.T) {
	t.Parallel()
	for name, s := range map[string]*extstatus.Snapshot{"zero": {}, "none": extstatus.NewSnapshot(nil)} {
		if got := text(s.Find(listed(), "Example Scans and Old Toons")); got != "ExampleScans("+scans+")=" {
			t.Errorf("%s: %q", name, got)
		}
		if s.Find(listed(), "Old Toons") != nil || s.Screen(listed(), []string{"Old Toons"}) != nil || s.PointedAt("<#"+status.String()+">") {
			t.Errorf("%s: something found", name)
		}
	}
	s := extstatus.NewSnapshot([]extstatus.Update{update("1", 1, typed("Old Toons"))})
	if got := text(s.Find(extissues.NewSnapshot(extissues.NewCatalog(nil, nil), true), "Old Toons")); got != "*OldToons()=1" {
		t.Errorf("none listed: %q", got)
	}
	if s.Find(&extissues.Snapshot{}, "Old Toons") != nil || s.Screen(&extissues.Snapshot{}, []string{"Old Toons"}) != nil {
		t.Error("found before there is a catalog")
	}
}

// TestIgnoredSpelling: a name ignored in one spelling, with or without its last s, is ignored in both.
func TestIgnoredSpelling(t *testing.T) {
	t.Parallel()
	for _, ignored := range []string{"Old Toon", "Old Toons"} {
		for _, name := range []string{"Old Toon", "Old Toons"} {
			listed := extissues.NewSnapshot(extissues.NewCatalog(nil, []string{ignored}), true)
			s := extstatus.NewSnapshot([]extstatus.Update{update("1", 1, typed(name))})
			for _, in := range []string{"old toon is down", "Old Toons is down"} {
				if got := text(s.Find(listed, in)); got != "" {
					t.Errorf("%q ignored, %q typed: Find(%q) = %q", ignored, name, in, got)
				}
			}
		}
	}
}

// TestTold: who was told of an update is known for the wait asked with, and forgotten when it went out to no one.
func TestTold(t *testing.T) {
	t.Parallel()
	const member, other = snowflake.ID(1), snowflake.ID(2)
	s := extstatus.New()
	check := func(what string, member snowflake.ID, id string, wait time.Duration, now int, want bool) {
		t.Helper()
		if got := s.Told(member, id, wait, at(now)); got != want {
			t.Errorf("%s: told %v", what, got)
		}
	}
	s.Tell(member, "a", at(1))
	check("within the wait", member, "a", 5*time.Minute, 5, true)
	check("past it", member, "a", 5*time.Minute, 6, false)
	check("without one", member, "a", 0, 1, false)
	check("another update", member, "b", time.Hour, 5, false)
	check("another member", other, "a", time.Hour, 5, false)
	s.Tell(member, "a", at(9))
	s.Untell(member, "a", at(1))
	check("told again since", member, "a", time.Hour, 10, true)
	s.Tell(member, "a", at(20))
	s.Untell(member, "a", at(20))
	check("not sent, told before", member, "a", time.Hour, 21, true)
	check("not sent, told before the wait", member, "a", 5*time.Minute, 21, false)
	s.Untell(member, "a", at(9))
	check("not sent", member, "a", time.Hour, 10, false)
	for i := range 10001 {
		s.Tell(other, fmt.Sprint(i), at(0).Add(time.Duration(i)*time.Second))
	}
	first, last := s.Told(other, "0", 9999*time.Hour, at(0)), s.Told(other, "10000", 9999*time.Hour, at(0))
	if first || !last {
		t.Errorf("full: the oldest %v, the newest %v", first, last)
	}
	var none *extstatus.Service
	none.Tell(member, "a", at(1))
	none.Untell(member, "a", at(1))
	if none.Told(member, "a", time.Hour, at(1)) {
		t.Error("a nil service holds something")
	}
}

func TestPointedAt(t *testing.T) {
	t.Parallel()
	s := extstatus.NewSnapshot([]extstatus.Update{update("1", 1, typed("Old Toons"))})
	ch := status.String()
	for in, want := range map[string]bool{
		"see https://discord.com/channels/1/" + ch + "/7": true,
		"https://ptb.discordapp.com/channels/1/" + ch:     true,
		"see <#" + ch + ">":                               true,
		"https://discord.com/channels/1/2/" + ch:          false,
		"https://discord.com/channels/1/" + ch + "0/7":    false,
		"<#2> " + ch: false,
		"":           false,
	} {
		if got := s.PointedAt(in); got != want {
			t.Errorf("PointedAt(%q) = %v", in, got)
		}
	}
}

func TestService(t *testing.T) {
	t.Parallel()
	s := extstatus.New()
	if s.Current().Len() != 0 || s.Answering() {
		t.Error("not empty at first")
	}
	s.Publish(extstatus.NewSnapshot([]extstatus.Update{update("1", 1, typed("Old Toons"))}))
	on := false
	s.Report(func() bool { return on })
	if s.Current().Len() != 1 || s.Answering() {
		t.Error("not published, or answering")
	}
	if on = true; !s.Answering() {
		t.Error("not answering")
	}
	var none *extstatus.Service
	none.Report(func() bool { return true })
	if none.Current().Len() != 0 {
		t.Error("a nil service holds something")
	}
}

func TestText(t *testing.T) {
	t.Parallel()
	u := update("7", 0, typed("Old Toons"))
	want := "Use the site.\n[Full update](https://discord.com/channels/1/1215000000000000050/7) · <t:1797156000:D>"
	if got := u.Text(core.Msg.English); got != want {
		t.Errorf("text %q, want %q", got, want)
	}
	if got := extstatus.Title("Old Toons").English(); got != "Status update: Old Toons" {
		t.Errorf("title %q", got)
	}
}

// The bounds of the updates module, and what a snapshot of as many may hold and take for a message:
// docs/architecture.md's Memory budget row.
const (
	scaleUpdates = 50
	scalePicked  = 30
	scaleTyped   = 10
	scaleHeap    = 8 << 20
	scaleFind    = 20 * time.Millisecond
)

// TestScaleSnapshot: 50 updates, each about 30 extensions and 10 names of 100 characters, beside a full
// catalog: the heap they hold, and the slowest search of the longest message.
func TestScaleSnapshot(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	testdb.Scale(t)
	exts := make([]extmatch.Extension, extmatch.MaxCatalog)
	for i := range exts {
		exts[i] = extmatch.Extension{Pkg: fmt.Sprintf("example.p%05d", i), Names: []string{fmt.Sprintf("Name%05d Scans", i)}}
	}
	all := extissues.NewSnapshot(extissues.NewCatalog(exts, nil), true)
	updates := make([]extstatus.Update, scaleUpdates)
	for i := range updates {
		names := make([]extstatus.Name, 0, scalePicked+scaleTyped)
		for j := range scalePicked {
			names = append(names, ext(fmt.Sprintf("example.gone%02d%02d", i, j), fmt.Sprintf("Gone%02d%02d Scans", i, j)))
		}
		for j := range scaleTyped {
			names = append(names, typed(fmt.Sprintf("t%02d%02d", i, j)+strings.Repeat(" ab", 31)))
		}
		updates[i] = update(fmt.Sprint(i), i, names...)
		updates[i].Short = strings.Repeat("x", 300)
	}
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return ms.HeapAlloc
	}
	before := heap()
	start := time.Now()
	s := extstatus.NewSnapshot(updates)
	built := time.Since(start)
	held := int64(heap()) - int64(before)
	var slowest time.Duration
	for _, msg := range []string{
		strings.Repeat("ab ", 1300), "Gone4929 Scans " + strings.Repeat("what now ", 440), "t4909" + strings.Repeat(" ab", 1300),
	} {
		for range 5 {
			start := time.Now()
			s.Find(all, msg)
			slowest = max(slowest, time.Since(start))
		}
	}
	if got := s.Find(all, "Gone4929 Scans"); len(got) != 1 || got[0].Update.ID != "49" || !slices.Equal(got[0].Pkgs, []string{"example.gone4929"}) {
		t.Errorf("found %+v", got)
	}
	runtime.KeepAlive(s)
	t.Logf("built in %v, %.2f MiB, slowest search %v", built, float64(held)/(1<<20), slowest)
	if held > scaleHeap || slowest > scaleFind {
		t.Errorf("holds %d bytes, of %d; searches %v, of %v", held, scaleHeap, slowest, scaleFind)
	}
}
