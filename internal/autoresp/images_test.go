package autoresp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/webapi"
)

func readLines(lines ...string) imageSubject {
	var f fakeReader
	f.says(lines...)
	return newImageSubject(f.lines)
}

func TestImageMatch(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind    Match
		pattern string
		lines   []string
		want    bool
	}{
		{MatchContains, "Failed to bypass Cloudflare", []string{"FailedtobypassCloudflare"}, true},
		{MatchContains, "Failed to bypass Cloudflare", []string{"Failed to bypass", "Cloudflare!"}, true},
		{MatchContains, "failed to bypass", []string{"FAILED TO BYPÁSS"}, true},
		{MatchContains, "Página não encontrada", []string{"Pagina nao encontrada"}, true},
		{MatchContains, "not installed", []string{"now installed"}, false},
		{MatchContains, "HTTP error 403", []string{"HTTP error 403"}, true},
		{MatchContains, "HTTP error 403", []string{"HTTPerror403", "12 / 30"}, true},
		{MatchContains, "HTTP error 40", []string{"HTTP error 403"}, false},
		{MatchContains, "HTTP error 40", []string{"HTTP error 403", "HTTP error 40."}, true},
		{MatchContains, "404 not found", []string{"1404 not found"}, false},
		{MatchContains, "404 not found", []string{"error404 not found"}, true},
		{MatchContains, "HTTP error", []string{"xHTTP errors"}, true},
		{MatchWord, "HTTP error", []string{"xHTTP error"}, false},
		{MatchWord, "HTTP error", []string{"HTTP errors"}, false},
		{MatchWord, "HTTP error", []string{"HTTP error_1"}, false},
		{MatchWord, "HTTP error", []string{"HTTP errors", "(HTTP error)"}, true},
		{MatchWord, "no entrance", []string{"no entrance\u0323s"}, false}, // a mark that has no composed form
		{MatchRegex, `http error (\d+)`, []string{"x", "HTTP error 403"}, true},
		{MatchRegex, `HTTP.error`, []string{"HTTP", "error"}, false},
		{MatchContains, "unmatched text", nil, false},
	} {
		m, msg := compileImage(tt.kind, tt.pattern)
		if refused(msg) {
			t.Errorf("%s %q refused: %s", tt.kind, tt.pattern, msg.English())
			continue
		}
		s := readLines(tt.lines...)
		if got := m.match(&s); got != tt.want {
			t.Errorf("%s %q in %q: %v, want %v", tt.kind, tt.pattern, tt.lines, got, tt.want)
		}
	}
}

func FuzzReduce(f *testing.F) {
	f.Add("HTTP error 403")
	f.Add("ﬁ½é\u0301\xff한")
	f.Fuzz(func(t *testing.T, s string) {
		r := reduce(s)
		if len(r.from) != len(r.text) || len(r.to) != len(r.text) {
			t.Fatalf("%d bytes, %d starts, %d ends", len(r.text), len(r.from), len(r.to))
		}
		for i := range r.from {
			if r.from[i] >= r.to[i] || r.to[i] > len(s) || i > 0 && r.from[i] < r.from[i-1] {
				t.Fatalf("byte %d of %q from [%d, %d) of %q", i, r.text, r.from[i], r.to[i], s)
			}
		}
	})
}

func TestCleanImages(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind    Match
		pattern string
		field   string
		want    core.Msg
	}{
		{MatchExact, "HTTP error 403", fieldMatchType, msgImagesType()},
		{MatchStartsWith, "HTTP error 403", fieldMatchType, msgImagesType()},
		{MatchWord, "error 4", fieldPattern, msgImagesPatternShort(8)},
		{MatchContains, "- a b c d e f g -", fieldPattern, msgImagesPatternShort(8)},
		{MatchContains, "", fieldPattern, msgPatternEmpty()},
		{kind: MatchContains, pattern: "error 403"},
		{kind: MatchRegex, pattern: `40\d`},
	} {
		in := input("x", tt.pattern, "y")
		in.MatchType = tt.kind
		in.ReadLogs = true
		f, bad := clean(&in, discordtest.GuildID)
		in.ReadImages, in.ReadLogs = true, false
		images, imagesBad := clean(&in, discordtest.GuildID)
		if !reflect.DeepEqual(bad, imagesBad) || !f.ReadLogs || f.ReadImages || images.ReadLogs || !images.ReadImages {
			t.Errorf("%s %q: %v %+v for logs, %v %+v for images", tt.kind, tt.pattern, bad, f, imagesBad, images)
		}
		if tt.field == "" {
			if len(bad) > 0 {
				t.Errorf("%s %q: %v", tt.kind, tt.pattern, bad)
			}
			continue
		}
		if len(bad) != 1 {
			t.Errorf("%s %q: %v", tt.kind, tt.pattern, bad)
			continue
		}
		wantRefusal(t, bad, tt.field, tt.want)
	}
}

