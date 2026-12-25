package emoji

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// The input parser (ADR 0022 §3), pure: what an add names, from typed text (/emoji add, the
// dashboard's Paste), a message's content (Add emoji) or a value a client sent back (a modal's
// custom ID or select value, the dashboard's ref). Every one is parsed by the same fixed
// patterns, whatever surface it came from.

const (
	// maxAdd is how many emoji one call adds (§3).
	maxAdd = 10
	// maxPick is how many a message offers to pick from (§6, a select's limit).
	maxPick = 25
	// minName and maxName bound an emoji's name (Discord's).
	minName, maxName = MinName, MaxName
	// maxQuoted cuts input quoted back in a refusal.
	maxQuoted = 40
)

// Kind is where an add's image comes from.
type Kind string

const (
	// KindDiscord is a custom emoji: <:name:id>, <a:name:id> or its Discord CDN link.
	KindDiscord Kind = "discord"
	// KindAttachment is a file: a Discord attachment (/emoji upload) or the dashboard's upload.
	KindAttachment Kind = "attachment"
	// KindVote is a suggestion of a vote that is over, its image stored.
	KindVote Kind = "vote"
	// Kind7TV is a 7TV emote: 7tv:<id> (autocomplete, the Add button), its page or CDN link.
	Kind7TV Kind = Source7TV
	// KindBTTV is a BetterTTV emote: its page or CDN link.
	KindBTTV Kind = SourceBTTV
)

// Candidate is one emoji named by input.
type Candidate struct {
	Kind Kind
	// ID is the custom emoji's.
	ID snowflake.ID
	// Ref is a 7TV or BTTV emote's ID (sevenTVID, bttvID).
	Ref string
	// Animated is the input's say (the a prefix, a .gif link, ?animated=true): it chooses which
	// renditions are tried, never the slot, which the bytes decide (§3). A 7TV emote's
	// comes from its emote(id) read.
	Animated bool
	// Name is the default name: the emoji's own, or the one a link carries (?name=); else "" (a 7TV
	// emote's comes from its read).
	Name string
}

// key tells candidates apart: the kind and the ID.
func (c Candidate) key() string {
	if c.Ref != "" {
		return string(c.Kind) + ":" + c.Ref
	}
	return string(c.Kind) + ":" + c.ID.String()
}

// sevenTVID matches a 7TV emote ID: a ULID (Crockford base32) or the older 24-hex form.
func sevenTVID() *regexp.Regexp {
	return regexp.MustCompile(`^(?:[0-9A-HJKMNP-TV-Z]{26}|[0-9a-f]{24})$`)
}

// bttvID matches a BTTV emote ID: 24 hex digits.
func bttvID() *regexp.Regexp {
	return regexp.MustCompile(`^[0-9a-f]{24}$`)
}

// SevenTVValue is a 7TV emote as an autocomplete choice's value: "7tv:<id>".
func SevenTVValue(id string) string { return Source7TV + ":" + id }

// ParseSevenTV reads a 7TV emote ID from an autocomplete value ("7tv:<id>"), a custom ID's part
// or the dashboard's ref (the bare ID), as untrusted input.
func ParseSevenTV(v string) (string, bool) {
	v = strings.TrimPrefix(v, Source7TV+":")
	return v, sevenTVID().MatchString(v)
}

// emojiRef matches a custom emoji in a message: as Discord writes it, or its Discord CDN link, bare
// or as a masked link, which is how modified clients send emoji the account can't use.
func emojiRef() *regexp.Regexp {
	return regexp.MustCompile(`<(a?):(\w{1,32}):(\d{1,20})>` +
		`|(?:\[[^\[\]\n]*\]\()?<?(https://(?:cdn\.discordapp\.com|media\.discordapp\.net)/emojis/\d{1,20}\.\w+(?:\?[\w%.~=&+-]*)?)>?\)?`)
}

// cdnPath matches the path of a custom emoji on Discord's CDN.
func cdnPath() *regexp.Regexp {
	return regexp.MustCompile(`^/emojis/(\d{1,20})\.(webp|png|gif|jpg|jpeg|avif)$`)
}

