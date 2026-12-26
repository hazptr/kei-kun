package cdnfetch

import (
	"net/url"
	"strconv"
	"time"
)

// maxExpiry is how far ahead an ex parameter may be believed: Discord signs links for about a day,
// and a time past year 9999 wouldn't encode, failing the whole page.
const maxExpiry = 365 * 24 * time.Hour

// LinkExpiry is when a signed Discord CDN URL runs out: its ex parameter, Unix seconds in hex. nil
// without one, when it doesn't parse or when it is more than maxExpiry after now; a hint only,
// since Discord may remove a file sooner.
func LinkExpiry(raw string, now time.Time) *time.Time {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	ex := u.Query().Get("ex")
	if ex == "" || len(ex) > 16 {
		return nil
	}
	n, err := strconv.ParseInt(ex, 16, 64)
	if err != nil || n <= 0 {
		return nil
	}
	t := time.Unix(n, 0).UTC()
	if t.After(now.Add(maxExpiry)) {
		return nil
	}
	return &t
}

// BareLink is raw without its parameters when it is on Discord's CDN, else raw. In a message's gallery
// or embed Discord signs such a link itself, and anew before it runs out; a signed one would die.
func BareLink(raw string) string {
	u, err := checkURL(raw)
	if err != nil {
		return raw
	}
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	return u.String()
}
