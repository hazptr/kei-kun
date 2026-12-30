package autoresp

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

const statusChan = snowflake.ID(1215000000000000060)

// updateText is the end of an answer about name, whose short answer is seedUpdates'.
func updateText(name string) string {
	return "\n**Status update: " + name + "**\nCheck <https://example.org> first.\n[Full update](<" + discord.MessageURL(discordtest.GuildID, statusChan, 7) +
		">) · <t:1797066000:D>"
}

// seedUpdates has an update up about Example Scans and the typed name Old Toons, beside seedExtensions.
func (e *env) seedUpdates() {
	e.t.Helper()
	e.seedExtensions()
	e.m.updates = extstatus.New()
	e.m.updates.Publish(extstatus.NewSnapshot([]extstatus.Update{{
		ID: "a", Names: []extstatus.Name{{Pkg: pkgExample, Name: "Example Scans"}, {Name: "Old Toons"}}, Short: "Check https://example.org first.",
		URL: discord.MessageURL(discordtest.GuildID, statusChan, 7), Channel: statusChan, At: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC),
	}}))
}

// TestUpdateText: an answer about the one extension with an update ends with it, with or without Show extension,
// typed or in an image; a log's names say nothing.
func TestUpdateText(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	in := image("error", "HTTP error 403", "Retry")
	in.ReadLogs = true
	id := e.add(in)
	e.start()
	for content, want := range map[string]string{
		"HTTP error 403 in Example Scans":                                    "Retry" + updateText("Example Scans"),
		"HTTP error 403 in old toons":                                        "Retry" + updateText("Old Toons"),
		"HTTP error 403 in Other Toons":                                      "Retry", // no update
		"HTTP error 403 Example Scans and Other Toons":                       "Retry",
		"HTTP error 403 `Example Scans`":                                     "Retry",
		"HTTP error 403, Example Scans is in <#" + statusChan.String() + ">": "Retry",
	} {
		e.clk.Advance(tellAgain)
		e.wantStep(core.ClaimText, chanA, content)
		if got := e.last(); got.Content != want || len(got.AllowedMentions.Parse)+len(got.AllowedMentions.Users) != 0 {
			t.Errorf("%q: %q, want %q", content, got.Content, want)
		}
	}
	e.clk.Advance(tellAgain)
	e.images.says("Ongoing • Example Scans (EN)", "HTTP error 403")
	e.post(chanA, "")
	if got, want := e.last().Content, "Retry"+updateText("Example Scans")+"\n-# From the image"; got != want {
		t.Errorf("image: %q, want %q", got, want)
	}
	e.images.log = "Example Scans\nHTTP error 403"
	e.postLog("")
	if got, want := e.last().Content, "Retry\n-# From the log"; got != want {
		t.Errorf("log: %q, want %q", got, want)
	}

	e.clk.Advance(tellAgain)
	in.ShowExtension = true
	e.resave(id, in, "0s", true)
	e.wantStep(core.ClaimText, chanA, "HTTP error 403 in Example Scans")
	if got, want := e.last().Content, "Retry\n"+exampleLine+updateText("Example Scans"); got != want {
		t.Errorf("with its line: %q, want %q", got, want)
	}
	e.clk.Advance(tellAgain)
	in.Response = strings.Repeat("x", MaxResponse)
	e.resave(id, in, "0s", true)
	e.wantStep(core.ClaimText, chanA, "HTTP error 403 in Example Scans")
	if got, tail := e.last().Content, "x…\n"+exampleLine; len([]rune(got)) != MaxResponse || !strings.HasSuffix(got, tail) {
		t.Errorf("%d characters, %q", len([]rune(got)), got[max(0, len(got)-400):])
	}
}

// publish has an update up with short as its short answer, about Old Toons.
func (e *env) publish(short string) {
	e.m.updates.Publish(extstatus.NewSnapshot([]extstatus.Update{{
		ID: "a", Names: []extstatus.Name{{Name: "Old Toons"}}, Short: short, URL: discord.MessageURL(discordtest.GuildID, statusChan, 7), Channel: statusChan,
	}}))
}

// TestUpdateLinks: links within staff's markdown stay links.
func TestUpdateLinks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	e.publish("Use [the site](https://example.org). **https://example.org**")
	e.add(input("error", "HTTP error 403", "Retry"))
	e.start()
	e.wantStep(core.ClaimText, chanA, "HTTP error 403 in Old Toons")
	if got, want := e.last().Content, "\nUse [the site](<https://example.org>). **<https://example.org>**\n"; !strings.Contains(got, want) {
		t.Errorf("sent %q, want %q in it", got, want)
	}
}