// withImage gives the message a screenshot.
func withImage(_ *core.Message, dm *discord.Message) {
	typ, w, h := "image/png", 1080, 2400
	dm.Attachments = []discord.Attachment{{
		ID: 9, Filename: "shot.png", ContentType: &typ, Width: &w, Height: &h, Size: 1000, URL: "https://cdn.discordapp.com/x.png",
	}}
}

// image is a rule of chanA that reads images.
func image(name, pattern, response string) RuleInput {
	in := input(name, pattern, response)
	in.OnlyIn, in.ReadImages = []snowflake.ID{chanA}, true
	return in
}

// post posts content with a screenshot in ch, which must pass, and waits for the answers.
func (e *env) post(ch snowflake.ID, content string, modify ...func(*core.Message, *discord.Message)) {
	e.t.Helper()
	if v := e.step(ch, content, append([]func(*core.Message, *discord.Message){withImage}, modify...)...); v != core.Pass {
		e.t.Errorf("%q with an image in %d: verdict %v, want pass", content, ch, v)
	}
	e.settle()
}

// last is the message sent last.
func (e *env) last() discord.MessageCreate {
	e.t.Helper()
	sent := e.rest.Created()
	if len(sent) == 0 {
		e.t.Fatal("nothing sent")
	}
	return *sent[len(sent)-1].Message
}

// TestImageAnswers: an image is answered by the first rule reading images there, as a reply, with
// the small line, and is never deleted.
func TestImageAnswers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := image("blocked", "Failed to bypass Cloudflare", "{mention} open it in WebView")
	in.DeleteMessage = true
	id := e.add(in)
	e.add(input("text only", "Cloudflare", "no"))
	e.images.says("Failed to bypass", "Cloudflare")
	e.start()

	e.post(threadA, "") // counts as chanA
	mc := e.last()
	want := "<@" + memberID.String() + "> open it in WebView\n-# From the image"
	if mc.Content != want {
		t.Errorf("content %q, want %q", mc.Content, want)
	}
	if mc.MessageReference == nil || *mc.MessageReference.MessageID != trigger || mc.AllowedMentions.RepliedUser {
		t.Errorf("reference %+v, mentions %+v", mc.MessageReference, mc.AllowedMentions)
	}
	if n := len(e.rest.Calls()); n != 1 {
		t.Errorf("%d calls, want the answer alone: %+v", n, e.rest.Calls())
	}
	if r, _ := e.rule(id); r.Uses != 1 {
		t.Errorf("uses %d", r.Uses)
	}
	e.post(chanA, "what is this?")
	e.wantSent("text no rule matches", 2)
	if logs := e.logs.String(); strings.Contains(logs, "bypass") {
		t.Errorf("the text read is logged:\n%s", logs)
	}
}

// TestImageNotRead: the image of a message no rule could answer isn't wanted.
func TestImageNotRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := image("blocked", "HTTP error 403", "x")
	in.NotForRoles = []snowflake.ID{modRole}
	id := e.add(in)
	e.add(input("hi", "hello", "Hi"))
	e.start()
	roles := func(ids ...snowflake.ID) func(*core.Message, *discord.Message) {
		return func(_ *core.Message, dm *discord.Message) { dm.Member.RoleIDs = ids }
	}
	e.post(chanB, "")
	e.post(unknown, "")
	e.post(chanA, "", roles(modRole))
	e.post(chanA, "", roles(exemptRole))
	e.post(chanA, "", func(m *core.Message, _ *discord.Message) { m.Claimed = "tags" })
	e.post(chanA, "", func(m *core.Message, _ *discord.Message) { m.Claimed, m.ClaimedText = "another", true })
	e.post(chanA, "", func(_ *core.Message, dm *discord.Message) { dm.Author.Bot = true })
	e.post(chanA, "hello", roles(exemptRole))
	if v := e.step(chanA, "hello", withImage); v != core.ClaimText {
		t.Errorf("typed text: verdict %v, want claim: it is answered at once", v)
	}
	e.settle()
	e.resave(id, in, "0s", false)
	e.post(chanA, "")
	if n := e.images.taken; n != 0 {
		t.Errorf("%d images wanted", n)
	}
	e.resave(id, in, "0s", true)
	e.post(chanA, "")
	e.settle()
	e.m.cool.Pause(chanA, e.clk.Now())
	e.post(chanA, "")
	if n := e.images.taken; n != 2 {
		t.Errorf("%d images wanted, want 2: in a paused channel too", n)
	}
}

