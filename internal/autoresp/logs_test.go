package autoresp

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/imagetext"
)

// crashLog is a crash log as an app shares it: the error, then the device's log, which names another.
const crashLog = "App version: 1.4.0 (abc1234)\nDevice name: Example One\n\n" +
	"java.lang.IllegalStateException: Reader page 7 missing\n\tat a.b.c.d(Unknown Source:12)\n\n" +
	"--------- beginning of main\n11-02 10:00:01.123 E Example Scans: HTTP error 403\n"

// withLog gives the message a log file.
func withLog(_ *core.Message, dm *discord.Message) {
	typ := "text/plain; charset=EUC-JP" // Discord's guess
	dm.Attachments = append(dm.Attachments, discord.Attachment{
		ID: 8, Filename: "crash.txt", ContentType: &typ, Size: 100_000, URL: "https://cdn.discordapp.com/x.txt",
	})
}

// logRule is a rule of chanA that reads logs.
func logRule(name, pattern, response string) RuleInput {
	in := input(name, pattern, response)
	in.OnlyIn, in.ReadLogs = []snowflake.ID{chanA}, true
	return in
}

// postLog posts content with a log in chanA, which must pass, and waits for the answers.
func (e *env) postLog(content string) {
	e.t.Helper()
	if v := e.step(chanA, content, withLog); v != core.Pass {
		e.t.Errorf("%q with a log: verdict %v, want pass", content, v)
	}
	e.settle()
}

// TestLogAnswers: a log is answered as an image is, reader or not: a reply with its own small line, never a
// deletion, a capture defused. What only the device's log says matches nothing, and no extension is named.
func TestLogAnswers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedExtensions()
	e.images.state, e.images.log = imagetext.StateNotRunning, crashLog
	in := logRule("page", `Reader page (\d+ \w+)`, "Update the app: {1}")
	in.MatchType, in.DeleteMessage, in.ShowExtension, in.Cooldown = MatchRegex, true, true, "1h"
	id := e.add(in)
	e.add(logRule("blocked", "HTTP error 403", "no"))
	e.start()

	e.postLog("it crashed")
	mc := e.last()
	if want := "Update the app: 7 missing\n-# From the log"; mc.Content != want {
		t.Errorf("content %q, want %q", mc.Content, want)
	}
	if mc.MessageReference == nil || *mc.MessageReference.MessageID != trigger {
		t.Errorf("reference %+v", mc.MessageReference)
	}
	if n := len(e.rest.Calls()); n != 1 {
		t.Errorf("%d calls, want the answer alone", n)
	}
	if r, _ := e.rule(id); r.Uses != 1 {
		t.Errorf("uses %d", r.Uses)
	}
	e.postLog("")
	e.wantSent("in the cooldown", 1)
	if !slices.Equal(e.images.answered, []bool{true, true}) {
		t.Errorf("answered %v, want both", e.images.answered)
	}
	if v := e.step(chanB, "", withLog); v != core.Pass || e.images.logs != 2 {
		t.Errorf("another channel: %v, %d logs wanted", v, e.images.logs)
	}
	if logs := e.logs.String(); strings.Contains(logs, "IllegalState") {
		t.Errorf("the text read is logged:\n%s", logs)
	}
}