// TestUpdateTextAndImage: an image's answer tells of the update its text names too, unless the hint to the text did.
func TestUpdateTextAndImage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	e.add(image("error", "HTTP error 403", "Retry"))
	e.start()
	e.images.says("Example Scans", "HTTP error 403")
	e.m.updates.Tell(memberID, "a", e.clk.Now())
	e.post(chanA, "Example Scans is broken")
	if got, want := e.last().Content, "Retry\n-# From the image"; got != want {
		t.Errorf("told by the hint: %q, want %q", got, want)
	}
	e.clk.Advance(tellAgain)
	e.post(chanA, "Example Scans is broken")
	if got, want := e.last().Content, "Retry"+updateText("Example Scans")+"\n-# From the image"; got != want {
		t.Errorf("without a hint: %q, want %q", got, want)
	}
}

// TestUpdateExpired: an answer that waited too long told nobody.
func TestUpdateExpired(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	e.add(input("error", "HTTP error 403", "Retry"))
	e.step(chanA, "HTTP error 403 in Old Toons")
	if !e.m.updates.Told(memberID, "a", tellAgain, e.clk.Now()) {
		t.Error("queued: not told")
	}
	e.clk.Advance(maxAge + time.Second)
	e.start()
	e.settle()
	e.wantSent("expired", 0)
	if e.m.updates.Told(memberID, "a", tellAgain, e.clk.Now()) {
		t.Error("expired: told")
	}
}

// TestUpdateNoCatalog: before the extensions are known no update is told of: the name may be within another.
func TestUpdateNoCatalog(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	e.issues.Publish(&extissues.Snapshot{})
	e.add(input("error", "HTTP error 403", "Retry"))
	e.start()
	e.wantStep(core.ClaimText, chanA, "HTTP error 403 in Example Scans Plus")
	if got := e.last().Content; got != "Retry" {
		t.Errorf("sent %q", got)
	}
}

// TestUpdateTold: a member told of an update, here or by a hint, isn't told again for a while, and the rule keeps
// their message in its cooldown. An answer that wasn't sent told nobody.
func TestUpdateTold(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	in := input("error", "HTTP error 403", "Retry")
	in.Cooldown = "1h"
	e.add(in)
	e.start()
	const asks = "HTTP error 403 in Old Toons"
	want := func(what, want string) {
		t.Helper()
		e.wantStep(core.ClaimText, chanA, asks)
		if got := e.last().Content; got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	want("the first", "Retry"+updateText("Old Toons"))
	e.wantStep(core.ClaimText, chanA, asks)
	e.wantSent("in the cooldown", 1)
	e.clk.Advance(tellAgain - time.Second)
	want("told lately", "Retry")
	e.clk.Advance(2 * time.Hour)
	want("a while later", "Retry"+updateText("Old Toons"))
	e.clk.Advance(tellAgain)
	e.m.updates.Tell(memberID, "a", e.clk.Now())
	want("told by a hint", "Retry")

	e.clk.Advance(tellAgain)
	e.rest.Fail(discordtest.MethodCreateMessage, errors.New("down"))
	e.step(chanA, asks)
	e.settle()
	if e.m.updates.Told(memberID, "a", tellAgain, e.clk.Now()) {
		t.Error("not sent: told")
	}
}

// TestUpdateLongResponse: staff's response is never cut for an update; without room it is left out, and to be told
// by the hint.
func TestUpdateLongResponse(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	room := MaxResponse - len([]rune(updateText("Old Toons")))
	for _, tt := range []struct {
		n    int
		want string
	}{{room, updateText("Old Toons")}, {room + 1, ""}} {
		text := strings.Repeat("x", tt.n)
		e.m.updates.Untell(memberID, "a", e.clk.Now())
		in := input(fmt.Sprint("error", tt.n), fmt.Sprint("error ", tt.n), text)
		e.add(in)
		e.start()
		e.wantStep(core.ClaimText, chanA, fmt.Sprint("error ", tt.n, " in Old Toons"))
		if got := e.last().Content; got != text+tt.want {
			t.Errorf("%d characters: %d sent", tt.n, len([]rune(got)))
		}
		if got := e.m.updates.Told(memberID, "a", tellAgain, e.clk.Now()); got != (tt.want != "") {
			t.Errorf("%d characters: told %v", tt.n, got)
		}
	}
}

// TestUpdateEnded: an update that ended before the answer is sent isn't linked.
func TestUpdateEnded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	e.add(input("error", "HTTP error 403", "Retry"))
	if v := e.step(chanA, "HTTP error 403 in Example Scans"); v != core.ClaimText {
		t.Fatalf("verdict %v", v)
	}
	e.m.updates.Publish(extstatus.NewSnapshot(nil))
	e.start()
	e.settle()
	if got := e.last().Content; got != "Retry" {
		t.Errorf("sent %q", got)
	}
}