// TestImageLateRules: an image is matched with the rules in use once it was read; an error or no
// text answers nothing.
func TestImageLateRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := image("blocked", "HTTP error 403", "old")
	id := e.add(in)
	e.images.says("HTTP error 403")
	e.images.hold = true
	e.start()
	e.post(chanA, "")
	in.Response = "new"
	e.resave(id, in, "1h", true)
	e.images.release()
	e.settle()
	if got := e.last().Content; got != "new\n-# From the image" {
		t.Errorf("content %q", got)
	}
	e.post(chanA, "")
	e.images.release()
	e.settle()
	e.wantSent("in the cooldown", 1)
	e.clk.Advance(time.Hour)
	e.post(chanA, "")
	e.resave(id, in, "1h", false)
	e.images.release()
	e.settle()
	e.wantSent("switched off meanwhile", 1)
	e.resave(id, in, "1h", true)
	e.images.hold, e.images.err = false, imagetext.ErrLate
	e.post(chanA, "")
	e.images.err = nil
	e.images.says()
	e.post(chanA, "")
	e.wantSent("an error, no text", 1)
}

// TestImageAnswered: a rule that matches has answered the image, so no hint follows: in its cooldown, in
// a channel paused meanwhile and with nothing to send too, as with typed text. None matching, or in
// Shadow, hasn't.
func TestImageAnswered(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := image("blocked", "HTTP error 403", "x")
	in.Cooldown = "1h"
	e.add(in)
	empty := image("empty", `HTTP error 40(4?)\b`, "{1}")
	empty.MatchType = MatchRegex
	e.add(empty)
	e.start()
	want := func(when string, answered bool, line string) {
		t.Helper()
		e.images.says(line)
		e.images.answered = nil
		e.post(chanA, "")
		if got := e.images.answered; !slices.Equal(got, []bool{answered}) {
			t.Errorf("%s: answered %v, want %v", when, got, answered)
		}
	}
	want("sent", true, "HTTP error 403")
	want("in the cooldown", true, "HTTP error 403")
	want("nothing to send", true, "HTTP error 40")
	want("no rule matches", false, "HTTP error 500")
	e.wantSent("once", 1)
	e.clk.Advance(2 * time.Hour)
	e.images.hold = true
	e.post(chanA, "")
	e.images.says("HTTP error 403")
	e.m.cool.Pause(chanA, e.clk.Now())
	e.images.answered = nil
	e.images.release()
	if !slices.Equal(e.images.answered, []bool{true}) {
		t.Errorf("paused meanwhile: answered %v", e.images.answered)
	}
	e.wantSent("paused meanwhile", 1)
	e.images.hold = false
	e.clk.Advance(24 * time.Hour)
	e.m.EnterShadow()
	want("Shadow", false, "HTTP error 403")
	e.images.taken = 0
	e.post(chanA, "HTTP error 403")
	if e.images.taken != 0 {
		t.Error("Shadow wants the image of a text it logged an answer to")
	}
}

// TestImageCaptures: an answer repeats a capture's first line, cut, and nothing in it links, pings
// or formats.
func TestImageCaptures(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := image("any", `(?s)error (?P<what>.*)`, "It says\n{what}")
	in.MatchType = MatchRegex
	e.add(in)
	e.start()
	for _, tt := range []struct{ line, want string }{
		{"error 403", "403"},
		{"error discord.gg/abc **now**", "discord.\u200bgg/abc \\*\\*now\\*\\*"},
		{"error https://example.org/x @everyone", "https:\u200b//example.org/x @\u200beveryone"},
		{"error " + strings.Repeat("x", 200), strings.Repeat("x", 99) + "…"},
		{"error # big", `\# big`},
		{"error -# small", `\-# small`},
		{"error - list", `\- list`},
		{"error 1. list", `1\. list`},
	} {
		e.images.says(tt.line, "second line")
		e.post(chanA, "")
		if got, want := e.last().Content, "It says\n"+tt.want+"\n-# From the image"; got != want {
			t.Errorf("%q: %q, want %q", tt.line, got, want)
		}
	}
}

