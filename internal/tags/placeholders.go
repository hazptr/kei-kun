package tags

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/tags/tagdate"
	"github.com/hazptr/kei-kun/internal/tagtext"
)

// The placeholders a body and its embed may use (ADR 0016); any other brace text is sent as
// written. Those after phAvatar came later (ADR 0016 §5): a tag flagged for
// review doesn't read them (filler.asWritten), as its text was written before they meant anything.
const (
	phUser    = "{user}"
	phMention = "{mention}"
	phChannel = "{channel}"
	phArgs    = "{args}"
	phAvatar  = "{avatar}" // the caller's avatar link

	// {date} is today; {date:format} is it in a format (tagdate), other text after the colon stays as written.
	openDate = "{date:"
	// {args:text} is {args} with a default for a call without arguments; {args_url} and
	// {args_url:text} are the same, encoded for a link; {random:a|b|c} is one of its choices.
	openArgs    = "{args:"
	phArgsURL   = "{args_url}"
	openArgsURL = "{args_url:"
	openRandom  = "{random:"
)

// maxArgsURL is the most of {args_url}, in encoded characters: a search never needs more, and
// encoding makes a text up to twelve times as long.
const maxArgsURL = 500

// placeholder is a placeholder, or a {random:…} that may lack a second choice or a {date:…} of no
// format. A default, a choice and a format are one line without braces, so nothing nests.
var placeholder = regexp.MustCompile(`\{(?:user|mention|channel|avatar|date(?::[^{}\n]*)?|args(?:_url)?(?::[^{}\n]*)?|random:[^{}\n]*)\}`)

// argsDefault is {args} with a default.
var argsDefault = regexp.MustCompile(`\{args:[^{}\n]*\}`)

// argsInHost is a link whose host the arguments write, through a placeholder {args} doesn't cover.
var argsInHost = regexp.MustCompile(`(?i)https?://[^\s/?#]*\{args(?:_url|:)`)

// renderer renders tags: the clock behind {date} and the choice behind {random:…}.
type renderer struct {
	now  func() time.Time
	pick func(n int) int // a number in [0, n)
}

// filler fills the placeholders of one use.
type filler struct {
	renderer
	who   tagtext.Caller
	at    time.Time // when, the same for every date of the use
	typed string    // the arguments
	args  string    // the arguments as {args} shows them
	// asWritten leaves all but the first five placeholders as written: the tag needs review.
	asWritten bool
	link      bool // the text is a link, whole: nothing in it is Markdown (unmask)
	plain     bool // the text shows no Markdown: an embed's author or footer
}

// fill is s with its placeholders filled in one pass (text a placeholder brings in is never read
// again), and the same with {user} left in (tagtext.Answer.Template).
func (f *filler) fill(s string) (text, template string) {
	var t, tpl strings.Builder
	end := 0
	for _, at := range placeholder.FindAllStringIndex(s, -1) {
		token := s[at[0]:at[1]]
		t.WriteString(s[end:at[0]])
		out := f.value(token, t.String())
		tpl.WriteString(s[end:at[0]])
		t.WriteString(out)
		if token == phUser {
			out = token
		}
		tpl.WriteString(out)
		end = at[1]
	}
	t.WriteString(s[end:])
	tpl.WriteString(s[end:])
	return t.String(), tpl.String()
}

// text is fill's text.
func (f *filler) text(s string) string {
	out, _ := f.fill(s)
	return out
}

// linkText is text for an embed's link.
func (f *filler) linkText(s string) string {
	g := *f
	g.link = true
	return g.text(s)
}

// plainText is text for an embed's author and footer.
func (f *filler) plainText(s string) string {
	g := *f
	g.plain = true
	return g.text(s)
}

