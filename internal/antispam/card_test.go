package antispam

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

// TestCardPicture: the shipped picture is a square PNG with a see-through background.
func TestCardPicture(t *testing.T) {
	t.Parallel()
	img, err := png.Decode(bytes.NewReader(honeypotPNG))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 320 || b.Dy() != 320 {
		t.Errorf("picture %v, want 320 by 320", b)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Errorf("corner alpha %d, want 0", a)
	}
}

// payload is body's payload_json and the names of its files.
func payload(t *testing.T, body any) (js string, files []string) {
	t.Helper()
	mb, ok := body.(*discord.MultipartBuffer)
	if !ok {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw), nil
	}
	_, params, err := mime.ParseMediaType(mb.ContentType)
	if err != nil {
		t.Fatal(err)
	}
	r := multipart.NewReader(mb.Buffer, params["boundary"])
	for {
		p, err := r.NextPart()
		if err == io.EOF { //nolint:errorlint // NextPart returns it bare
			return js, files
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		if p.FormName() == "payload_json" {
			js = string(b)
		} else {
			files = append(files, p.FormName()+" "+p.FileName())
		}
	}
}

// TestCardWire: what Discord gets: the component layout, no content or embeds, no mentions; the
// own picture uploaded and the only attachment listed, a link's edit dropping the upload; only the
// edit of a plain message empties its content.
func TestCardWire(t *testing.T) {
	t.Parallel()
	link := defaultCard()
	link.Image, link.Color, link.Counter = "https://example.com/a.png", 0xffaa00, ""
	for _, tt := range []struct {
		name     string
		c        card
		files    []string
		has, not []string
	}{
		{
			"own picture", defaultCard(),
			[]string{"files[0] honeypot.png"},
			[]string{
				`"attachments":[{"id":0,"description":"Honeypot"}]`, `"url":"attachment://honeypot.png"`, `"id":21001`,
				`"content":"## DO NOT SEND MESSAGES IN THIS CHANNEL"`, `"label":"Bans: 0"`, `"disabled":true`,
			},
			[]string{`"accent_color"`},
		},
		{"link", link, nil, []string{`"url":"https://example.com/a.png"`, `"accent_color":16755200`}, []string{`"label"`, "attachment://"}},
	} {
		create, err := tt.c.create().ToBody()
		if err != nil {
			t.Fatal(err)
		}
		update, err := tt.c.update(false).ToBody()
		if err != nil {
			t.Fatal(err)
		}
		convert, err := tt.c.update(true).ToBody()
		if err != nil {
			t.Fatal(err)
		}
		for what, body := range map[string]any{"create": create, "update": update, "convert": convert} {
			js, files := payload(t, body)
			if !slices.Equal(files, tt.files) {
				t.Errorf("%s, %s: files %q, want %q", tt.name, what, files, tt.files)
			}
			has := append([]string{`"flags":32768`, `"allowed_mentions":{`}, tt.has...)
			if what != "create" && tt.files == nil {
				has = append(has, `"attachments":[]`)
			}
			for _, w := range has {
				if !strings.Contains(js, w) {
					t.Errorf("%s, %s: no %s in %s", tt.name, what, w, js)
				}
			}
			if emptied := strings.HasPrefix(js, `{"content":"",`); emptied != (what == "convert") || strings.Count(js, `"content":""`) > 1 {
				t.Errorf("%s, %s: content emptied %v in %s", tt.name, what, emptied, js)
			}
			for _, w := range append([]string{`"embeds"`, `"parse":[`}, tt.not...) {
				if strings.Contains(js, w) {
					t.Errorf("%s, %s: %s in %s", tt.name, what, w, js)
				}
			}
		}
	}
}