// TestImageGone: an image deleted meanwhile gets no answer, and no second try.
func TestImageGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := image("blocked", "HTTP error 403", "x")
	in.Cooldown = "1h"
	id := e.add(in)
	e.images.says("HTTP error 403")
	e.rest.FailWhere(discordtest.MethodCreateMessage, discordtest.ErrUnknownReference,
		func(discordtest.Call) bool { return true })
	e.start()
	e.post(chanA, "")
	e.wantSent("the message gone", 1)
	if r, _ := e.rule(id); r.Uses != 0 {
		t.Errorf("uses %d", r.Uses)
	}
	e.post(chanA, "")
	e.wantSent("the cooldown given back", 2)
}

// TestNoImageReader: without the reader rules answer text as before, nothing is logged, and health
// says so only while a rule reads images.
func TestNoImageReader(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.images.state = imagetext.StateNotRunning
	e.add(input("help", "help", "Hi"))
	e.start()
	if h := e.m.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("no rule reads images: health %+v", h)
	}
	id := e.add(image("blocked", "HTTP error 403", "x"))
	before := e.logs.String()
	e.post(chanA, "HTTP error 40")
	if v := e.step(chanA, "HTTP error 403", withImage); v != core.ClaimText {
		t.Errorf("typed: %v", v)
	}
	e.settle()
	e.wantSent("typed", 1)
	if got := e.last().Content; got != "x" {
		t.Errorf("answer to text %q", got)
	}
	if logs := e.logs.String(); logs != before {
		t.Errorf("logged:\n%s", strings.TrimPrefix(logs, before))
	}
	h := e.m.Health(t.Context())
	if healthtest.Problems(&h) != "Images not read: the image reader isn't running" || healthtest.Figure(&h, "Rules reading images") != "1" {
		t.Errorf("health %s", healthtest.Text(&h))
	}
	e.images.state = imagetext.StateRunning
	if h := e.m.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("health %+v with a reader", h)
	}
	e.images.state = imagetext.StateNoAVX2
	e.resave(id, image("blocked", "HTTP error 403", "x"), "0s", false)
	if h := e.m.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("health %+v with the rule off", h)
	}
}

// Packages of the tests' index.
const (
	pkgExample = "org.example.scans"
	pkgOther   = "org.example.other"
	pkgHidden  = "org.example.hidden"
	pkgTwo     = "org.example.two"
	pkgGone    = "org.example.gone"
)

func pack(pkg, name, version string) extindex.Package {
	return extindex.Package{Pkg: pkg, Name: name, Code: 1, Version: version, Content: extindex.ContentSafe, Langs: []string{"en"}}
}

// seedExtensions lists the packages and publishes their issues: Example Scans has three.
func (e *env) seedExtensions() {
	e.t.Helper()
	g := discordtest.GuildID
	extindextest.Feeds(e.t, e.pool, g, repoA, repoB)
	hidden := pack(pkgHidden, "Hidden Comics", "2.0")
	hidden.Content = extindex.ContentNSFW
	extindextest.Store(e.t, e.pool, g, repoA, e.clk.Now(), nil, pack(pkgExample, "App: Example Scans", "1.6.12"),
		pack(pkgOther, "Other Toons", "1.0"), hidden, pack(pkgTwo, "Double House", "1.1"), pack(pkgGone, "Gone Manga", "1.0"))
	extindextest.Store(e.t, e.pool, g, repoB, e.clk.Now(), nil, pack(pkgTwo, "Double House", "1.2"))
	extindextest.Remove(e.t, e.pool, g, repoA, e.clk.Now(), pkgGone)
	exts := []extmatch.Extension{
		{Pkg: pkgExample, Names: []string{"Example Scans"}},
		{Pkg: pkgOther, Names: []string{"Other Toons"}},
		{Pkg: pkgHidden, Names: []string{"Hidden Comics"}},
		{Pkg: pkgTwo, Names: []string{"Double House"}},
		{Pkg: pkgGone, Names: []string{"Gone Manga"}},
	}
	s := extissues.NewSnapshot(extissues.NewCatalog(exts, nil), true)
	for i, title := range []string{"Example Scans: old", "Example Scans: older", "Example Scans: *No* pages discord.gg/x " + strings.Repeat("y", 60)} {
		s.Add(&extissues.Issue{Repo: "example/extensions", Number: 121 + i, Title: title, Updated: e.clk.Now().Add(time.Duration(i) * time.Hour)}, "")
	}
	e.issues.Publish(s)
}

