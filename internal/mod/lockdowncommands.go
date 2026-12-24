package mod

import (
	"errors"
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// /lockdown start, its preview's Lock, and /lockdown end.

// lockdownCommand is /lockdown start [for] [reason] and /lockdown end, under mod.lockdown.
func (m *Module) lockdownCommand() core.Command {
	sub := func(name string, desc core.Msg, opts ...discord.ApplicationCommandOption) discord.ApplicationCommandOption {
		return discord.ApplicationCommandOptionSubCommand{
			Name: name, Description: desc.English(), DescriptionLocalizations: m.describe(desc), Options: opts,
		}
	}
	const start, end = "/" + cmdLockdown + "/" + subStart, "/" + cmdLockdown + "/" + subEnd
	return core.Command{
		Create: discord.SlashCommandCreate{
			Name: cmdLockdown, Description: msgCmdLockdown().English(), DescriptionLocalizations: m.describe(msgCmdLockdown()),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				sub(subStart, msgCmdLockdownStart(),
					m.stringOption(optDuration, msgOptLockdownFor(minLock, maxLock), maxDurationText),
					m.stringOption(optReason, msgOptReason(), cases.MaxReason)),
				sub(subEnd, msgCmdLockdownEnd()),
			},
		},
		Caps: map[string]core.CapID{start: CapLockdown, end: CapLockdown},
		Mount: func(r handler.Router) {
			r.SlashCommand(start, m.slashLockdownStart)
			r.SlashCommand(end, m.slashLockdownEnd)
		},
	}
}

// slashLockdownStart answers /lockdown start with how many channels it would lock, and Lock.
func (m *Module) slashLockdownStart(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	const cmd = cmdLockdown + " " + subStart
	a, err := m.commandActor(e)
	if err != nil {
		return fmt.Errorf("/%s: %w", cmd, err)
	}
	var (
		ask     lockdownAsk
		refusal core.Msg
	)
	if ask.length, ask.reason, refusal = lockTerms(data.String(optDuration), data.String(optReason)); refused(refusal) {
		return m.runPrepared(e, cmd, Prepared{}, refusal, nil)
	}
	if err = e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /%s: %w", cmd, err)
	}
	s, refusal, err := m.previewLockdown(e.Ctx)
	if err != nil || refused(refusal) {
		return m.runDeferred(e, cmd, Prepared{}, refusal, err)
	}
	mu := m.lockdownPreview(m.locales.ForInteraction(e.ApplicationCommandInteraction), a, e.Channel().ID(), ask, s)
	if _, err = e.UpdateInteractionResponse(mu); err != nil {
		return fmt.Errorf("answer /%s: %w", cmd, err)
	}
	return nil
}

// lockdownPreview is the message asking a whether to do s, which ask asks for; its Lock takes it.
func (m *Module) lockdownPreview(p *i18n.Printer, a Actor, channel snowflake.ID, ask lockdownAsk, s lockdownScope) discord.MessageUpdate {
	ask.version = s.version()
	silenced := ""
	if m.silences(a.Member) {
		silenced = "yes"
	}
	token := m.lockdowns.put(a.Member.UserID, channel, ask, m.now())
	return discord.NewMessageUpdate().WithContent(p.Text(msgLockdownAsk(s.count(), s.already, len(s.lacking), silenced))).
		WithAllowedMentions(&discord.AllowedMentions{}).
		AddActionRow(discord.NewDangerButton(p.Text(msgLockdownLock()), "/mod/lockdown/"+token))
}

// lockdownButton is a preview's Lock, purgeButton's way. When the lockdown would lock other channels by
// now, it asks again.
func (m *Module) lockdownButton(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	a, err := m.memberActor(e.Member())
	if err != nil {
		return fmt.Errorf("lockdown button: %w", err)
	}
	pr := m.locales.ForInteraction(e.ComponentInteraction)
	ask, ok := m.lockdowns.take(e.Vars["token"], a.Member.UserID, e.Channel().ID(), m.now())
	if !ok {
		return answer(e.CreateMessage, ephemeral(pr.Text(msgExpired())), "answer lockdown button")
	}
	if err = e.UpdateMessage(discord.NewMessageUpdate().ClearComponents()); err != nil {
		return fmt.Errorf("answer lockdown button: %w", err)
	}
	var mu discord.MessageUpdate
	msg, err := m.deferredAnswer(e.Ctx, cmdLockdown, m.startLockdown(a, ask), core.Msg{}, nil)
	if errors.Is(err, errLockdownChanged) {
		var s lockdownScope
		if s, msg, err = m.previewLockdown(e.Ctx); err == nil && !refused(msg) {
			mu = m.lockdownPreview(pr, a, e.Channel().ID(), ask, s)
		}
	}
	if err != nil {
		return err
	}
	if refused(msg) {
		mu = discord.NewMessageUpdate().WithContent(pr.Text(msg)).WithAllowedMentions(&discord.AllowedMentions{})
	}
	ctx, cancel := bookkeeping(e.Ctx)
	defer cancel()
	if _, err = e.UpdateInteractionResponse(mu, rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("answer lockdown button: %w", err)
	}
	return nil
}

// slashLockdownEnd answers /lockdown end, which asks nothing back.
func (m *Module) slashLockdownEnd(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.commandActor(e)
	return m.runPrepared(e, cmdLockdown+" "+subEnd, m.stopLockdown(a, anyLockdown), core.Msg{}, err)
}
