package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/duration"
)

// The commands that change something: each reads its options, runs its core (cores.go, acts.go)
// and answers with the refusal or the Outcome. No check of who may do what to whom lives here.

// actionCommands are /reason, /note, /warn, /timeout, /untimeout, /kick, /ban, /tempban,
// /softban and /unban.
func (m *Module) actionCommands() []core.Command {
	minNumber, maxText := 1, cases.MaxReason
	member, user := m.userOption(optMember, msgOptMember()), m.userOption(optUser, msgOptUser())
	dm := discord.ApplicationCommandOptionBool{
		Name: optDM, Description: msgOptDm().English(), DescriptionLocalizations: m.describe(msgOptDm()),
	}
	reason, required := suggested(m.stringOption(optReason, msgOptReasonLog(), maxText)), suggested(m.textOption(optReason, msgOptReason()))
	deletes := func(lo, def time.Duration) discord.ApplicationCommandOptionString {
		return m.stringOption(optDeleteMessages, msgOptDelete(lo, duration.MaxBanDelete, def), maxDurationText)
	}
	length := func(lo, hi time.Duration) discord.ApplicationCommandOptionString {
		o := m.stringOption(optDuration, msgOptDuration(lo, hi), maxDurationText)
		o.Required = true
		return o
	}
	return []core.Command{
		m.reasonCommand(cmdReason, msgCmdReason(), CapCasesEdit, m.slashReason, discord.ApplicationCommandOptionInt{
			Name: optCase, Description: msgOptNumber().English(), DescriptionLocalizations: m.describe(msgOptNumber()),
			Required: true, MinValue: &minNumber,
		}, required),
		m.command(cmdNote, msgCmdNote(), CapWarn, m.slashNote, member, m.textOption(optText, msgOptText())),
		m.reasonCommand(cmdWarn, msgCmdWarn(), CapWarn, m.slashWarn, member, required, dm),
		m.reasonCommand(cmdTimeout, msgCmdTimeout(), CapTimeout, m.slashTimeout, member, length(time.Second, duration.MaxTimeout), reason, dm),
		m.reasonCommand(cmdUntimeout, msgCmdUntimeout(), CapTimeout, m.slashUntimeout, member, reason),
		m.reasonCommand(cmdKick, msgCmdKick(), CapKick, m.slashKick, member, reason, dm),
		m.reasonCommand(cmdBan, msgCmdBan(), CapBan, m.slashBan, user, reason, deletes(0, 0), dm),
		m.reasonCommand(cmdTempban, msgCmdTempban(), CapBan, m.slashTempban, user, length(duration.MinTempban, duration.MaxTempban), reason,
			deletes(0, 0), dm),
		m.reasonCommand(cmdSoftban, msgCmdSoftban(), CapBan, m.slashSoftban, member, reason, deletes(time.Second, softbanDeleteSpan), dm),
		m.reasonCommand(cmdUnban, msgCmdUnban(), CapBan, m.slashUnban, user, reason),
	}
}

// maxDurationText is the longest duration an option takes, as typed.
const maxDurationText = 32

// command is a slash command of the server, named name, under capability c.
func (m *Module) command(name string, desc core.Msg, c core.CapID, h handler.SlashCommandHandler,
	opts ...discord.ApplicationCommandOption,
) core.Command {
	return core.Command{
		Create: discord.SlashCommandCreate{
			Name: name, Description: desc.English(), DescriptionLocalizations: m.describe(desc),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild}, Options: opts,
		},
		Caps:  map[string]core.CapID{"/" + name: c},
		Mount: func(r handler.Router) { r.SlashCommand("/"+name, h) },
	}
}

func (m *Module) describe(desc core.Msg) map[discord.Locale]string {
	return m.locales.Descriptions(desc)
}

// userOption is a required user option.
func (m *Module) userOption(name string, desc core.Msg) discord.ApplicationCommandOptionUser {
	return discord.ApplicationCommandOptionUser{
		Name: name, Description: desc.English(), DescriptionLocalizations: m.describe(desc), Required: true,
	}
}

// stringOption is an optional text of at most maxLen characters.
func (m *Module) stringOption(name string, desc core.Msg, maxLen int) discord.ApplicationCommandOptionString {
	return discord.ApplicationCommandOptionString{
		Name: name, Description: desc.English(), DescriptionLocalizations: m.describe(desc), MaxLength: &maxLen,
	}
}

