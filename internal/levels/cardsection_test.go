package levels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestCardsSave: the page reads the look, saves an accent and a background, audited, and gets a
// refused field back.
func TestCardsSave(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	get := func() Cards {
		t.Helper()
		rec, _ := h.serve(t, sectionCall{method: http.MethodGet, pattern: PathCards, viewer: staffViewer()})
		return decodeAs[Cards](t, rec, http.StatusOK)
	}
	if got := get(); got != (Cards{Accent: "#6d7cff", Background: CardGlow}) {
		t.Errorf("defaults %+v", got)
	}
	save := func(base int64, accent string, bg CardBackground) sectionCall {
		return sectionCall{
			method: http.MethodPost, pattern: PathCards, viewer: staffViewer(),
			body: SaveCards{BaseVersion: base, Accent: accent, Background: bg},
		}
	}
	rec, summary := h.serve(t, save(0, "#0A00ff", CardRings))
	want := Cards{Accent: "#0a00ff", Background: CardRings, Version: 1}
	if got := decodeAs[Cards](t, rec, http.StatusOK); got != want || get() != want || summary != "level cards: #0a00ff, rings" {
		t.Errorf("saved %+v, audited %q", got, summary)
	}
	for _, c := range []struct {
		accent string
		bg     CardBackground
		field  string
		code   string
	}{
		{"0a00ff", CardRings, "accent", "levels.cards.accent"},
		{"#0a00f", CardRings, "accent", "levels.cards.accent"},
		{"#0a00fff", CardRings, "accent", "levels.cards.accent"},
		{"#+a00ff", CardRings, "accent", "levels.cards.accent"},
		{"", CardRings, "accent", "levels.cards.accent"},
		{"#0a00ff", "stripes", "background", "levels.cards.background"},
		{"#0a00ff", CardCustom, "background", "levels.cards.no_image"},
	} {
		rec, summary = h.serve(t, save(1, c.accent, c.bg))
		if f := refusedField(t, rec); f.Field != c.field || f.Code != c.code || summary != "" {
			t.Errorf("%q %q: %+v, audited %q", c.accent, c.bg, f, summary)
		}
	}
	rec, summary = h.serve(t, save(0, "#ffffff", CardPlain))
	if got := decodeAs[struct {
		Error struct {
			Code string
			Data Cards
		}
	}](t, rec, http.StatusConflict).Error; got.Code != webapi.CodeConflict || got.Data != want || summary != "" {
		t.Errorf("saved on an outdated look: %+v, audited %q", got, summary)
	}
	if get() != want {
		t.Error("a refused save changed the look")
	}
}

