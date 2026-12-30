package github

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

const (
	statusChan snowflake.ID = 9200
	quietPkg                = "example.quiet" // listed, without an issue
)

// statusHarness is the hints harness with Quiet Comics listed too, and status updates to tell of: none yet.
func statusHarness(t *testing.T) *hintsHarness {
	t.Helper()
	h := siteHarness(t)
	h.cat.set(ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader"), ext(thirdPkg, "Third Source"), ext(quietPkg, "Quiet Comics"))
	h.updates = extstatus.New()
	h.restart()
	return h
}

// status is the update id about names, those that are a package picked as it, posted on December 12, 2026.
func status(id string, names ...extstatus.Name) extstatus.Update {
	return extstatus.Update{
		ID: id, Names: names, Short: "Use the site until " + id + ".", URL: discord.MessageURL(testGuild, statusChan, 7), Channel: statusChan,
		At: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC),
	}
}

func about(pkg, name string) extstatus.Name { return extstatus.Name{Pkg: pkg, Name: name} }

// up makes updates those that are up.
func (h *hintsHarness) up(updates ...extstatus.Update) {
	h.updates.Publish(extstatus.NewSnapshot(updates))
}

// told is what a hint says of the update id.
func told(id string) string {
	return "Use the site until " + id + ".\n[Full update](" + discord.MessageURL(testGuild, statusChan, 7) + ") · <t:1797066000:D>"
}

// TestStatusHint: what a hint is with an update: before the issues, once for both extensions of a message, for
// an extension without an issue, for a typed name and for an extension no longer listed.
func TestStatusHint(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.cat.remove(h.clk.Now().Add(-day), gonePkg, "Gone Comics")
	h.index(h.stored(40, "Gone Comics: site shut down", siteTag))
	scans := hintLink(5) + " Example Scans images\n" + hintLink(2) + " Crash on open\n" + hintLink(1) + " Example Scans: pages blank"
	removed := hintLink(40) + " Gone Comics: site shut down\n**Gone Comics** was removed on <t:" + fmt.Sprint(h.clk.Now().Add(-day).Unix()) +
		":D> because its site is down or broken."
	for _, tt := range []struct {
		name    string
		up      []extstatus.Update
		text    string
		want    string
		without string // what the same message gets with no update
	}{
		{
			"alone",
			[]extstatus.Update{status("a", about(quietPkg, "Quiet Comics"))},
			"Quiet Comics is down",
			"Status update: Quiet Comics\n" + told("a"), "",
		},
		{
			"with issues",
			[]extstatus.Update{status("a", about(scansPkg, "Example Scans"))},
			"Example Scans is down",
			"Status update: Example Scans\n" + told("a") + "\n\n**Open issues**\n" + scans + strings.TrimPrefix(openNote, "\n"),
			"Open issues with Example Scans\n" + scans + openNote,
		},
		{
			"two with one update",
			[]extstatus.Update{status("a", about(quietPkg, "Quiet Comics"), about(readerPkg, "Other Reader"))},
			"Quiet Comics and Other Reader",
			"Status update: Quiet Comics and Other Reader\n" + told("a") + "\n\n**Open issues**\nOther Reader: " + hintLink(3) + " Other Reader timeout" +
				strings.TrimPrefix(openNote, "\n"),
			"Open issues with Other Reader\n" + hintLink(3) + " Other Reader timeout" + openNote,
		},
		{
			"two with one each",
			[]extstatus.Update{status("a", about(quietPkg, "Quiet Comics")), status("b", about("", "Old Toons"), about(scansPkg, "Example Scans")), status("c", about(readerPkg, "Other Reader"))},
			"Other Reader, Quiet Comics",
			"Status update: Other Reader\n" + told("c") + "\n\n**Status update: Quiet Comics**\n" + told("a") + "\n\n**Open issues**\nOther Reader: " +
				hintLink(3) + " Other Reader timeout" + strings.TrimPrefix(openNote, "\n"),
			"Open issues with Other Reader\n" + hintLink(3) + " Other Reader timeout" + openNote,
		},
		{
			"the issues of another",
			[]extstatus.Update{status("a", about(quietPkg, "Quiet Comics"))},
			"Quiet Comics or Third Source",
			"Status update: Quiet Comics\n" + told("a") + "\n\n**Open issues**\nThird Source: " + hintLink(4) + " Third Source login" + strings.TrimPrefix(openNote, "\n"),
			"Open issues with Third Source\n" + hintLink(4) + " Third Source login" + openNote,
		},
		{
			"a typed name",
			[]extstatus.Update{status("a", about("", "Old *Toons*"))},
			"are old toons gone?",
			"Status update: Old \\*Toons\\*\n" + told("a"), "",
		},
		{
			"no longer listed",
			[]extstatus.Update{status("a", about(gonePkg, "Gone Comics"))},
			"Gone Comics?",
			"Status update: Gone Comics\n" + told("a") + "\n\n**Removed**\n" + removed,
			"Removed: Gone Comics\n" + strings.Replace(removed, "\n", "\n\n", 1),
		},
		{"a third one", []extstatus.Update{status("a", about(quietPkg, "Quiet Comics"))}, "Quiet Comics, Other Reader, Third Source", "", ""},
		{
			"it links to the channel",
			[]extstatus.Update{status("a", about(quietPkg, "Quiet Comics"))},
			"Quiet Comics, as in <#" + statusChan.String() + ">", "", "",
		},
		{"it points at an issue", []extstatus.Update{status("a", about(quietPkg, "Quiet Comics"))}, "Quiet Comics, see #3", "", ""},
	} {
		h.m.hintLimits = newHintLimits()
		h.up(tt.up...)
		if got := h.ask(hintChan, tt.text); got != tt.want {
			t.Errorf("%s:\n%s\nwant\n%s", tt.name, got, tt.want)
		}
		h.m.hintLimits = newHintLimits()
		h.up()
		if got := h.ask(hintChan, tt.text); got != tt.without {
			t.Errorf("%s, without it:\n%s\nwant\n%s", tt.name, got, tt.without)
		}
	}
}

