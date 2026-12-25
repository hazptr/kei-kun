package carltags

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/carl"
	"github.com/hazptr/kei-kun/internal/tags/tagdate"
)

// The translation (docs/tags.md#carl-bot): Carl's TagScript is not run. Each top-level block of a body
// that has a kei-kun equivalent becomes it ({delete} the Delete command message option, {require} the
// allowed roles, the embed blocks the embed's parts, Carl's properties kei-kun's placeholders),
// one that does nothing is dropped, the reply-target mention is dropped (a prefix call answering
// a reply pings the replied member), and every other block stays as written, with the reason the
// body needs review. Blocks inside a kept block are never touched: that text is for a person to
// rewrite. The embed's texts get the placeholder substitutions only.

// translation is a translated body.
type translation struct {
	content    string
	embed      *Embed
	deleteCall bool
	// roles are the allowed roles: the role allow-list's, narrowed by each {require} (Carl
	// enforces all of them); restricted says whether any applies.
	roles      []snowflake.ID
	restricted bool
	translated []string
	review     []string
}

// translate translates content and embed (nil: none) with v's roles and channels; wl are the
// role allow-list's roles (nil: no allow-list).
func translate(content string, embed *Embed, wl []snowflake.ID, v *env) translation {
	t := &translation{embed: embed, roles: wl, restricted: wl != nil}
	if embed != nil {
		t.embedTexts()
	}
	pieces := carl.Split(content)
	t.unclosed(pieces)
	commands := slices.ContainsFunc(pieces, func(p carl.Piece) bool { return p.Block && carl.IsCommand(carl.Parse(p.Text)) })
	var b strings.Builder
	for i := 0; i < len(pieces); i++ {
		p := pieces[i]
		if !p.Block {
			b.WriteString(p.Text)
			continue
		}
		leading := strings.TrimSpace(strings.ReplaceAll(b.String(), carl.Removed, "")) == ""
		out, drop := t.block(p.Text, v, leading, commands)
		b.WriteString(out)
		if drop && i+1 < len(pieces) && !pieces[i+1].Block {
			// the reply-target mention's separator: "{target(mention)}, text"
			pieces[i+1].Text = strings.TrimLeft(strings.TrimPrefix(strings.TrimLeft(pieces[i+1].Text, " "), ","), " ")
		}
	}
	t.content = carl.Tidy(b.String())
	t.translated, t.review = dedupe(t.translated), dedupe(t.review)
	return t.result()
}

func (t *translation) result() translation { return *t }

// block translates one top-level block of the body: its replacement, and whether it was a
// leading reply-target mention whose separator goes too.
func (t *translation) block(text string, v *env, leading, commands bool) (string, bool) {
	b := carl.Parse(text)
	if gone, sep := t.drops(b, leading, commands); gone {
		return carl.Removed, sep
	}
	if l, ok := carl.RoleListOf(b); ok && l.Kind == carl.KindRequire {
		if t.require(l, v) {
			return carl.Removed, false
		}
		return text, false
	}
	if b.LName == "embed" && b.HasParam {
		if t.embedBlock(b) {
			return carl.Removed, false
		}
		return text, false
	}
	if out, ok := t.substitute(b); ok {
		return out, false
	}
	t.review = append(t.review, carl.Reason(b))
	return text, false
}

// drops reports whether b goes whole as a native feature or a no-op ({delete}, {=():}, the
// reply-target mention, {override} without a command block), and whether it was a leading
// mention whose separator goes too.
func (t *translation) drops(b carl.Block, leading, commands bool) (gone, sep bool) {
	var note string
	switch {
	case carl.IsEmptyAssignment(b):
		note = "{=():}: no-op, dropped"
	case b.LName == "override" && b.Bare() && !commands:
		note = "{override}: no-op without a command block, dropped"
	case carl.IsDelete(b):
		t.deleteCall = true
		note = "{delete}: Delete command message"
	case carl.IsReplyPing(b):
		note = "reply-target mention: dropped (reply ping)"
	case leading && carl.IsLeadingTargetMention(b):
		note, sep = "reply-target mention: dropped (reply ping)", true
	default:
		return false, false
	}
	t.translated = append(t.translated, note)
	return true, sep
}

// embedTexts runs the substitutions over the embed's texts and links.
func (t *translation) embedTexts() {
	e := t.embed
	sub := func(s *string) { *s = t.inline(*s) }
	sub(&e.Title)
	sub(&e.Description)
	sub(&e.URL)
	for i := range e.Fields {
		sub(&e.Fields[i].Name)
		sub(&e.Fields[i].Value)
	}
	if e.Author != nil {
		sub(&e.Author.Name)
		sub(&e.Author.URL)
		sub(&e.Author.IconURL)
	}
	if e.Footer != nil {
		sub(&e.Footer.Text)
		sub(&e.Footer.IconURL)
	}
	if e.Image != nil {
		sub(&e.Image.URL)
	}
	if e.Thumbnail != nil {
		sub(&e.Thumbnail.URL)
	}
}

// inline is s with the substitutions made, every other block kept and a review reason.
func (t *translation) inline(s string) string {
	var b strings.Builder
	pieces := carl.Split(s)
	t.unclosed(pieces)
	for _, p := range pieces {
		if !p.Block {
			b.WriteString(p.Text)
			continue
		}
		bl := carl.Parse(p.Text)
		if out, ok := t.substitute(bl); ok {
			b.WriteString(out)
			continue
		}
		t.review = append(t.review, carl.Reason(bl))
		b.WriteString(p.Text)
	}
	return b.String()
}