// textOption is a required reason or note, of at most cases.MaxReason characters.
func (m *Module) textOption(name string, desc core.Msg) discord.ApplicationCommandOptionString {
	minText := 1
	o := m.stringOption(name, desc, cases.MaxReason)
	o.Required, o.MinLength = true, &minText
	return o
}

// slashReason answers /reason <case> <reason> (PrepareReason).
func (m *Module) slashReason(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.commandActor(e)
	if err != nil {
		return fmt.Errorf("/reason: %w", err)
	}
	reason, refusal := m.commandReason(data.String(optReason))
	if refused(refusal) {
		return m.answerNow(e, cmdReason, Prepared{}, refusal, nil)
	}
	p, refusal, err := m.PrepareReason(e.Ctx, a, data.Int(optCase), reason, nil)
	return m.answerNow(e, cmdReason, p, refusal, err)
}

// slashNote answers /note <member> <text> (PrepareNote).
func (m *Module) slashNote(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.commandActor(e)
	if err != nil {
		return fmt.Errorf("/note: %w", err)
	}
	p, refusal, err := m.PrepareNote(e.Ctx, a, commandTarget(data, optMember), Options{Reason: data.String(optText)})
	return m.answerNow(e, cmdNote, p, refusal, err)
}

// slashWarn answers /warn <member> <reason> [dm] (PrepareWarn).
func (m *Module) slashWarn(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runAction(data, e, cmdWarn, optMember, m.PrepareWarn)
}

// slashTimeout answers /timeout <member> <duration> [reason] [dm] (PrepareTimeout).
func (m *Module) slashTimeout(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runAction(data, e, cmdTimeout, optMember, m.PrepareTimeout)
}

// slashUntimeout answers /untimeout <member> [reason] (PrepareUntimeout).
func (m *Module) slashUntimeout(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runAction(data, e, cmdUntimeout, optMember, m.PrepareUntimeout)
}

// slashKick answers /kick <member> [reason] [dm] (PrepareKick).
func (m *Module) slashKick(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runAction(data, e, cmdKick, optMember, m.PrepareKick)
}

// slashBan answers /ban <user> [reason] [delete_messages] [dm] (PrepareBan).
func (m *Module) slashBan(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runAction(data, e, cmdBan, optUser, m.PrepareBan)
}

// slashTempban answers /tempban <user> <duration> [reason] [delete_messages] [dm] (PrepareTempban).
func (m *Module) slashTempban(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runAction(data, e, cmdTempban, optUser, m.PrepareTempban)
}

// slashSoftban answers /softban <member> [reason] [delete_messages] [dm] (PrepareSoftban).
func (m *Module) slashSoftban(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runAction(data, e, cmdSoftban, optMember, m.PrepareSoftban)
}

// slashUnban answers /unban <user> [reason] (PrepareUnban).
func (m *Module) slashUnban(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runAction(data, e, cmdUnban, optUser, m.PrepareUnban)
}

// commandActor is the member who ran the command (memberActor).
func (m *Module) commandActor(e *handler.CommandEvent) (Actor, error) {
	return m.memberActor(e.Member())
}

// memberActor is an interaction's member, with the roles Discord sent along and the server-wide
// permissions those give (the interaction's own are the channel's).
func (m *Module) memberActor(rm *discord.ResolvedMember) (Actor, error) {
	mem, err := core.MemberFromCache(m.caches, m.guild, rm.User.ID, &rm.Member)
	if err != nil {
		return Actor{}, fmt.Errorf("actor: %w", err)
	}
	return Actor{Username: rm.User.Username, Member: mem, Via: cases.SourceBot}, nil
}

// commandTarget is the user in option opt as Discord resolved them for the interaction.
func commandTarget(data discord.SlashCommandInteractionData, opt string) Target {
	t := Target{ID: data.Snowflake(opt)}
	if u, ok := data.OptUser(opt); ok {
		t.Bot = u.Bot || u.System
	}
	if rm, ok := data.OptMember(opt); ok {
		t.Member = &rm.Member
	}
	return t
}

// commandOptions are the options an action's command may have; one it lacks is absent.
func commandOptions(data discord.SlashCommandInteractionData) Options {
	dm, set := data.OptBool(optDM)
	return Options{
		Reason: data.String(optReason), NoDM: set && !dm, Duration: data.String(optDuration),
		DeleteMessages: data.String(optDeleteMessages),
	}
}

