package levels

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels/internal/card"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Level cards page (ADR 0015's amendment of 2026-12-22): the accent colour and the
// background of the cards, the custom background's upload, and previews drawn by the code that
// draws the real ones. All under levels.cards.

// cardImageTimeout bounds one upload: reading 4 MiB and scaling it.
const cardImageTimeout = 30 * time.Second

// cardRoutes registers the page's routes on r (levels.cards).
func (m *Module) cardRoutes(r *webapi.Router) {
	webapi.Get(r, PathCards, m.getCards)
	webapi.Post(r, PathCards, m.saveCards)
	webapi.Raw(r, http.MethodPost, PathCardImage, http.HandlerFunc(m.postCardImage),
		webapi.RawOpts{BodyLimit: MaxCardImage + formSlack, Timeout: cardImageTimeout, Multipart: true})
	webapi.Delete(r, PathCardImage, m.removeCardImage)
	webapi.Raw(r, http.MethodGet, PathCardPreview, http.HandlerFunc(m.getCardPreview), webapi.RawOpts{})
}

// getCards answers GET /cards.
func (m *Module) getCards(r *http.Request) (Cards, error) {
	if err := webapi.Params(r); err != nil {
		return Cards{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return m.cardsView(r.Context())
}

func (m *Module) cardsView(ctx context.Context) (Cards, error) {
	look, err := m.cards.db.look(ctx)
	if err != nil {
		return Cards{}, err
	}
	return Cards{
		Accent: hexColor(look.accent), Background: CardBackground(look.background), Version: look.version,
		HasImage: look.hasImage, ImageRev: look.imageRev,
	}, nil
}

func hexColor(v int) string { return fmt.Sprintf("#%06x", v) }

// fieldRefused is 422 validation for one field.
func (m *Module) fieldRefused(r *http.Request, field string, msg core.Msg) error {
	return &webapi.Error{
		Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: msg,
		Fields: []webapi.FieldError{{Field: field, Code: string(msg.ID), Message: m.locales.ForRequest(r).Text(msg)}},
	}
}

// parseLook reads an accent and a background as SaveCards has them, or the refusal of a field.
func (m *Module) parseLook(r *http.Request, accent string, bg CardBackground) (int, card.Background, error) {
	digits, ok := strings.CutPrefix(accent, "#")
	v, err := strconv.ParseUint(digits, 16, 24)
	if !ok || err != nil || len(digits) != 6 {
		return 0, "", m.fieldRefused(r, "accent", msgCardsAccent())
	}
	if !slices.Contains([]CardBackground{CardPlain, CardGlow, CardAurora, CardWaves, CardRings, CardCustom}, bg) {
		return 0, "", m.fieldRefused(r, "background", msgCardsBackground())
	}
	return int(v), card.Background(bg), nil
}

// saveCards answers POST /cards: the look as saved, used from the next card on. One saved since
// the version it was edited on is 409 conflict with the look as it is now, nothing written.
func (m *Module) saveCards(r *http.Request, req SaveCards) (Cards, error) {
	accent, bg, err := m.parseLook(r, req.Accent, req.Background)
	if err != nil {
		return Cards{}, err
	}
	switch err = m.cards.db.saveLook(r.Context(), req.BaseVersion, accent, bg); {
	case errors.Is(err, errStaleLook):
		now, viewErr := m.cardsView(r.Context())
		if viewErr != nil {
			return Cards{}, viewErr
		}
		return Cards{}, &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Msg: msgCardsStale(), Data: now}
	case errors.Is(err, errNoCardImage):
		return Cards{}, m.fieldRefused(r, "background", msgCardsNoImage())
	case err != nil:
		return Cards{}, err
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditCards(hexColor(accent), string(bg))))
	return m.cardsView(r.Context())
}

// postCardImage answers POST /cards/image: the image decoded within card's limits, scaled and
// written anew (card.NormalizeBackground), then kept. One is read at a time (uploading, 409
// upload_running), so only one decoded image is ever held.
func (m *Module) postCardImage(w http.ResponseWriter, r *http.Request) {
	view, err := m.saveCardImage(r)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	if err := webapi.WriteJSON(w, http.StatusOK, view); err != nil {
		m.log.DebugContext(r.Context(), "write cards", slog.Any("err", err))
	}
}

func (m *Module) saveCardImage(r *http.Request) (Cards, error) {
	if !m.uploading.CompareAndSwap(false, true) {
		return Cards{}, &webapi.Error{Status: http.StatusConflict, Code: CodeUploadRunning, Msg: msgCardsUploadRunning()}
	}
	defer m.uploading.Store(false)
	b, err := readFilePart(r, MaxCardImage)
	if err != nil {
		return Cards{}, err
	}
	switch b, err = card.NormalizeBackground(r.Context(), b); {
	case errors.Is(err, card.ErrImageFormat):
		return Cards{}, m.fieldRefused(r, "file", msgCardsImageFormat())
	case errors.Is(err, card.ErrImageSize):
		return Cards{}, m.fieldRefused(r, "file", msgCardsImageSize(card.MinBackgroundSide, card.MaxBackgroundPixels>>20))
	case err != nil:
		return Cards{}, fmt.Errorf("card image: %w", err)
	}
	if err := m.cards.db.saveImage(r.Context(), b); err != nil {
		return Cards{}, err
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditCardsImage()))
	return m.cardsView(r.Context())
}

