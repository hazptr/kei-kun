package quotes

import (
	"context"
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/answer"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// buttonRemove answers Remove, for the quoted member and who quoted them. It is stored that the quote is
// to be deleted, and the job does it at once, or as soon as Discord lets it.
func (m *Module) buttonRemove(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	var ids [3]snowflake.ID
	for i, name := range []string{"message", "author", "by"} {
		id, err := snowflake.Parse(e.Vars[name])
		if err != nil {
			return fmt.Errorf("remove a quote: %w", err)
		}
		ids[i] = id
	}
	o := original{message: ids[0], channel: e.Message.ChannelID, author: ids[1], by: ids[2]}
	p, user := m.locales.ForInteraction(e.ComponentInteraction), e.User().ID
	if user != o.author && user != o.by {
		return answer.Text(e.CreateMessage, p.Text(core.MsgNotAllowed()), "answer Remove")
	}
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	if err := m.db.remove(ctx, e.Message.ID, o); err != nil {
		return err
	}
	m.woken.Signal()
	mc := answer.Private(p.Text(msgRemoved()))
	if user != o.by { // quoted by someone else
		mc.Components = []discord.LayoutComponent{refuseButton(p)}
	}
	return answer.Send(e.CreateMessage, mc, "answer Remove")
}

func refuseButton(p *i18n.Printer) discord.ActionRowComponent {
	return discord.NewActionRow(discord.NewSecondaryButton(p.Text(msgButtonRefuse()), "/"+Name+refusePath))
}

func allowButton(p *i18n.Printer) discord.ActionRowComponent {
	return discord.NewActionRow(discord.NewSecondaryButton(p.Text(msgButtonAllow()), "/"+Name+allowPath))
}

// standing is whether others can quote a member, with the button to change it.
func standing(p *i18n.Printer, refuses bool) (text string, button discord.ActionRowComponent) {
	if refuses {
		return p.Text(msgRefused()), allowButton(p)
	}
	return p.Text(msgAllowed()), refuseButton(p)
}

// slashQuotes answers /quotes: whether others can quote its user.
func (m *Module) slashQuotes(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	refuses, err := m.db.refuses(ctx, e.User().ID)
	if err != nil {
		return err
	}
	text, button := standing(m.locales.ForInteraction(e.ApplicationCommandInteraction), refuses)
	mc := answer.Private(text)
	mc.Components = []discord.LayoutComponent{button}
	return answer.Send(e.CreateMessage, mc, "answer /quotes")
}

// buttonRefuse answers Don't quote me: others can't quote its user any more, and what they quoted goes.
func (m *Module) buttonRefuse(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return m.change(e, true, m.db.refuse)
}

// buttonAllow answers Allow quotes.
func (m *Module) buttonAllow(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return m.change(e, false, m.db.allow)
}

// change stores whether e's user refuses quotes, and shows that in place of what the button was under.
func (m *Module) change(e *handler.ComponentEvent, refuses bool, store func(ctx context.Context, member snowflake.ID) error) error {
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	if err := store(ctx, e.User().ID); err != nil {
		return err
	}
	m.woken.Signal()
	text, button := standing(m.locales.ForInteraction(e.ComponentInteraction), refuses)
	mu := answer.Edited(text)
	mu.Components = &[]discord.LayoutComponent{button}
	if err := e.UpdateMessage(mu); err != nil {
		return fmt.Errorf("answer the switch of /%s: %w", cmdQuotes, err)
	}
	return nil
}
