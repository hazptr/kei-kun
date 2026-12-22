package autoresp

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/carl"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Carl-bot's triggers as rules (docs/autoresp.md#import), pure: the dashboard's triggers endpoint
// read through internal/carl. TagScript is not run: the blocks a rule has a field or a placeholder
// for become it, any other keeps its trigger out. What a rule can't express never widens it: such
// a rule comes switched off, with the reason.

// imported is one of Carl's triggers as a rule.
type imported struct {
	rule RuleInput
	// skip are the reasons the trigger can't work as a rule; none: it can.
	skip []string
	// off are the reasons the rule comes switched off: it would answer more members or channels
	// than the trigger did.
	off []string
	// translated names what became a rule's option, or was dropped without widening it.
	translated []string
}

// Carl's match types.
const (
	carlContains = 1 + iota
	carlStrict
	carlChannel
	carlExact
	carlStartsWith
	carlEndsWith
	carlRegex
	carlRole
)

// carlBody is the triggers endpoint's body.
type carlBody struct {
	Triggers   []carlTrigger   `json:"triggers"`
	GuildRoles []carl.Named    `json:"guild_roles"`
	Channels   []carl.Named    `json:"channels"`
	Ignored    json.RawMessage `json:"ignored_channels"`
}

// carlTrigger is one trigger. Its lists are ID lists (strings or numbers), null for none; the
// role lists come under two names.
type carlTrigger struct {
	Trigger   string          `json:"trigger"`
	Response  string          `json:"response"`
	MatchType json.RawMessage `json:"match_type"`
	Embed     json.RawMessage `json:"embed"` // a JSON string of the object ("{}": none), the object, or null
	// Specific is a channel trigger's channel; Channel where a role trigger answers.
	Specific  json.RawMessage `json:"specific_channel"`
	Channel   json.RawMessage `json:"channel"`
	ChannelWL json.RawMessage `json:"channel_wl"`
	ChannelBL json.RawMessage `json:"channel_bl"`
	RoleWL    json.RawMessage `json:"role_wl"`
	RolesWL   json.RawMessage `json:"roles_wl"`
	RoleBL    json.RawMessage `json:"role_bl"`
	RolesBL   json.RawMessage `json:"roles_bl"`
}

// readCarl reads data, a dashboard snapshot or the triggers endpoint's body, into rules under
// names unique in the file. The warnings name the entries without a trigger text, left out.
func readCarl(data []byte) ([]imported, []string, error) {
	raw, err := carl.Endpoint(data, "triggers", "triggers")
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // carl names the file's problem
	}
	var b carlBody
	if err := raw.Decode(&b); err != nil {
		return nil, nil, err //nolint:wrapcheck // carl names the body
	}
	if b.Triggers == nil {
		return nil, nil, errors.New("carl triggers: no triggers list")
	}
	v := &carlServer{Server: carl.NewServer(b.GuildRoles, b.Channels, raw.Exact), ignored: idList(b.Ignored)}
	var (
		out      []imported
		warnings []string
		names    = ruleNames{}
	)
	for i := range b.Triggers {
		t := &b.Triggers[i]
		name := names.next(t.Trigger)
		if name == "" {
			warnings = append(warnings, fmt.Sprintf("entry %d: no trigger text, skipped", i+1))
			continue
		}
		im := v.rule(t)
		im.rule.Name = name
		out = append(out, im)
	}
	return out, warnings, nil
}

// carlServer is what every trigger is read against: the server's roles and channels, and the
// entries ignored for all of its triggers.
type carlServer struct {
	*carl.Server
	ignored []json.RawMessage
}

// rule is t as a rule, but for its name.
func (v *carlServer) rule(t *carlTrigger) imported {
	im := imported{rule: RuleInput{
		IgnoreCase: true, OnlyIn: []snowflake.ID{}, NotIn: []snowflake.ID{}, NotForRoles: []snowflake.ID{},
		Cooldown: defaultCooldown, Enabled: true,
	}}
	channelOnly := im.match(t)
	if hasEmbed(t.Embed) {
		im.skip = append(im.skip, "embed: a rule sends text only")
	}
	im.response(t.Response, v)
	if len(im.skip) > 0 {
		im.off, im.translated = nil, nil
		return im
	}
	if channelOnly {
		im.specific(t, v)
	} else {
		im.channels(t, v)
	}
	im.roles(t, v)
	if carl.Present(t.Channel) != nil {
		im.off = append(im.off, "answered in another channel")
	}
	im.off, im.translated = unique(im.off), unique(im.translated)
	im.rule.Enabled = len(im.off) == 0
	return im
}

