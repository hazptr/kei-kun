package antispam

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Page is anti-spam's dashboard section: the honeypot's hits (ADR 0013 §12, hits.go) and what the
// settings page's preview of the honeypot notice needs (ADR 0021 §8). It reads the
// database and the catalog only, so it is there in every mode of the module, Off included: a notice is
// set up before anti-spam is switched on, and the hits stay after it is switched off.
type Page struct{ d PageDeps }

// PageDeps is what the section reads through.
type PageDeps struct {
	GuildID snowflake.ID
	// Read runs fn's queries in a bounded read (db.Read on the pool).
	Read func(ctx context.Context, fn func(q db.DBTX) error) error
	// Locales renders the notice's texts in the server locale.
	Locales serverLocale
	Cases   caseReader
	People  peopleResolver
	Now     func() time.Time
}

// caseReader finds the cases hits opened (cases.Service).
type caseReader interface {
	Get(ctx context.Context, q db.DBTX, guildID snowflake.ID, number int) (cases.Case, bool, error)
	ByIDs(ctx context.Context, q db.DBTX, ids []int64) (map[int64]cases.Case, error)
}

// peopleResolver names the members of a page (people.Resolver). It may wait on Discord for up to its
// budget: the section calls it from requests only.
type peopleResolver interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

var _ webapi.Provider = (*Page)(nil)

// NewPage returns the section.
func NewPage(d PageDeps) *Page { return &Page{d: d} }

// Name implements webapi.Provider: the module's name.
func (*Page) Name() string { return "antispam" }

// Title implements webapi.Provider.
func (*Page) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: dashboard.use. The notice is public in its channel; the hits need
// antispam.hits besides.
func (*Page) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider.
func (p *Page) API(r *webapi.Router) {
	all := r.Need(webapi.CapUse)
	webapi.Get(all, PathNotice, p.notice)
	webapi.Raw(all, http.MethodGet, PathNoticePicture, picture, webapi.RawOpts{Files: true})
	webapi.Get(r.Need(CapHits), PathHits, p.hits)
}

// notice answers GET /notice.
func (p *Page) notice(r *http.Request) (Notice, error) {
	if err := webapi.Params(r); err != nil {
		return Notice{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	ctx := r.Context()
	var bans int64
	err := p.d.Read(ctx, func(q db.DBTX) (err error) {
		bans, err = dbNotices{q: q}.bans(ctx, p.d.GuildID)
		return err
	})
	if err != nil {
		return Notice{}, err
	}
	pr := p.d.Locales.ForServer()
	return Notice{
		Heading: pr.Text(msgHoneypotHeading()),
		TextBan: pr.Text(msgHoneypotNotice(string(ActionBan))), TextSoftban: pr.Text(msgHoneypotNotice(string(ActionSoftban))),
		Counter: pr.Text(msgHoneypotCounter(CountMark)), Alt: pr.Text(msgHoneypotPicture()), Bans: bans,
	}, nil
}

// picture answers GET /notice/picture: the bot's own picture, the same bytes it uploads.
func picture(w http.ResponseWriter, _ *http.Request) error {
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("Content-Length", strconv.Itoa(len(honeypotPNG)))
	if _, err := w.Write(honeypotPNG); err != nil {
		return fmt.Errorf("write honeypot picture: %w", err)
	}
	return nil
}
