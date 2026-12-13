package webapi_test

import (
	"net/http/httptest"
	"testing"

	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// envelope is e as the dashboard writes it in English: the status and the body.
func envelope(t *testing.T, e *webapi.Error) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	webapi.WriteError(rec, i18ntest.Catalog(t).Printer(), e, "")
	return rec.Code, rec.Body.String()
}
