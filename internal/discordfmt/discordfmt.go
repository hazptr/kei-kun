// Package discordfmt formats text for Discord messages and embeds: escaping, code blocks,
// truncation, user lines, timestamps and the colours every log uses.
package discordfmt

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/unicode/norm"
)

// Embed colours.
const (
	ColorRed    = 0xE74C3C
	ColorOrange = 0xE67E22
	ColorYellow = 0xF1C40F
	ColorGreen  = 0x2ECC71
	ColorBlue   = 0x3498DB
	ColorPurple = 0x9B59B6
	ColorGrey   = 0x95A5A6
)

// Truncate cuts s to at most n runes, marking the cut; n <= 0 gives "". A cut never splits a
// user, role or channel mention, custom emoji or timestamp (<@id>, <@!id>, <@&id>, <#id>,
// <:name:id>, <a:name:id>, <t:unix:R>) of up to 100 runes: it moves to before it, so the text
// never shows half an ID.
func Truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := n - 1
	if start, ok := tokenAround(r, cut); ok {
		cut = start
	}
	return string(r[:cut]) + "…"
}

// CutCharacters is the first n characters of s, a character and its combining marks counting as one, and "…"
// right after a cut. It is for text shown outside Discord: markup may be split.
func CutCharacters(s string, n int) string {
	end := 0
	for range n {
		if end == len(s) {
			return s
		}
		end += norm.NFC.NextBoundaryInString(s[end:], true)
	}
	if end == len(s) {
		return s
	}
	return strings.TrimRightFunc(s[:end], unicode.IsSpace) + "…"
}

// maxToken bounds how far a markup token (<@id>, <t:unix:R>, <a:name:id>, ...) can reach.
const maxToken = 100

// tokenAround reports whether cut falls inside a markup token of r, and where it starts. A
// token is "<" followed by "@", "#", ":", "a:" or "t:" and closed by ">" with no whitespace or
// "<" in between.
func tokenAround(r []rune, cut int) (int, bool) {
	for start := cut - 1; start >= 0 && cut-start < maxToken; start-- {
		switch r[start] {
		case '>', ' ', '\n', '\t':
			return 0, false
		case '<':
			if !tokenOpens(r[start+1:]) {
				return 0, false
			}
			for end := cut; end < len(r) && end-start < maxToken; end++ {
				switch r[end] {
				case '>':
					return start, true
				case '<', ' ', '\n', '\t':
					return 0, false
				}
			}
			return 0, false
		}
	}
	return 0, false
}

func tokenOpens(r []rune) bool {
	if len(r) == 0 {
		return false
	}
	switch r[0] {
	case '@', '#', ':':
		return true
	case 'a', 't':
		return len(r) > 1 && r[1] == ':'
	}
	return false
}

// Quote renders user text inside a code block, safe against breaking out of it: no run of
// three backticks survives, so the text can't close the block.
func Quote(s string, limit int) string {
	if s == "" {
		return "*(no text)*"
	}
	// One pass leaves a run where a broken fence meets the next backtick ("````" becomes
	// "`\u200b```"), so repeat until none is left.
	for strings.Contains(s, "```") {
		s = strings.ReplaceAll(s, "```", "`\u200b``")
	}
	return "```\n" + Truncate(s, limit-8) + "\n```"
}

// Escape backslash-escapes Discord's markdown characters in s, the backslash itself and the
// brackets of a masked link included, and the markers that only count at the start of a line
// (headings "#", subtext "-#", lists "-" and "1."), so s shows as typed.
func Escape(s string) string {
	lines := strings.Split(EscapeInline(s), "\n")
	for i, l := range lines {
		lines[i] = escapeLineStart(l)
	}
	return strings.Join(lines, "\n")
}

// EscapeInline is Escape without the line-start markers: for text placed after other text on a
// line, where "#", "-" and "1." have no meaning and an escape would only add a backslash.
func EscapeInline(s string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, ">", `\>`,
		"[", `\[`, "]", `\]`).Replace(s)
}

// escapedChannel is a channel mention as Escape leaves it: its ">" escaped, so it no longer links.
var escapedChannel = regexp.MustCompile(`<#(\d+)\\>`)

// EscapeText is Escape with channel mentions kept whole ("<#ID>", that form only), so they link; they
// ping nobody. For a case's reason, which staff write.
func EscapeText(s string) string { return escapedChannel.ReplaceAllString(Escape(s), "<#$1>") }