const exampleLine = "**Example Scans** 1.6.12 · [#123](<https://github.com/example/extensions/issues/123>) " +
	"Example Scans: \\*No\\* pages discord.\u200bgg/x yyyyyyyyyyyyyyyyyyyy… · 2 more"

// TestExtensionLine: the line names the one extension a typed message or a screen names, as the
// index lists it.
func TestExtensionLine(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := image("error", "HTTP error 403", "Retry")
	in.ShowExtension = true
	e.add(in)
	e.start()
	typed := func(content string) string {
		t.Helper()
		e.wantStep(core.ClaimText, chanA, content)
		return e.last().Content
	}
	if got := typed("Example Scans HTTP error 403"); got != "Retry" {
		t.Errorf("nothing published: %q", got)
	}
	e.seedExtensions()
	for content, want := range map[string]string{
		"HTTP error 403 in example scan":            "Retry\n" + exampleLine,
		"HTTP error 403":                            "Retry",
		"HTTP error 403 Example Scans, Other Toons": "Retry",
		"HTTP error 403 `Example Scans`":            "Retry",
		"HTTP error 403 Other Toons":                "Retry\n**Other Toons** 1.0",
		"HTTP error 403 Hidden Comics":              "Retry",
		"HTTP error 403 Double House":               "Retry\n**Double House**",
		"HTTP error 403 Gone Manga":                 "Retry",
	} {
		if got := typed(content); got != want {
			t.Errorf("%q: %q, want %q", content, got, want)
		}
	}
	for _, tt := range []struct {
		line, want string
	}{
		{"Ongoing • Example Scans (EN)", "Retry\n" + exampleLine + "\n-# From the image"},
		{"Read by Example Scans", "Retry\n-# From the image"},
	} {
		e.images.says(tt.line, "HTTP error 403")
		e.post(chanA, "Other Toons") // the image's name is read on the image only
		if got := e.last().Content; got != tt.want {
			t.Errorf("screen %q: %q, want %q", tt.line, got, tt.want)
		}
	}
	e.publishUnindexed()
	if got := typed("HTTP error 403 Example Scans"); got != "Retry\n**Example Scans** 1.6.12" {
		t.Errorf("no issue index: %q", got)
	}
}

// publishUnindexed publishes Example Scans without an issue index.
func (e *env) publishUnindexed() {
	s := extissues.NewSnapshot(extissues.NewCatalog([]extmatch.Extension{{Pkg: pkgExample, Names: []string{"Example Scans"}}}, nil), false)
	s.Add(&extissues.Issue{Repo: "example/extensions", Number: 1, Title: "Example Scans", Updated: e.clk.Now()}, "")
	e.issues.Publish(s)
}

// TestExtensionLineRoom: a full response is cut to make room; a rule without the switch has no line,
// and neither has an answer whose index read failed.
func TestExtensionLineRoom(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedExtensions()
	in := image("long", "HTTP error 403", strings.Repeat("x", MaxResponse))
	in.ShowExtension = true
	e.add(in)
	e.add(input("plain", "Example", "plain"))
	e.start()
	e.images.says("Example Scans", "HTTP error 403")
	e.post(chanA, "")
	got := e.last().Content
	if tail := "x…\n" + exampleLine + "\n-# From the image"; len([]rune(got)) != MaxResponse || !strings.HasSuffix(got, tail) {
		t.Errorf("%d characters, %q", len([]rune(got)), got[max(0, len(got)-300):])
	}
	e.wantStep(core.ClaimText, chanA, "Example Scans")
	if got := e.last().Content; got != "plain" {
		t.Errorf("without the switch %q", got)
	}
	e.m.index = brokenIndex{}
	e.wantStep(core.ClaimText, chanA, "Example Scans HTTP error 403")
	if got := e.last().Content; got != strings.Repeat("x", MaxResponse) {
		t.Errorf("index down: %q", got[max(0, len(got)-300):])
	}
	if !strings.Contains(e.logs.String(), "read extension for auto response") {
		t.Error("the failed read isn't logged")
	}
	e.m.index = hungIndex{}
	e.wantStep(core.ClaimText, chanA, "Example Scans HTTP error 403")
	calls := e.rest.Created()
	if c := calls[len(calls)-1]; c.Message.Content != strings.Repeat("x", MaxResponse) || c.CtxDone {
		t.Errorf("index hung: ended context %v, %q", c.CtxDone, c.Message.Content[max(0, len(c.Message.Content)-300):])
	}
}

