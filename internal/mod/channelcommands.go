package mod

import (
	"context"
	"fmt"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
)

// /purge, Purge to here, their preview's Delete, /slowmode, /lock and /unlock; /lockdown is
// lockdowncommands.go's.

// purgeCommandTimeout bounds a purge's interaction: reading up to maxScan messages, then commandWait.
const purgeCommandTimeout = time.Minute

// maxEdgeText is the longest message link or ID an option takes.
const maxEdgeText = 150

// channelCommands are /purge, /slowmode, /lock, /unlock and /lockdown.
func (m *Module) channelCommands() []core.Command {
	low, high := 1, MaxPurge
	member := m.userOption(optMember, msgOptPurgeMember())
	member.Required = false
	only := m.stringOption(optOnly, msgOptPurgeOnly(), 0)
	only.MaxLength = nil
	for _, c := range []struct {
		value string
		name  core.Msg
	}{{OnlyBots, msgChoiceBots()}, {OnlyLinks, msgChoiceLinks()}, {OnlyAttachments, msgChoiceAttachments()}} {
		only.Choices = append(only.Choices, discord.ApplicationCommandOptionChoiceString{
			Name: c.name.English(), NameLocalizations: m.describe(c.name), Value: c.value,
		})
	}
	purge := m.command(cmdPurge, msgCmdPurge(), CapPurge, m.slashPurge,
		discord.ApplicationCommandOptionInt{
			Name: optCount, Description: msgOptPurgeCount().English(), DescriptionLocalizations: m.describe(msgOptPurgeCount()),
			MinValue: &low, MaxValue: &high,
		},
		member, only, m.stringOption(optContains, msgOptPurgeContains(), MaxContains),
		m.stringOption(optBefore, msgOptPurgeBefore(), maxEdgeText), m.stringOption(optAfter, msgOptPurgeAfter(), maxEdgeText))
	purge.Timeout = purgeCommandTimeout
	delay := m.stringOption(optDelay, msgOptSlowmodeDelay(maxSlowmode), maxDurationText)
	delay.Required = true
	kinds := []discord.ChannelType{
		discord.ChannelTypeGuildText, discord.ChannelTypeGuildForum, discord.ChannelTypeGuildMedia, discord.ChannelTypeGuildVoice,
		discord.ChannelTypeGuildStageVoice, discord.ChannelTypeGuildNewsThread, discord.ChannelTypeGuildPublicThread,
		discord.ChannelTypeGuildPrivateThread,
	}
	lockKinds := append([]discord.ChannelType{discord.ChannelTypeGuildNews}, kinds...)
	unlock := m.command(cmdUnlock, msgCmdUnlock(), CapChannels, m.slashUnlock, m.channelOption(msgOptLockChannel(), lockKinds))
	return []core.Command{
		purge,
		m.command(cmdSlowmode, msgCmdSlowmode(), CapChannels, m.slashSlowmode, delay, m.channelOption(msgOptSlowmodeChannel(), kinds)),
		m.command(cmdLock, msgCmdLock(), CapChannels, m.slashLock,
			m.stringOption(optDuration, msgOptLockFor(minLock, maxLock), maxDurationText),
			m.stringOption(optReason, msgOptReason(), cases.MaxReason),
			m.channelOption(msgOptLockChannel(), lockKinds)),
		unlock,
		m.lockdownCommand(),
	}
}

// channelOption is the optional channel a command is for, of one of kinds.
func (m *Module) channelOption(desc core.Msg, kinds []discord.ChannelType) discord.ApplicationCommandOptionChannel {
	return discord.ApplicationCommandOptionChannel{
		Name: optChannel, Description: desc.English(), DescriptionLocalizations: m.describe(desc), ChannelTypes: kinds,
	}
}