// TestLogMatching: a pattern sees the lines before the device's log, 4,000 characters at most.
func TestLogMatching(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, pattern, log string
		want               bool
	}{
		{"the error", "IllegalStateException", crashLog, true},
		{"the lines at the top", "App version 1.4.0", crashLog, true},
		{"only in the device's log", "HTTP error 403", crashLog, false},
		{"no marker", "HTTP error 403", "pasted\nHTTP error 403", true},
		{"within 4,000 characters", "HTTP error 403", strings.Repeat("x", 3985) + " HTTP error 403", true},
		{"past 4,000 characters", "HTTP error 403", strings.Repeat("x", 4000) + " HTTP error 403", false},
		{"not text", "HTTP error 403", "HTTP error 403\x00", false},
	} {
		m, msg := compileImage(MatchContains, tt.pattern)
		if refused(msg) {
			t.Fatal(msg.English())
		}
		text, _ := imagetext.ParseLog([]byte(tt.log))
		s := newImageSubject(text.Lines)
		if got := m.match(&s); got != tt.want {
			t.Errorf("%s: matched %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestLogThenImage: typed text goes before the log, the log before the image, and one rule answers.
func TestLogThenImage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(logRule("page", "Reader page 7", "log rule"))
	e.add(image("blocked", "HTTP error 403", "image rule"))
	e.images.log = crashLog
	e.images.says("HTTP error 403")
	e.start()
	e.post(chanA, "", withLog)
	e.wantSent("the log matches", 1)
	if got := e.last().Content; got != "log rule\n-# From the log" {
		t.Errorf("content %q", got)
	}
	e.images.log = "nothing here"
	e.post(chanA, "", withLog)
	e.wantSent("the image matches", 2)
	if got := e.last().Content; got != "image rule\n-# From the image" {
		t.Errorf("content %q", got)
	}
	e.images.answered = nil
	if v := e.step(chanA, "HTTP error 403", withImage, withLog); v != core.ClaimText || len(e.images.answered) != 0 {
		t.Errorf("typed text: verdict %v, files answered %v", v, e.images.answered)
	}
	e.settle()
	e.wantSent("typed", 3)
}

// TestLogOrImage: a rule reads the kinds of files switched on for it, and only files some rule reads are wanted.
func TestLogOrImage(t *testing.T) {
	t.Parallel()
	both := image("both", "Reader page 7", "x")
	both.ReadLogs = true
	for name, tt := range map[string]struct {
		rule       RuleInput
		log, image bool // read
	}{
		"images": {image("images", "Reader page 7", "x"), false, true},
		"logs":   {logRule("logs", "Reader page 7", "x"), true, false},
		"both":   {both, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.add(tt.rule)
			e.images.log = crashLog
			e.images.says("Reader page 7")
			e.start()
			for _, f := range []struct {
				line   string
				reads  bool
				attach func(*core.Message, *discord.Message)
			}{{"-# From the log", tt.log, withLog}, {"-# From the image", tt.image, withImage}} {
				before := len(e.rest.Created())
				e.images.taken, e.images.logs = 0, 0
				e.step(chanA, "", f.attach)
				e.settle()
				answered := len(e.rest.Created()) > before
				if answered != f.reads || (e.images.taken+e.images.logs == 1) != f.reads {
					t.Errorf("%s: answered %v, %d images and %d logs wanted; want %v", f.line, answered, e.images.taken, e.images.logs, f.reads)
				}
				if answered && e.last().Content != "x\n"+f.line {
					t.Errorf("content %q", e.last().Content)
				}
			}
		})
	}
}

// TestFileChannels: Only in and Not in decide for files as for text; without either a rule reads them in
// every channel, one the cache lacks included unless it has a Not in.
func TestFileChannels(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		onlyIn, notIn []snowflake.ID
		want          []snowflake.ID
	}{
		"every channel": {nil, nil, []snowflake.ID{chanA, chanB, threadA, unknown}},
		"only in":       {[]snowflake.ID{chanA}, nil, []snowflake.ID{chanA, threadA}},
		"not in":        {nil, []snowflake.ID{chanA}, []snowflake.ID{chanB}},
		"both":          {[]snowflake.ID{chanA, chanB}, []snowflake.ID{chanA}, []snowflake.ID{chanB}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			in := input("page", "Reader page 7", "x")
			in.OnlyIn, in.NotIn, in.ReadImages, in.ReadLogs = tt.onlyIn, tt.notIn, true, true
			e.add(in)
			for _, attach := range []func(*core.Message, *discord.Message){withLog, withImage} {
				var got []snowflake.ID
				for _, ch := range []snowflake.ID{chanA, chanB, threadA, unknown} {
					e.images.taken, e.images.logs = 0, 0
					e.step(ch, "", attach)
					if e.images.taken+e.images.logs > 0 {
						got = append(got, ch)
					}
				}
				if !slices.Equal(got, tt.want) {
					t.Errorf("read in %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// TestLogRulesApart: a rule for images alone isn't tried on a log another rule wants read, nor the
// other way round.
func TestLogRulesApart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(image("images", "Reader page 7", "image rule"))
	e.add(logRule("logs", "HTTP error 403", "log rule"))
	e.images.log = crashLog // what the images' rule looks for
	e.images.says("HTTP error 403")
	e.start()
	e.post(chanA, "", withLog)
	e.wantSent("each matches only the other's file", 0)
	if !slices.Equal(e.images.answered, []bool{false, false}) {
		t.Errorf("answered %v", e.images.answered)
	}
}

// TestLogShadow: Shadow logs the rule for the log alone, as On would answer once, and leaves the image to
// the hints.
func TestLogShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedExtensions()
	page := logRule("page", "Reader page 7", "log rule")
	page.ShowExtension, page.DeleteMessage = true, true
	e.add(page)
	e.add(image("blocked", "HTTP error 403", "image rule"))
	e.m.EnterShadow()
	e.images.log = crashLog
	e.images.says("Example Scans", "HTTP error 403")
	e.start()
	e.post(chanA, "", withLog)
	e.wantSent("Shadow", 0)
	if !slices.Equal(e.images.answered, []bool{false, false}) {
		t.Errorf("answered %v, want neither, both handed over", e.images.answered)
	}
	got := e.would.Take()
	if len(got) != 1 || !got[0].Detail.Log || got[0].Detail.Image || got[0].Detail.Deletes || got[0].Detail.Name != "page" {
		t.Errorf("shadow log %+v, want the log's alone", got)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "source=log") || strings.Contains(logs, "extension=") {
		t.Errorf("logs:\n%s", logs)
	}
}

// TestFileShadowText: the shadow log keeps nothing read in a file, whose placeholders stay as written; a
// typed message's are filled.
func TestFileShadowText(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		content string
		attach  []func(*core.Message, *discord.Message)
		want    string
	}{
		"log":   {"", []func(*core.Message, *discord.Message){withLog}, "Saw {1} {device} {0} in <#" + chanA.String() + ">"},
		"image": {"", []func(*core.Message, *discord.Message){withImage}, "Saw {1} {device} {0} in <#" + chanA.String() + ">"},
		"typed": {"Device name: Example One", nil, "Saw Example One Example One Device name: Example One in <#" + chanA.String() + ">"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			in := logRule("device", "Device name: (?P<device>.+)", "Saw {1} {device} {0} in {channel}")
			in.MatchType, in.ReadImages = MatchRegex, true
			e.add(in)
			e.m.EnterShadow()
			e.images.log = crashLog
			e.images.says("Device name: Example One")
			e.start()
			e.step(chanA, tt.content, tt.attach...)
			e.settle()
			got := e.would.Take()
			if len(got) != 1 || got[0].Detail.Text != tt.want {
				t.Errorf("shadow log %+v, want the answer %q", got, tt.want)
			}
			if logs := e.logs.String(); strings.Contains(logs, "Example One") {
				t.Errorf("the text read is logged:\n%s", logs)
			}
		})
	}
}

// TestLogGone: a log deleted meanwhile gets no answer, and no second try.
func TestLogGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(logRule("page", "Reader page 7", "x"))
	e.images.log = crashLog
	e.rest.FailWhere(discordtest.MethodCreateMessage, discordtest.ErrUnknownReference, func(discordtest.Call) bool { return true })
	e.start()
	e.postLog("")
	e.wantSent("the message gone", 1)
}

// TestSectionTestLog: a text file is tested without a reader, its lines without a confidence.
func TestSectionTestLog(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedExtensions()
	e.images.state = imagetext.StateNotRunning
	rule := [2]string{ImageTestRule, ruleJSON(t, Test{MatchType: MatchContains, Pattern: "Reader page 7", Response: "Update", ShowExtension: true})}
	got := decode[Tested](t, e.uploadTest(rule, [2]string{ImageTestFile, "Example Scans\n" + crashLog}), http.StatusOK)
	want := Tested{Matches: true, Response: "Update", Captures: []Capture{}, Lines: []ReadLine{
		{Text: "Example Scans"},
		{Text: "App version: 1.4.0 (abc1234)"},
		{Text: "Device name: Example One"},
		{Text: "java.lang.IllegalStateException: Reader page 7 missing"},
		{Text: "at a.b.c.d(Unknown Source:12)"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tested %+v\nwant %+v", got, want)
	}
	rec := e.uploadTest(rule, [2]string{ImageTestFile, "PK\x03\x04\x00"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "File unreadable.") {
		t.Errorf("a binary: %d %s", rec.Code, rec.Body)
	}
	for _, head := range []string{"BMApp", "GIF89a"} { // a text's first letters, not an image's
		if got := decode[Tested](t, e.uploadTest(rule, [2]string{ImageTestFile, head + "\n" + crashLog}), http.StatusOK); !got.Matches {
			t.Errorf("a log starting with %s: %+v", head, got)
		}
	}
	rec = e.uploadTest(rule, [2]string{ImageTestFile, "GIF89a\x01\x00\x01\x00"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "File unreadable.") {
		t.Errorf("a GIF: %d %s", rec.Code, rec.Body)
	}
	if len(e.images.read) != 0 {
		t.Errorf("%d files sent to the reader", len(e.images.read))
	}
}