// TestImageShadow: Shadow reads images and logs what it would answer, with the extension.
func TestImageShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedExtensions()
	in := image("error", "HTTP error 403", "x")
	in.ShowExtension = true
	e.add(in)
	e.m.EnterShadow()
	e.images.says("Example Scans", "HTTP error 403")
	e.start()
	e.post(chanA, "")
	e.wantStep(core.Pass, chanA, "Other Toons HTTP error 403")
	e.wantSent("Shadow", 0)
	head := `msg="would answer" module=autoresp rule=error channel=` + chanA.String() + " user=" + memberID.String()
	if got := e.would.Take(); len(got) != 2 || !got[0].Detail.Image && !got[1].Detail.Image || got[0].Detail.Text == "" {
		t.Errorf("shadow log %+v, want the image's and the text's", got)
	}
	for _, want := range []string{head + " source=image extension=" + pkgExample, head + " extension=" + pkgOther} {
		if !strings.Contains(e.logs.String(), want) {
			t.Errorf("no line %q:\n%s", want, e.logs)
		}
	}
}

// uploadTest posts an image test with parts.
func (e *env) uploadTest(parts ...[2]string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.uploadTestAs(staffID, parts...)
}

// answered writes a route's error to rec as the dashboard writes it.
func (e *env) answered(rec *httptest.ResponseRecorder, err error) {
	e.t.Helper()
	if err == nil {
		return
	}
	we, ok := errors.AsType[*webapi.Error](err)
	if !ok {
		we = &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
	}
	webapi.WriteError(rec, e.m.locales.ForRequest(nil), we, "")
}

func (e *env) uploadTestAs(viewer snowflake.ID, parts ...[2]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for _, p := range parts {
		if err := w.WriteField(p[0], p[1]); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		e.t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(webapi.WithViewer(e.t.Context(), e.viewer(viewer)), http.MethodPost, "/x", &body)
	r.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	e.answered(rec, e.m.testImage(rec, r))
	return rec
}

func ruleJSON(tb testing.TB, in Test) string {
	tb.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		tb.Fatal(err)
	}
	return string(b)
}

// png starts as a PNG, which is how the test tells an image from a log.
const png = "\x89PNG\r\n\x1a\n"

func TestSectionTestImage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedExtensions()
	in := Test{MatchType: MatchRegex, Pattern: `error (\d+)`, Response: "{user}: {1}", ShowExtension: true}
	e.images.says("Example Scans", "HTTP ERROR 403")
	got := decode[Tested](t, e.uploadTest([2]string{ImageTestRule, ruleJSON(t, in)}, [2]string{ImageTestFile, png}), http.StatusOK)
	want := Tested{
		Matches: true, Response: `view\_er: 403`, Extension: exampleLine,
		Captures: []Capture{{Keys: []string{"0"}, Value: "ERROR 403", Took: true}, {Keys: []string{"1"}, Value: "403", Took: true}},
		Lines:    []ReadLine{{Text: "Example Scans", Confidence: new(0.9)}, {Text: "HTTP ERROR 403", Confidence: new(0.9)}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tested %+v\nwant %+v", got, want)
	}
	if len(e.images.read) != 1 || string(e.images.read[0]) != png {
		t.Errorf("read %q", e.images.read)
	}
	in.ShowExtension = false
	in.Pattern = "nothing"
	got = decode[Tested](t, e.uploadTest([2]string{ImageTestFile, png}, [2]string{ImageTestRule, ruleJSON(t, in)}), http.StatusOK)
	if got.Matches || got.Extension != "" || got.Captures == nil || len(got.Lines) != 2 {
		t.Errorf("without a match %+v", got)
	}
	typed, _ := get[Tested](e, request{method: http.MethodPost, pattern: PathTest, body: Test{
		MatchType: MatchContains, Pattern: "403", Response: "x", ShowExtension: true, Message: "Example Scans 403",
	}})
	if typed.Extension != exampleLine || typed.Lines == nil {
		t.Errorf("typed %+v", typed)
	}
}

func TestSectionTestImageRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	good := ruleJSON(t, Test{MatchType: MatchRegex, Pattern: "x", Response: "y"})
	file := [2]string{ImageTestFile, png}
	check := func(name string, status int, code, message string, parts ...[2]string) {
		t.Helper()
		body := decode[webapi.Envelope](t, e.uploadTest(parts...), status).Error
		if body.Code != code || message != "" && body.Message != message {
			t.Errorf("%s: %+v", name, body)
		}
	}
	check("no file", 400, webapi.CodeBadRequest, "", [2]string{ImageTestRule, good})
	check("no rule", 400, webapi.CodeBadRequest, "", file)
	check("twice", 400, webapi.CodeBadRequest, "", file, file)
	check("empty file", 400, webapi.CodeBadRequest, "", [2]string{ImageTestRule, good}, [2]string{ImageTestFile, ""})
	check("unknown part", 400, webapi.CodeBadRequest, "", [2]string{"x", "y"})
	check("not JSON", 400, webapi.CodeBadRequest, "", [2]string{ImageTestRule, "{"}, file)
	check("unknown member", 400, webapi.CodeBadRequest, "", [2]string{ImageTestRule, `{"x":1}`}, file)
	check("too big", 409, CodeRefused, "File over 8 MiB.", [2]string{ImageTestFile, strings.Repeat("x", imagetext.MaxBytes+1)})
	check("match type", 422, webapi.CodeValidation, "Match type can't read images or logs.",
		[2]string{ImageTestRule, ruleJSON(t, Test{MatchType: MatchExact, Pattern: "HTTP error"})}, file)
	check("pattern", 422, webapi.CodeValidation, "Pattern for images and logs under 8 letters and digits.",
		[2]string{ImageTestRule, ruleJSON(t, Test{MatchType: MatchWord, Pattern: "error"})}, file)
	if len(e.images.read) != 0 {
		t.Errorf("%d images read", len(e.images.read))
	}
	for err, message := range map[error]string{
		imagetext.ErrRefused: "File unreadable.", imagetext.ErrBusy: "Image reader busy.", imagetext.ErrNotRunning: "Image reader not running.",
	} {
		e.images.err = fmt.Errorf("read: %w", err)
		check(message, 409, CodeRefused, message, [2]string{ImageTestRule, good}, file)
	}
	e.images.err = errors.New("broken")
	check("failed", 500, webapi.CodeInternal, "", [2]string{ImageTestRule, good}, file)
	e.images.err = nil
	for range maxImageTests {
		e.m.testing <- struct{}{}
	}
	check("four running", 409, CodeRefused, "Image reader busy.", [2]string{ImageTestRule, good}, file)
	<-e.m.testing
	e.images.state = imagetext.StateNotRunning
	check("no reader", 409, CodeRefused, "Image reader not running.", [2]string{ImageTestRule, good}, file)
}

func TestSectionImageReader(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for state, want := range map[imagetext.State]ReaderState{
		imagetext.StateRunning: ReaderStateRunning, imagetext.StateNotRunning: ReaderStateNotRunning, imagetext.StateNoAVX2: ReaderStateNoAVX2,
	} {
		e.images.state = state
		if got, _ := get[ImageReader](e, request{method: http.MethodGet, pattern: PathImageReader}); got.State != want {
			t.Errorf("%s: %q, want %q", state, got.State, want)
		}
	}
}

// TestImageRuleSaved: the fields go through the API and the list marks the rule.
func TestImageRuleSaved(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := image("a", "HTTP error 403", "x")
	in.ShowExtension, in.ReadLogs = true, true
	r, _ := get[Rule](e, request{method: http.MethodPost, pattern: PathRules, body: in})
	if !r.ReadImages || !r.ReadLogs || !r.ShowExtension {
		t.Errorf("created %+v", r)
	}
	in.ReadImages, in.ReadLogs, in.ShowExtension = false, false, false
	r, _ = get[Rule](e, request{method: http.MethodPatch, pattern: PathRule, id: r.ID, body: EditRule{Rule: in, BaseUpdatedAt: r.UpdatedAt}})
	if r.ReadImages || r.ReadLogs || r.ShowExtension {
		t.Errorf("edited %+v", r)
	}
	e.add(image("b", "HTTP error 403", "x"))
	e.add(logRule("c", "HTTP error 403", "x"))
	page, _ := get[Rules](e, request{method: http.MethodGet, pattern: PathRules})
	if len(page.Items) != 3 || page.Items[0].ReadImages || page.Items[0].ReadLogs || !page.Items[1].ReadImages || page.Items[1].ReadLogs ||
		page.Items[2].ReadImages || !page.Items[2].ReadLogs {
		t.Errorf("list %+v", page.Items)
	}
}