// MessageCommands implements core.MessageCommander: Purge to here, under mod.purge.
func (m *Module) MessageCommands() []core.MessageCommand {
	return []core.MessageCommand{{
		Create: discord.MessageCommandCreate{
			Name: cmdPurgeHere, NameLocalizations: m.describe(msgCmdPurgeHere()),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Timeout: purgeCommandTimeout,
		Handle:  m.messagePurge,
		Cap:     CapPurge,
	}}
}

// slashPurge answers /purge: over askAbove messages with the preview, fewer by deleting them.
func (m *Module) slashPurge(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	o := purgeOptions{
		Member: data.Snowflake(optMember), Only: data.String(optOnly), Contains: data.String(optContains),
		Before: data.String(optBefore), After: data.String(optAfter), Until: e.ID(),
	}
	if n, ok := data.OptInt(optCount); ok {
		o.Count = &n
	}
	return m.purgeCommand(e, cmdPurge, askAbove, func(ctx context.Context, a Actor, p place) (purgePlan, core.Msg, error) {
		return m.preparePurge(ctx, a, p, o)
	})
}

// messagePurge answers Purge to here, always with the preview.
func (m *Module) messagePurge(data discord.MessageCommandInteractionData, e *handler.CommandEvent) error {
	target := data.TargetID()
	return m.purgeCommand(e, cmdPurgeHere, 0, func(ctx context.Context, a Actor, p place) (purgePlan, core.Msg, error) {
		return m.preparePurgeToHere(ctx, a, p, target, e.ID())
	})
}

// purgeCommand defers, since picking the messages reads Discord, and shows the purge prepare picked
// when it takes more than ask messages, else runs it.
func (m *Module) purgeCommand(e *handler.CommandEvent, cmd string, ask int,
	prepare func(ctx context.Context, a Actor, p place) (purgePlan, core.Msg, error),
) error {
	a, err := m.commandActor(e)
	if err != nil {
		return fmt.Errorf("/%s: %w", cmd, err)
	}
	p, err := m.usedIn(e.Channel())
	if err != nil {
		return fmt.Errorf("/%s: %w", cmd, err)
	}
	if err = e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /%s: %w", cmd, err)
	}
	plan, refusal, err := prepare(e.Ctx, a, p)
	if err != nil || refused(refusal) {
		return m.runDeferred(e, cmd, Prepared{}, refusal, err)
	}
	if len(plan.ids) > ask {
		return m.showPreview(e, cmd, m.previews.put(a.Member.UserID, p.ch.ID(), plan, m.now()), plan)
	}
	prep, refusal, err := m.prepareDelete(a, p, plan)
	return m.runDeferred(e, cmd, prep, refusal, err)
}

// showPreview edits the deferred answer to plan's preview, whose Delete takes token.
func (m *Module) showPreview(e *handler.CommandEvent, cmd, token string, plan purgePlan) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	text := p.Text(msgPurgeAsk(len(plan.ids), shortTime(plan.oldest()), shortTime(plan.newest()), plan.kept, plan.scanned))
	mu := discord.NewMessageUpdate().WithContent(text).WithAllowedMentions(&discord.AllowedMentions{}).
		AddActionRow(discord.NewDangerButton(p.Text(msgPurgeDelete()), "/mod/purge/"+token))
	if _, err := e.UpdateInteractionResponse(mu); err != nil {
		return fmt.Errorf("answer /%s: %w", cmd, err)
	}
	return nil
}

// shortTime is Discord's short date-time markup.
func shortTime(t time.Time) string { return fmt.Sprintf("<t:%d:f>", t.Unix()) }

