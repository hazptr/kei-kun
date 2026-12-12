package mod

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// actionCommands are the commands that open or edit cases: /reason, /note and /warn.
func (m *Module) actionCommands() []core.Command {
	guildOnly := []discord.InteractionContextType{discord.InteractionContextTypeGuild}
	minNumber, minText, maxText := 1, 1, cases.MaxReason
	member := discord.ApplicationCommandOptionUser{Name: optMember, Description: optMemberDesc, Required: true}
	text := func(name, desc string) discord.ApplicationCommandOptionString {
		return discord.ApplicationCommandOptionString{
			Name: name, Description: desc, Required: true, MinLength: &minText, MaxLength: &maxText,
		}
	}
	return []core.Command{
		{
			Create: discord.SlashCommandCreate{
				Name:        cmdReason,
				Description: cmdReasonDesc,
				Contexts:    guildOnly,
				Options: []discord.ApplicationCommandOption{
					discord.ApplicationCommandOptionInt{Name: optCase, Description: optNumberDesc, Required: true, MinValue: &minNumber},
					text(optReason, optReasonDesc),
				},
			},
			Mount: func(r handler.Router) { r.SlashCommand("/reason", m.slashReason) },
		},
		{
			Create: discord.SlashCommandCreate{
				Name:        cmdNote,
				Description: cmdNoteDesc,
				Contexts:    guildOnly,
				Options:     []discord.ApplicationCommandOption{member, text(optText, optTextDesc)},
			},
			Mount: func(r handler.Router) { r.SlashCommand("/note", m.slashNote) },
		},
		{
			Create: discord.SlashCommandCreate{
				Name:        cmdWarn,
				Description: cmdWarnDesc,
				Contexts:    guildOnly,
				Options: []discord.ApplicationCommandOption{
					member, text(optReason, optReasonDesc),
					discord.ApplicationCommandOptionBool{Name: optDM, Description: optDMDesc},
				},
			},
			Mount: func(r handler.Router) { r.SlashCommand("/warn", m.slashWarn) },
		},
	}
}

// slashReason answers /reason <case> <reason>: sets the case's reason, recording who and when,
// and queues the edit of its post. One database write comes before the answer, so it doesn't
// defer. A case whose post is gone still gets the new reason; the edit finds the post missing
// and the case forgets it (cases.Service.RefreshPost).
func (m *Module) slashReason(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	guildID, ok, err := m.staff(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/reason: %w", err)
	}
	if !ok {
		return answer(e.CreateMessage, ephemeral(msgNotStaff), "refuse /reason")
	}
	reason := strings.TrimSpace(data.String(optReason))
	if refusal := textRefusal(reason, msgReasonEmpty, msgReasonTooLong); refusal != "" {
		return answer(e.CreateMessage, ephemeral(refusal), "refuse /reason")
	}
	number := data.Int(optCase)
	c, found, err := m.cases.UpdateReason(e.Ctx, m.db, guildID, number, cases.ReasonEdit{
		Reason: reason, By: e.Member().User.ID, At: m.now(),
	})
	switch {
	case err != nil:
		return fmt.Errorf("/reason %d: %w", number, err)
	case !found:
		return answer(e.CreateMessage, ephemeral(msgCaseNotFound(number)), "answer /reason")
	}
	m.cases.RefreshPost(e.Ctx, c)
	return answer(e.CreateMessage, ephemeral(msgReasonUpdated(c.Number)), "answer /reason")
}

// slashNote answers /note <member> <text>: a note case, posted to the mod log. Nothing is sent to
// the member. One database write and one read come before the answer, so it doesn't defer.
func (m *Module) slashNote(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	guildID, ok, err := m.staff(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/note: %w", err)
	}
	if !ok {
		return answer(e.CreateMessage, ephemeral(msgNotStaff), "refuse /note")
	}
	text := strings.TrimSpace(data.String(optText))
	if refusal := textRefusal(text, msgNoteEmpty, msgNoteTooLong); refusal != "" {
		return answer(e.CreateMessage, ephemeral(refusal), "refuse /note")
	}
	target := data.Snowflake(optMember)
	c, err := m.cases.Create(e.Ctx, m.db, cases.New{
		GuildID: guildID, Action: "note", TargetID: target, ModeratorID: e.Member().User.ID, Reason: text,
	})
	if err != nil {
		return fmt.Errorf("/note about %d: %w", target, err)
	}
	m.cases.Post(e.Ctx, c.ID, logpost.Post{})
	return answer(e.CreateMessage, ephemeral(msgNoted(c.Number)), "answer /note")
}