// match sets im's match type and pattern from t's; channelOnly is Carl's channel trigger.
func (im *imported) match(t *carlTrigger) (channelOnly bool) {
	r := &im.rule
	r.Pattern = t.Trigger
	n, err := strconv.Atoi(string(t.MatchType))
	if err != nil {
		im.skip = append(im.skip, "match type missing")
		return false
	}
	switch n {
	case carlContains:
		r.MatchType = MatchContains
	case carlStrict:
		r.MatchType = MatchWord
	case carlChannel:
		r.MatchType = MatchContains
		return true
	case carlExact:
		r.MatchType = MatchExact
	case carlStartsWith:
		r.MatchType = MatchStartsWith
	case carlEndsWith:
		// A regex is taken as written, and messages are compared in NFC.
		r.MatchType, r.Pattern = MatchRegex, regexp.QuoteMeta(norm.NFC.String(plain(t.Trigger)))+`\s*$`
		im.translated = append(im.translated, "ends with: a regex")
	case carlRegex:
		r.MatchType = MatchRegex
		im.translated = append(im.translated, "regex: case ignored (Carl-bot doesn't document it)")
	case carlRole:
		im.skip = append(im.skip, "role trigger: answers a role change, not a message")
	default:
		im.skip = append(im.skip, fmt.Sprintf("match type %d unknown", n))
	}
	return false
}

// specific limits im to a channel trigger's channel. Carl ignores the trigger's other channel
// lists there, and the server's ignored channels.
func (im *imported) specific(t *carlTrigger, v *carlServer) {
	raw := carl.Present(t.Specific)
	if raw == nil {
		im.off = append(im.off, "its channel is missing")
		return
	}
	id, ok := v.channel(raw)
	if !ok {
		im.off = append(im.off, "only in: unknown channel "+label(raw))
		return
	}
	im.rule.OnlyIn = append(im.rule.OnlyIn, id)
	if len(idList(t.ChannelWL))+len(idList(t.ChannelBL)) > 0 {
		im.translated = append(im.translated, "channel lists: unused by a channel trigger, dropped")
	}
}

// channels sets im's channel lists from t's and the server's ignored channels.
func (im *imported) channels(t *carlTrigger, v *carlServer) {
	r := &im.rule
	var unknown []string
	for _, raw := range idList(t.ChannelWL) {
		if id, ok := v.channel(raw); ok {
			r.OnlyIn = append(r.OnlyIn, id)
		} else {
			unknown = append(unknown, "only in: unknown channel "+label(raw))
		}
	}
	if len(r.OnlyIn) > 0 { // without the unknown ones it answers in fewer channels, never more
		im.translated = append(im.translated, unknown...)
	} else {
		im.off = append(im.off, unknown...)
	}
	im.notIn(idList(t.ChannelBL), "not in: unknown channel ", v)
	im.notIn(v.ignored, "ignored on the whole server: unknown channel ", v)
	if carl.Present(t.Specific) != nil {
		im.off = append(im.off, "limited to one channel, but is no channel trigger")
	}
}

// notIn keeps im out of the channels in list; one that is unknown switches it off, for why.
func (im *imported) notIn(list []json.RawMessage, why string, v *carlServer) {
	for _, raw := range list {
		if id, ok := v.channel(raw); ok {
			im.rule.NotIn = append(im.rule.NotIn, id)
		} else {
			im.off = append(im.off, why+label(raw))
		}
	}
}

