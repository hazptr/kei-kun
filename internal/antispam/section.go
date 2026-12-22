package antispam

import (
	"context"
	"net/http"
	"strconv"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Page is anti-spam's dashboard section (ADR 0021, amended 2026-12-22): what the settings page's
// preview of the honeypot notice needs. It reads the database and the catalog only, so it is there
// in every mode of the module, Off included: a notice is set up before anti-spam is switched on.
type Page struct {
	guildID snowflake.ID
	read    reader
	locales serverLocale
}

// reader runs fn's queries in a bounded read (db.Read on the pool).
type reader func(ctx context.Context, fn func(q db.DBTX) error) error

var _ webapi.Provider = (*Page)(nil)

// NewPage returns the section for guildID; locales renders the notice's texts in the server
// locale.
func NewPage(guildID snowflake.ID, read func(ctx context.Context, fn func(q db.DBTX) error) error, locales serverLocale) *Page {
	return &Page{guildID: guildID, read: read, locales: locales}
}

// Name implements webapi.Provider: the module's name.
func (*Page) Name() string { return "antispam" }

// Title implements webapi.Provider.
func (*Page) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: dashboard.use. The notice is public in its channel.
func (*Page) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider.
func (p *Page) API(r *webapi.Router) {
	all := r.Need(webapi.CapUse)
	webapi.Get(all, PathNotice, p.notice)
	webapi.Raw(all, http.MethodGet, PathNoticePicture, http.HandlerFunc(picture), webapi.RawOpts{Files: true})
}

// notice answers GET /notice.
func (p *Page) notice(r *http.Request) (Notice, error) {
	if err := webapi.Params(r); err != nil {
		return Notice{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	ctx := r.Context()
	var bans int64
	err := p.read(ctx, func(q db.DBTX) (err error) {
		bans, err = dbNotices{q: q}.bans(ctx, p.guildID)
		return err
	})
	if err != nil {
		return Notice{}, err
	}
	pr := p.locales.ForServer()
	return Notice{
		Heading: pr.Text(msgHoneypotHeading()),
		TextBan: pr.Text(msgHoneypotNotice(string(ActionBan))), TextSoftban: pr.Text(msgHoneypotNotice(string(ActionSoftban))),
		Counter: pr.Text(msgHoneypotCounter(CountMark)), Alt: pr.Text(msgHoneypotPicture()), Bans: bans,
	}, nil
}

// picture answers GET /notice/picture: the bot's own picture, the same bytes it uploads.
func picture(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("Content-Length", strconv.Itoa(len(honeypotPNG)))
	_, _ = w.Write(honeypotPNG) // the viewer left
}