// slashWarn answers /warn <member> <reason> [dm]: a warning case, and unless dm is false a DM to
// the member with the server, the reason and the case number. The case is opened with its DM
// pending, and what became of it is recorded before the case is posted, so the post shows it.
// Staff, bots and the moderator themselves are refused, as are an empty or over-long reason.
// It defers once the checks pass: the DM is two Discord calls.
func (m *Module) slashWarn(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	guildID, ok, err := m.staff(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/warn: %w", err)
	}
	if !ok {
		return answer(e.CreateMessage, ephemeral(msgNotStaff), "refuse /warn")
	}
	moderator := e.Member().User.ID
	refusal, err := m.warnRefusal(guildID, moderator, data)
	if err != nil {
		return fmt.Errorf("/warn: %w", err)
	}
	if refusal != "" {
		return answer(e.CreateMessage, ephemeral(refusal), "refuse /warn")
	}
	reason := strings.TrimSpace(data.String(optReason))
	if refusal := textRefusal(reason, msgReasonEmpty, msgReasonTooLong); refusal != "" {
		return answer(e.CreateMessage, ephemeral(refusal), "refuse /warn")
	}
	g, ok := m.caches.Guild(guildID)
	if !ok {
		return fmt.Errorf("/warn: guild %d not cached", guildID)
	}
	if err = e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /warn: %w", err)
	}

	// The case is opened with its DM pending, so a stop mid-send shows as such.
	dm := cases.DMOff
	if send, set := data.OptBool(optDM); send || !set {
		dm = cases.DMPending
	}
	target := data.Snowflake(optMember)
	c, err := m.cases.Create(e.Ctx, m.db, cases.New{
		GuildID: guildID, Action: "warn", TargetID: target, ModeratorID: moderator, Reason: reason, DM: dm,
	})
	if err != nil {
		return fmt.Errorf("/warn %d: %w", target, err)
	}
	// The case stands whatever follows, so recording and posting it outlive the interaction's
	// deadline, which the DM may have spent.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.Ctx), bookkeepingTimeout)
	defer cancel()
	recorded := true
	if dm == cases.DMPending {
		dm = m.cases.SendDM(e.Ctx, target, cases.DMEmbed(cases.DMContent{
			Action: "warn", Server: g.Name, Body: discordfmt.Escape(reason), Case: c.Number,
		}))
		if err = m.cases.SetDM(ctx, m.db, c.ID, dm); err != nil {
			m.log.ErrorContext(ctx, "record warning DM", slog.Int("case", c.Number), slog.Any("err", err))
			recorded = false
		}
	}
	m.cases.Post(ctx, c.ID, logpost.Post{})
	msg := msgWarned(c.Number, dm)
	if !recorded {
		msg = msgWarnedUnrecorded(c.Number, dm)
	}
	if _, err = e.UpdateInteractionResponse(discord.NewMessageUpdate().WithContent(msg).
		WithAllowedMentions(&discord.AllowedMentions{})); err != nil {
		return fmt.Errorf("answer /warn: %w", err)
	}
	return nil
}

// bookkeepingTimeout bounds what /warn records and queues after the DM, apart from the
// interaction's own deadline.
const bookkeepingTimeout = 5 * time.Second

// textRefusal is why a reason or note's text is refused, "" if it isn't: empty (after trimming)
// or over cases.MaxReason characters.
func textRefusal(text, empty string, tooLong func(int) string) string {
	if text == "" {
		return empty
	}
	if cases.CheckReason(text) != nil {
		return tooLong(cases.MaxReason)
	}
	return ""
}

// warnRefusal is why /warn refuses its target, "" if it doesn't: the moderator themselves, a bot,
// a user who isn't a member, or staff. A target the cache can't apply the staff rule to is an
// error, never warned.
func (m *Module) warnRefusal(guildID, moderator snowflake.ID, data discord.SlashCommandInteractionData) (string, error) {
	target := data.Snowflake(optMember)
	if target == moderator {
		return msgNotSelf, nil
	}
	if u, ok := data.OptUser(optMember); ok && (u.Bot || u.System) {
		return msgNotBot, nil
	}
	rm, ok := data.OptMember(optMember)
	if !ok {
		return msgNotMember, nil
	}
	mem, err := core.MemberFromCache(m.caches, guildID, target, &rm.Member)
	if err != nil {
		return "", fmt.Errorf("staff check of %d: %w", target, err)
	}
	if m.shared.Current().IsStaff(mem) {
		return msgNotStaffTarget, nil
	}
	return "", nil
}