// roles keeps im from t's role deny list; a role allow-list, which a rule lacks, switches it off.
func (im *imported) roles(t *carlTrigger, v *carlServer) {
	for _, raw := range slices.Concat(idList(t.RoleBL), idList(t.RolesBL)) {
		id, ok := v.RoleID(raw)
		if ok { // only one the server has
			var ids []snowflake.ID
			ids, _ = v.Roles([]string{id.String()})
			ok = len(ids) > 0
		}
		if ok {
			im.rule.NotForRoles = append(im.rule.NotForRoles, id)
		} else {
			im.off = append(im.off, "not for roles: unknown role "+label(raw))
		}
	}
	if len(idList(t.RoleWL))+len(idList(t.RolesWL)) > 0 {
		im.off = append(im.off, "only some roles could trigger it: no equivalent")
	}
}

// channel is the server's channel raw names by ID.
func (v *carlServer) channel(raw json.RawMessage) (snowflake.ID, bool) {
	id, ok := v.ChannelID(raw)
	if !ok {
		return 0, false
	}
	return v.Channel(id.String())
}

// response sets im's response from TagScript.
func (im *imported) response(text string, v *carlServer) {
	pieces := carl.Split(strings.ReplaceAll(plain(text), "\r\n", "\n"))
	var b strings.Builder
	for i := 0; i < len(pieces); i++ {
		p := pieces[i]
		if !p.Block {
			if _, inner, ok := strings.Cut(p.Text, "{"); ok && strings.Contains(inner, "}") {
				im.skip = append(im.skip, "a { is never closed")
			}
			b.WriteString(p.Text)
			continue
		}
		bl := carl.Parse(p.Text)
		if to, ok := placeholder(bl); ok {
			b.WriteString(to)
			continue
		}
		leading := strings.TrimSpace(strings.ReplaceAll(b.String(), carl.Removed, "")) == ""
		switch {
		case leading && carl.IsLeadingTargetMention(bl):
			im.replies()
			if i+1 < len(pieces) && !pieces[i+1].Block { // its separator: "{target(mention)}, text"
				pieces[i+1].Text = strings.TrimPrefix(strings.TrimLeft(pieces[i+1].Text, " "), ",")
			}
		case !im.option(bl, v):
			im.skip = append(im.skip, carl.Reason(bl))
		}
		b.WriteString(carl.Removed)
	}
	im.rule.Response = tidy(b.String())
}

// option takes a block that is no text: an option of the rule, a role list or a no-op; false for
// any other.
func (im *imported) option(b carl.Block, v *carlServer) bool {
	if l, ok := carl.RoleListOf(b); ok {
		im.roleList(l, v)
		return true
	}
	switch {
	case carl.IsDelete(b):
		im.rule.DeleteMessage = true
		im.translated = append(im.translated, "{delete}: Delete message")
	case carl.IsReplyPing(b):
		im.replies()
	case carl.IsEmptyAssignment(b):
		im.translated = append(im.translated, "{=():}: no-op, dropped")
	case b.LName == "override" && b.Bare(): // it acts on {command}, which keeps the trigger out
		im.translated = append(im.translated, "{override}: no-op, dropped")
	default:
		return false
	}
	return true
}

// replies makes im answer as a reply, for Carl's reply-target mention.
func (im *imported) replies() {
	im.rule.Reply = true
	im.translated = append(im.translated, "reply-target mention: Send as reply")
}

// roleList takes a {blacklist}, whose roles im is not for and whose channels it isn't in, or a
// {require}, which a rule lacks.
func (im *imported) roleList(l carl.RoleList, v *carlServer) {
	if l.Kind == carl.KindRequire {
		im.off = append(im.off, "{require}: no equivalent: "+strings.Join(l.Items, ", "))
		return
	}
	for _, item := range l.Items {
		roles, unresolved := v.Roles([]string{item})
		if len(roles) > 0 {
			im.rule.NotForRoles = append(im.rule.NotForRoles, roles...)
			im.translated = append(im.translated, "{blacklist}: Not for roles")
		} else if id, ok := v.Channel(item); ok {
			im.rule.NotIn = append(im.rule.NotIn, id)
			im.translated = append(im.translated, "{blacklist}: Not in")
		} else {
			im.off = append(im.off, "{blacklist}: "+strings.Join(unresolved, ", "))
		}
	}
	if l.Message != "" {
		im.translated = append(im.translated, "{blacklist} message dropped")
	}
}

