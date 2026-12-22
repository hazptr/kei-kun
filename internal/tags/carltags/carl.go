// Package carltags reads Carl-bot's tags into plain tags for the tags import (docs/tags.md#import):
// a dashboard snapshot or the body of the dashboard's tags endpoint ({"tags", "guild_roles",
// "channels"}), through internal/carl. Carl's TagScript is not run: the common idioms become
// kei-kun's own features (translate), the rest stays as written with the reasons it needs review.
// Carl's API has no aliases.
package carltags

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/carl"
)

// Tag is one of Carl's tags, translated: its name, body and embed, owner, uses, creation time and
// options, with what the translation did (Translated) and why the body needs review (Review).
type Tag struct {
	Name         string
	Content      string
	Embed        *Embed // nil: none
	OwnerID      snowflake.ID
	Uses         int64
	CreatedAt    *time.Time
	AllowedRoles []snowflake.ID
	DeleteCall   bool
	Translated   []string
	Review       []string
}

// Embed is a tag's embed as Carl's dashboard stores it: Discord's embed object, the parts the
// import carries.
type Embed struct {
	Title       string  `json:"title,omitempty"`
	Description string  `json:"description,omitempty"`
	URL         string  `json:"url,omitempty"`
	Color       int     `json:"color,omitempty"`
	Fields      []Field `json:"fields,omitempty"`
	Author      *Author `json:"author,omitempty"`
	Footer      *Footer `json:"footer,omitempty"`
	Image       *Image  `json:"image,omitempty"`
	Thumbnail   *Image  `json:"thumbnail,omitempty"`
}

// Field is an embed field.
type Field struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// Author is an embed's author line.
type Author struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	IconURL string `json:"icon_url,omitempty"`
}

// Footer is an embed's footer.
type Footer struct {
	Text    string `json:"text"`
	IconURL string `json:"icon_url,omitempty"`
}

// Image is an embed's image or thumbnail.
type Image struct {
	URL string `json:"url"`
}

// body is the tags endpoint's body.
type body struct {
	Tags       []entry      `json:"tags"`
	GuildRoles []carl.Named `json:"guild_roles"`
	Channels   []carl.Named `json:"channels"`
}

// entry is one tag of the body.
type entry struct {
	Name       string            `json:"name"`
	Content    string            `json:"content"`
	Embed      json.RawMessage   `json:"embed"` // a JSON string of the object ("{}": none), the object, or null
	OwnerID    json.RawMessage   `json:"owner_id"`
	Uses       json.RawMessage   `json:"uses"`
	CreatedAt  json.RawMessage   `json:"created_at"`
	NSFW       bool              `json:"nsfw"`
	Restricted bool              `json:"restricted"`
	ChannelWL  []json.RawMessage `json:"channel_wl"`
	ChannelBL  []json.RawMessage `json:"channel_bl"`
	RoleWL     []json.RawMessage `json:"role_wl"`
	RoleBL     []json.RawMessage `json:"role_bl"`
	// kei-kun's own export keys, which no Carl tag has: a kei file read as Carl's.
	AllowedRoles json.RawMessage `json:"allowed_roles"`
	Aliases      json.RawMessage `json:"aliases"`
	DeleteCall   json.RawMessage `json:"delete_call"`
	ReviewNotes  json.RawMessage `json:"review_notes"`
}

// keiOnly reports whether e has a key only kei-kun's export writes.
func (e *entry) keiOnly() bool {
	return e.AllowedRoles != nil || e.Aliases != nil || e.DeleteCall != nil || e.ReviewNotes != nil
}

// errKeiFile is a kei-kun export read as Carl's tags.
var errKeiFile = errors.New("carl tags: this is a kei-kun export, not Carl's tags; import it with format kei")

// Parse reads data, a snapshot or a tags body, and translates each tag. The warnings name what
// the import can't carry: an entry without a name, Carl's channel lists, role deny list, NSFW and
// restricted flags, and an ID that lost its precision. In a snapshot the server's text
// (body_raw) is read when kept; its parsed body otherwise, where a numeric ID above 2^53 went
// through a float and is no longer exact: such an owner is left unset (the import's owner
// takes it), such a role is matched to the server's roles by its rounded value.
func Parse(data []byte) ([]Tag, []string, error) {
	raw, err := carl.Endpoint(data, "tags", "tags")
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // carl names the file's problem
	}
	var b body
	if err := raw.Decode(&b); err != nil {
		return nil, nil, err //nolint:wrapcheck // carl names the body
	}
	if b.Tags == nil {
		return nil, nil, errors.New("carl tags: no tags list")
	}
	if raw.Bare && b.GuildRoles == nil && b.Channels == nil || slices.ContainsFunc(b.Tags, func(e entry) bool { return e.keiOnly() }) {
		return nil, nil, errKeiFile
	}
	env := &env{Server: carl.NewServer(b.GuildRoles, b.Channels, raw.Exact)}
	var (
		tags     []Tag
		warnings []string
	)
	for i := range b.Tags {
		e := &b.Tags[i]
		if strings.TrimSpace(e.Name) == "" {
			warnings = append(warnings, fmt.Sprintf("entry %d: no name, skipped", i+1))
			continue
		}
		t, w := env.tag(e)
		tags = append(tags, t)
		warnings = append(warnings, w...)
	}
	return tags, warnings, nil
}