// textBlock is a block on one line, without another in it.
var textBlock = regexp.MustCompile(`\{[^{}\n]+\}`)

// unclosed notes the blocks in pieces' text, which a "{" never closed before them made text: kei-kun
// reads its placeholders there all the same. Its first five, which it fills in any tag, are taken out
// before looking, so a block around one ("{if({args}==a):…}") counts.
func (t *translation) unclosed(pieces []carl.Piece) {
	first := strings.NewReplacer("{user}", "", "{mention}", "", "{channel}", "", "{args}", "", "{avatar}", "")
	for _, p := range pieces {
		if p.Block {
			continue
		}
		for _, s := range textBlock.FindAllString(first.Replace(p.Text), -1) {
			t.review = append(t.review, carl.Reason(carl.Parse(s)))
		}
	}
}

// substitute is the kei-kun placeholder for a Carl variable with one, and true; a kei-kun
// placeholder stays.
func (t *translation) substitute(b carl.Block) (string, bool) {
	if b.LName == "strf" && !b.HasParam {
		format, ok := tagdate.FromStrftime(b.Payload)
		if !ok {
			return "", false
		}
		to := "{date:" + format + "}"
		t.translated = append(t.translated, "{strf:"+b.Payload+"} → "+to)
		return to, true
	}
	if b.HasPayload {
		return "", false
	}
	key := b.LName
	if b.HasParam {
		key += "(" + strings.ToLower(strings.TrimSpace(b.Param)) + ")"
	}
	to, ok := map[string]string{
		"user": "{user}", "mention": "{mention}", "channel": "{channel}", "args": "{args}",
		"user(name)": "{user}", "user(mention)": "{mention}", "user(icon)": "{avatar}", "user(avatar)": "{avatar}",
		"target": "{user}", "target(name)": "{user}", "target(user)": "{user}",
		"target(icon)": "{avatar}", "target(avatar)": "{avatar}",
		"channel(mention)": "{channel}", "message": "{args}", "args(1)": "{args}", "1": "{args}",
	}[key]
	if !ok {
		return "", false
	}
	if from := "{" + key + "}"; from != to {
		note := from + " → " + to
		if strings.HasPrefix(key, "target") {
			note += " (the caller: Carl's target without a mention)"
		}
		t.translated = append(t.translated, note)
	}
	return to, true
}

// hexColor is an embed color in hex.
var hexColor = regexp.MustCompile(`^#?([0-9a-fA-F]{6}|[0-9a-fA-F]{3})$`)

// require turns {require(message):role,…} into allowed roles (carl.Server.Roles), narrowing the
// roles already allowed (the allow-list, an earlier {require}): Carl enforces every one. A channel
// or an unknown entry is a review reason; the block goes once at least one role resolved (the tag
// is then only stricter than Carl's), and stays with a review reason when none is left.
func (t *translation) require(l carl.RoleList, v *env) bool {
	got, unresolved := v.Roles(l.Items)
	for _, u := range unresolved {
		t.review = append(t.review, "{require}: "+u)
	}
	if len(got) == 0 {
		t.review = append(t.review, "{require}: no role resolved, kept")
		return false
	}
	if t.restricted {
		got = slices.DeleteFunc(got, func(id snowflake.ID) bool { return !slices.Contains(t.roles, id) })
		if len(got) == 0 {
			t.review = append(t.review, "{require}: no role also allowed by the role allow-list, kept")
			return false
		}
	}
	t.roles, t.restricted = got, true
	t.translated = append(t.translated, "{require}: allowed roles")
	if l.Message != "" {
		t.translated = append(t.translated, "{require} message dropped")
	}
	return true
}

// embedBlock applies {embed(color|title|description|url):value} with a plain value to the
// embed, starting one when the tag has none. It
// reports whether the block goes; one it can't apply stays with a review reason.
func (t *translation) embedBlock(b carl.Block) bool {
	attr := strings.ToLower(strings.TrimSpace(b.Param))
	set := embedSetter(attr, b.Payload)
	switch {
	case set == nil:
		t.review = append(t.review, "{embed("+attr+")}: no equivalent")
		return false
	case t.embed == nil:
		// Carl's attribute blocks build an embed of their own.
		t.embed = &Embed{}
	}
	set(t.embed)
	t.translated = append(t.translated, "{embed("+attr+")}: embed "+attr)
	return true
}

// embedSetter is what {embed(attr):payload} sets: a color in hex, a title or description without
// blocks, an http(s) link (or none); nil for anything else.
func embedSetter(attr, payload string) func(*Embed) {
	value := strings.TrimSpace(payload)
	plain := !strings.ContainsAny(value, "{}")
	switch {
	case attr == "color" && hexColor.MatchString(value):
		hex := strings.TrimPrefix(value, "#")
		if len(hex) == 3 {
			hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
		}
		n, err := strconv.ParseInt(hex, 16, 32)
		if err != nil {
			return nil
		}
		return func(e *Embed) { e.Color = int(n) }
	case attr == "title" && plain:
		return func(e *Embed) { e.Title = payload }
	case attr == "description" && plain:
		return func(e *Embed) { e.Description = payload }
	case attr == "url" && plain && !strings.Contains(value, " ") &&
		(value == "" || strings.HasPrefix(strings.ToLower(value), "http")):
		return func(e *Embed) { e.URL = value }
	}
	return nil
}