// placeholder is the rule's placeholder for a Carl variable with one.
func placeholder(b carl.Block) (string, bool) {
	if b.HasPayload {
		return "", false
	}
	key := b.LName
	if b.HasParam {
		key += "(" + strings.ToLower(strings.TrimSpace(b.Param)) + ")"
	}
	switch key {
	case "user", "user(name)":
		return "{" + keyUser + "}", true
	case "mention", "user(mention)":
		return "{" + keyMention + "}", true
	case "channel", "channel(mention)":
		return "{" + keyChannel + "}", true
	}
	return "", false
}

// removed is where one or more blocks were removed on a line, with the white space around.
var removed = regexp.MustCompile(`[ \t]*(?:` + carl.Removed + `[ \t]*)+`)

// tidy is s without the white space the removed blocks leave: at a line's ends none, inside one a
// single space, and a line left empty goes.
func tidy(s string) string {
	if !strings.Contains(s, carl.Removed) {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		var b strings.Builder
		at := 0
		for _, m := range removed.FindAllStringIndex(l, -1) {
			b.WriteString(l[at:m[0]])
			at = m[1]
			switch gap := l[m[0]:m[1]]; {
			case m[0] == 0 || m[1] == len(l):
				b.WriteString(carl.Removed) // Tidy drops the mark, and the line if nothing else is on it
			case strings.ContainsAny(gap, " \t"):
				b.WriteByte(' ')
			}
		}
		b.WriteString(l[at:])
		lines[i] = b.String()
	}
	return carl.Tidy(strings.Join(lines, "\n"))
}

// hasEmbed reports whether a trigger's embed shows something: a color alone doesn't. One that
// doesn't read counts, so the trigger isn't imported without it.
func hasEmbed(raw json.RawMessage) bool {
	raw = carl.Present(raw)
	var text string
	if raw != nil && json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(strings.TrimSpace(text))
	}
	if len(raw) == 0 {
		return false
	}
	var parts map[string]any
	if json.Unmarshal(raw, &parts) != nil {
		return true
	}
	for k, v := range parts {
		list, isList := v.([]any)
		object, isObject := v.(map[string]any)
		empty := v == nil || v == "" || isList && len(list) == 0 || isObject && len(object) == 0
		if !empty && k != "color" && k != "type" {
			return true
		}
	}
	return false
}

// idList is an ID list's entries: none for null, a value alone as one.
func idList(raw json.RawMessage) []json.RawMessage {
	raw = carl.Present(raw)
	if raw == nil {
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	return []json.RawMessage{raw}
}

// maxLabel is how many characters of an entry label shows: an ID, and more than one.
const maxLabel = 40

// label is a list entry as a report shows it.
func label(raw json.RawMessage) string {
	return discordfmt.Truncate(strings.Trim(string(raw), `"`), maxLabel)
}

// ruleNames are the names a file's rules took so far, by nameKey.
type ruleNames map[string]bool

// next is the rule name of a trigger's text: on one line, cut to MaxName, and with a number when an
// earlier trigger of the file has it, so the same file gives the same names. "" for a text with
// nothing in it.
func (n ruleNames) next(trigger string) string {
	base := cutName(oneLine(trigger), MaxName)
	name := base
	for i := 2; name != "" && n[nameKey(name)]; i++ {
		suffix := " " + strconv.Itoa(i)
		name = cutName(base, MaxName-len(suffix)) + suffix
	}
	n[nameKey(name)] = true
	return name
}

// oneLine is s with control characters and runs of white space as one space.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, norm.NFC.String(plain(s)))
	return strings.Join(strings.Fields(s), " ")
}

// cutName is the first n characters of s without white space at the cut.
func cutName(s string, n int) string { return strings.TrimSpace(firstChars(s, n)) }

// nameKey is equal for names the unique index takes as one: it compares lower(name).
func nameKey(name string) string { return fold(strings.ToLower(name)) }

// unique is s without repeats, in first-seen order.
func unique(s []string) []string {
	var out []string
	for _, x := range s {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}
