package settingsapi_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestEnvelopesPseudo: each of the golden's refusals renders in en-XA, nothing in English.
func TestEnvelopesPseudo(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	conflict := func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{Exists: true, Version: 6, Values: raw("count", "9")}, settings.ErrConflict
	}
	invalid := func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{}, settings.ValidationError{Fields: []core.FieldError{core.ErrAboveZero("count")}}
	}
	for _, row := range []struct {
		group, body string
		set         func(settings.Patch) (settings.Doc, error)
	}{
		{"nope", `{"baseVersion":1}`, nil},
		{"sample", `{"baseVersion":4,"values":{"count":7}}`, conflict},
		{"sample", `{"baseVersion":4,"values":{"count":0}}`, invalid},
		{"sample", `{"baseVersion":4,"values":{"gone":1}}`, nil},
		{"sample", `{"baseVersion":4,"values":{"count":1},"reset":["count"]}`, nil},
		{"shared", `{"baseVersion":1,"values":{"staff_roles":["5"]}}`, nil},
	} {
		s, sh := sampleGroup(t), sharedGroup(t)
		s.set = row.set
		p := i18ntest.Pseudo(t)
		ae := patchError(t, newAPI(t, p, s, sh), staff, row.group, row.body)
		rec := httptest.NewRecorder()
		webapi.WriteError(rec, p, ae, "")
		var env webapi.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if !strings.ContainsRune(env.Error.Message, '⟦') {
			t.Errorf("%s %s: %q not rendered by the pseudo-locale", row.group, row.body, env.Error.Message)
		}
		i18ntest.NoEnglish(t, env.Error.Message)
	}
}
