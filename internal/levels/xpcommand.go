package levels

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
)

// /xp's command and option names.
const (
	cmdXP     = "xp"
	optAmount = "amount"
	optReason = "reason"
)

// xpAnswerTimeout bounds sending /xp's answer, which has its own time: the change may have spent the
// interaction's.
const xpAnswerTimeout = 10 * time.Second

// xpCommand is /xp set, add and remove <member> <amount> <reason>, under levels.xp.
func (m *Module) xpCommand() core.Command {
	guildOnly := []discord.InteractionContextType{discord.InteractionContextTypeGuild}
	most, minReason, maxReason := int(MaxXP), 1, MaxXPReason
	sub := func(op XPOp, desc core.Msg, least int) discord.ApplicationCommandOption {
		return discord.ApplicationCommandOptionSubCommand{
			Name: string(op), Description: desc.English(), DescriptionLocalizations: m.locales.Descriptions(desc),
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionUser{
					Name: optMember, Description: msgOptXpMember().English(),
					DescriptionLocalizations: m.locales.Descriptions(msgOptXpMember()), Required: true,
				},
				discord.ApplicationCommandOptionInt{
					Name: optAmount, Description: msgOptAmount().English(),
					DescriptionLocalizations: m.locales.Descriptions(msgOptAmount()), Required: true, MinValue: &least, MaxValue: &most,
				},
				discord.ApplicationCommandOptionString{
					Name: optReason, Description: msgOptReason().English(),
					DescriptionLocalizations: m.locales.Descriptions(msgOptReason()), Required: true, MinLength: &minReason, MaxLength: &maxReason,
				},
			},
		}
	}
	ops := []XPOp{XPSet, XPAdd, XPRemove}
	caps := make(map[string]core.CapID, len(ops))
	for _, op := range ops {
		caps["/"+cmdXP+"/"+string(op)] = CapXP
	}
	return core.Command{
		Create: discord.SlashCommandCreate{
			Name: cmdXP, Description: msgCmdXp().English(), DescriptionLocalizations: m.locales.Descriptions(msgCmdXp()),
			Contexts: guildOnly, Options: []discord.ApplicationCommandOption{
				sub(XPSet, msgCmdXpSet(), 0), sub(XPAdd, msgCmdXpAdd(), 1), sub(XPRemove, msgCmdXpRemove(), 1),
			},
		},
		Caps: caps,
		Mount: func(r handler.Router) {
			for _, op := range ops {
				r.SlashCommand("/"+cmdXP+"/"+string(op),
					func(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
						return m.slashXP(op, data, e)
					})
			}
		},
	}
}

// slashXP answers /xp <op>, ephemerally: a refusal at once, else deferred, since the unsaved XP is
// written first.
func (m *Module) slashXP(op XPOp, data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	looked := m.mono()
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	user := data.User(optMember)
	_, in := data.OptMember(optMember)
	amount, reason := int64(data.Int(optAmount)), strings.TrimSpace(data.String(optReason))
	_, refusal := xpRefusal(op, amount, reason)
	if user.Bot || user.System {
		refusal = msgBot()
	}
	if refusal.ID != "" {
		return answer(e, ephemeralText(p.Text(refusal)), "refuse /xp")
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /xp: %w", err)
	}
	got, err := m.changeXP(e.Ctx, &xpEdit{
		user: user.ID, actor: e.User().ID, inServer: in, looked: looked, op: op, amount: amount, reason: reason,
		via: XPViaCommand, request: e.ID().String(),
	})
	var msg core.Msg
	switch {
	case err == nil:
		from, to := Level(got.old), Level(got.new)
		msg = msgXpChanged(int(got.old), int(got.new), from, to)
		if from == to {
			msg = msgXpChangedWithin(int(got.old), int(got.new), to)
		}
	case errors.Is(err, errXPSame):
		msg = msgXpSame()
	case errors.Is(err, errXPUnsaved):
		m.log.WarnContext(e.Ctx, "xp not changed", slog.Any("err", err))
		msg = msgXpUnsaved()
	default:
		m.log.ErrorContext(e.Ctx, "xp change unknown", slog.Uint64("user", uint64(user.ID)), slog.Any("err", err))
		msg = msgXpUnknown()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.Ctx), xpAnswerTimeout)
	defer cancel()
	if _, err := e.UpdateInteractionResponse(discord.NewMessageUpdate().WithContent(p.Text(msg)).
		WithAllowedMentions(&discord.AllowedMentions{}), rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("answer /xp: %w", err)
	}
	return nil
}
