package discordtest

import (
	"encoding/json"
	"fmt"
)

// ErrDuplicateID is the 400 Discord answers for two components of a message or modal with one custom ID, as
// production got it on 2026-12-25.
var ErrDuplicateID = FormError(`{"components":{"_errors":[{"code":"COMPONENT_CUSTOM_ID_DUPLICATED","message":"Component custom id cannot be duplicated"}]}}`)

// checkIDs is ErrDuplicateID when two of the components in body, a message or modal, have one custom ID.
func checkIDs(body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode components: %w", err)
	}
	var tree struct {
		Components []any `json:"components"`
	}
	if err := json.Unmarshal(raw, &tree); err != nil {
		return fmt.Errorf("decode components: %w", err)
	}
	seen := map[string]bool{}
	for _, id := range customIDs(nil, tree.Components) {
		if seen[id] {
			return ErrDuplicateID
		}
		seen[id] = true
	}
	return nil
}

// customIDs appends the custom IDs in v, decoded JSON, to ids.
func customIDs(ids []string, v any) []string {
	switch v := v.(type) {
	case []any:
		for _, c := range v {
			ids = customIDs(ids, c)
		}
	case map[string]any:
		if id, ok := v["custom_id"].(string); ok && id != "" {
			ids = append(ids, id)
		}
		for _, c := range v {
			ids = customIDs(ids, c)
		}
	}
	return ids
}