// TestStatusNames: hint_ignore holds for the names of updates too, and a typed name within a listed one isn't
// meant.
func TestStatusNames(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.cat.set(ext(scansPkg, "Example Scans"), ext("a", "Sample Comics Plus"), ext("b", "Sample Comics Plus"), ext("c", "Sample Comics Plus"),
		ext("d", "Sample Comics Plus"))
	h.catalog(catalogEvery)
	h.up(status("a", about("", "Sample Comics"), about("", "Old Toons")))
	for text, want := range map[string]bool{"Sample Comics Plus": false, "Sample Comics": true, "Old Toons": true} {
		if got := h.ask(hintChan, text) != ""; got != want {
			t.Errorf("%q: hint %v", text, got)
		}
	}
	h.change(func(s *Settings) { s.HintIgnore = "Old Toons" })
	h.catalog(catalogTick)
	h.m.hintLimits = newHintLimits()
	if got := h.ask(hintChan, "Old Toons"); got != "" {
		t.Errorf("ignored: %q", got)
	}
}

// TestStatusLimits: an update and the issues of an extension are held apart: what is held drops out alone, and
// doesn't make room for a broader update.
func TestStatusLimits(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	ask := func(name, text, want string) {
		t.Helper()
		h.clk.Advance(8 * time.Minute) // past the channel's and the member's own wait, within that for an extension
		before := len(h.texts(hintChan))
		h.post(hintMsg(snowflake.ID(100+before), hintChan, member, text))
		got := strings.Join(h.texts(hintChan)[before:], "|")
		if got != want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, want)
		}
	}
	reader := hintLink(3) + " Other Reader timeout"
	ask("issues", "Other Reader", "Open issues with Other Reader\n"+reader+openNote)
	broad := status("b", about(readerPkg, "Other Reader"), about(quietPkg, "Quiet Comics"), about(thirdPkg, "Third Source"))
	own := status("a", about(readerPkg, "Other Reader"))
	h.up(own, broad)
	ask("an update posted since", "Other Reader", "Status update: Other Reader\n"+told("a"))
	ask("both held", "Other Reader", "")
	ask("another extension's", "Third Source and Other Reader", "Status update: Third Source\n"+told("b")+"\n\n**Open issues**\n"+
		hintLink(4)+" Third Source login"+strings.TrimPrefix(openNote, "\n"))
	ask("a held update", "Quiet Comics", "")
	h.cat.set(ext(readerPkg, "Other Reader"), ext(quietPkg, "Quiet Comics"), ext("example.fourth", "Fourth Source"))
	h.catalog(catalogEvery)
	h.up(status("b", about(fourthPkg, "Fourth Source"), about(quietPkg, "Quiet Comics")))
	ask("a held update beside free issues", "Fourth Source", "Open issues with Fourth Source\n"+hintLink(6)+" Fourth Source search"+openNote)
}

