package emoji

import (
	"encoding/hex"
	"net/http"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Emoji section's Vote tab (ADR 0022 §13): the members' suggestions, under emoji.add.

// getSuggestions answers GET /suggestions.
func (m *Module) getSuggestions(r *http.Request) (Suggestions, error) {
	list, err := m.suggestions.list(r.Context())
	if err != nil {
		return Suggestions{}, err
	}
	out := Suggestions{Items: make([]Suggestion, len(list)), Open: m.set.Current().VoteChannel != 0}
	ids := make([]snowflake.ID, len(list))
	for i := range list {
		s := &list[i]
		ids[i] = s.user
		out.Items[i] = Suggestion{ID: s.id, Name: s.name, Animated: s.animated, Hash: hex.EncodeToString(s.hash), UserID: s.user, At: s.at}
	}
	out.People = m.people.Resolve(r.Context(), ids, nil)
	return out, nil
}

// getSuggestionImage answers GET /suggestions/{id}/image/{hash}.
func (m *Module) getSuggestionImage(w http.ResponseWriter, r *http.Request) error {
	id, err := webapi.PathNumber(r, "id")
	if err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	hash, err := hex.DecodeString(r.PathValue("hash"))
	if err != nil {
		return webapi.NotFound()
	}
	b, ok, err := m.suggestions.image(r.Context(), id, hash)
	if err != nil {
		return err
	}
	sn, known := Sniff(b)
	if !ok || !known {
		return webapi.NotFound()
	}
	return writeImage(w, b, sn.Format)
}

// declineSuggestion answers DELETE /suggestions/{id}; 404 once it is decided on, deleted, or replaced by
// its member, whose new one has another ID.
func (m *Module) declineSuggestion(r *http.Request) (Declined, error) {
	id, err := webapi.PathNumber(r, "id")
	if err != nil {
		return Declined{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	name, ok, err := m.suggestions.decline(r.Context(), id)
	if err != nil {
		return Declined{}, err
	}
	if !ok {
		return Declined{}, webapi.NotFound()
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditDecline(name)))
	return Declined{ID: id}, nil
}