// TestUpdateCooldown: in its cooldown a rule leaves a message about an extension with an update to the hint, and
// keeps every other one; in a paused channel it keeps both.
func TestUpdateCooldown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	in := image("error", "HTTP error 403", "Retry")
	in.Cooldown, in.ReadLogs = "1h", true
	e.add(in)
	e.start()
	e.wantStep(core.ClaimText, chanA, "HTTP error 403 in Example Scans")
	e.wantSent("the first", 1)
	e.wantStep(core.ClaimText, chanA, "HTTP error 403 in Example Scans") // told by the first
	e.m.updates.Untell(memberID, "a", e.clk.Now())
	e.wantStep(core.Pass, chanA, "HTTP error 403 in Example Scans")
	e.wantStep(core.ClaimText, chanA, "HTTP error 403 in Other Toons")
	e.wantStep(core.ClaimText, chanA, "HTTP error 403")
	kept := func(what string, want bool) {
		t.Helper()
		if got := e.images.answered[len(e.images.answered)-1]; got != want {
			t.Errorf("%s: kept %v, want %v", what, got, want)
		}
	}
	e.images.says("Example Scans", "HTTP error 403")
	e.post(chanA, "")
	kept("an image of it", false)
	e.images.says("Other Toons", "HTTP error 403")
	e.post(chanA, "")
	kept("an image of another", true)
	e.images.log = "Example Scans\nHTTP error 403"
	e.postLog("")
	kept("a log", true)
	e.wantSent("in the cooldown", 1)
	e.clk.Advance(2 * time.Hour)
	e.m.cool.Pause(chanA, e.clk.Now())
	e.wantStep(core.ClaimText, chanA, "HTTP error 403 in Example Scans")
	e.wantSent("in a paused channel", 1)
}

// TestUpdateShadow: Shadow logs the update the answer would end with.
func TestUpdateShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	e.add(input("error", "HTTP error 403", "Retry"))
	e.m.EnterShadow()
	e.start()
	e.wantStep(core.Pass, chanA, "HTTP error 403 in Old Toons")
	e.wantSent("Shadow", 0)
	e.would.Want(t, shadowlog.Entry{
		Kind: shadowlog.KindAutoResponse, Channel: chanA, Message: trigger, Content: "HTTP error 403 in Old Toons", Users: []snowflake.ID{memberID},
		Detail: shadowlog.Detail{Name: "error", Text: "Retry", Links: []shadowlog.Link{{
			Text: "Status update: Old Toons", URL: discord.MessageURL(discordtest.GuildID, statusChan, 7),
		}}},
	})
	if e.m.updates.Told(memberID, "a", tellAgain, e.clk.Now()) {
		t.Error("told")
	}
	if !strings.Contains(e.logs.String(), " update=a") {
		t.Errorf("logs %s", e.logs)
	}
}

// TestSectionTestUpdate: the test shows the update an answer would end with.
func TestSectionTestUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedUpdates()
	in := Test{MatchType: MatchContains, Pattern: "HTTP error 403", Response: "x", Message: "Example Scans HTTP error 403"}
	want := strings.TrimPrefix(updateText("Example Scans"), "\n")
	got, _ := get[Tested](e, request{method: http.MethodPost, pattern: PathTest, body: in})
	if got.Update != want || got.Extension != "" {
		t.Errorf("typed %+v", got)
	}
	e.images.says("Example Scans", "HTTP error 403")
	got = decode[Tested](t, e.uploadTest([2]string{ImageTestRule, ruleJSON(t, in)}, [2]string{ImageTestFile, png}), http.StatusOK)
	if got.Update != want {
		t.Errorf("image %+v", got)
	}
}