// TestCardSum: every part changes the sum; the same card has the same one.
func TestCardSum(t *testing.T) {
	t.Parallel()
	base := sumOf(t, defaultCard())
	if again := sumOf(t, defaultCard()); again != base || base == "" {
		t.Errorf("sums %q, %q", base, again)
	}
	seen := map[string]string{base: "default"}
	for name, change := range map[string]func(*card){
		"heading": func(c *card) { c.Heading = "x" }, "text": func(c *card) { c.Text = "x" }, "image": func(c *card) { c.Image = "https://x.example/a" },
		"alt": func(c *card) { c.Alt = "x" }, "color": func(c *card) { c.Color = 1 }, "counter": func(c *card) { c.Counter = "Bans: 1" },
		"no counter": func(c *card) { c.Counter = "" },
	} {
		c := defaultCard()
		change(&c)
		sum := sumOf(t, c)
		if other, ok := seen[sum]; ok {
			t.Errorf("%s has the sum of %s", name, other)
		}
		seen[sum] = name
	}
}

// TestIsCard: a card is known by its container's ID after a round trip through Discord's JSON.
func TestIsCard(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(map[string]any{
		"id": "5", "channel_id": "6", "type": 0, "flags": discord.MessageFlagIsComponentsV2, "components": defaultCard().components(),
		"author": map[string]any{"id": "7", "username": "bot"}, "timestamp": "2026-12-01T10:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	var m discord.Message
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if !isCard(&m) {
		t.Error("the card isn't known")
	}
	m.Components = []discord.LayoutComponent{discord.ContainerComponent{ID: 1}}
	if isCard(&m) {
		t.Error("another container taken for the card")
	}
}

// TestParseColor: #rrggbb in any case; empty is none; black is Discord's 1, as 0 is none.
func TestParseColor(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]int{"": 0, "#ffaa00": 0xffaa00, "#FFAA00": 0xffaa00, "#000000": 1} {
		if got, ok := parseColor(in); !ok || got != want {
			t.Errorf("%q = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"ffaa00", "#ffaa0", "#ffaa000", "#gggggg", "red", "#ffaa00\n"} {
		if _, ok := parseColor(in); ok {
			t.Errorf("%q read as a color", in)
		}
	}
}

// TestNoticeLook: every setting reaches the card.
func TestNoticeLook(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store := newMemNotices()
		store.setBans(4)
		e := newNoticeEnv(t, noticeOpts{store: store, cfg: func(s *Settings) {
			s.HoneypotNoticeHeading, s.HoneypotNoticeText = "Keep out", "Or else."
			s.HoneypotNoticeImage, s.HoneypotNoticeColor = "https://example.com/a.png", "#ffaa00"
			s.HoneypotNoticeStart = 400
		}})
		checkCards(t, e.rest)
		c := e.rest.Created()
		if len(c) != 1 {
			t.Fatalf("%d posts, want one", len(c))
		}
		h, text, image, counter := cardParts(t, c[0].Message.Components)
		if h != "## Keep out" || text != "Or else." || image != "https://example.com/a.png" || counter != "Bans: 404" {
			t.Errorf("card %q %q %q %q", h, text, image, counter)
		}
		if box, _ := c[0].Message.Components[0].(discord.ContainerComponent); box.AccentColor != 0xffaa00 {
			t.Errorf("accent %x", box.AccentColor)
		}
	})
}

// TestNoticeCounter: the card's count: one edit noticeCountEvery after a raid's first ban, then
// at most one per interval; checks of the message in between edit nothing; a change of the
// settings takes the count along; no ban, no edit.
func TestNoticeCounter(t *testing.T) {
	t.Parallel()
	t.Run("raid of hundreds", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{})
			n := len(e.rest.Calls())
			for range 240 { // 480 bans in 4 minutes
				e.ban(2)
				e.advance(time.Second)
			}
			if got := e.methods(n); len(got) != 0 {
				t.Errorf("calls during the raid: %v, want none", got)
			}
			e.advance(time.Minute + noticeTick)
			if _, counter := e.lastEdit(); !slices.Equal(e.methods(n), []string{mEdit}) || counter != "Bans: 480" {
				t.Errorf("calls %v, counter %q; want one edit to 480", e.methods(n), counter)
			}
			e.advance(6 * time.Hour)
			if got := e.methods(n); len(got) != 1 {
				t.Errorf("calls %v, want no more", got)
			}
			if e.store.card() != e.cardNow(480) || !e.settled() {
				t.Error("row's card isn't the one shown, or not settled")
			}
			checkCards(t, e.rest)
		})
	})
	t.Run("raid of an hour", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{})
			for range 3600 {
				e.ban(1)
				e.advance(time.Second)
			}
			if u := len(e.rest.Updated()); u < 10 || u > 12 {
				t.Errorf("%d edits in an hour, want one per interval", u)
			}
			e.advance(noticeCountEvery + noticeTick)
			if _, counter := e.lastEdit(); counter != "Bans: 3600" {
				t.Errorf("counter %q, want every ban", counter)
			}
		})
	})
	t.Run("message checked before the count is due", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{})
			e.ban(1)
			n := len(e.rest.Calls())
			for range 10 {
				e.m.unverifyNotice()
				e.advance(noticeTick)
			}
			if got := e.methods(n); len(got) != 10 || slices.Contains(got, mEdit) {
				t.Errorf("calls %v, want reads alone", got)
			}
		})
	})
	t.Run("settings changed", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{})
			e.ban(3)
			e.live.set(func(s *Settings) { s.HoneypotNoticeText = "Changed." })
			e.advance(time.Hour)
			if text, counter := e.lastEdit(); text != "Changed." || counter != "Bans: 3" || len(e.rest.Updated()) != 1 {
				t.Errorf("%q %q after %d edits, want one with both", text, counter, len(e.rest.Updated()))
			}
		})
	})
	t.Run("hidden", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{cfg: func(s *Settings) { s.HoneypotNoticeCounter = false }})
			e.ban(3)
			e.live.set(func(s *Settings) { s.HoneypotNoticeStart = 5 }) // changes nothing shown
			e.advance(time.Hour)
			if u, c := len(e.rest.Updated()), e.store.counts; u != 0 || c != 0 {
				t.Errorf("%d edits, %d counts; want none", u, c)
			}
			e.live.set(func(s *Settings) { s.HoneypotNoticeCounter = true })
			e.advance(noticeTick)
			if _, counter := e.lastEdit(); counter != "Bans: 8" {
				t.Errorf("shown again: %q", counter)
			}
		})
	})
}

