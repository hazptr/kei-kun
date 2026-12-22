package autoresp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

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

const (
	// maxTriggers is how many entries of a file are read. Carl-bot allows a server 75.
	maxTriggers = 1000
	// maxTagScript is the longest response read as TagScript, in characters: Carl-bot's own limit.
	maxTagScript = 25_000
	// maxReasons and maxReason bound a report line's lists: the reasons in each, and a reason's
	// characters.
	maxReasons = 10
	maxReason  = 200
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

// readCarl reads data, a dashboard snapshot or the triggers endpoint's body, into rules of the
// server guild, under names unique in the file. The warnings name the entries left out: without a
// trigger text, or past maxTriggers.
func readCarl(ctx context.Context, data []byte, guild snowflake.ID) ([]imported, []string, error) {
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
	v := newCarlServer(&b, raw.Exact, guild)
	var (
		out      []imported
		warnings []string
		names    = ruleNames{taken: map[string]bool{}, next: map[string]int{}}
	)
	for i := range b.Triggers {
		if err := ctx.Err(); err != nil {
			return nil, nil, fmt.Errorf("read carl triggers: %w", err)
		}
		if i == maxTriggers {
			warnings = append(warnings, fmt.Sprintf("%d entries past the first %d: not read", len(b.Triggers)-i, i))
			break
		}
		t := &b.Triggers[i]
		name := names.name(t.Trigger)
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

// carlServer is what every trigger is read against: the server's roles and channels, and what is
// ignored for all of its triggers.
type carlServer struct {
	*carl.Server
	guild snowflake.ID
	// ignored are the ignored channels, ascending: at most one more than a rule may have, which
	// says there are too many. notChannels are why a rule can't leave out the entries that are no
	// listed channel: members can be ignored too.
	ignored     []snowflake.ID
	notChannels []string
}

func newCarlServer(b *carlBody, exact bool, guild snowflake.ID) *carlServer {
	v := &carlServer{Server: carl.NewServer(b.GuildRoles, b.Channels, exact), guild: guild}
	for _, raw := range idList(b.Ignored) {
		ids, why := v.channel(raw)
		v.ignored = append(v.ignored, ids...)
		if why != "" {
			addReason(&v.notChannels, "ignored on the whole server: "+why)
		}
	}
	v.ignored, _ = cutIDs(v.ignored, MaxChannels+1)
	return v
}

// rule is t as a rule, but for its name.
func (v *carlServer) rule(t *carlTrigger) imported {
	im := imported{rule: RuleInput{IgnoreCase: true, Cooldown: defaultCooldown}}
	channelOnly := im.match(t)
	if hasEmbed(t.Embed) {
		addReason(&im.skip, "embed: a rule sends text only")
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
	for _, why := range v.notChannels {
		addReason(&im.off, why)
	}
	im.roles(t, v)
	if carl.Present(t.Channel) != nil {
		addReason(&im.off, "answered in another channel")
	}
	im.limit()
	im.rule.Enabled = len(im.off) == 0
	return im
}

// limit cuts im's lists to a rule's limits. A shorter allow-list answers in fewer channels; a
// shorter deny list in more, so it switches the rule off.
func (im *imported) limit() {
	r := &im.rule
	var over bool
	if r.OnlyIn, over = cutIDs(r.OnlyIn, MaxChannels); over {
		addReason(&im.translated, fmt.Sprintf("only in: over %d channels, the rest dropped", MaxChannels))
	}
	if r.NotIn, over = cutIDs(r.NotIn, MaxChannels); over {
		addReason(&im.off, fmt.Sprintf("not in: over %d channels, the rest dropped", MaxChannels))
	}
	if r.NotForRoles, over = cutIDs(r.NotForRoles, MaxRoles); over {
		addReason(&im.off, fmt.Sprintf("not for roles: over %d roles, the rest dropped", MaxRoles))
	}
}

// cutIDs is ids ascending, each once, and only the first limit of them; over says there were more.
func cutIDs(ids []snowflake.ID, limit int) (cut []snowflake.ID, over bool) {
	ids = append([]snowflake.ID{}, ids...)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > limit {
		return ids[:limit], true
	}
	return ids, false
}

// match sets im's match type and pattern from t's; channelOnly is Carl's channel trigger.
func (im *imported) match(t *carlTrigger) (channelOnly bool) {
	r := &im.rule
	r.Pattern = t.Trigger
	raw := carl.Present(t.MatchType)
	if raw == nil {
		addReason(&im.skip, "match type missing")
		return false
	}
	n, err := strconv.Atoi(string(raw))
	if err != nil {
		addReason(&im.skip, "match type unreadable: "+label(raw))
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
		addReason(&im.translated, "ends with: a regex")
	case carlRegex:
		r.MatchType = MatchRegex
		addReason(&im.translated, "regex: case ignored (Carl-bot doesn't document it)")
	case carlRole:
		addReason(&im.skip, "role trigger: answers a role change, not a message")
	default:
		addReason(&im.skip, fmt.Sprintf("match type %d unknown", n))
	}
	return false
}

// specific limits im to a channel trigger's channel. No other channel list applies to one: "This
// will bypass any channel ignores (member ignores still work)", docs.carl.gg/tagstriggers.md on
// "triggers channel".
func (im *imported) specific(t *carlTrigger, v *carlServer) {
	raw := carl.Present(t.Specific)
	if raw == nil {
		addReason(&im.off, "its channel is missing")
		return
	}
	ids, why := v.channel(raw)
	if why != "" {
		addReason(&im.off, "only in: "+why)
		return
	}
	im.rule.OnlyIn = ids
	if slices.ContainsFunc(ids, func(id snowflake.ID) bool { return slices.Contains(v.ignored, id) }) {
		addReason(&im.translated, "its channel is ignored on the whole server: a channel trigger answers there anyway")
	}
	if len(idList(t.ChannelWL))+len(idList(t.ChannelBL)) > 0 {
		addReason(&im.translated, "channel lists: unused by a channel trigger, dropped")
	}
}

// channels sets im's channel lists from t's and the server's ignored channels.
func (im *imported) channels(t *carlTrigger, v *carlServer) {
	r := &im.rule
	var unknown []string
	for _, raw := range idList(t.ChannelWL) {
		ids, why := v.channel(raw)
		r.OnlyIn = append(r.OnlyIn, ids...)
		if why != "" {
			addReason(&unknown, "only in: "+why)
		}
	}
	to := &im.off
	if len(r.OnlyIn) > 0 { // without the unknown ones it answers in fewer channels, never more
		to = &im.translated
	}
	for _, why := range unknown {
		addReason(to, why)
	}
	for _, raw := range idList(t.ChannelBL) {
		ids, why := v.channel(raw)
		r.NotIn = append(r.NotIn, ids...)
		if why != "" {
			addReason(&im.off, "not in: "+why)
		}
	}
	r.NotIn = append(r.NotIn, v.ignored...)
	if carl.Present(t.Specific) != nil {
		addReason(&im.off, "limited to one channel, but is no channel trigger")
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
			im.notFor(v, id)
		} else {
			addReason(&im.off, "not for roles: unknown role "+label(raw))
		}
	}
	if len(idList(t.RoleWL))+len(idList(t.RolesWL)) > 0 {
		addReason(&im.off, "only some roles could trigger it: no equivalent")
	}
}

// notFor keeps im from the holders of roles. A rule can't name @everyone: one for nobody is one
// switched off.
func (im *imported) notFor(v *carlServer, roles ...snowflake.ID) {
	for _, id := range roles {
		if id == v.guild {
			addReason(&im.off, "not for roles: @everyone, so it answered nobody")
			continue
		}
		im.rule.NotForRoles = append(im.rule.NotForRoles, id)
	}
}

// channel is the listed channels raw, an ID, stands for (a category's are its channels now), or
// why there are none.
func (v *carlServer) channel(raw json.RawMessage) (ids []snowflake.ID, why string) {
	id, ok := v.ChannelID(raw)
	if ok {
		ids, ok = v.Expand(id)
	}
	switch {
	case !ok:
		return nil, "unknown channel " + label(raw)
	case len(ids) == 0:
		return nil, "category " + label(raw) + " has no channels"
	}
	return ids, ""
}

// response sets im's response from TagScript.
func (im *imported) response(text string, v *carlServer) {
	if utf8.RuneCountInString(text) > maxTagScript {
		addReason(&im.skip, fmt.Sprintf("response over %d characters", maxTagScript))
		return
	}
	pieces := carl.Split(strings.ReplaceAll(plain(text), "\r\n", "\n"))
	var b strings.Builder
	leading := true // no text yet
	for i := 0; i < len(pieces); i++ {
		p := pieces[i]
		if !p.Block {
			if _, inner, ok := strings.Cut(p.Text, "{"); ok && strings.Contains(inner, "}") {
				addReason(&im.skip, "a { is never closed")
			}
			b.WriteString(p.Text)
			leading = leading && strings.TrimSpace(p.Text) == ""
			continue
		}
		bl := carl.Parse(p.Text)
		if to, ok := placeholder(bl); ok {
			b.WriteString(to)
			leading = false
			continue
		}
		switch {
		case leading && carl.IsLeadingTargetMention(bl):
			im.replies()
			if i+1 < len(pieces) && !pieces[i+1].Block { // its separator: "{target(mention)}, text"
				pieces[i+1].Text = strings.TrimPrefix(strings.TrimLeft(pieces[i+1].Text, " "), ",")
			}
		case !im.option(bl, v):
			addReason(&im.skip, carl.Reason(bl))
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
		addReason(&im.translated, "{delete}: Delete message")
	case carl.IsReplyPing(b):
		im.replies()
	case carl.IsEmptyAssignment(b):
		addReason(&im.translated, "{=():}: no-op, dropped")
	case b.LName == "override" && b.Bare(): // it acts on {command}, which keeps the trigger out
		addReason(&im.translated, "{override}: no-op, dropped")
	default:
		return false
	}
	return true
}

// replies makes im answer as a reply, for Carl's reply-target mention.
func (im *imported) replies() {
	im.rule.Reply = true
	addReason(&im.translated, "reply-target mention: Send as reply")
}

// roleList takes a {blacklist}, whose roles im is not for and whose channels it isn't in, or a
// {require}, which a rule lacks. An entry that fits several roles or channels denies them all, but
// for a channel whose name is an exact role name in another case (carl.Server.Matches).
func (im *imported) roleList(l carl.RoleList, v *carlServer) {
	if l.Kind == carl.KindRequire {
		why := "{require}: no equivalent"
		if len(l.Items) > 0 {
			why += ": " + strings.Join(l.Items, ", ")
		}
		addReason(&im.off, why)
		return
	}
	for _, item := range l.Items {
		roles, channels, passed := v.Matches(item)
		im.notFor(v, roles...)
		im.rule.NotIn = append(im.rule.NotIn, channels...)
		quoted := strconv.Quote(discordfmt.Truncate(item, maxLabel))
		if passed {
			addReason(&im.translated, "{blacklist}: "+quoted+" read as the role, not the channel in another case")
		}
		switch {
		case len(roles) > 0 && len(channels) > 0:
			addReason(&im.translated, "{blacklist}: "+quoted+" is a role and a channel: Not for roles and Not in")
		case len(roles) > 0:
			addReason(&im.translated, "{blacklist}: Not for roles")
		case len(channels) > 0:
			addReason(&im.translated, "{blacklist}: Not in")
		case v.Empty():
			addReason(&im.off, "{blacklist}: the file lists no roles and channels to find "+quoted)
		default:
			addReason(&im.off, "{blacklist}: unknown role or channel "+quoted)
		}
	}
	if l.Message != "" {
		addReason(&im.translated, "{blacklist} message dropped")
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

// ruleNames names a file's rules, each name once.
type ruleNames struct {
	taken map[string]bool // by nameKey
	next  map[string]int  // the next number to try, by the start of the name (stemLength)
}

// stemLength leaves room for " " and any number up to maxTriggers+1.
const stemLength = MaxName - 5

// name is the rule name of a trigger's text: on one line, cut to MaxName, and with a number when
// an earlier trigger of the file has it, so the same file gives the same names. "" for a text with
// nothing in it.
func (n *ruleNames) name(trigger string) string {
	base := cutName(oneLine(trigger), MaxName)
	name := base
	if name != "" && n.taken[nameKey(name)] {
		// Names cut to the same start share their numbers, so no number is tried twice.
		stem := nameKey(cutName(base, stemLength))
		i := max(n.next[stem], 2)
		for ; n.taken[nameKey(name)]; i++ {
			suffix := " " + strconv.Itoa(i)
			name = cutName(base, MaxName-len(suffix)) + suffix
		}
		n.next[stem] = i
	}
	n.taken[nameKey(name)] = true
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

// addReason adds s to a report line's list unless it is there, cut to maxReason; past maxReasons
// one "…" stands for the rest.
func addReason(list *[]string, s string) {
	s = discordfmt.Truncate(s, maxReason)
	if len(*list) > maxReasons || slices.Contains(*list, s) {
		return
	}
	if len(*list) == maxReasons {
		s = "…"
	}
	*list = append(*list, s)
}
