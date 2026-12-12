package dashboard

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/webapi"
)

const (
	// faviconRoute redirects to the bot's avatar, so the tab icon is the bot's before the SPA runs.
	faviconRoute = "/favicon.png"
	// cacheFavicon keeps an avatar change visible within minutes; cacheFaviconUnknown keeps the
	// placeholder from outliving the bot's user becoming known.
	cacheFavicon        = "public, max-age=300"
	cacheFaviconUnknown = "no-cache"
	faviconSize         = 64
	discordCDN          = "https://cdn.discordapp.com"
)

// selfCache is the bot's own user as the gateway caches it (the client's Caches): set by READY,
// kept current by USER_UPDATE.
type selfCache interface {
	SelfUser() (discord.OAuth2User, bool)
}

// selfREST fetches the bot's own user (the client's Rest), for the time before READY.
type selfREST interface {
	GetCurrentUser(bearerToken string, opts ...rest.RequestOpt) (*discord.OAuth2User, error)
}

// self is the bot's own user: the cached one, else the one fetchSelf got before READY.
func (d *Dashboard) self() (discord.User, bool) {
	if u, ok := d.selfCache.SelfUser(); ok {
		return u.User, true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fetchedSelf == nil {
		return discord.User{}, false
	}
	return *d.fetchedSelf, true
}

// fetchSelf is the job self: GET /users/@me once, unless READY came first. A failure, a timeout
// included, is logged, not retried: READY fills the cache moments later, and until then the
// dashboard shows no name. A stop (parent ended) is silent.
func (d *Dashboard) fetchSelf(parent context.Context) error {
	if _, ok := d.selfCache.SelfUser(); ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, d.selfTimeout)
	defer cancel()
	u, err := d.selfREST.GetCurrentUser("", rest.WithCtx(ctx))
	switch {
	case parent.Err() != nil:
	case err != nil:
		d.log.WarnContext(parent, "fetch bot user", slog.Any("err", err))
	case u == nil:
		d.log.WarnContext(parent, "fetch bot user", slog.String("err", "no user"))
	default:
		d.mu.Lock()
		d.fetchedSelf = &u.User
		d.mu.Unlock()
	}
	return nil
}

// brand answers GET /api/brand: the bot's user, read on every call, so a new avatar or name
// shows without a restart. Over the per-address limit: 429 rate_limited with Retry-After.
func (d *Dashboard) brand(w http.ResponseWriter, r *http.Request) error {
	if ok, wait := d.takeBrand(d.clientOf(r).key); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		return &webapi.Error{Status: http.StatusTooManyRequests, Code: webapi.CodeRateLimited, Msg: msgRateLimited}
	}
	u, ok := d.self()
	if !ok {
		return writeJSON(w, Brand{})
	}
	out := Brand{Known: true, ID: u.ID, Name: u.EffectiveName(), Discriminator: u.Discriminator}
	if u.Avatar != nil {
		out.Avatar = *u.Avatar
	}
	return writeJSON(w, out)
}

// favicon answers GET /favicon.png with 302 to the bot's avatar on Discord's CDN, its default
// avatar without one, and the first default avatar while the bot's user isn't known.
func (d *Dashboard) favicon(w http.ResponseWriter, r *http.Request) {
	u, ok := d.self()
	cache := cacheFavicon
	if !ok {
		cache = cacheFaviconUnknown
	}
	w.Header().Set("Cache-Control", cache)
	http.Redirect(w, r, avatarURL(u, ok), http.StatusFound)
}

// avatarURL is u's avatar on Discord's CDN at faviconSize, or its default avatar.
func avatarURL(u discord.User, known bool) string {
	switch {
	case !known:
		return discordCDN + "/embed/avatars/0.png"
	case u.Avatar != nil && *u.Avatar != "":
		return fmt.Sprintf("%s/avatars/%d/%s.png?size=%d", discordCDN, u.ID, url.PathEscape(*u.Avatar), faviconSize)
	default:
		return fmt.Sprintf("%s/embed/avatars/%d.png", discordCDN, defaultAvatar(u))
	}
}

// defaultAvatar is the index of u's default avatar: the discriminator mod 5 on the legacy
// username system (bots keep one), the ID's timestamp bits mod 6 on the new one.
// Discord's rule (Image Formatting, Default User Avatar): a discriminator of "0" means the new
// system; anything that doesn't parse is treated the same.
func defaultAvatar(u discord.User) int {
	if n, err := strconv.Atoi(u.Discriminator); err == nil && n > 0 {
		return n % 5
	}
	return int((u.ID >> 22) % 6)
}