// TestNoticeCounterOutage: with Discord failing the edit is tried once a minute, without a
// post or delete, and the count at the end is right; with the database failing nothing is sent.
func TestNoticeCounterOutage(t *testing.T) {
	t.Parallel()
	t.Run("Discord", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &discordtest.Rest{}
			var down atomic.Bool
			down.Store(true)
			r.FailWhere(mEdit, apiErr(503, 0, "Service Unavailable"), func(discordtest.Call) bool { return down.Load() })
			e := newNoticeEnv(t, noticeOpts{rest: r})
			e.ban(1)
			for range 30 {
				e.advance(time.Minute)
				e.ban(1)
			}
			if w := e.writes(); len(w) < 10 || len(w) > 28 || !strings.HasPrefix(e.status(), "Retrying at ") {
				t.Errorf("%d writes in 30 minutes, status %q; want a try a minute at most", len(w), e.status())
			}
			if e.store.card() != "" {
				t.Error("the row still says what the message shows; a cut edit may have gone through")
			}
			down.Store(false)
			e.advance(noticeCountEvery + time.Minute)
			if _, counter := e.lastEdit(); counter != "Bans: 31" || len(r.Created()) != 1 {
				t.Errorf("counter %q, %d posts; want 31, the first post only", counter, len(r.Created()))
			}
		})
	})
	t.Run("database", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{})
			n := len(e.rest.Calls())
			e.store.setFail(errors.New("database down"))
			e.ban(1)
			e.advance(20 * time.Minute)
			if got := e.methods(n); len(got) != 0 {
				t.Errorf("calls %v with the database down, want none", got)
			}
			e.store.setFail(nil)
			e.advance(noticeRetryTransient + noticeTick)
			if _, counter := e.lastEdit(); counter != "Bans: 1" || !slices.Equal(e.methods(n), []string{mEdit}) {
				t.Errorf("counter %q, calls %v", counter, e.methods(n))
			}
		})
	})
}

