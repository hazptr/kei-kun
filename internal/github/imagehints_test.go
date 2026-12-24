package github

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// gets hands over the lines read in an image and reports whether it was answered.
type gets func(lines ...string) bool

// image runs the chain step on msg, then asks for its image as the reader's step does; nil when it
// isn't wanted.
func (h *hintsHarness) image(msg discord.Message) gets {
	h.t.Helper()
	h.step(msg)
	take := h.m.TakeImage(&core.Message{Event: discordtest.GuildMessage(h.client, msg)})
	if take == nil {
		return nil
	}
	return func(lines ...string) bool {
		text := imagetext.Text{Lines: make([]imagetext.Line, len(lines))}
		for i, l := range lines {
			text.Lines[i] = imagetext.Line{Text: l, Confidence: 0.9}
		}
		return take(h.ctx, text)
	}
}

// screen posts an image in ch that must be wanted.
func (h *hintsHarness) screen(id, ch, author snowflake.ID, content string) gets {
	h.t.Helper()
	g := h.image(hintMsg(id, ch, author, content))
	if g == nil {
		h.t.Fatalf("message %d: image not wanted", id)
	}
	return g
}

// TestImageWanted: an image is wanted when its message may get a hint and its text names no extension,
// whatever kept that one's hint back.
func TestImageWanted(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.addThread(9061, hintForum, discord.ChannelTypeGuildPublicThread, "Help, see #3")
	bot := hintMsg(1, hintChan, member, "")
	bot.Author.Bot = true
	for name, tt := range map[string]struct {
		msg  discord.Message
		want bool
	}{
		"no text":                       {hintMsg(1, hintChan, member, ""), true},
		"text naming nothing":           {hintMsg(1, hintChan, member, "why does this happen"), true},
		"a name in code isn't read":     {hintMsg(1, hintChan, member, "`Example Scans`"), true},
		"a thread":                      {hintMsg(1, hintThread, member, "this"), true},
		"a forum post's starter":        {hintMsg(hintPost2, hintPost2, member, ""), true},
		"a later message in a post":     {hintMsg(1, hintPost, member, ""), true},
		"a starter whose post names it": {hintMsg(hintPost, hintPost, member, ""), false},
		"one named":                     {hintMsg(1, hintChan, member, "Example Scans"), false},
		"two named":                     {hintMsg(1, hintChan, member, "Example Scans and Other Reader"), false},
		"three named":                   {hintMsg(1, hintChan, member, "Example Scans, Other Reader, Third Source"), false},
		"points at an issue":            {hintMsg(1, hintChan, member, "is this #3?"), false},
		"its post points at an issue":   {hintMsg(9061, 9061, member, ""), false},
		"staff":                         {hintMsg(1, hintChan, member, "", staffRole), false},
		"an exempt role":                {hintMsg(1, hintChan, member, "", exemptRole), false},
		"a bot":                         {bot, false},
		"an unlisted channel":           {hintMsg(1, hintUnlisted, member, ""), false},
		"an uncached thread":            {hintMsg(1, hintUncached, member, ""), false},
	} {
		if got := h.image(tt.msg) != nil; got != tt.want {
			t.Errorf("%s: wanted %v, want %v", name, got, tt.want)
		}
	}
	plain := hintMsg(1, hintChan, member, "")
	msg := &core.Message{Event: discordtest.GuildMessage(h.client, plain), Claimed: "claimer"}
	if h.m.TakeImage(msg) != nil {
		t.Error("claimed: wanted")
	}
	h.m.limits.pause(hintChan, h.clk.now())
	if h.image(plain) != nil {
		t.Error("in a paused channel: wanted")
	}
	h.m.limits = newRefLimits()
	h.change(func(s *Settings) { s.Hints = HintsTrial })
	if h.image(plain) == nil {
		t.Error("in trial: not wanted")
	}
	h.change(func(s *Settings) { s.Hints = HintsOff })
	if h.image(plain) != nil {
		t.Error("hints off: wanted")
	}
	h.change(func(s *Settings) { s.Hints = HintsOn })
	h.m.issues.Publish(&extissues.Snapshot{})
	if h.image(plain) != nil {
		t.Error("nothing published: wanted")
	}
}

