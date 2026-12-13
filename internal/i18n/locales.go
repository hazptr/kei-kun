package i18n

import (
	"net/http"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
)

// Locales picks the printer for each reader of the server's text (ADR 0007 §2): every output
// takes exactly one of ForInteraction, ForServer and ForRequest, and command descriptions
// Descriptions. A printer is built per output, never cached, so a change of shared.locale
// applies from the next output on. Create it with NewLocales; safe for concurrent use.
type Locales struct {
	c      *Catalog
	shared core.Source[core.Shared]
}

// NewLocales is the locale picker over c, with the server locale read from shared's Locale
// at each call (a tag the manifest lists; "" or one it doesn't is skipped, so the chain goes on
// to English).
func NewLocales(c *Catalog, shared core.Source[core.Shared]) *Locales {
	return &Locales{c: c, shared: shared}
}

// server is the server locale's tag; und when shared.locale is empty.
func (l *Locales) server() language.Tag {
	return language.Make(l.shared.Current().Locale)
}

// ForServer is the printer of text everyone may read: non-ephemeral replies and edits of a
// message others see, channel, log and alert posts, DMs not answering the recipient's own
// interaction, and text rendered once and stored (audit-log and case reasons): the server
// locale, then English.
func (l *Locales) ForServer() *Printer {
	return l.c.Printer(l.server())
}

// ForInteraction is the printer of text only the interaction's user reads: ephemeral replies,
// follow-ups and edits, modals, autocomplete choices, and a DM sent because of the recipient's
// own interaction. Its chain is the interaction's Discord
// locale (DiscordTag, then Match), the server locale, then English; a Discord code outside
// DiscordTag's table, or none, starts the chain at the server locale. Discord's codes are
// never stored.
func (l *Locales) ForInteraction(i discord.Interaction) *Printer {
	if tag, ok := DiscordTag(i.Locale()); ok {
		return l.c.Printer(tag, l.server())
	}
	return l.c.Printer(l.server())
}

// ForRequest is the printer of a dashboard request: the shipped locales its Accept-Language
// header names (AcceptLanguage), in its order, then the server locale, then English. The
// pseudo-locale is never picked.
func (l *Locales) ForRequest(r *http.Request) *Printer {
	return l.c.Printer(append(AcceptLanguage(r.Header.Get("Accept-Language")), l.server())...)
}

// Descriptions are m's localisations for a command, option or choice description
// (DescriptionLocalizations, NameLocalizations): m rendered for each of Discord's client
// locales whose catalog (DiscordTag, then Match) has m itself and isn't English, which is
// Discord's default. Nil when none has it, and for a core.Literal.
func (l *Locales) Descriptions(m core.Msg) map[discord.Locale]string {
	if m.ID == "" {
		return nil
	}
	var out map[discord.Locale]string
	for code := range discord.Locales {
		tag, ok := l.c.MatchDiscord(code)
		if !ok || tag == language.English {
			continue
		}
		if _, has := l.c.byTag[tag.String()].byID[string(m.ID)]; !has {
			continue
		}
		if out == nil {
			out = map[discord.Locale]string{}
		}
		out[code] = l.c.Printer(tag).Text(m)
	}
	return out
}