// value is what token becomes after the text before; token itself where it isn't read.
func (f *filler) value(token, before string) string {
	switch token {
	case phUser:
		return f.user()
	case phMention:
		return f.who.Mention
	case phChannel:
		return f.who.Channel
	case phAvatar:
		return f.who.Avatar
	case phArgs:
		return f.args
	}
	if f.asWritten {
		return token
	}
	inner := strings.TrimSuffix(token, "}")
	switch {
	case strings.HasPrefix(token, "{date"):
		return f.date(token)
	case token == phArgsURL:
		return encodeArgs(f.typed)
	case strings.HasPrefix(token, openArgsURL):
		if f.typed == "" {
			return encodeArgs(strings.TrimSpace(strings.TrimPrefix(inner, openArgsURL)))
		}
		return encodeArgs(f.typed)
	case strings.HasPrefix(token, openArgs):
		if f.typed == "" {
			return strings.TrimSpace(strings.TrimPrefix(inner, openArgs))
		}
		if f.link {
			return f.args
		}
		return unmask(f.args, before)
	}
	choices := strings.Split(strings.TrimPrefix(inner, openRandom), "|")
	if len(choices) < 2 {
		return token
	}
	return strings.TrimSpace(choices[f.pick(len(choices))])
}

// user is the caller's name, escaped where the text shows Markdown.
func (f *filler) user() string {
	if f.plain {
		return f.who.Name
	}
	return discordfmt.Escape(f.who.Name)
}

// date is what {date} or a {date:format} becomes; token itself without a format there is.
func (f *filler) date(token string) string {
	format, ok := strings.CutPrefix(strings.TrimSuffix(token, "}"), openDate)
	if !ok {
		format = tagdate.Default
	}
	if out, ok := tagdate.Text(format, f.at, f.plain); ok {
		return out
	}
	return token
}

// unmask is s, its brackets escaped when it holds an address, so no [text](address) that s opens,
// closes or both hides where it leads. A bracket already escaped, by s or by a backslash the text
// before ends in, stays. {args} doesn't: it shows the arguments as typed, as it did before.
func unmask(s, before string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	var b strings.Builder
	escaped := (len(before)-len(strings.TrimRight(before, `\`)))%2 == 1
	for _, r := range s {
		if (r == '[' || r == ']') && !escaped {
			b.WriteByte('\\')
		}
		escaped = r == '\\' && !escaped
		b.WriteRune(r)
	}
	return b.String()
}

// encodeArgs is s percent-encoded for any part of a link, whole characters up to maxArgsURL.
// Everything but ASCII letters, digits, "-" and "." is encoded, "_" and "~" (which a link may
// hold) included: they are Markdown.
func encodeArgs(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for _, r := range s {
		var enc []byte
		for _, c := range []byte(string(r)) {
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' {
				enc = append(enc, c)
			} else {
				enc = append(enc, '%', hex[c>>4], hex[c&15])
			}
		}
		if b.Len()+len(enc) > maxArgsURL {
			break
		}
		b.Write(enc)
	}
	return b.String()
}

// linksArgs reports whether the arguments typed bring a link into content through {args}, with or
// without a default.
func linksArgs(content, typed string, asWritten bool) bool {
	return (strings.Contains(content, phArgs) || !asWritten && argsDefault.MatchString(content)) && reply.HasLink(typed)
}

// newAddresses are the Discord addresses of text, what content became, that content doesn't hold:
// those of a channel or message aside, which show no card.
func newAddresses(text, content string) []string {
	return slices.DeleteFunc(discordfmt.Addresses(text), func(a string) bool {
		return strings.Contains(content, a) || channelAddress.MatchString(a)
	})
}

var channelAddress = regexp.MustCompile(`(?i)^discord(?:app)?\.com/channels/`)

// word is a link, in <…> or not, or a run without white space.
var word = regexp.MustCompile(`(?i)<?https?://[^\s<>]+>?|[^\s<]+`)

// breakAddresses is text with addresses broken up, out of their <…>: Discord shows an invite's card
// for a link in <…> too, and with the message's embeds suppressed.
func breakAddresses(text string, addresses []string) string {
	return word.ReplaceAllStringFunc(text, func(w string) string {
		if !slices.ContainsFunc(addresses, func(a string) bool { return strings.Contains(w, a) }) {
			return w
		}
		if inner, ok := strings.CutPrefix(w, "<"); ok {
			w = strings.TrimSuffix(inner, ">")
		}
		return discordfmt.Defuse(w)
	})
}

// withoutFirst is s without the first five placeholders.
func withoutFirst(s string) string {
	return strings.NewReplacer(phUser, "", phMention, "", phChannel, "", phArgs, "", phAvatar, "").Replace(s)
}