// Parse reads typed text: up to maxAdd custom emoji (distinct by ID, in order; their links too when
// they carry a name), or one emoji link. A refusal is a non-zero Msg.
func Parse(text string) ([]Candidate, core.Msg) {
	refs := emojiRef()
	var out []Candidate
	seen := map[string]bool{}
	nameless := false
	rest := refs.ReplaceAllStringFunc(text, func(ref string) string {
		m := refs.FindStringSubmatch(ref)
		c, ok := refCandidate(m)
		if !ok && m[4] != "" {
			return ref // quoted back below
		}
		if ok && !seen[c.key()] {
			seen[c.key()] = true
			out = append(out, c)
			nameless = nameless || c.Name == ""
		}
		return " "
	})
	for _, f := range strings.Fields(rest) {
		c, ok := linkCandidate(f)
		if !ok {
			return nil, msgUnrecognised(core.Quoted(cut(f)))
		}
		if !seen[c.key()] {
			seen[c.key()] = true
			out = append(out, c)
		}
	}
	switch {
	case len(out) == 0:
		return nil, msgNoInput()
	case (nameless || strings.TrimSpace(rest) != "") && len(out) > 1:
		return nil, msgOneLink()
	case len(out) > maxAdd:
		return nil, msgTooMany(maxAdd)
	}
	return out, core.Msg{}
}

// MessageEmoji are the custom emoji in content, distinct by ID in order, at most maxPick (the
// message command's choice), their CDN links included; one without a name is offered as emoji_<id>.
func MessageEmoji(contents ...string) []Candidate {
	refs := emojiRef()
	var out []Candidate
	seen := map[snowflake.ID]bool{}
	for _, content := range contents {
		for _, m := range refs.FindAllStringSubmatch(content, -1) {
			c, ok := refCandidate(m)
			if !ok || seen[c.ID] {
				continue
			}
			if c.Name == "" {
				c.Name = "emoji_" + c.ID.String()
			}
			seen[c.ID] = true
			out = append(out, c)
			if len(out) == maxPick {
				return out
			}
		}
	}
	return out
}

// refCandidate is the candidate of an emojiRef match.
func refCandidate(m []string) (Candidate, bool) {
	if m[4] != "" {
		return linkCandidate(m[4])
	}
	id, err := snowflake.Parse(m[3])
	if err != nil || id == 0 {
		return Candidate{}, false
	}
	return Candidate{Kind: KindDiscord, ID: id, Animated: m[1] == "a", Name: m[2]}, true
}

// linkCandidate reads an emoji link: https, no port or user info, and one of the fixed hosts and
// paths (§3): a custom emoji on Discord's CDN (/emojis/<id>.<ext>; a .gif link or
// ?animated=true says animated, ?name= is its name), a 7TV emote's page or CDN file, a BTTV emote's page or CDN file.
func linkCandidate(raw string) (Candidate, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return Candidate{}, false
	}
	switch u.Host {
	case "cdn.discordapp.com", "media.discordapp.net":
	case "7tv.app", "cdn.7tv.app":
		return sourceLink(Kind7TV, u, sevenTVPage(), sevenTVFile())
	case "betterttv.com", "cdn.betterttv.net":
		return sourceLink(KindBTTV, u, bttvPage(), bttvFile())
	default:
		return Candidate{}, false
	}
	m := cdnPath().FindStringSubmatch(u.Path)
	if m == nil {
		return Candidate{}, false
	}
	id, err := snowflake.Parse(m[1])
	if err != nil || id == 0 {
		return Candidate{}, false
	}
	q := u.Query()
	name, _, _ := strings.Cut(q.Get("name"), "~") // clients number emoji of the same name: cat~1
	if name = CleanName(name); !ValidName(name) {
		name = ""
	}
	return Candidate{Kind: KindDiscord, ID: id, Animated: m[2] == "gif" || q.Get("animated") == "true", Name: name}, true
}

