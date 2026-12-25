package mod

import (
	"errors"
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/answer"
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
	return answer.Edit(e.UpdateInteractionResponse, mu, "answer /"+cmd)
}

// lockdownPreview is the message asking a whether to do s, which ask asks for; its Lock takes it.
func (m *Module) lockdownPreview(p *i18n.Printer, a Actor, channel snowflake.ID, ask lockdownAsk, s lockdownScope) discord.MessageUpdate {
	ask.version = s.version()
	silenced := ""
	if m.silences(a.Member) {
		silenced = "yes"
	}
	token := m.lockdowns.put(a.Member.UserID, channel, ask, m.now())
	return answer.Edited(p.Text(msgLockdownAsk(s.count(), s.already, len(s.lacking), silenced))).
		AddActionRow(discord.NewDangerButton(p.Text(msgLockdownLock()), "/mod/lockdown/"+token))
}

// lockdownButton is a preview's Lock (pressPreview). When the lockdown would lock other channels by now, it
// asks again.
func (m *Module) lockdownButton(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return pressPreview(m, e, &m.lockdowns, "lockdown button", func(p *i18n.Printer, a Actor, ask lockdownAsk) (discord.MessageUpdate, error) {
		msg, err := m.deferredAnswer(e.Ctx, cmdLockdown, m.startLockdown(a, ask), core.Msg{}, nil)
		if errors.Is(err, errLockdownChanged) {
			var s lockdownScope
			if s, msg, err = m.previewLockdown(e.Ctx); err == nil && !refused(msg) {
				return m.lockdownPreview(p, a, e.Channel().ID(), ask, s), nil
			}
		}
		return answer.Edited(p.Text(msg)), err
	})
}

// slashLockdownEnd answers /lockdown end, which asks nothing back.
func (m *Module) slashLockdownEnd(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.commandActor(e)
	return m.runPrepared(e, cmdLockdown+" "+subEnd, m.stopLockdown(a, anyLockdown), core.Msg{}, err)
}
