package dashboard

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// privacyRoute is the bot's public privacy page (ADR 0036): HTML from the server, so it reads
// without JavaScript.
const privacyRoute = "/privacy"

// cachePrivacy lets browsers and proxies keep the page for minutes. no-transform: a proxy may not
// rewrite it, as some do to email addresses, which then need a script our CSP refuses.
const cachePrivacy = "public, max-age=300, no-transform"

// policyPage is the privacy page (privacy.Service): whether there is one now, and its HTML in the
// reader's language for the bot named bot ("": not known yet).
type policyPage interface {
	Published() bool
	Page(ctx context.Context, p *i18n.Printer, bot string) ([]byte, error)
}

// published reports whether the privacy page is there: never on the setup variant.
func (d *Dashboard) published() bool { return d.policy != nil && d.policy.Published() }

// privacy answers GET /privacy: 404 while it isn't published.
func (d *Dashboard) privacy(w http.ResponseWriter, r *http.Request) {
	if !d.published() {
		d.writeText(w, r, http.StatusNotFound, webapi.MsgNotFound())
		return
	}
	bot := ""
	if u, ok := d.self(); ok {
		bot = u.EffectiveName()
	}
	page, err := d.policy.Page(r.Context(), d.locales.ForRequest(r), bot)
	if err != nil {
		d.log.ErrorContext(r.Context(), "write privacy page", slog.Any("err", err))
		d.internalError(w, r, stateOf(r).id)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", cachePrivacy)
	h.Set("Vary", "Accept-Language")
	_, _ = w.Write(page) // the client left
}