// TestStatusHeldBesideIssues: the update of a message is held, its issues aren't: the hint is as without one.
func TestStatusHeldBesideIssues(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.up(status("a", about(quietPkg, "Quiet Comics"), about(readerPkg, "Other Reader")))
	h.post(hintMsg(1, hintChan, member, "Quiet Comics"))
	h.clk.Advance(8 * time.Minute)
	h.post(hintMsg(2, hintChan, member, "Other Reader"))
	want := []string{"Status update: Quiet Comics\n" + told("a"), "Open issues with Other Reader\n" + hintLink(3) + " Other Reader timeout" + openNote}
	if got := h.texts(hintChan); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// TestStatusThread: in a thread an update is told once, stored without a repository, and counts among its 3
// hints, across restarts; the rows of a repository taken out go without it.
func TestStatusThread(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.up(status("a", about(scansPkg, "Example Scans"), about(quietPkg, "Quiet Comics")), status("b", about("", "Old Toons")), status("c", about("", "Older Toons")))
	author := member
	ask := func(name, text string, want bool) {
		t.Helper()
		author++
		h.clk.Advance(time.Minute)
		before := len(h.texts(hintThread))
		h.post(hintMsg(100+author%1000, hintThread, author, text))
		if got := len(h.texts(hintThread)) > before; got != want {
			t.Errorf("%s: hint %v", name, got)
		}
	}
	ask("the first", "Example Scans", true)
	if got, want := h.threadRows(hintThread), []string{scansPkg + "@1", "update:a@1"}; !slices.Equal(got, want) {
		t.Errorf("rows %q, want %q", got, want)
	}
	if n := h.count(`SELECT count(*) FROM github_hint_threads WHERE (repo IS NULL) = (pkg = 'update:a') AND open`); n != 2 {
		t.Errorf("%d rows with the right repository", n)
	}
	h.restart()
	ask("told before the restart", "Quiet Comics", false)
	ask("the second", "Old Toons", true)
	ask("the third", "Older Toons", true)
	h.up(status("d", about(quietPkg, "Quiet Comics")))
	ask("a fourth", "Quiet Comics", false)
	if _, err := h.pool.Exec(h.ctx, `DELETE FROM github_repos`); err != nil {
		t.Fatal(err)
	}
	if got, want := h.threadRows(hintThread), []string{"update:a@1", "update:b@2", "update:c@3"}; !slices.Equal(got, want) {
		t.Errorf("rows without the repository %q, want %q", got, want)
	}
}

// TestStatusThreadQueued: of two messages queued together in a thread only the first is told of the update they
// share.
func TestStatusThreadQueued(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.up(status("a", about(quietPkg, "Quiet Comics"), about(readerPkg, "Other Reader")))
	h.step(hintMsg(1, hintThread, member, "Quiet Comics"))
	h.step(hintMsg(2, hintThread, otherMember, "Other Reader"))
	h.flush()
	want := []string{"Status update: Quiet Comics\n" + told("a"), "Open issues with Other Reader\n" + hintLink(3) + " Other Reader timeout" + openNote}
	if got := h.texts(hintThread); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// TestStatusNoneListed: a typed name is told of with no extension listed, but not before a catalog is published.
func TestStatusNoneListed(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.up(status("a", about("", "Old Toons")))
	h.m.issues.Publish(&extissues.Snapshot{})
	if got := h.ask(hintChan, "Old Toons"); got != "" {
		t.Errorf("without a catalog: %q", got)
	}
	h.m.issues.Publish(extissues.NewSnapshot(extissues.NewCatalog(nil, nil), true))
	if got, want := h.ask(hintChan, "Old Toons"), "Status update: Old Toons\n"+told("a"); got != want {
		t.Errorf("none listed: %q, want %q", got, want)
	}
	if !h.screen(30, hintChan2, otherMember, "")("Old Toons") {
		t.Error("none listed, on the screen: no hint")
	}
}

// TestStatusTypedRemoved: a typed name that is a removed extension's shows its site problem too.
func TestStatusTypedRemoved(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.cat.remove(h.clk.Now().Add(-day), gonePkg, "Gone Comics")
	h.index(h.stored(40, "Gone Comics: site shut down", siteTag))
	h.up(status("a", about("", "Gone Comics")))
	want := "Status update: Gone Comics\n" + told("a") + "\n\n**Removed**\n" + hintLink(40)
	if got := h.ask(hintChan, "Gone Comics?"); !strings.HasPrefix(got, want) {
		t.Errorf("got %q, want %q first", got, want)
	}
}

// TestStatusTold: who an auto response told of an update isn't told again within hint_wait_member_extension; the
// issues still show. A hint sent counts for the auto responses, one that went out to no one or in Shadow doesn't.
func TestStatusTold(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.up(status("a", about(quietPkg, "Quiet Comics"), about(readerPkg, "Other Reader")))
	h.updates.Tell(member, "a", h.clk.Now())
	h.clk.Advance(time.Minute)
	h.post(hintMsg(1, hintChan, member, "Quiet Comics"))
	h.post(hintMsg(2, hintChan, member, "Other Reader"))
	want := []string{"Open issues with Other Reader\n" + hintLink(3) + " Other Reader timeout" + openNote}
	if got := h.texts(hintChan); !slices.Equal(got, want) {
		t.Errorf("told before: %q, want %q", got, want)
	}
	h.clk.Advance(h.m.settings.Current().HintWaitMemberPkg)
	h.step(hintMsg(3, hintChan, member, "Quiet Comics"))
	if !h.updates.Told(member, "a", time.Second, h.clk.Now()) {
		t.Error("queued: not told")
	}
	h.up()
	h.flush()
	if h.updates.Told(member, "a", time.Second, h.clk.Now()) {
		t.Error("ended before the send: told")
	}
	h.up(status("a", about(quietPkg, "Quiet Comics")))
	h.clk.Advance(time.Minute)
	h.post(hintMsg(4, hintChan, member, "Quiet Comics"))
	if got := h.texts(hintChan); len(got) != 2 || !h.updates.Told(member, "a", time.Second, h.clk.Now()) {
		t.Errorf("past the wait: %q", got)
	}
	h.change(func(s *Settings) { s.Hints = HintsTrial })
	h.clk.Advance(8 * time.Minute)
	h.post(hintMsg(5, hintChan, otherMember, "Quiet Comics"))
	if h.updates.Told(otherMember, "a", time.Hour, h.clk.Now()) {
		t.Error("Shadow: told")
	}
}

// TestStatusEnded: an update that ended after the hint was queued isn't linked, and holds nothing back; what a
// hint says is what the update says when it is sent.
func TestStatusEnded(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	quiet, scans := status("a", about(quietPkg, "Quiet Comics")), status("b", about(scansPkg, "Example Scans"))
	h.up(quiet, scans)
	h.step(hintMsg(1, hintChan, member, "Quiet Comics"))
	h.step(hintMsg(2, hintThread, otherMember, "Example Scans"))
	h.up()
	h.flush()
	if got := h.texts(hintChan); len(got) != 0 {
		t.Errorf("alone: %q", got)
	}
	if got := h.texts(hintThread); len(got) != 1 || !strings.HasPrefix(got[0], hintTitleText) {
		t.Errorf("with issues: %q", got)
	}
	if got := h.threadRows(hintThread); !slices.Equal(got, []string{scansPkg + "@1"}) {
		t.Errorf("rows %q", got)
	}
	edited := quiet
	edited.Short = "Fixed on the site."
	h.up(quiet, scans)
	h.clk.Advance(time.Minute)
	h.step(hintMsg(3, hintChan, member, "Quiet Comics"))
	h.step(hintMsg(4, hintThread, otherMember, "Example Scans"))
	h.up(edited, scans)
	h.flush()
	if got := h.texts(hintChan); len(got) != 1 || !strings.Contains(got[0], "Fixed on the site.\n") {
		t.Errorf("posted again: %q", got)
	}
	if got := h.texts(hintThread); len(got) != 2 || got[1] != "Status update: Example Scans\n"+told("b") {
		t.Errorf("posted again, in the thread: %q", got)
	}
}

// TestStatusImage: an image naming what an update is about gets it, and a text naming it decides alone.
func TestStatusImage(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.up(status("a", about(quietPkg, "Quiet Comics")), status("b", about("", "Old Toons")))
	for i, name := range []string{"Quiet Comics", "Old Toons"} {
		id := snowflake.ID(10 + i)
		if h.image(hintMsg(id, hintChan, member+id, name)) != nil {
			t.Errorf("%s in the text: image wanted", name)
		}
		if !h.screen(id+10, hintChan2, otherMember+id, "")("12:30", "Ongoing • "+name+" (EN)") {
			t.Errorf("%s on the screen: no hint", name)
		}
	}
	h.flush()
	got := h.texts(hintChan2)
	if want := "Status update: Old Toons\n" + told("b"); len(got) < 2 || got[1] != want {
		t.Errorf("hints %q", got)
	}
	var last *discord.MessageCreate // in the image's channel: the other one's hint may be sent after it
	for _, c := range h.rest.Created() {
		if c.ChannelID == hintChan2 {
			last = c.Message
		}
	}
	if f := last.Embeds[0].Footer; f == nil || f.Text != "From the image" || !last.MessageReference.FailIfNotExists {
		t.Errorf("from an image: %+v", last)
	}
	linked := "here <#" + statusChan.String() + ">"
	if h.screen(31, hintThread, 1215000000000000901, linked)("Old Toons") {
		t.Error("the message links to the channel: hint")
	}
}

// TestStatusShadow: Shadow logs the updates of a would-be hint, before its issues.
func TestStatusShadow(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	h.change(func(s *Settings) { s.Hints = HintsTrial })
	h.up(status("a", about(readerPkg, "Other Reader")), status("b", about("", "Old Toons")))
	h.post(hintMsg(1, hintChan, member, "Other Reader"))
	h.post(hintMsg(2, hintThread, otherMember, "Old Toons"))
	if got := h.rest.Calls(); len(got) != 0 || len(h.threadRows(hintThread)) != 0 {
		t.Errorf("calls %+v, rows %v", got, h.threadRows(hintThread))
	}
	entry := func(ch, msg, author snowflake.ID, content string, links ...shadowlog.Link) shadowlog.Entry {
		return shadowlog.Entry{
			Kind: shadowlog.KindHint, Channel: ch, Message: msg, Content: content, Users: []snowflake.ID{author}, Detail: shadowlog.Detail{Links: links},
		}
	}
	url := discord.MessageURL(testGuild, statusChan, 7)
	h.would.Want(t,
		entry(hintChan, 1, member, "Other Reader", shadowlog.Link{Text: "Status update: Other Reader", URL: url},
			shadowlog.Link{Text: "example-org/app#3", URL: "https://github.com/example-org/app/issues/3"}),
		entry(hintThread, 2, otherMember, "Old Toons", shadowlog.Link{Text: "Status update: Old Toons", URL: url}))
	if logs := h.logs.String(); !strings.Contains(logs, `issues=example-org/app#3 updates=a`) || !strings.Contains(logs, `issues="" updates=b`) {
		t.Errorf("logs %s", logs)
	}
}

// TestStatusAnswering: the hints say they answer only while they are sent.
func TestStatusAnswering(t *testing.T) {
	t.Parallel()
	h := statusHarness(t)
	check := func(name string, want bool) {
		t.Helper()
		if got := h.updates.Answering(); got != want {
			t.Errorf("%s: answering %v", name, got)
		}
	}
	check("on", true)
	h.change(func(s *Settings) { s.Hints = HintsTrial })
	check("in Shadow of their own", false)
	h.change(func(s *Settings) { s.Hints = HintsOff })
	check("off", false)
	h.change(func(s *Settings) { s.Hints, s.HintChannels = HintsOn, nil })
	check("without a channel", false)
	h.change(func(s *Settings) { s.HintChannels, s.Repositories = []snowflake.ID{hintChan}, nil })
	check("without a repository", false)
	h.build()
	h.change(func(s *Settings) { s.Repositories = []Repository{{Repo: appRepo}} })
	check("again", true)
	h.m.EnterShadow()
	check("in Shadow", false)
	h.build()
	h.m.token = ""
	check("without a token", false)
}

// TestStatusWorstCase: updates and issues at their longest fit: the issues that don't are left out.
func TestStatusWorstCase(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"*", "😀", "x"} {
		up := extstatus.Update{Short: strings.Repeat(c, 300), URL: discord.MessageURL(1<<63, 1<<63, 1<<63), At: time.Unix(1<<40, 0)}
		name := strings.Repeat(c, 200)
		updates := []HintUpdate{{&up, []string{"a" + name}}, {&up, []string{"b" + name}}}
		issue := HintIssue{
			Issue:      extissues.Issue{Repo: strings.Repeat(c, maxRepo), Number: 1 << 30, Title: strings.Repeat(c, 200), URL: hintURL()},
			Extensions: []string{"a" + name, "b" + name},
		}
		m := HintReply(1, []HintIssue{issue, issue, issue}, true, updates...)
		s := checkLimits(t, c, &m)
		if n := strings.Count(m.Embeds[0].Description, "/issues/"); n == 0 || c == "x" && n != 3 {
			t.Errorf("%s: %d issues", c, n)
		}
		t.Logf("%s: description %d, total %d", c, s.description, s.total)
		one := updates[:1]
		one[0].Extensions = append(one[0].Extensions, "b"+name)
		m = HintReply(1, nil, false, one...)
		checkLimits(t, c+", one for both", &m)
	}
	if got := (known{issues: &extissues.Snapshot{}, updates: &extstatus.Snapshot{}}).namedIn("Example Scans"); len(got) != 0 {
		t.Errorf("nothing published: %+v", got)
	}
}

func hintURL() string { return "https://github.com/" + strings.Repeat("a", 150) + "/issues/1" }
