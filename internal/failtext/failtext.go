// Package failtext is the text people read for a stored failure reason: the features that poll or
// post keep a terse reason in the database ("HTTP 503", "connection failed") and their health
// shows it as a message.
package failtext

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
)

// Msg is reason as a message. Details after a colon are left out of a reason this package knows; one
// it doesn't know is shown as it is.
func Msg(reason string) core.Msg {
	if n, ok := numbered(reason, "HTTP "); ok {
		return status(n)
	}
	if n, ok := numbered(reason, "Discord error "); ok {
		return msgDiscord(strconv.Itoa(n))
	}
	kind, _, _ := strings.Cut(reason, ":")
	switch kind {
	case "connection failed", "dns lookup failed":
		return msgUnreachable()
	case "address not allowed":
		return msgAddress()
	case "tls handshake failed":
		return msgCertificate()
	case "timeout", "request timed out", "fetch timed out", "timed out waiting for the request in flight":
		return msgTimeout()
	case "redirect refused":
		return msgRedirect()
	case "body cut short", "bad content encoding", "bad response body", "next link refused", "Not storable":
		return msgUnreadable()
	case "body over 16 MiB":
		return msgTooLarge()
	case "Invalid index":
		return msgInvalidIndex()
	case "token rejected":
		return msgToken()
	case "not a text or announcement channel":
		return msgNotText()
	case "unknown channel":
		return msgNoChannel()
	case "missing access", "missing permissions":
		return core.MsgHealthMissingPermissions()
	}
	return core.Literal(reason)
}

// numbered is the number after prefix, when reason is only that.
func numbered(reason, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(reason, prefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil
}

func status(code int) core.Msg {
	c := strconv.Itoa(code)
	switch {
	case code == http.StatusNotFound || code == http.StatusGone:
		return msgNotFound(c)
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return msgForbidden(c)
	case code == http.StatusTooManyRequests:
		return msgLimited(c)
	case code >= http.StatusInternalServerError:
		return msgServer(c)
	default:
		return msgHTTP(c)
	}
}