// purgeButton is a preview's Delete: it takes the preview, once, for the member it was shown and in
// its channel, checks the channel again and deletes the messages it counted. The button goes first,
// so the result isn't lost to a second press, which says Expired. in a message of its own.
func (m *Module) purgeButton(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	a, err := m.memberActor(e.Member())
	if err != nil {
		return fmt.Errorf("purge button: %w", err)
	}
	p, err := m.usedIn(e.Channel())
	if err != nil {
		return fmt.Errorf("purge button: %w", err)
	}
	pr := m.locales.ForInteraction(e.ComponentInteraction)
	plan, ok := m.previews.take(e.Vars["token"], a.Member.UserID, p.ch.ID(), m.now())
	if !ok {
		return answer(e.CreateMessage, ephemeral(pr.Text(msgExpired())), "answer purge button")
	}
	if err = e.UpdateMessage(discord.NewMessageUpdate().ClearComponents()); err != nil {
		return fmt.Errorf("answer purge button: %w", err)
	}
	prep, refusal, err := m.prepareDelete(a, p, plan)
	msg, err := m.deferredAnswer(e.Ctx, cmdPurge, prep, refusal, err)
	if err != nil {
		return err
	}
	ctx, cancel := bookkeeping(e.Ctx)
	defer cancel()
	if _, err = e.UpdateInteractionResponse(discord.NewMessageUpdate().WithContent(pr.Text(msg)).
		WithAllowedMentions(&discord.AllowedMentions{}), rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("answer purge button: %w", err)
	}
	return nil
}

// slashSlowmode answers /slowmode <delay> [channel]: in the channel given, or this one.
func (m *Module) slashSlowmode(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.commandActor(e)
	if err != nil {
		return fmt.Errorf("/slowmode: %w", err)
	}
	p, refusal, err := m.commandPlace(data, e)
	if err != nil || refused(refusal) {
		return m.runPrepared(e, cmdSlowmode, Prepared{}, refusal, err)
	}
	prep, refusal, err := m.prepareSlowmode(a, p, data.String(optDelay))
	return m.runPrepared(e, cmdSlowmode, prep, refusal, err)
}

// slashLock answers /lock [for] [reason] [channel]: in the channel given, or this one.
func (m *Module) slashLock(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.commandActor(e)
	if err != nil {
		return fmt.Errorf("/lock: %w", err)
	}
	p, refusal, err := m.commandPlace(data, e)
	if err != nil || refused(refusal) {
		return m.runPrepared(e, cmdLock, Prepared{}, refusal, err)
	}
	prep, refusal, err := m.prepareLock(a, p, data.String(optDuration), data.String(optReason))
	return m.runPrepared(e, cmdLock, prep, refusal, err)
}

// slashUnlock answers /unlock [channel]. It defers first: a thread archived since it was locked is
// read from Discord.
func (m *Module) slashUnlock(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.commandActor(e)
	if err != nil {
		return fmt.Errorf("/unlock: %w", err)
	}
	if err = e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /unlock: %w", err)
	}
	var (
		p       place
		refusal core.Msg
	)
	given, ok := data.OptChannel(optChannel)
	if _, cached := m.channel(given.ID); ok && !cached && given.ID != e.Channel().ID() && core.IsThread(given.Type) {
		p, _, refusal, err = m.uncachedPlace(e.Ctx, given.ID)
	} else {
		p, refusal, err = m.commandPlace(data, e)
	}
	if err != nil || refused(refusal) {
		return m.runDeferred(e, cmdUnlock, Prepared{}, refusal, err)
	}
	prep, refusal, err := m.prepareUnlock(a, p)
	return m.runDeferred(e, cmdUnlock, prep, refusal, err)
}

// commandPlace is the channel a command is for. A thread Discord names that isn't cached is
// archived: the cache holds the active ones.
func (m *Module) commandPlace(data discord.SlashCommandInteractionData, e *handler.CommandEvent) (place, core.Msg, error) {
	given, ok := data.OptChannel(optChannel)
	if !ok || given.ID == e.Channel().ID() {
		p, err := m.usedIn(e.Channel())
		return p, core.Msg{}, err
	}
	ch, ok := m.channel(given.ID)
	switch {
	case !ok && core.IsThread(given.Type):
		return place{}, msgSlowmodeArchived(), nil
	case !ok:
		return place{}, msgChannelUnknown(), nil
	}
	p, err := m.placeOf(ch, false)
	return p, core.Msg{}, err
}
