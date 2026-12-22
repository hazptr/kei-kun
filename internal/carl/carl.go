// Package carl reads what Carl-bot's dashboard gives, for the imports from it (tags, auto
// responses): a snapshot of its endpoints or one endpoint's body, read so that snowflakes stay
// exact; the server's roles and channels as the body names them, resolving a role by mention, ID
// or name; and TagScript's blocks (tagscript.go), which the imports translate into their own
// features. Nothing here runs TagScript.
package carl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/disgoorg/snowflake/v2"
)

// Body is one endpoint's body: its JSON and whether its numbers are exact. The server's text
// (a snapshot's body_raw, or a body saved as the server sent it) is exact; a snapshot's parsed
// body went through a browser's JSON.parse, which rounds numbers above 2^53 (Carl sends some
// snowflakes as numbers).
type Body struct {
	Raw   json.RawMessage
	Exact bool
	// Bare is set when the file was the body itself, not a snapshot: whether it is Carl's at all
	// is for the reader to check (another bot's export can look alike).
	Bare bool
}

// snapshot is a dashboard snapshot, {guild, taken_at, endpoints: {name: {status, body,
// body_raw?}}}: each endpoint's status and parsed body, and the server's text when kept.
type snapshot struct {
	Endpoints map[string]struct {
		Status  int             `json:"status"`
		Body    json.RawMessage `json:"body"`
		BodyRaw *string         `json:"body_raw"`
	} `json:"endpoints"`
}

// Endpoint finds endpoint's body in data: a snapshot's (its body_raw when kept, else its parsed
// body), or data itself when it is that body, which a top-level member bareKey marks (the tags
// body's "tags").
func Endpoint(data []byte, endpoint, bareKey string) (Body, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return Body{}, fmt.Errorf("carl %s: neither a snapshot nor a %s body: %w", endpoint, endpoint, err)
	}
	if _, ok := top["endpoints"]; !ok {
		if _, ok := top[bareKey]; !ok {
			return Body{}, fmt.Errorf("carl %s: neither a snapshot (endpoints) nor a %s body (%s)", endpoint, endpoint, bareKey)
		}
		return Body{Raw: data, Exact: true, Bare: true}, nil
	}
	var s snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return Body{}, fmt.Errorf("carl snapshot: %w", err)
	}
	ep, ok := s.Endpoints[endpoint]
	switch {
	case !ok:
		return Body{}, fmt.Errorf("carl snapshot: no %s endpoint", endpoint)
	case ep.Status != 200:
		return Body{}, fmt.Errorf("carl snapshot: %s endpoint answered %d", endpoint, ep.Status)
	case ep.BodyRaw != nil:
		return Body{Raw: json.RawMessage(*ep.BodyRaw), Exact: true}, nil
	}
	return Body{Raw: ep.Body}, nil
}

// Decode decodes b into v with numbers kept as written (json.Number, or json.RawMessage), so a
// snowflake in the server's text stays exact.
func (b Body) Decode(v any) error {
	dec := json.NewDecoder(bytes.NewReader(b.Raw))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("carl body: %w", err)
	}
	return nil
}

// Named is a role or channel as a body lists it (guild_roles, channels): its ID and name, and a
// channel's type and category.
type Named struct {
	ID       json.RawMessage `json:"id"`
	Name     string          `json:"name"`
	Type     json.RawMessage `json:"type"`
	ParentID json.RawMessage `json:"parent_id"`
}

// category reports whether n is a channel category: Discord's channel type 4.
func (n *Named) category() bool { return strings.Trim(string(n.Type), `"`) == "4" }

// MaxExact is the largest integer a float64 holds exactly: a number above it that went through
// one (a browser's JSON.parse) is rounded.
const MaxExact = 1 << 53

// Server is a body's server: its roles and channels, and whether the body's numbers are exact.
type Server struct {
	exact     bool
	roles     map[snowflake.ID]string // ID: name
	channels  map[snowflake.ID]string
	roleNames []named // in the body's order, for Roles
	// Each ID by the float64 it rounds to; 0 where several do.
	roundedRoles, roundedChannels map[float64]snowflake.ID
	// What Matches finds by looseName; categories aren't in it.
	rolesByName, channelsByName map[string][]snowflake.ID
	categories                  map[snowflake.ID][]snowflake.ID // a category's channels
}

type named struct {
	id   snowflake.ID
	name string
}

