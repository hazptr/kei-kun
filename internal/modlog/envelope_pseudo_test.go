package modlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// parseError is the *webapi.Error parseMessages refuses query with, on a module with set.
func parseError(t *testing.T, set Settings, query string) *webapi.Error {
	t.Helper()
	m := pagesModule(t, nil, set, &fakeNamer{})
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/m/modlog/messages?"+query, nil)
	_, err := m.parseMessages(r)
	var ae *webapi.Error
	if !errors.As(err, &ae) {
		t.Fatalf("%s: err = %v, want an *webapi.Error", query, err)
	}
	return ae
}

// TestEnvelopesPseudo: each of the golden's refusals renders in en-XA, nothing in English.
func TestEnvelopesPseudo(t *testing.T) {
	t.Parallel()
	set := DefaultSettings()
	set.IgnoredChannels = []snowflake.ID{ignoredCh}
	authors := make([]string, MaxFilterIDs+1)
	for i := range authors {
		authors[i] = fmt.Sprintf("author=%d", 1000+i)
	}
	for _, query := range []string{
		"before=" + webapi.Cursor(msgCursor{ID: 0}),
		"from=2026-11-20T00:00:00Z&to=2026-11-19T00:00:00Z",
		"from=2026-10-01T00:00:00Z",
		strings.Join(authors, "&"),
		"author=me",
	} {
		rec := httptest.NewRecorder()
		webapi.WriteError(rec, i18ntest.Pseudo(t), parseError(t, set, query), "")
		var env webapi.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if !strings.ContainsRune(env.Error.Message, '⟦') {
			t.Errorf("%s: %q not rendered by the pseudo-locale", query, env.Error.Message)
		}
		i18ntest.NoEnglish(t, env.Error.Message)
	}
}

// TestRangeTooLongOneDay: a one-day retention reads in the singular.
func TestRangeTooLongOneDay(t *testing.T) {
	t.Parallel()
	set := DefaultSettings()
	set.LogTTL = 24 * time.Hour
	ae := parseError(t, set, "from=2026-11-01T00:00:00Z")
	if got, want := ae.Error(), "range_too_long: Date range too long: at most 1 day."; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}