// TestImageHint: an image that names exactly one extension with issues gets the hint a typed name does,
// saying where the name was read.
func TestImageHint(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.cat.set(ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader"), ext("example.quiet", "Quiet Comics"))
	h.catalog(catalogEvery)
	for _, tt := range []struct {
		name  string
		lines []string
		want  bool
	}{
		{"one, beside a status", []string{"Chapter list", "Ongoing • Example Scans (EN)", "HTTP error 403"}, true},
		{"one, alone on its line", []string{"Example Scans"}, true},
		{"two", []string{"Example Scans", "Other Reader"}, false},
		{"one without issues", []string{"Quiet Comics"}, false},
		{"inside a longer line", []string{"Read at Example Scans now"}, false},
		{"lettering", []string{"EXAMPLE SCANS"}, false},
		{"nothing read", nil, false},
	} {
		h.m.hintLimits = newHintLimits()
		before := len(h.rest.Created())
		if got := h.screen(77, hintChan, member, "")(tt.lines...); got != tt.want {
			t.Errorf("%s: answered %v, want %v", tt.name, got, tt.want)
		}
		h.flush()
		if got := len(h.rest.Created()) - before; got != btoi(tt.want) {
			t.Errorf("%s: %d messages", tt.name, got)
		}
	}
	mc := h.rest.Created()[0].Message
	if got := hintLines(mc); !slices.Equal(got, lines("example-org/app#5", "example-org/app#2", "example-org/app#1")) {
		t.Errorf("issues %v", got)
	}
	if f := mc.Embeds[0].Footer; f == nil || f.Text != "From the image" {
		t.Errorf("footer %+v", f)
	}
	if r := mc.MessageReference; r == nil || *r.MessageID != 77 || !r.FailIfNotExists || mc.AllowedMentions.RepliedUser {
		t.Errorf("reference %+v, mentions %+v", r, mc.AllowedMentions)
	}
	if b := hintButton(t, mc); !strings.HasPrefix(b.CustomID, "/github/dismiss/"+member.String()) {
		t.Errorf("button %+v", b)
	}

	h.post(hintMsg(5, hintChan2, otherMember, "Example Scans"))
	c := h.rest.Created()
	if typed := c[len(c)-1].Message; typed.Embeds[0].Footer != nil || typed.MessageReference.FailIfNotExists {
		t.Errorf("a typed name's hint: %+v", typed)
	}
	if sent, images := healthFigure(h.m, "Sent"), healthFigure(h.m, "From images"); sent != "3" || images != "2" {
		t.Errorf("Sent %s, From images %s; want 3, 2", sent, images)
	}
	if logs := h.logs.String(); strings.Contains(logs, "Chapter list") {
		t.Errorf("the text read is logged:\n%s", logs)
	}
}

// TestImageHintLate: what decides is what holds once the image was read, not when it was posted.
func TestImageHintLate(t *testing.T) {
	t.Parallel()
	for name, meanwhile := range map[string]func(h *hintsHarness){
		"hints off":                  func(h *hintsHarness) { h.change(func(s *Settings) { s.Hints = HintsOff }) },
		"channel taken out":          func(h *hintsHarness) { h.change(func(s *Settings) { s.HintChannels = []snowflake.ID{hintForum} }) },
		"thread gone from the cache": func(h *hintsHarness) { h.client.Caches.RemoveChannel(hintThread) },
		"channel paused":             func(h *hintsHarness) { h.m.limits.pause(hintThread, h.clk.now()) },
		"extension not listed any more": func(h *hintsHarness) {
			h.cat.set(ext(readerPkg, "Other Reader"))
			h.catalog(catalogEvery)
		},
		"thread dismissed": func(h *hintsHarness) {
			if _, err := h.pool.Exec(h.ctx, `INSERT INTO github_hint_dismissals VALUES ($1, $2, now(), 1)`, testGuild, int64(hintThread)); err != nil {
				h.t.Fatal(err)
			}
		},
		"typed hint in the thread": func(h *hintsHarness) { h.post(hintMsg(5, hintThread, otherMember, "Example Scans")) },
		"typed hint to the member": func(h *hintsHarness) { h.post(hintMsg(5, hintChan, member, "Other Reader")) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHintsHarness(t)
			read := h.screen(77, hintThread, member, "what is this")
			meanwhile(h)
			before := len(h.rest.Created())
			if read("Example Scans") {
				t.Error("answered")
			}
			h.flush()
			if got := h.rest.Created()[before:]; len(got) != 0 {
				t.Errorf("sent %+v", got)
			}
			if logs := h.logs.String(); strings.Contains(logs, "level=ERROR") {
				t.Errorf("logs %s", logs)
			}
		})
	}
}