// TestNoticeCounterRestart: a start with the count unchanged reads the card and leaves it; with
// bans the last run didn't show, it edits once.
func TestNoticeCounterRestart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r, store := &discordtest.Rest{}, newMemNotices()
		newNoticeEnv(t, noticeOpts{rest: r, store: store})
		n := len(r.Calls())
		second := newNoticeEnv(t, noticeOpts{rest: r, store: store})
		if got := second.methods(n); !slices.Equal(got, []string{mGet}) {
			t.Errorf("calls %v, want a read", got)
		}
		store.setBans(2)
		n = len(r.Calls())
		third := newNoticeEnv(t, noticeOpts{rest: r, store: store})
		if _, counter := third.lastEdit(); !slices.Equal(third.methods(n), []string{mGet, mEdit}) || counter != "Bans: 2" {
			t.Errorf("calls %v, counter %q; want a read and an edit to 2", third.methods(n), counter)
		}
	})
}

// TestNoticeRefusedKeepsMessages: while Discord refuses the card, the plain notice stands and the
// bot's other messages in the channel are left alone, however often it is tried; the same when a
// card deleted by hand can't be posted again, in this process or the next.
func TestNoticeRefusedKeepsMessages(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		row  *noticeRow
		tries,
		first []string // the calls of a later try and of the first
	}{
		{"plain notice", rowOf(honeypotCh, messageID(1)), []string{mGet, mEdit}, []string{mGet, mEdit}},
		{"notice deleted by hand", rowOf(honeypotCh, messageID(9)), []string{mScan, mPost}, []string{mGet, mScan, mPost}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r, store := &discordtest.Rest{}, newMemNotices()
				r.Fail(mEdit, discordtest.ErrInvalidForm)
				r.Fail(mPost, discordtest.ErrInvalidForm)
				for i := range 6 {
					r.SetMessage(botMessage(i+1, "Text."))
				}
				store.set(*tt.row)
				e := newNoticeEnv(t, noticeOpts{rest: r, store: store})
				want := slices.Clone(tt.first)
				for range 5 {
					e.advance(noticeRetryFailed + noticeTick)
					want = append(want, tt.tries...)
				}
				if got := e.methods(0); !slices.Equal(got, want) {
					t.Errorf("calls %v, want %v", got, want)
				}
				newNoticeEnv(t, noticeOpts{rest: r, store: store})
				for i := range 6 {
					if m, ok := r.Message(messageID(i + 1)); !ok || m.Content != "Text." {
						t.Errorf("message %d %+v %v, want it untouched", i+1, m, ok)
					}
				}
				if got := e.status(); got != "Failed: Invalid Form Body" {
					t.Errorf("status %q", got)
				}
			})
		})
	}
}

// TestNoticeOffAndOn: a notice turned off and on again is posted anew: the bot's other messages
// aren't taken for it.
func TestNoticeOffAndOn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newNoticeEnv(t, noticeOpts{})
		e.rest.SetMessage(botMessage(3, "Text."))
		n := len(e.rest.Calls())
		e.live.set(func(s *Settings) { s.HoneypotNotice = false })
		e.advance(noticeTick)
		e.live.set(func(s *Settings) { s.HoneypotNotice = true })
		e.advance(noticeTick)
		if got := e.methods(n); !slices.Equal(got, []string{mDel, mScan, mPost}) {
			t.Errorf("calls %v, want the delete, then a scan and a post", got)
		}
	})
}

// TestNoticeRaidReads: deletes of a raid's messages while the counter's item runs make no reads:
// the notice's message is known, and it isn't theirs.
func TestNoticeRaidReads(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		e := newNoticeEnv(t, noticeOpts{rest: r})
		h := newHeldREST(r, mEdit)
		e.m.rest = h
		n := len(r.Calls())
		e.ban(1)
		e.advance(noticeCountEvery + noticeTick)
		<-h.held
		for i := range 20 {
			if err := e.m.onNoticeDelete(t.Context(), discordtest.GuildMessageDelete(nil, guildID, honeypotCh, messageID(100+i))); err != nil {
				t.Fatal(err)
			}
			if err := e.m.onNoticeBulkDelete(t.Context(), discordtest.BulkDelete(nil, guildID, honeypotCh, messageID(200+i), messageID(300+i))); err != nil {
				t.Fatal(err)
			}
		}
		close(h.release)
		e.advance(time.Hour)
		if got := e.methods(n); !slices.Equal(got, []string{mEdit}) {
			t.Errorf("calls %v, want the edit alone", got)
		}
	})
}