// readFilePart reads a form of one "file" part of at most limit bytes; anything else is refused.
func readFilePart(r *http.Request, limit int64) ([]byte, error) {
	var bad error = &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, bad
	}
	part, err := mr.NextPart()
	if err != nil {
		return nil, uploadError(err, bad)
	}
	if part.FormName() != "file" {
		return nil, bad
	}
	b, err := io.ReadAll(io.LimitReader(part, limit+1))
	if err != nil {
		return nil, uploadError(err, bad)
	}
	if int64(len(b)) > limit {
		return nil, &webapi.Error{Status: http.StatusRequestEntityTooLarge, Code: webapi.CodeTooLarge}
	}
	if _, err := mr.NextPart(); !errors.Is(err, io.EOF) {
		return nil, uploadError(err, bad)
	}
	return b, nil
}

// removeCardImage answers DELETE /cards/image; 404 without one.
func (m *Module) removeCardImage(r *http.Request) (Cards, error) {
	removed, err := m.cards.db.removeImage(r.Context())
	if err != nil {
		return Cards{}, err
	}
	if !removed {
		return Cards{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditCardsImageRemoved()))
	return m.cardsView(r.Context())
}

// getCardPreview answers GET /cards/preview: the card asked for as the bot draws it in the look
// asked for, with made-up numbers: the viewer's rank card, or a page of made-up members with the
// viewer among them. One preview is drawn at a time, leaving a drawer to the commands.
func (m *Module) getCardPreview(w http.ResponseWriter, r *http.Request) {
	b, err := m.cardPreview(r)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(b); err != nil { //nolint:gosec // G705: a PNG the bot encoded, served as image/png with nosniff
		m.log.DebugContext(r.Context(), "write card preview", slog.Any("err", err))
	}
}

func (m *Module) cardPreview(r *http.Request) ([]byte, error) {
	if err := webapi.Params(r, "card", "accent", "background", "rev"); err != nil {
		return nil, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q := r.URL.Query()
	accent, bg, err := m.parseLook(r, q.Get("accent"), CardBackground(q.Get("background")))
	if err != nil {
		return nil, err
	}
	kind := q.Get("card")
	if kind != CardRank && kind != CardBoard {
		return nil, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadParam("card")}
	}
	ctx := r.Context()
	look, err := m.cards.db.look(ctx)
	if err != nil {
		return nil, err
	}
	if bg == card.BackgroundCustom && !look.hasImage {
		return nil, m.fieldRefused(r, "background", msgCardsNoImage())
	}
	look.accent, look.background = accent, bg
	if err = m.previews.Acquire(ctx, 1); err != nil {
		return nil, fmt.Errorf("wait to preview: %w", err)
	}
	defer m.previews.Release(1)
	p := m.locales.ForRequest(r)
	who := m.findMember(ctx, webapi.ViewerOf(r).UserID)
	var b []byte
	if kind == CardRank {
		b, err = m.cards.rankImage(ctx, p, &look, sampleRank(p, &who, accent))
	} else {
		b, err = m.cards.boardImage(ctx, p, &look, sampleBoard(p, &who))
	}
	if errors.Is(err, errNoCardImage) { // removed meanwhile
		return nil, m.fieldRefused(r, "background", msgCardsNoImage())
	}
	return b, err
}

// sampleRank is the viewer's made-up rank card.
func sampleRank(p *i18n.Printer, who *rankMember, accent int) *RankView {
	const level = 27
	return &RankView{
		Member: who.person.ID, Name: who.person.Name, Username: who.username, Avatar: who.person.Avatar, Level: level,
		XP: Cum(level) + Need(level)*3/5, Into: Need(level) * 3 / 5, Need: Need(level), Rank: 4, Messages: 2_314,
		Role: p.Text(msgCardsSampleRole()), RoleColor: accent,
	}
}

// sampleBoard is a first page of made-up members, the viewer fourth.
func sampleBoard(p *i18n.Printer, who *rankMember) *LeaderboardView {
	v := &LeaderboardView{Invoker: who.person.ID, Rows: make([]LeaderboardRow, lbPageSize)}
	for i := range v.Rows {
		level := 40 - 3*i
		v.Rows[i] = LeaderboardRow{
			Rank: i + 1, Member: snowflake.ID(i + 1), Name: p.Text(msgCardsSampleName(i + 1)),
			Level: level, XP: Cum(level) + Need(level)*int64(9-(i*4)%9)/10,
		}
	}
	me := &v.Rows[3]
	me.Member, me.Name, me.Username, me.Avatar = who.person.ID, who.person.Name, who.username, who.person.Avatar
	return v
}
