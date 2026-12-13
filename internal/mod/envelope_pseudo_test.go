package mod

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestEnvelopesPseudo: each of the golden's refusals renders in en-XA, nothing in English.
func TestEnvelopesPseudo(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	members := make([]string, MaxFilterIDs+1)
	for i := range members {
		members[i] = "member=" + strconv.Itoa(i+1)
	}
	for _, row := range []struct{ pattern, value, query string }{
		{PathCases, "", "q=ab"},
		{PathCase, "abc", ""},
		{PathCases, "", "before=" + webapi.Cursor(caseCursor{Number: 0})},
		{PathCases, "", strings.Join(members, "&")},
		{PathCases, "", "from=2026-02-01T00:00:00Z&to=2026-01-01T00:00:00Z"},
		{PathCases, "", "member=abc"},
		{PathCases, "", "active=yes"},
	} {
		rec := httptest.NewRecorder()
		webapi.WriteError(rec, i18ntest.Pseudo(t), endpointError(t, e.mod, row.pattern, row.value, row.query), "")
		var env webapi.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if !strings.ContainsRune(env.Error.Message, '⟦') {
			t.Errorf("%s?%s: %q not rendered by the pseudo-locale", row.pattern, row.query, env.Error.Message)
		}
		i18ntest.NoEnglish(t, env.Error.Message)
	}
}