// escapeLineStart escapes a heading, subtext or list marker at the start of line, after any
// indentation.
func escapeLineStart(line string) string {
	rest := strings.TrimLeft(line, " \t")
	indent := line[:len(line)-len(rest)]
	if strings.HasPrefix(rest, "#") || strings.HasPrefix(rest, "-") {
		return indent + `\` + rest
	}
	digits := len(rest) - len(strings.TrimLeft(rest, "0123456789"))
	if digits > 0 && strings.HasPrefix(rest[digits:], ".") {
		return indent + rest[:digits] + `\` + rest[digits:]
	}
	return line
}

// Invisible reports what Plain strips: control (Cc), format (Cf) and line and paragraph
// separators (Zl, Zp), except the zero-width joiner and non-joiner that emoji and some scripts
// need.
func Invisible(r rune) bool {
	if r == '\u200c' || r == '\u200d' {
		return false
	}
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// Plain is the text rule for one line of text from outside the bot (a name, a title, a label):
// valid UTF-8, whitespace (tabs and line breaks included) collapsed to single spaces, Invisible
// characters stripped, trimmed. So the text can't start a line of its own (a heading, a forged
// row), reorder what follows it (bidirectional overrides) or hide characters.
func Plain(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case Invisible(r):
			return -1
		default:
			return r
		}
	}, strings.ToValidUTF8(s, "\uFFFD"))
	return strings.Join(strings.Fields(s), " ")
}

// UserLine is a user's mention, escaped name (if known) and ID.
func UserLine(id snowflake.ID, name string) string {
	if name == "" {
		return fmt.Sprintf("<@%d> (`%d`)", id, id)
	}
	return fmt.Sprintf("<@%d> %s (`%d`)", id, Escape(name), id)
}

// Relative is Discord's relative timestamp markup.
func Relative(t time.Time) string { return fmt.Sprintf("<t:%d:R>", t.Unix()) }

// Full is Discord's long date-time markup.
func Full(t time.Time) string { return fmt.Sprintf("<t:%d:f>", t.Unix()) }

// Date is t as Discord shows a date, in each reader's language and time zone.
func Date(t time.Time) string { return fmt.Sprintf("<t:%d:D>", t.Unix()) }

// ChannelURL links a channel; discord.MessageURL links a message.
func ChannelURL(guild, channel snowflake.ID) string {
	return fmt.Sprintf("https://discord.com/channels/%d/%d", guild, channel)
}

// Units is s's length in UTF-16 code units, what Discord's limits count: a character outside
// the BMP is two.
func Units(s string) int {
	n := 0
	for _, c := range s {
		n += utf16.RuneLen(c)
	}
	return n
}

// Cut is esc(s) in at most room UTF-16 units: whole when it fits, else esc of the longest prefix
// whose escape fits with "…" after it, each character escaped on its own so an escape stays with
// its character. The cut moves back before combining marks and joiners so it doesn't split a
// character from its accent or an emoji sequence (an approximation of grapheme boundaries).
func Cut(s string, room int, esc func(string) string) string {
	if out := esc(s); Units(out) <= room {
		return out
	}
	if room <= 0 {
		return ""
	}
	rs := []rune(s)
	pieces := make([]string, 0, len(rs))
	used := 0
	for _, c := range rs {
		e := esc(string(c))
		if used+Units(e)+1 > room {
			break
		}
		pieces = append(pieces, e)
		used += Units(e)
	}
	n := len(pieces)
	for n > 0 && n < len(rs) && (joins(rs[n]) || rs[n-1] == zwj) {
		n--
	}
	return strings.Join(pieces[:n], "") + "…"
}

// zwj is the zero-width joiner, which ties emoji into one.
const zwj = '\u200d'

// joins reports whether c attaches to the character before it: a combining mark (variation
// selectors included), an emoji modifier or the zero-width joiner.
func joins(c rune) bool {
	return c == zwj || unicode.Is(unicode.M, c) || (c >= 0x1F3FB && c <= 0x1F3FF)
}

// Defuse breaks @everyone and @here with a zero-width space after the "@", and every URL scheme
// with one after its ":", so no URL in text from outside the bot links: Discord's link pattern
// needs "://" whole (a zero-width space after it isn't whitespace to Discord, so the link would
// still match). Apply it before escaping, so no backslash lands inside.
//
// Discord also links its own addresses without a scheme ("discord.gg/x"), so those get one after
// their dot.
func Defuse(s string) string {
	s = strings.NewReplacer("@everyone", "@\u200beveryone", "@here", "@\u200bhere", "://", ":\u200b//").Replace(s)
	return bareInvite.ReplaceAllString(s, "${1}.\u200b${2}")
}

// bareInvite matches the start of a Discord address that works without a scheme: an invite, a gift,
// a server template.
var bareInvite = regexp.MustCompile(`(?i)(discord(?:app)?)\.((?:gg|gift|new|com)/)`)

// bareAddress is bareInvite to the address's end.
var bareAddress = regexp.MustCompile(bareInvite.String() + `[^\s<>]*`)

// Addresses are the Discord addresses in s, from "discord" on, a scheme or subdomain before it or
// not: the ones Discord may show a card for, an invite's most of all.
func Addresses(s string) []string { return bareAddress.FindAllString(s, -1) }

// Inline is text from outside the bot (a title from GitHub, a repository name) for the middle of
// a line: one line by the text rule (Plain: no line breaks, so no heading or forged line, no
// bidirectional overrides or other invisible characters), defused (Defuse), and Discord's
// markdown escaped (EscapeInline), so a mention (<@id>, <@&id>) loses its closing ">" to an
// escape and doesn't render. Embeds never ping; this keeps the text from even looking like a
// mention or a link.
func Inline(s string) string { return EscapeInline(Defuse(Plain(s))) }

// SafeLink is u when a message may use it as a markdown link's target, else "": it starts with
// prefix (an https origin and path, such as "https://github.com/"), has something after it, is
// at most maxBytes long, and what follows prefix is letters, digits and "-._/" only, so it can't
// break out of the link or point anywhere else.
func SafeLink(u, prefix string, maxBytes int) string {
	path, ok := strings.CutPrefix(u, prefix)
	if !ok || path == "" || len(u) > maxBytes {
		return ""
	}
	for i := range len(path) {
		switch c := path[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '.', c == '_', c == '/':
		default:
			return ""
		}
	}
	return u
}
