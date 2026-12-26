package emoji

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/answer"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/posthere"
)

const (
	// cmdTop is the command's name.
	cmdTop = "emojis"
	// maxTop is how many emoji it lists: with the longest names and numbers they fit one message.
	maxTop = 15
)

// topCommand is /emojis, for everyone.
func (m *Module) topCommand() core.Command {
	msg, path := msgCmdTop(), "/"+cmdTop
	return core.Command{
		Create: discord.SlashCommandCreate{
			Name: cmdTop, Description: msg.English(), DescriptionLocalizations: m.locales.Descriptions(msg),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Caps:  map[string]core.CapID{path: core.Public},
		Mount: func(r handler.Router) { r.SlashCommand(path, m.slashTop) },
	}
}

// slashTop answers /emojis: the most used emoji to the member alone, with Post here. One bounded read, so it
// doesn't defer.
func (m *Module) slashTop(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	p, now := m.locales.ForInteraction(e.ApplicationCommandInteraction), m.now()
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	sums, err := m.useStore.since(ctx, now)
	if err != nil {
		return fmt.Errorf("/emojis: %w", err)
	}
	top := m.mostUsed(sums.byEmoji)
	if len(top) == 0 {
		return answer.Text(e.CreateMessage, p.Text(msgTopNone()), "answer /emojis")
	}
	mc := discord.MessageCreate{Content: topText(p, top, sums.since, now), AllowedMentions: &discord.AllowedMentions{}}
	if err := m.postHere.Answer(e, posthere.Private, mc); err != nil {
		return fmt.Errorf("answer /emojis: %w", err)
	}
	return nil
}

// usedEmoji is one of the server's emoji and its uses.
type usedEmoji struct {
	discord.Emoji
	uses int64
}

// mostUsed are the maxTop most used of the server's emoji, by name among equals. It leaves out what not everyone
// can use: an emoji limited to roles, and one Discord has disabled since the server lost boosts.
func (m *Module) mostUsed(uses map[snowflake.ID]int64) []usedEmoji {
	var out []usedEmoji
	for id, n := range uses {
		if e, ok := m.caches.Emoji(m.guild, id); ok && n > 0 && len(e.Roles) == 0 && e.Available {
			out = append(out, usedEmoji{e, n})
		}
	}
	slices.SortFunc(out, func(x, y usedEmoji) int {
		return cmp.Or(cmp.Compare(y.uses, x.uses), cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), cmp.Compare(x.ID, y.ID))
	})
	return out[:min(len(out), maxTop)]
}

// topText is the answer: the emoji with their uses, over which days, and since when they are counted until all
// of those days were.
func topText(p *i18n.Printer, top []usedEmoji, since day, now time.Time) string {
	lines := []string{p.Text(msgTopTitle())}
	for i, e := range top {
		lines = append(lines, p.Text(msgTopRow(i+1, mention(e.Emoji), int(e.uses))))
	}
	lines = append(lines, p.Text(msgTopNote(UseDays)))
	if since > firstUseDay(now) {
		// Noon, so that it is the same date in nearly every time zone Discord shows it in.
		lines = append(lines, p.Text(msgTopSince(fmt.Sprintf("<t:%d:D>", since.date().Add(12*time.Hour).Unix()))))
	}
	return strings.Join(lines, "\n")
}
