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
)

// Candidate is one emoji named by input.
type Candidate struct {
	Kind Kind
	// ID is the custom emoji's.
	ID snowflake.ID
	// Animated is the input's say (the a prefix, a .gif link, ?animated=true): it chooses which
	// renditions are tried, never the slot, which the bytes decide (§3 step 5).
	Animated bool
	// Name is the default name: the emoji's own; "" for a link, which has none.
	Name string
}

// emojiTag matches a custom emoji as Discord writes it in a message.
func emojiTag() *regexp.Regexp {
	return regexp.MustCompile(`<(a?):(\w{1,32}):(\d{1,20})>`)
}

// cdnPath matches the path of a custom emoji on Discord's CDN.
func cdnPath() *regexp.Regexp {
	return regexp.MustCompile(`^/emojis/(\d{1,20})\.(webp|png|gif|jpg|jpeg|avif)$`)
}

// Parse reads typed text: up to maxAdd custom emoji (distinct by ID, in order), or one emoji
// link. A refusal is a non-zero Msg.
func Parse(text string) ([]Candidate, core.Msg) {
	tags := emojiTag()
	var out []Candidate
	seen := map[snowflake.ID]bool{}
	rest := tags.ReplaceAllStringFunc(text, func(tag string) string {
		if c, ok := tagCandidate(tags.FindStringSubmatch(tag)); ok && !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
		return " "
	})
	for _, f := range strings.Fields(rest) {
		c, ok := linkCandidate(f)
		if !ok {
			return nil, msgUnrecognised(core.Quoted(cut(f)))
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	links := len(strings.Fields(rest))
	switch {
	case len(out) == 0:
		return nil, msgNoInput()
	case links > 0 && len(out) > 1:
		return nil, msgOneLink()
	case len(out) > maxAdd:
		return nil, msgTooMany(maxAdd)
	}
	return out, core.Msg{}
}

// MessageEmoji are the custom emoji in content, distinct by ID in order, at most maxPick (the
// message command's choice; links in a message aren't read).
func MessageEmoji(contents ...string) []Candidate {
	tags := emojiTag()
	var out []Candidate
	seen := map[snowflake.ID]bool{}
	for _, content := range contents {
		for _, m := range tags.FindAllStringSubmatch(content, -1) {
			c, ok := tagCandidate(m)
			if !ok || seen[c.ID] {
				continue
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

// tagCandidate is the candidate of an emojiTag match.
func tagCandidate(m []string) (Candidate, bool) {
	if len(m) != 4 {
		return Candidate{}, false
	}
	id, err := snowflake.Parse(m[3])
	if err != nil || id == 0 {
		return Candidate{}, false
	}
	return Candidate{Kind: KindDiscord, ID: id, Animated: m[1] == "a", Name: m[2]}, true
}

// linkCandidate reads a link to a custom emoji on Discord's CDN: https, the host exactly
// cdn.discordapp.com or media.discordapp.net, no port or user info, the path /emojis/<id>.<ext>.
// A .gif link or ?animated=true says animated.
func linkCandidate(raw string) (Candidate, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" ||
		(u.Host != "cdn.discordapp.com" && u.Host != "media.discordapp.net") {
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
	return Candidate{Kind: KindDiscord, ID: id, Animated: m[2] == "gif" || u.Query().Get("animated") == "true"}, true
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

// CleanName is a default name with every character outside [A-Za-z0-9_] dropped (§3 step 1).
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