// TestCardImage: an uploaded image is kept as a JPEG of the cards' size, audited, and used once
// chosen; removing it puts the cards back on the default. A refused image, another part, a file too
// large and an upload during another change nothing.
func TestCardImage(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	post := func(file []byte, fields ...string) (int, string, string) {
		t.Helper()
		body, ct := form(t, file, fields...)
		rec, summary := h.upload(t, PathCardImage, body, ct, nil)
		return rec.Code, rec.Body.String(), summary
	}
	code, body, summary := post(plainPNG(300))
	if code != http.StatusOK || !strings.Contains(body, `"hasImage":true,"imageRev":1`) || summary != "level cards: background uploaded" {
		t.Fatalf("upload: %d %s, audited %q", code, body, summary)
	}
	kept, _ := h.cards.Image(t.Context())
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(kept)); err != nil || cfg.Width != 840 {
		t.Errorf("kept %d×%d, %v; want a JPEG 840 wide", cfg.Width, cfg.Height, err)
	}
	if err := h.cards.Save(t.Context(), 0, 1, card.BackgroundCustom); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name  string
		file  []byte
		field string
		code  int
		says  string
	}{
		{"not an image", []byte("GIF89a"), "", 422, "levels.cards.image_format"},
		{"truncated", plainPNG(300)[:200], "", 422, "levels.cards.image_format"},
		{"small", plainPNG(100), "", 422, "at least 200 px a side and at most 4 megapixels"},
		{"too large", make([]byte, MaxCardImage+1), "", 413, webapi.CodeTooLarge},
		{"far too large", make([]byte, MaxCardImage+2*formSlack), "", 413, webapi.CodeTooLarge},
		{"another part", nil, "image", 400, webapi.CodeBadRequest},
		{"two files", []byte("x"), "file", 400, webapi.CodeBadRequest},
		{"no file", nil, "", 400, webapi.CodeBadRequest},
	} {
		fields := []string{}
		if c.field != "" {
			fields = append(fields, c.field, "x")
		}
		if got, says, audited := post(c.file, fields...); got != c.code || !strings.Contains(says, c.says) || audited != "" {
			t.Errorf("%s: %d %s, audited %q; want %d %s", c.name, got, says, audited, c.code, c.says)
		}
	}
	h.m.uploading.Store(true)
	if code, body, _ := post([]byte("x")); code != http.StatusConflict || !strings.Contains(body, CodeUploadRunning) {
		t.Errorf("during another upload: %d %s", code, body)
	}
	h.m.uploading.Store(false)
	if l, _ := h.cards.Look(t.Context()); l.ImageRev != 1 || l.Background != card.BackgroundCustom {
		t.Errorf("a refused upload changed the look: %+v", l)
	}

	remove := sectionCall{method: http.MethodDelete, pattern: PathCardImage, viewer: staffViewer()}
	rec, summary := h.serve(t, remove)
	if got := decodeAs[Cards](t, rec, http.StatusOK); got.HasImage || got.Background != CardGlow || got.ImageRev != 2 ||
		summary != "level cards: background removed" {
		t.Errorf("removed: %+v, audited %q", got, summary)
	}
	if rec, _ := h.serve(t, remove); rec.Code != http.StatusNotFound {
		t.Errorf("removed twice: %d", rec.Code)
	}
}

// preview is a request for a preview.
func preview(kind, accent string, bg CardBackground) sectionCall {
	q := url.Values{"card": {kind}, "accent": {accent}, "background": {string(bg)}, "rev": {"3"}}
	return sectionCall{method: http.MethodGet, pattern: PathCardPreview, viewer: staffViewer(), query: q.Encode()}
}

// TestCardPreview: the previews are the real renderer's PNGs in the look asked for, whatever is
// stored, uncached; the rank card is the viewer's, the page has the viewer among made-up members;
// a wrong parameter is refused.
func TestCardPreview(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	h.people.set(people.Person{ID: staffUser, Name: "Juniper Vale", Avatar: "avatars/5/aa"})

	rec, _ := h.serve(t, preview(CardRank, "#ff0000", CardPlain))
	ranks, _, themes := h.draw.take()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("answer %d, %v", rec.Code, rec.Header())
	}
	if len(ranks) != 1 || ranks[0].Name != "Juniper Vale" || ranks[0].Avatar == nil || ranks[0].Role != "Role" || ranks[0].Progress <= 0 ||
		themes[0].Background != card.BackgroundPlain || themes[0].Accent != rgbOf(0xff0000) {
		t.Errorf("rank preview %+v", ranks)
	}
	h.serve(t, preview(CardBoard, "#ff0000", CardWaves))
	_, boards, _ := h.draw.take()
	if len(boards) != 1 || len(boards[0].Rows) != 10 || boards[0].Rows[0].Name != "Member 1" || !boards[0].Rows[3].Self ||
		boards[0].Rows[3].Name != "Juniper Vale" {
		t.Errorf("leaderboard preview %+v", boards)
	}
	for i := range boards[0].Rows {
		if p := boards[0].Rows[i].Progress; p <= 0 || p > 1 {
			t.Errorf("row %d: progress %v", i, p)
		}
	}
	if l, _ := h.cards.Look(t.Context()); l != cardlook.Default() {
		t.Errorf("a preview changed the look: %+v", l)
	}

	for _, c := range []struct {
		call sectionCall
		code int
	}{
		{preview("poster", "#ff0000", CardPlain), http.StatusBadRequest},
		{preview(CardRank, "red", CardPlain), http.StatusUnprocessableEntity},
		{preview(CardRank, "#ff0000", "x"), http.StatusUnprocessableEntity},
		{preview(CardRank, "#ff0000", CardCustom), http.StatusUnprocessableEntity},
		{sectionCall{method: http.MethodGet, pattern: PathCardPreview, viewer: staffViewer(), query: "size=9"}, http.StatusBadRequest},
	} {
		if got, _ := h.serve(t, c.call); got.Code != c.code {
			t.Errorf("%s: %d, want %d", c.call.query, got.Code, c.code)
		}
	}

	h.m.cards.draw = card.NewRenderer()
	rec, _ = h.serve(t, preview(CardRank, "#ff0000", CardGlow))
	if cfg, format, err := image.DecodeConfig(rec.Body); err != nil || format != "png" || cfg.Width != 840 {
		t.Errorf("drawn: %s %+v, %v", format, cfg, err)
	}
}