// answerNow answers a command whose Run is a write or two in the database, so it doesn't defer: the
// write is bounded, and what follows it waits for the answer. msg is its refusal, the zero Msg for none.
func (m *Module) answerNow(e *handler.CommandEvent, cmd string, prep Prepared, msg core.Msg, err error) error {
	if err == nil && !refused(msg) {
		ctx, cancel := db.Bound(e.Ctx)
		defer cancel()
		var out Outcome
		if out, msg, err = prep.run(ctx); err == nil && !refused(msg) {
			msg = out.Answer()
			defer prep.follow(e.Ctx)
		}
	}
	if err != nil {
		return fmt.Errorf("/%s: %w", cmd, err)
	}
	text := m.locales.ForInteraction(e.ApplicationCommandInteraction).Text(msg)
	return answer(e.CreateMessage, ephemeral(text), "answer /"+cmd)
}

// runAction runs an action about the user in option opt: a refusal is answered at once; else it
// defers, since the action calls Discord, and edits the answer in.
func (m *Module) runAction(data discord.SlashCommandInteractionData, e *handler.CommandEvent, cmd, opt string,
	prepare prepareFunc,
) error {
	a, err := m.commandActor(e)
	if err != nil {
		return fmt.Errorf("/%s: %w", cmd, err)
	}
	o := commandOptions(data)
	var refusal core.Msg
	if o.Reason, refusal = m.commandReason(o.Reason); refused(refusal) {
		return m.runPrepared(e, cmd, Prepared{}, refusal, nil)
	}
	prep, refusal, err := prepare(e.Ctx, a, commandTarget(data, opt), o)
	return m.runPrepared(e, cmd, prep, refusal, err)
}

// runPrepared answers a command with refusal, the zero Msg for none, at once, or defers and runs the
// prepared action; err is its Prepare's.
func (m *Module) runPrepared(e *handler.CommandEvent, cmd string, prep Prepared, refusal core.Msg, err error) error {
	if err != nil {
		return fmt.Errorf("/%s: %w", cmd, err)
	}
	if refused(refusal) {
		return answer(e.CreateMessage, ephemeral(m.locales.ForInteraction(e.ApplicationCommandInteraction).Text(refusal)), "refuse /"+cmd)
	}
	if err = e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /%s: %w", cmd, err)
	}
	return m.runDeferred(e, cmd, prep, core.Msg{}, nil)
}

// runDeferred runs a prepared action of a command already deferred and edits the answer in; msg is
// its refusal, the zero Msg for none, and err its Prepare's, which may itself come after the
// deferral.
func (m *Module) runDeferred(e *handler.CommandEvent, cmd string, prep Prepared, msg core.Msg, err error) error {
	msg, err = m.deferredAnswer(e.Ctx, cmd, prep, msg, err)
	if err != nil {
		return err
	}
	// The action may have spent the interaction's deadline; the answer has its own.
	ctx, cancel := bookkeeping(e.Ctx)
	defer cancel()
	return editAnswer(ctx, e, m.locales.ForInteraction(e.ApplicationCommandInteraction).Text(msg), "answer /"+cmd)
}

// deferredAnswer runs a prepared action and is what to answer: msg, its refusal, if that isn't the
// zero Msg; that Discord is unavailable, if err or Run's error says so; else what Run did.
func (m *Module) deferredAnswer(ctx context.Context, cmd string, prep Prepared, msg core.Msg, err error) (core.Msg, error) {
	if err == nil && !refused(msg) {
		var out Outcome
		if out, msg, err = prep.Run(ctx); err == nil && !refused(msg) {
			msg = out.Answer()
		}
	}
	switch {
	case errors.Is(err, errDiscordUnavailable):
		m.log.WarnContext(ctx, "action not tried", slog.String("command", cmd), slog.Any("err", err))
		return msgUnavailable(), nil
	case err != nil:
		return core.Msg{}, fmt.Errorf("/%s: %w", cmd, err)
	}
	return msg, nil
}

// editAnswer edits the deferred answer to msg on ctx, mentioning nobody, wrapping a failure with
// what.
func editAnswer(ctx context.Context, e *handler.CommandEvent, msg, what string) error {
	if _, err := e.UpdateInteractionResponse(discord.NewMessageUpdate().WithContent(msg).
		WithAllowedMentions(&discord.AllowedMentions{}), rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