// NewServer is the server of a body listing roles and channels; exact as the Body's.
func NewServer(roles, channels []Named, exact bool) *Server {
	s := &Server{
		exact: exact, roles: map[snowflake.ID]string{}, channels: map[snowflake.ID]string{},
		roundedRoles: map[float64]snowflake.ID{}, roundedChannels: map[float64]snowflake.ID{},
		rolesByName: map[string][]snowflake.ID{}, channelsByName: map[string][]snowflake.ID{},
		categories: map[snowflake.ID][]snowflake.ID{},
	}
	for _, r := range roles {
		if id, ok := PlainID(r.ID); ok {
			addRounded(s.roundedRoles, s.roles, id)
			s.roles[id] = r.Name
			s.roleNames = append(s.roleNames, named{id: id, name: r.Name})
			addName(s.rolesByName, r.Name, id)
		}
	}
	for i := range channels {
		c := &channels[i]
		id, ok := PlainID(c.ID)
		if !ok {
			continue
		}
		addRounded(s.roundedChannels, s.channels, id)
		s.channels[id] = c.Name
		if c.category() {
			if s.categories[id] == nil {
				s.categories[id] = []snowflake.ID{} // known, also without channels
			}
			continue
		}
		addName(s.channelsByName, c.Name, id)
		if parent, ok := PlainID(c.ParentID); ok {
			s.categories[parent] = append(s.categories[parent], id)
		}
	}
	return s
}

// addRounded adds id, unless known has it, to the IDs by the float64 they round to.
func addRounded(by map[float64]snowflake.ID, known map[snowflake.ID]string, id snowflake.ID) {
	if _, ok := known[id]; ok {
		return
	}
	key := float64(id)
	if _, taken := by[key]; taken {
		id = 0
	}
	by[key] = id
}

func addName(by map[string][]snowflake.ID, name string, id snowflake.ID) {
	if key := looseName(name); key != "" {
		by[key] = append(by[key], id)
	}
}

// looseName is equal for names that differ only in case, invisible characters and the white space
// around; "" for one that shows nothing.
func looseName(name string) string { return strings.ToLower(strings.ToUpper(visible(name))) }

// UserID reads a user ID given as a string or a number. lossy: a number in an inexact body
// above 2^53, which went through a float.
func (s *Server) UserID(raw json.RawMessage) (id snowflake.ID, lossy, ok bool) {
	n, err := strconv.ParseUint(strings.Trim(string(raw), `"`), 10, 64)
	if err != nil || n == 0 {
		return 0, false, false
	}
	if !s.exact && raw[0] != '"' && n > MaxExact {
		return 0, true, false
	}
	return snowflake.ID(n), false, true
}

// RoleID reads a role ID given as a string or a number: exact, or in an inexact body a rounded
// number matched to the one server role it rounds from (none or several: false).
func (s *Server) RoleID(raw json.RawMessage) (snowflake.ID, bool) {
	return s.listID(raw, s.roundedRoles)
}

// ChannelID reads a channel ID as RoleID does a role's.
func (s *Server) ChannelID(raw json.RawMessage) (snowflake.ID, bool) {
	return s.listID(raw, s.roundedChannels)
}

// listID is RoleID against the server's roles or channels by the float64 each rounds to.
func (s *Server) listID(raw json.RawMessage, rounded map[float64]snowflake.ID) (snowflake.ID, bool) {
	n, err := strconv.ParseUint(strings.Trim(string(raw), `"`), 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	if s.exact || raw[0] == '"' || n <= MaxExact {
		return snowflake.ID(n), true
	}
	id := rounded[float64(n)]
	return id, id != 0
}

// Roles resolves the entries of a TagScript role list ({require}, {blacklist}): role mentions,
// role IDs and role names (exact, then without case, then without the invisible characters some
// names carry, when that leaves one). It returns the roles found and, for each
// entry naming none, why (a channel, an unknown role).
func (s *Server) Roles(items []string) (ids []snowflake.ID, unresolved []string) {
	for _, item := range items {
		if id, ok := s.role(item); ok {
			ids = append(ids, id)
		} else {
			unresolved = append(unresolved, s.why(item))
		}
	}
	return ids, unresolved
}

// The mentions a role list may hold.
var (
	rolePattern    = regexp.MustCompile(`^<@&(\d+)>$`)
	channelPattern = regexp.MustCompile(`^<#(\d+)>$`)
	digits         = regexp.MustCompile(`^\d+$`)
)

// Matches is every role and channel an entry of a TagScript role list may name, for a reader that
// must miss none: by mention, by ID, and by name whatever its case and invisible characters, where
// Roles settles on one role. A category is named by its ID only, and stands for its channels. An
// ID the body doesn't list is nothing, but for a role mention when the body lists no roles or
// channels at all. A name that is a role's to the letter (invisible characters aside) isn't a
// channel's in another case: {blacklist:Support} is the role Support, not the channel support;
// passed reports such a channel left out.
func (s *Server) Matches(item string) (roles, channels []snowflake.ID, passed bool) {
	if m := channelPattern.FindStringSubmatch(item); m != nil {
		return nil, s.channelByID(m[1]), false
	}
	if rolePattern.MatchString(item) {
		if id, ok := s.role(item); ok {
			roles = append(roles, id)
		}
		return roles, nil, false
	}
	name := looseName(item)
	roles, channels = slices.Clone(s.rolesByName[name]), slices.Clone(s.channelsByName[name])
	is := func(names map[snowflake.ID]string) func(snowflake.ID) bool {
		return func(id snowflake.ID) bool { return visible(names[id]) == visible(item) }
	}
	if slices.ContainsFunc(roles, is(s.roles)) {
		all := len(channels)
		channels = slices.DeleteFunc(channels, func(id snowflake.ID) bool { return !is(s.channels)(id) })
		passed = len(channels) < all
	}
	if digits.MatchString(item) {
		if id, ok := s.role(item); ok && !s.Empty() {
			roles = append(roles, id)
		}
		channels = append(channels, s.channelByID(item)...)
	}
	return roles, channels, passed
}

// Empty reports whether the body lists no roles and no channels: nothing says what an ID is.
func (s *Server) Empty() bool { return len(s.roles) == 0 && len(s.channels) == 0 }

// channelByID is what the channel ID an entry gives stands for; nil for one the body doesn't list.
func (s *Server) channelByID(digits string) []snowflake.ID {
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		return nil
	}
	ids, _ := s.Expand(snowflake.ID(n))
	return ids
}

