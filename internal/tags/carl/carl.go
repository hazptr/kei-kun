// Package carl reads a tag export of Carl-bot's dashboard into plain tags, for the tags import
// (docs/tags.md#import).
//
// UNVERIFIED: no real export has been seen. The shape read here is a guess at what Carl-bot's
// dashboard gives (a JSON array of tag objects, or an object holding one under "tags"), so each
// field is read under the names it most likely has, and anything else is ignored. When a real
// export exists, check it against this package and its tests, then drop this paragraph.
package carl

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// Tag is one tag of the export: its name, body, other names, owner, uses and creation time,
// each zero when the export lacks it.
type Tag struct {
	Name      string
	Content   string
	Aliases   []string
	OwnerID   snowflake.ID
	Uses      int64
	CreatedAt *time.Time
}

// entry is one object of the export, every field under each name it may have.
type entry struct {
	Name      string          `json:"name"`
	Content   *string         `json:"content"`
	Text      *string         `json:"text"`
	Body      *string         `json:"body"`
	Uses      json.RawMessage `json:"uses"`
	UseCount  json.RawMessage `json:"use_count"`
	Owner     json.RawMessage `json:"owner"`
	OwnerID   json.RawMessage `json:"owner_id"`
	AuthorID  json.RawMessage `json:"author_id"`
	UserID    json.RawMessage `json:"user_id"`
	Created   json.RawMessage `json:"created_at"`
	CreatedTS json.RawMessage `json:"created"`
	Aliases   []string        `json:"aliases"`
	// An alias entry names the tag it stands for; its own body, if any, is ignored.
	AliasOf   *string `json:"alias_of"`
	AliasedTo *string `json:"aliased_to"`
	Original  *string `json:"original"`
}

// Parse reads data. Alias entries become their tag's aliases; one naming a tag the export
// doesn't hold is a warning, as is an entry without a name. An export that isn't one of the two
// shapes is an error.
func Parse(data []byte) ([]Tag, []string, error) {
	var list []entry
	if err := json.Unmarshal(data, &list); err != nil {
		var wrapped struct {
			Tags []entry `json:"tags"`
		}
		if err2 := json.Unmarshal(data, &wrapped); err2 != nil || wrapped.Tags == nil {
			return nil, nil, fmt.Errorf("carl export: neither a list of tags nor an object with tags: %w", err)
		}
		list = wrapped.Tags
	}
	var (
		tags     []Tag
		warnings []string
		aliases  []entry
	)
	byName := map[string]int{}
	for i := range list {
		e := &list[i]
		if strings.TrimSpace(e.Name) == "" {
			warnings = append(warnings, fmt.Sprintf("entry %d: no name, skipped", i+1))
			continue
		}
		if target := first(e.AliasOf, e.AliasedTo, e.Original); target != "" {
			aliases = append(aliases, *e)
			continue
		}
		t, w := e.tag(i + 1)
		warnings = append(warnings, w...)
		byName[strings.ToLower(t.Name)] = len(tags)
		tags = append(tags, t)
	}
	for i := range aliases {
		e := &aliases[i]
		target := first(e.AliasOf, e.AliasedTo, e.Original)
		n, ok := byName[strings.ToLower(target)]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("alias %q: tag %q not in the export, skipped", e.Name, target))
			continue
		}
		tags[n].Aliases = append(tags[n].Aliases, e.Name)
	}
	return tags, warnings, nil
}

// tag is e as a Tag; fields that don't read are warnings and left zero.
func (e *entry) tag(n int) (Tag, []string) {
	t := Tag{Name: e.Name, Content: first(e.Content, e.Text, e.Body), Aliases: e.Aliases}
	var warnings []string
	warn := func(field string, err error) {
		warnings = append(warnings, fmt.Sprintf("entry %d (%s): %s: %v", n, e.Name, field, err))
	}
	if raw := firstRaw(e.Uses, e.UseCount); raw != nil {
		v, err := number(raw)
		if err != nil {
			warn("uses", err)
		}
		t.Uses = v
	}
	if raw := firstRaw(e.OwnerID, e.Owner, e.AuthorID, e.UserID); raw != nil {
		id, err := userID(raw)
		if err != nil {
			warn("owner", err)
		}
		t.OwnerID = id
	}
	if raw := firstRaw(e.Created, e.CreatedTS); raw != nil {
		at, err := timestamp(raw)
		if err != nil {
			warn("created", err)
		} else {
			t.CreatedAt = &at
		}
	}
	return t, warnings
}

func first(vs ...*string) string {
	for _, v := range vs {
		if v != nil && *v != "" {
			return *v
		}
	}
	return ""
}

func firstRaw(vs ...json.RawMessage) json.RawMessage {
	for _, v := range vs {
		if len(v) > 0 && string(v) != "null" {
			return v
		}
	}
	return nil
}

// number reads a whole number, given as a number or a string of one.
func number(raw json.RawMessage) (int64, error) {
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, errors.New("not a number")
		}
		n = json.Number(s)
	}
	v, err := strconv.ParseInt(n.String(), 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("not a count: %s", n)
	}
	return v, nil
}

// userID reads a user ID, given as a string or a number, or an object with an "id".
func userID(raw json.RawMessage) (snowflake.ID, error) {
	var obj struct {
		ID json.RawMessage `json:"id"`
	}
	if raw[0] == '{' {
		if err := json.Unmarshal(raw, &obj); err != nil || obj.ID == nil {
			return 0, errors.New("an object without an id")
		}
		raw = obj.ID
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		s = string(raw) // a number, written as it is
	}
	id, err := snowflake.Parse(s)
	if err != nil || id == 0 {
		return 0, errors.New("not a user ID")
	}
	return id, nil
}

// timestamp reads an RFC 3339 time, or Unix seconds (milliseconds past 1e11).
func timestamp(raw json.RawMessage) (time.Time, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return time.Time{}, errors.New("not an RFC 3339 time")
		}
		return t, nil
	}
	v, err := number(raw)
	if err != nil {
		return time.Time{}, errors.New("not a time")
	}
	if v > 1e11 {
		return time.UnixMilli(v).UTC(), nil
	}
	return time.Unix(v, 0).UTC(), nil
}
