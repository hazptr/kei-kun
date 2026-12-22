package failtext

import (
	"testing"

	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

func TestMsg(t *testing.T) {
	t.Parallel()
	for reason, want := range map[string]string{
		"HTTP 404":                           "Not found (HTTP 404)",
		"HTTP 403":                           "Access refused (HTTP 403)",
		"HTTP 429":                           "Asked to wait (HTTP 429)",
		"HTTP 503":                           "Server error (HTTP 503)",
		"HTTP 418":                           "HTTP 418",
		"connection failed":                  "Can't be reached",
		"dns lookup failed":                  "Can't be reached",
		"address not allowed":                "Private address refused",
		"tls handshake failed":               "Certificate not valid",
		"fetch timed out":                    "No answer in time",
		"redirect refused":                   "Moved. Enter the new address",
		"Not storable: SQLSTATE 22021":       "Answer can't be read",
		"body over 16 MiB":                   "Answer too large",
		"Invalid index: unsupported format":  "Not a valid extension index",
		"token rejected":                     "Token rejected",
		"missing access":                     "Missing permissions",
		"unknown channel":                    "Channel deleted",
		"not a text or announcement channel": "Not a text or announcement channel",
		"Discord error 50006":                "Refused by Discord (error 50006)",
		"Something else":                     "Something else",
	} {
		m := Msg(reason)
		if got := m.English(); got != want {
			t.Errorf("%q reads %q, want %q", reason, got, want)
		}
		if m.ID != "" {
			i18ntest.NoEnglish(t, i18ntest.Pseudo(t).Text(m))
		}
	}
}
