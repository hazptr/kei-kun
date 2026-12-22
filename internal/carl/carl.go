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

// Named is a role or channel as a body lists it (guild_roles, channels): its ID and name.
type Named struct {
	ID   json.RawMessage `json:"id"`
	Name string          `json:"name"`
}

// MaxExact is the largest integer a float64 holds exactly: a number above it that went through
// one (a browser's JSON.parse) is rounded.
const MaxExact = 1 << 53

// Server is a body's server: its roles and channels, and whether the body's numbers are exact.
type Server struct {
	exact    bool
	roles    map[snowflake.ID]string // ID: name
	channels map[snowflake.ID]string
	// In the body's order, for name lookups.
	roleNames, channelNames []named
}

type named struct {
	id   snowflake.ID
	name string
}

// NewServer is the server of a body listing roles and channels; exact as the Body's.
func NewServer(roles, channels []Named, exact bool) *Server {
	s := &Server{exact: exact, roles: map[snowflake.ID]string{}, channels: map[snowflake.ID]string{}}
	for _, r := range roles {
		if id, ok := PlainID(r.ID); ok {
			s.roles[id] = r.Name
			s.roleNames = append(s.roleNames, named{id: id, name: r.Name})
		}
	}
	for _, c := range channels {
		if id, ok := PlainID(c.ID); ok {
			s.channels[id] = c.Name
			s.channelNames = append(s.channelNames, named{id: id, name: c.Name})
		}
	}
	return s
}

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
func (s *Server) RoleID(raw json.RawMessage) (snowflake.ID, bool) { return s.listID(raw, s.roles) }

// ChannelID reads a channel ID as RoleID does a role's.
func (s *Server) ChannelID(raw json.RawMessage) (snowflake.ID, bool) {
	return s.listID(raw, s.channels)
}

// listID is RoleID against known, the server's roles or channels.
func (s *Server) listID(raw json.RawMessage, known map[snowflake.ID]string) (snowflake.ID, bool) {
	n, err := strconv.ParseUint(strings.Trim(string(raw), `"`), 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	if s.exact || raw[0] == '"' || n <= MaxExact {
		return snowflake.ID(n), true
	}
	var found snowflake.ID
	for id := range known {
		if float64(id) == float64(n) {
			if found != 0 {
				return 0, false // two round to it
			}
			found = id
		}
	}
	return found, found != 0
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

// Channel is the channel an entry of a TagScript role list names, which may name channels too: by
// mention, ID or name, as Roles reads a role.
func (s *Server) Channel(item string) (snowflake.ID, bool) {
	return s.entry(item, channelPattern, s.channels, s.channelNames)
}

// role is the role an entry names.
func (s *Server) role(item string) (snowflake.ID, bool) {
	return s.entry(item, rolePattern, s.roles, s.roleNames)
}

// entry is what an entry names among known (names, in order): a mention, an ID or a name. An ID
// known lacks is taken only when the body lists no roles or channels at all (nothing to check it
// against).
func (s *Server) entry(item string, mention *regexp.Regexp, known map[snowflake.ID]string, names []named) (snowflake.ID, bool) {
	if m := mention.FindStringSubmatch(item); m != nil {
		item = m[1]
	}
	if digits.MatchString(item) {
		n, err := strconv.ParseUint(item, 10, 64)
		if err != nil || n == 0 {
			return 0, false
		}
		id := snowflake.ID(n)
		if _, ok := known[id]; ok || len(s.roles) == 0 && len(s.channels) == 0 {
			return id, true
		}
		return 0, false
	}
	return byName(item, names)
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
