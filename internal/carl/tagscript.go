package carl

import (
	"strings"
)

// TagScript, as far as the imports read it: a text is runs of text and top-level blocks
// ("{name(param):payload}", braces balanced); a block's name, parameter and payload; the blocks
// the imports turn into their own features ({delete}, the role lists, the reply-target mention,
// the no-ops) and, for any other, the reason it stays as written for review.

// Piece is a run of text or one top-level block.
type Piece struct {
	Text  string
	Block bool
}

// Split cuts s into text and top-level blocks; a "{" never closed is text.
func Split(s string) []Piece {
	var out []Piece
	start, depth, open := 0, 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			if depth == 0 {
				open = i
			}
			depth++
		case '}':
			if depth == 0 {
				continue
			}
			depth--
			if depth == 0 {
				if open > start {
					out = append(out, Piece{Text: s[start:open]})
				}
				out = append(out, Piece{Text: s[open : i+1], Block: true})
				start = i + 1
			}
		}
	}
	if start < len(s) {
		out = append(out, Piece{Text: s[start:]})
	}
	return out
}

// Block is a parsed block, {Name(Param):Payload}; LName is the name trimmed and lower case.
type Block struct {
	Name, LName, Param, Payload string
	HasParam, HasPayload        bool
}

// Bare reports whether b has neither a parameter nor a payload.
func (b Block) Bare() bool { return !b.HasParam && !b.HasPayload }

// Parse reads a block's text ("{…}") into its name, parameter and payload; nesting in the
// parameter is kept whole. A name holding a block ({rule{num}}) or text after the parameter make
// the whole the name.
func Parse(text string) Block {
	in := text[1 : len(text)-1]
	var b Block
	i := 0
	for i < len(in) && in[i] != '(' && in[i] != ':' {
		if in[i] == '{' {
			b.Name, b.LName = in, strings.ToLower(in)
			return b
		}
		i++
	}
	b.Name = in[:i]
	if i < len(in) && in[i] == '(' {
		j := closing(in, i)
		if j < 0 {
			b.Name, b.LName = in, strings.ToLower(in)
			return b
		}
		b.Param, b.HasParam = in[i+1:j], true
		i = j + 1
	}
	if i < len(in) && in[i] == ':' {
		b.Payload, b.HasPayload = in[i+1:], true
	} else if i < len(in) {
		b.Name = in
	}
	b.LName = strings.ToLower(strings.TrimSpace(b.Name))
	return b
}

// closing is the index of the ")" closing the "(" at in[open], nesting counted; -1 for none.
func closing(in string, open int) int {
	depth := 0
	for j := open; j < len(in); j++ {
		switch in[j] {
		case '(', '{':
			depth++
		case ')', '}':
			depth--
		}
		if depth == 0 {
			return j
		}
	}
	return -1
}

