package i18n

import (
	"strings"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/language"
)

// DiscordTag is the catalog tag for one of Discord's client locales: English and Spanish
// variants share one catalog, Norwegian is Bokmål, Chinese is by script. A hand-written table,
// so it is reviewed rather than guessed by a matcher; false for a code Discord doesn't list.
func DiscordTag(l discord.Locale) (language.Tag, bool) {
	var tag string
	switch l {
	case discord.LocaleEnglishUS, discord.LocaleEnglishGB:
		tag = "en"
	case discord.LocaleSpanishES, discord.LocaleSpanishLATAM:
		tag = "es"
	case discord.LocalePortugueseBR:
		tag = "pt-BR"
	case discord.LocaleNorwegian:
		tag = "nb"
	case discord.LocaleChineseCN:
		tag = "zh-Hans"
	case discord.LocaleChineseTW:
		tag = "zh-Hant"
	case discord.LocaleSwedish:
		tag = "sv"
	case discord.LocaleBulgarian, discord.LocaleCroatian, discord.LocaleCzech, discord.LocaleDanish,
		discord.LocaleDutch, discord.LocaleFinnish, discord.LocaleFrench, discord.LocaleGerman,
		discord.LocaleGreek, discord.LocaleHindi, discord.LocaleHungarian, discord.LocaleIndonesian,
		discord.LocaleItalian, discord.LocaleJapanese, discord.LocaleKorean, discord.LocaleLithuanian,
		discord.LocalePolish, discord.LocaleRomanian, discord.LocaleRussian, discord.LocaleThai,
		discord.LocaleTurkish, discord.LocaleUkrainian, discord.LocaleVietnamese:
		tag = string(l) // already a bare language code
	default:
		return language.Und, false
	}
	return language.Make(tag), true
}

// Match is the shipped locale for tag: the first shipped of tag and the tags made by dropping
// its last subtag one at a time ("de-CH-1996", "de-CH", "de"), where a tag that has an alias
// ("zh-TW" → "zh-Hant", "no" → "nb") is followed by the alias rather than by a shorter tag. A
// script subtag is never dropped, so "zh-Hant" doesn't fall back to a "zh" written in the other
// script; extensions and private use are ignored. False when none is shipped. No likely
// subtags, no distance matching: the rules stay reviewable.
func (c *Catalog) Match(tag language.Tag) (language.Tag, bool) {
	for _, cand := range candidates(tag) {
		if _, ok := c.byTag[cand]; ok {
			return language.Make(cand), true
		}
	}
	return language.Und, false
}

// candidates are the tags Match tries for tag, in order.
func candidates(tag language.Tag) []string {
	parts := strings.Split(tag.String(), "-")
	for i, p := range parts {
		if i > 0 && len(p) == 1 { // a singleton starts an extension or private use
			parts = parts[:i]
			break
		}
	}
	var out []string
	for {
		cur := strings.Join(parts, "-")
		out = append(out, cur)
		if a, ok := alias(cur); ok {
			parts = strings.Split(a, "-")
			continue
		}
		if len(parts) == 1 || isScript(parts[len(parts)-1]) {
			return out
		}
		parts = parts[:len(parts)-1]
	}
}

// alias is the catalog tag a tag stands for: Chinese by region to its script, Norwegian to
// Bokmål. No alias maps to a tag that has one.
func alias(tag string) (string, bool) {
	switch tag {
	case "zh-CN", "zh-SG":
		return "zh-Hans", true
	case "zh-TW", "zh-HK", "zh-MO":
		return "zh-Hant", true
	case "no":
		return "nb", true
	}
	return "", false
}

// isScript reports whether a subtag is a script: four letters.
func isScript(subtag string) bool {
	return len(subtag) == 4 && strings.IndexFunc(subtag, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) < 0
}

// MatchDiscord is the shipped locale for a Discord client locale: its DiscordTag, matched.
func (c *Catalog) MatchDiscord(l discord.Locale) (language.Tag, bool) {
	tag, ok := DiscordTag(l)
	if !ok {
		return language.Und, false
	}
	return c.Match(tag)
}