// The 7TV and BTTV link paths: an emote's page and its CDN files; the first group is the ID.
func sevenTVPage() *regexp.Regexp { return regexp.MustCompile(`^/emotes/([0-9A-Za-z]{24,26})/?$`) }

func sevenTVFile() *regexp.Regexp {
	return regexp.MustCompile(`^/emote/([0-9A-Za-z]{24,26})/[1-4]x(?:_static)?\.(?:webp|avif|gif|png)$`)
}

func bttvPage() *regexp.Regexp { return regexp.MustCompile(`^/emotes/([0-9a-f]{24})/?$`) }

func bttvFile() *regexp.Regexp {
	return regexp.MustCompile(`^/emote/([0-9a-f]{24})/[123]x(?:\.(?:webp|png|gif))?$`)
}

// sourceLink is a 7TV or BTTV link's candidate: the page path on the site's host, the file
// path on its CDN, the ID checked by the source's own pattern. The name comes from the 7TV read;
// a BTTV link has none.
func sourceLink(k Kind, u *url.URL, page, file *regexp.Regexp) (Candidate, bool) {
	re := page
	if strings.HasPrefix(u.Host, "cdn.") {
		re = file
	}
	m := re.FindStringSubmatch(u.Path)
	if m == nil {
		return Candidate{}, false
	}
	valid := bttvID()
	if k == Kind7TV {
		valid = sevenTVID()
	}
	if !valid.MatchString(m[1]) {
		return Candidate{}, false
	}
	return Candidate{Kind: k, Ref: m[1], Animated: k == KindBTTV && strings.HasSuffix(u.Path, ".gif")}, true
}

// PickValue is a candidate as a select option's value or a modal's custom ID part:
// "<a|s>:<id>:<name>". The name is the emoji's, already [A-Za-z0-9_].
func PickValue(c Candidate) string {
	return animFlag(c.Animated) + ":" + c.ID.String() + ":" + c.Name
}

// ParsePick reads a PickValue back, as untrusted as any input: a flag, a snowflake and a name
// of the emoji tag's characters.
func ParsePick(v string) (Candidate, bool) {
	flag, rest, ok := strings.Cut(v, ":")
	if !ok {
		return Candidate{}, false
	}
	idText, name, ok := strings.Cut(rest, ":")
	if !ok {
		return Candidate{}, false
	}
	return discordCandidate(flag, idText, name)
}

// discordCandidate is a custom emoji named by its parts: the "a"/"s" flag, the ID and its
// name (empty allowed: a link's).
func discordCandidate(flag, idText, name string) (Candidate, bool) {
	if flag != "a" && flag != "s" || len(name) > maxName || strings.ContainsFunc(name, notNameChar) {
		return Candidate{}, false
	}
	if idText == "" || len(idText) > 20 || strings.ContainsFunc(idText, func(r rune) bool { return r < '0' || r > '9' }) {
		return Candidate{}, false
	}
	id, err := snowflake.Parse(idText)
	if err != nil || id == 0 {
		return Candidate{}, false
	}
	return Candidate{Kind: KindDiscord, ID: id, Animated: flag == "a", Name: name}, true
}

func animFlag(animated bool) string {
	if animated {
		return "a"
	}
	return "s"
}

// notNameChar reports a character an emoji name can't hold.
func notNameChar(r rune) bool {
	return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_'
}

// CleanName is a default name with every character outside [A-Za-z0-9_] dropped (§3).
func CleanName(s string) string {
	return strings.Map(func(r rune) rune {
		if notNameChar(r) {
			return -1
		}
		return r
	}, s)
}

// ValidName reports whether s is a name Discord takes: 2–32 of [A-Za-z0-9_].
func ValidName(s string) bool {
	return len(s) >= minName && len(s) <= maxName && !strings.ContainsFunc(s, notNameChar)
}

// cut is s cut for quoting back, at most maxQuoted runes.
func cut(s string) string {
	if r := []rune(s); len(r) > maxQuoted {
		return string(r[:maxQuoted-1]) + "…"
	}
	return s
}