// SplitTop splits s at sep outside braces and parentheses.
func SplitTop(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{', '(':
			depth++
		case '}', ')':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// IsDelete reports whether b is {delete} (or {del}): delete the invoking message.
func IsDelete(b Block) bool {
	return (b.LName == "delete" || b.LName == "del") && b.Bare()
}

// IsEmptyAssignment reports whether b is {=():} (or another assignment of nothing): a no-op.
func IsEmptyAssignment(b Block) bool {
	return Assignment(b.LName) && b.Param == "" && b.Payload == ""
}

// Assignment reports whether name is a variable assignment block's.
func Assignment(name string) bool {
	return name == "=" || name == "assign" || name == "let" || name == "var"
}

// Role list kinds: who may use the tag or trigger, and who may not.
const (
	KindRequire   = "require"
	KindBlacklist = "blacklist"
)

// RoleList is a {require(message):a,b} or {blacklist(message):a,b} block: its kind, the
// message Carl answers a refused member with ("" none), and its entries (roles or channels, by
// mention, ID or name; resolved with Server.Roles), trimmed, empty ones left out.
type RoleList struct {
	Kind    string
	Message string
	Items   []string
}

// RoleListOf reads b as a role list; false for any other block.
func RoleListOf(b Block) (RoleList, bool) {
	if b.LName != KindRequire && b.LName != KindBlacklist {
		return RoleList{}, false
	}
	l := RoleList{Kind: b.LName, Message: strings.TrimSpace(b.Param)}
	for _, item := range SplitTop(b.Payload, ',') {
		if item = strings.TrimSpace(item); item != "" {
			l.Items = append(l.Items, item)
		}
	}
	return l, true
}

// IsReplyPing reports whether b is the reply-target mention idiom: {if(cond):then} where cond
// compares {user(id)} and {target(id)} with !=, then mentions the target (<@{target(id)}>,
// <@!…> or {target(mention)}) with at most punctuation and spaces around, and there is no else.
// It pings the member a reply answers, which the imports' own reply ping does.
func IsReplyPing(b Block) bool {
	if b.LName != "if" {
		return false
	}
	sides := strings.Split(b.Param, "!=")
	if len(sides) != 2 || strings.Contains(b.Param, "==") {
		return false
	}
	pair := strings.ToLower(strings.TrimSpace(sides[0])) + "!=" + strings.ToLower(strings.TrimSpace(sides[1]))
	if pair != "{user(id)}!={target(id)}" && pair != "{target(id)}!={user(id)}" {
		return false
	}
	parts := SplitTop(b.Payload, '|')
	if len(parts) > 2 || len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
		return false
	}
	then := strings.ToLower(strings.Trim(parts[0], " \t\r\n,.:;!"))
	return then == "<@{target(id)}>" || then == "<@!{target(id)}>" || then == "{target(mention)}"
}

// IsLeadingTargetMention reports whether b is {target(mention)}: at a text's start, the other
// form of the reply-target mention.
func IsLeadingTargetMention(b Block) bool {
	return b.LName == "target" && strings.EqualFold(b.Param, "mention") && !b.HasPayload
}

// IsCommand reports whether b runs a Carl command ({command}, {cmd}, {c}).
func IsCommand(b Block) bool {
	return b.LName == "command" || b.LName == "cmd" || b.LName == "c" || b.LName == "cmdadmin"
}

// Reason is why a block kept as written needs review, in a few words.
func Reason(b Block) string {
	switch b.LName {
	case "if", "any", "or", "all", "and", "break", "short", "shortcircuit":
		return "{" + b.LName + "}: conditional logic"
	case "random", "rand", "#", "50", "5050", "?":
		return "{random}: random choice"
	case "range", "rangef":
		return "{range}: random number"
	case "=", "assign", "let", "var":
		return "variables"
	case "command", "cmd", "c", "cmdadmin":
		return "{command}: runs a Carl command"
	case "strf", "timedelta", "td":
		return "{" + b.LName + "}: time formatting"
	case "blacklist":
		return "{blacklist}: no equivalent"
	case "override":
		return "{override}: no equivalent"
	}
	head := "{" + b.Name
	if b.HasParam {
		head += "(" + b.Param + ")"
	}
	head += "}"
	if r := []rune(head); len(r) > 40 {
		head = string(r[:39]) + "…"
	}
	return head + ": no equivalent"
}

// Removed marks where a dropped block stood in a translated text, so Tidy drops a line it left
// empty.
const Removed = "\x00"

// Tidy drops the lines dropped blocks left empty, the Removed marks, runs of blank lines and the
// white space around the whole.
func Tidy(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		bare := strings.ReplaceAll(l, Removed, "")
		if strings.Contains(l, Removed) {
			if strings.TrimSpace(bare) == "" {
				continue
			}
			bare = strings.TrimRight(bare, " \t\r")
		}
		if bare == "" && len(out) > 0 && out[len(out)-1] == "" {
			continue
		}
		out = append(out, bare)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