// TestCardPreviewWaits: a second preview waits for the first, and one the page gave up waiting for
// or whose card isn't drawn fails with the cause, for the dashboard's answer.
func TestCardPreviewWaits(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	if err := h.m.previews.Acquire(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	c := preview(CardRank, "#ff0000", CardPlain)
	fails := func(ctx context.Context) error {
		r := httptest.NewRequestWithContext(webapi.WithViewer(ctx, c.viewer), c.method, "/x?"+c.query, nil)
		return endpoint(t, h.m, c.method, c.pattern).Serve(httptest.NewRecorder(), r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := fails(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("given up: %v", err)
	}
	late, cancelLate := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancelLate()
	if err := fails(late); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("out of time: %v", err)
	}
	h.m.previews.Release(1)
	h.draw.fail(fmt.Errorf("load: %w", db.ErrReadTimeout))
	if err := fails(t.Context()); !errors.Is(err, db.ErrReadTimeout) {
		t.Errorf("a slow query: %v", err)
	}
	h.draw.fail(cardlook.ErrNoImage)
	if rec, _ := h.serve(t, c); refusedField(t, rec).Field != "background" {
		t.Errorf("the image removed meanwhile: %d %s", rec.Code, rec.Body)
	}
	broken := errors.New("out of ink")
	h.draw.fail(broken)
	if err := fails(t.Context()); !errors.Is(err, broken) {
		t.Errorf("not drawn: %v", err)
	}
}

// TestCardsPseudo: every text the page answers and draws comes from the catalog in en-XA; only the
// viewer's name does not.
func TestCardsPseudo(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	h.people.set(people.Person{ID: staffUser, Name: "1234"})
	p := i18ntest.Pseudo(t)
	h.m.locales = i18ntest.Fixed{Printer: p}
	var texts []string
	refused := func(c sectionCall) {
		c.printer = p
		rec, _ := h.serve(t, c)
		texts = append(texts, refusedField(t, rec).Message)
	}
	refused(preview(CardRank, "red", CardPlain))
	refused(preview(CardRank, "#ff0000", "x"))
	refused(preview(CardRank, "#ff0000", CardCustom))
	for _, file := range [][]byte{[]byte("GIF89a"), plainPNG(100)} {
		body, ct := form(t, file)
		rec, _ := h.upload(t, PathCardImage, body, ct, p)
		texts = append(texts, refusedField(t, rec).Message)
	}
	h.m.uploading.Store(true)
	body, ct := form(t, nil)
	rec, _ := h.upload(t, PathCardImage, body, ct, p)
	texts = append(texts, decodeAs[webapi.Envelope](t, rec, http.StatusConflict).Error.Message)
	h.serve(t, preview(CardRank, "#ff0000", CardPlain))
	h.serve(t, preview(CardBoard, "#ff0000", CardPlain))
	ranks, boards, _ := h.draw.take()
	texts = append(texts, ranks[0].Role, ranks[0].Level, boards[0].Title, boards[0].Rows[0].Name)
	for _, text := range texts {
		if !strings.ContainsRune(text, '⟦') {
			t.Errorf("%q not rendered by the pseudo-locale", text)
		}
		i18ntest.NoEnglish(t, text)
	}
}