// Expand is the channels a channel ID stands for: itself, or a category's channels as the body has
// them (none for an empty one); false for an ID the body doesn't list.
func (s *Server) Expand(id snowflake.ID) ([]snowflake.ID, bool) {
	if _, ok := s.channels[id]; !ok {
		return nil, false
	}
	if in, ok := s.categories[id]; ok {
		return slices.Clone(in), true
	}
	return []snowflake.ID{id}, true
}

// role is the role an entry names: a mention, an ID or a name. An ID the server's roles lack is
// taken only when the body lists no roles or channels at all (nothing to check it against).
func (s *Server) role(item string) (snowflake.ID, bool) {
	if m := rolePattern.FindStringSubmatch(item); m != nil {
		item = m[1]
	}
	if digits.MatchString(item) {
		n, err := strconv.ParseUint(item, 10, 64)
		if err != nil || n == 0 {
			return 0, false
		}
		id := snowflake.ID(n)
		if _, ok := s.roles[id]; ok || s.Empty() {
			return id, true
		}
		return 0, false
	}
	return byName(item, s.roleNames)
}

// byName is the one of names called item: exactly, then without case (the first), then without
// invisible characters and only when a single one is.
func byName(item string, names []named) (snowflake.ID, bool) {
	for _, n := range names {
		if n.name == item {
			return n.id, true
		}
	}
	for _, n := range names {
		if strings.EqualFold(n.name, item) {
			return n.id, true
		}
	}
	want := visible(item)
	if want == "" {
		return 0, false
	}
	var found snowflake.ID
	for _, n := range names {
		if strings.EqualFold(visible(n.name), want) {
			if found != 0 {
				return 0, false
			}
			found = n.id
		}
	}
	return found, found != 0
}

// visible is s without format characters (U+200E and its like, which don't show) and the white
// space around it.
func visible(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
}

// why says why an entry named no role.
func (s *Server) why(item string) string {
	if m := channelPattern.FindStringSubmatch(item); m != nil {
		item = m[1]
	}
	if digits.MatchString(item) {
		if n, err := strconv.ParseUint(item, 10, 64); err == nil {
			if _, ok := s.channels[snowflake.ID(n)]; ok {
				return "channel " + item + " not carried (no per-channel rules)"
			}
		}
		return "unknown role ID " + item
	}
	for _, name := range s.channels {
		if strings.EqualFold(name, item) {
			return "channel " + strconv.Quote(item) + " not carried (no per-channel rules)"
		}
	}
	return "unknown role " + strconv.Quote(item)
}

// PlainID reads an ID Carl sends as a string (the body's roles and channels).
func PlainID(raw json.RawMessage) (snowflake.ID, bool) {
	n, err := strconv.ParseUint(strings.Trim(string(raw), `"`), 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	return snowflake.ID(n), true
}

// Present is raw unless it is absent or null.
func Present(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

// Timestamp reads Carl's times: RFC 1123 ("Sun, 11 Feb 2024 01:20:45 GMT"), or RFC 3339.
func Timestamp(raw json.RawMessage) (time.Time, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC1123, time.RFC1123Z, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}