// TestImageHintDismissedQueued: a thread dismissed between the read and the send gets no hint, and the
// limits are given back.
func TestImageHintDismissedQueued(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	if !h.screen(77, hintThread, member, "")("Example Scans") {
		t.Fatal("not answered")
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO github_hint_dismissals VALUES ($1, $2, now(), 1)`, testGuild, int64(hintThread)); err != nil {
		t.Fatal(err)
	}
	h.flush()
	if got := h.rest.Calls(); len(got) != 0 {
		t.Errorf("calls %+v", got)
	}
	if got := h.m.hintLimits.mayAdmit(hintThread, member, openPkgs(scansPkg), true, h.waits(), h.clk.now()); len(got) != 1 {
		t.Error("limits kept")
	}
}

// TestImageHintThread: a hint in a thread is stored as a typed one is, so the next message naming the
// extension there gets none.
func TestImageHintThread(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.screen(hintPost2, hintPost2, member, "it broke")("Example Scans")
	h.flush()
	if rows := h.threadRows(hintPost2); len(rows) != 1 || rows[0] != scansPkg+"@1" {
		t.Errorf("rows %v", rows)
	}
	h.post(hintMsg(5, hintPost2, otherMember, "Example Scans"))
	if got := len(h.hints(hintPost2)); got != 1 {
		t.Errorf("%d hints, want 1", got)
	}
}

// TestImageHintGone: a hint whose image is gone is tried once, never without the reference: the limits
// are given back, nothing is stored and it is no failure.
func TestImageHintGone(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.rest.FailWhere(discordtest.MethodCreateMessage, restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody,
		`{"message_reference":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE","message":"Unknown message"}]}}`),
		func(discordtest.Call) bool { return true })
	h.screen(77, hintThread, member, "")("Example Scans")
	h.flush()
	if got := h.rest.Calls(); len(got) != 1 {
		t.Errorf("%d calls, want 1: %+v", len(got), got)
	}
	if rows := h.threadRows(hintThread); len(rows) != 0 {
		t.Errorf("rows %v", rows)
	}
	if got := h.m.hintLimits.mayAdmit(hintThread, member, openPkgs(scansPkg), true, h.waits(), h.clk.now()); len(got) != 1 {
		t.Error("limits kept")
	}
	if logs := h.logs.String(); strings.Contains(logs, "level=WARN") || strings.Contains(logs, "level=ERROR") {
		t.Errorf("logs %s", logs)
	}
	if got := healthFigure(h.m, "From images"); got != "0" {
		t.Errorf("From images %s", got)
	}
}

// TestImageHintShadow: in trial and in Shadow the would-be hint is logged and kept as from an image, with
// the typed text, and nothing goes out.
func TestImageHintShadow(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(h *hintsHarness){
		"trial":  func(h *hintsHarness) { h.change(func(s *Settings) { s.Hints = HintsTrial }) },
		"Shadow": func(h *hintsHarness) { h.m.EnterShadow() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHintsHarness(t)
			set(h)
			if h.screen(77, hintThread, member, "what now")("Example Scans") {
				t.Error("answered")
			}
			h.flush()
			if got := h.rest.Calls(); len(got) != 0 {
				t.Errorf("calls %+v", got)
			}
			got := h.would.Take()
			if len(got) != 1 || got[0].Kind != shadowlog.KindHint || !got[0].Detail.Image || got[0].Content != "what now" ||
				got[0].Message != 77 || len(got[0].Detail.Links) != 3 {
				t.Errorf("shadow log %+v", got)
			}
			if logs := h.logs.String(); !strings.Contains(logs, `msg="would hint"`) || !strings.Contains(logs, "source=image") {
				t.Errorf("logs %s", logs)
			}
			h.clk.add(24 * time.Hour)
			h.post(hintMsg(5, hintChan, otherMember, "Example Scans"))
			if got := h.would.Take(); len(got) != 1 || got[0].Detail.Image {
				t.Errorf("typed: shadow log %+v", got)
			}
		})
	}
}

// oneLine is an image's text of one line.
func oneLine(l string) imagetext.Text { return imagetext.Text{Lines: []imagetext.Line{{Text: l}}} }

// TestImageHintHungDatabase: the read of a thread's stored limits gives up at db.HandlerTimeout, so the
// reader's next image waits no longer.
func TestImageHintHungDatabase(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, c, _ := memoryModule(t, HintsOn)
		m.stepDB = hungDB{}
		take := m.TakeImage(&core.Message{Event: discordtest.GuildMessage(c, hintMsg(1, hintThread, member, ""))})
		start := time.Now()
		if take(t.Context(), oneLine("Example Scans")) {
			t.Error("answered")
		}
		if waited := time.Since(start); waited != db.HandlerTimeout {
			t.Errorf("waited %v, want %v", waited, db.HandlerTimeout)
		}
		if got := m.queue.Stats(); got.Bytes != 0 {
			t.Errorf("queued: %+v", got)
		}
	})
}

// TestImageHintRace: images read and texts posted at once about one extension in one channel: one hint.
func TestImageHintRace(t *testing.T) {
	t.Parallel()
	m, c, would := memoryModule(t, HintsTrial)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			content := ""
			if i%2 == 0 {
				content = "Example Scans"
			}
			msg := &core.Message{Event: discordtest.GuildMessage(c,
				hintMsg(snowflake.ID(i+1), hintChan, snowflake.ID(1215000000000000900+i), content))}
			if _, err := m.OnMessage(t.Context(), msg); err != nil {
				t.Error(err)
			}
			take := m.TakeImage(msg)
			if (take != nil) != (content == "") {
				t.Errorf("%q: image wanted %v", content, take != nil)
			}
			if take != nil {
				take(t.Context(), oneLine("Example Scans"))
			}
		})
	}
	wg.Wait()
	if got := would.Take(); len(got) != 1 {
		t.Errorf("%d hints, want 1", len(got))
	}
}