// TestErrorRules: a support server's five rules for error screenshots can be written in the form,
// and each answers its errors, typed or on a screen as a reader gives it, and nothing else.
func TestErrorRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedExtensions()
	errs := map[string][]string{
		"Check in WebView": {"Failed to bypass Cloudflare", "HTTP error 403", "HTTP 403", "Solve captcha in WebView", "Log in via WebView"},
		"Site problem":     {"HTTP error 404", "HTTP 404", "HTTP error 503", "HTTP 522"},
		"Can't connect": {
			"Unable to resolve host \"example.org\": No address associated with hostname", "Couldn't reach example.org",
			"Failed to connect to example.org/192.0.2.1:443", "Chain validation failed",
			"java.security.cert.CertPathValidatorException: Trust anchor for certification path not found.", "Unable to parse TLS packet header",
		},
		"Runtime":          {"Example Runtime isn't installed", "Update Example Runtime"},
		"Broken extension": {"Unexpected JSON token at offset 0", "java.lang.NullPointerException"},
	}
	answers := map[string]string{}
	for _, r := range []struct{ name, pattern, response string }{
		{"Check in WebView", `Failed\s*to\s*bypass\s*Cloudflare|HTTP\s*(error\s*)?403\b|Solve\s*captcha\s*in\s*WebView|Log\s*in\s*via\s*WebView`, "Open the source in WebView, do what the site asks, then go back and retry."},
		{"Site problem", `HTTP\s*(error\s*)?(404|5\d\d)\b`, "That's the site, not the extension. If it's broken in WebView too, wait or use another source."},
		{"Can't connect", `Unable\s*to\s*resolve\s*host|Couldn['’]?t\s*reach|Failed\s*to\s*connect\s*to|Chain\s*validation\s*failed|Trust\s*anchor\s*for\s*certification\s*path\s*not\s*found|Unable\s*to\s*parse\s*TLS\s*packet\s*header`, "Your device can't reach the site. Check its date and time, then try mobile data or another DNS."},
		{"Runtime", `Example\s*Runtime\s*isn['’]?t\s*installed|Update\s*Example\s*Runtime`, "Install or update it: https://example.org/runtime"},
		{"Broken extension", `Unexpected\s*JSON\s*token|NullPointerException`, "Update the extension. Still broken? Search with `/issue`."},
	} {
		in := image(r.name, r.pattern, r.response)
		in.MatchType, in.IgnoreCase, in.ShowExtension, in.Reply = MatchRegex, true, true, true
		if rec, _ := e.serve(request{method: http.MethodPost, pattern: PathRules, body: in}); rec.Code != http.StatusOK {
			t.Fatalf("%s: %s", r.name, rec.Body)
		}
		answers[r.name] = r.response
	}
	e.start()
	for name, texts := range errs {
		for _, text := range texts {
			e.wantStep(core.ClaimText, chanA, "Example Scans: "+text)
			if got, want := e.last().Content, answers[name]+"\n"+exampleLine; got != want {
				t.Errorf("typed %q: %q, want %q", text, got, want)
			}
			half := len(text) / 2
			if i := strings.LastIndex(text[:half], " "); i > 0 && !strings.HasPrefix(text, "HTTP") {
				half = i
			} else {
				half = len(text)
			}
			for _, screen := range [][]string{{text}, {strings.ReplaceAll(text, " ", "")}, {text[:half], strings.TrimSpace(text[half:])}} {
				e.images.says(append([]string{"12:30", "English • Example Scans"}, screen...)...)
				e.post(chanA, "")
				if got, want := e.last().Content, answers[name]+"\n"+exampleLine+"\n-# From the image"; got != want {
					t.Errorf("screen %q: %q, want %q", screen, got, want)
				}
			}
		}
	}
	n := len(e.rest.Created())
	for _, quiet := range []string{"No results found", "No pages found", "timeout", "Chapter 403", "HTTP 5030", "HTTP error 429"} {
		e.wantStep(core.Pass, chanA, quiet)
		e.images.says(quiet)
		e.post(chanA, "")
	}
	e.wantSent("nothing to answer", n)
}

// brokenIndex is an index whose reads fail.
type brokenIndex struct{}

func (brokenIndex) Filter() extindex.Filter { return extindex.Filter{} }

func (brokenIndex) Exact(context.Context, db.DBTX, extindex.ExactQuery) ([]extindex.Found, error) {
	return nil, errors.New("database down")
}

// hungIndex is an index whose reads end only with their context.
type hungIndex struct{ brokenIndex }

func (hungIndex) Exact(ctx context.Context, _ db.DBTX, _ extindex.ExactQuery) ([]extindex.Found, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