// env is what translating a tag reads from the body: the server's roles and channels.
type env struct {
	*carl.Server
}

// tag translates one entry.
func (v *env) tag(e *entry) (Tag, []string) {
	t := Tag{Name: e.Name}
	var warnings []string
	warn := func(format string, args ...any) {
		warnings = append(warnings, e.Name+": "+fmt.Sprintf(format, args...))
	}
	v.meta(e, &t, warn)
	embed, embedReview := parseEmbed(e.Embed)
	wl := v.allowList(e, &t)
	tr := translate(e.Content, embed, wl, v)
	t.Content, t.Embed, t.DeleteCall = tr.content, tr.embed, tr.deleteCall
	t.Translated, t.Review = slices.Concat(t.Translated, tr.translated), slices.Concat(t.Review, embedReview, tr.review)
	roles := slices.Clone(tr.roles)
	slices.Sort(roles)
	t.AllowedRoles = slices.Compact(roles)
	restrictions(e, warn)
	t.Review = dedupe(t.Review)
	t.Translated = dedupe(t.Translated)
	return t, warnings
}

// meta carries e's owner, uses and creation time into t; what doesn't read is a warning.
func (v *env) meta(e *entry, t *Tag, warn func(string, ...any)) {
	if raw := carl.Present(e.OwnerID); raw != nil {
		id, lossy, ok := v.UserID(raw)
		switch {
		case lossy:
			warn("owner ID %s lost precision in the snapshot; the import's owner takes it", strings.Trim(string(raw), `"`))
		case !ok:
			warn("owner %s is no user ID", string(raw))
		default:
			t.OwnerID = id
		}
	}
	if raw := carl.Present(e.Uses); raw != nil {
		if n, err := strconv.ParseInt(strings.Trim(string(raw), `"`), 10, 64); err == nil && n >= 0 {
			t.Uses = n
		} else {
			warn("uses %s is no count", string(raw))
		}
	}
	if raw := carl.Present(e.CreatedAt); raw != nil {
		if at, ok := carl.Timestamp(raw); ok {
			t.CreatedAt = &at
		} else {
			warn("created_at %s is no time", string(raw))
		}
	}
}

// allowList is e's role allow-list as roles (nil: none, or none of its roles known); an entry
// naming no server role is a review reason.
func (v *env) allowList(e *entry, t *Tag) []snowflake.ID {
	var roles []snowflake.ID
	for _, raw := range e.RoleWL {
		if id, ok := v.RoleID(raw); ok {
			roles = append(roles, id)
		} else {
			t.Review = append(t.Review, "role allow-list: unknown role "+strings.Trim(string(raw), `"`))
		}
	}
	if len(roles) > 0 {
		t.Translated = append(t.Translated, "role allow-list: allowed roles")
	}
	return roles
}

// restrictions warns about e's restrictions kei-kun has no equivalent for.
func restrictions(e *entry, warn func(string, ...any)) {
	if len(e.ChannelWL) > 0 {
		warn("channel allow-list (%d) not carried: kei-kun has no per-channel tags", len(e.ChannelWL))
	}
	if len(e.ChannelBL) > 0 {
		warn("channel deny list (%d) not carried: kei-kun has no per-channel tags", len(e.ChannelBL))
	}
	if len(e.RoleBL) > 0 {
		warn("role deny list (%d) not carried: kei-kun has allowed roles only", len(e.RoleBL))
	}
	if e.NSFW {
		warn("nsfw flag not carried")
	}
	if e.Restricted {
		warn("restricted flag not carried")
	}
}

// parseEmbed reads a tag's embed: a JSON string of the object or the object; nil for none (null,
// "", "{}", an object showing nothing). Parts the import doesn't carry are review reasons.
func parseEmbed(raw json.RawMessage) (*Embed, []string) {
	raw, ok := embedObject(raw)
	if !ok {
		return nil, []string{"embed unreadable"}
	}
	if raw == nil {
		return nil, nil
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return nil, []string{"embed unreadable"}
	}
	var review []string
	for k := range keys {
		switch k {
		case "title", "description", "url", "color", "fields", "author", "footer", "image", "thumbnail":
		default:
			review = append(review, "embed "+k+": not carried")
		}
	}
	slices.Sort(review)
	var e Embed
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, append(review, "embed unreadable")
	}
	if e.empty() {
		return nil, review
	}
	return &e, review
}

// embedObject is the embed's object: raw, or the object a JSON string holds; nil for none (absent,
// null, a blank string). ok is false for a string that doesn't read.
func embedObject(raw json.RawMessage) (json.RawMessage, bool) {
	raw = carl.Present(raw)
	if raw == nil || raw[0] != '"' {
		return raw, true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, false
	}
	if strings.TrimSpace(s) == "" {
		return nil, true
	}
	return json.RawMessage(s), true
}

// empty reports whether e shows nothing (a color alone shows nothing).
func (e *Embed) empty() bool {
	return e.Title == "" && e.Description == "" && len(e.Fields) == 0 && e.Author == nil && e.Footer == nil &&
		e.Image == nil && e.Thumbnail == nil
}

// dedupe is s without repeats, in first-seen order.
func dedupe(s []string) []string {
	var out []string
	for _, x := range s {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}
