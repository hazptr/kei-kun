package mod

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
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// Spans and limits of the member actions.
const (
	// softbanDeleteSpan is the history a softban deletes when the moderator gives none.
	softbanDeleteSpan = duration.Day
	// maxAuditReason is the most characters Discord keeps of an audit log reason.
	maxAuditReason = 512
)

// dmTiming is when a member action DMs the member.
type dmTiming int

const (
	dmNever  dmTiming = iota // the action sends none (untimeout, unban)
	dmBefore                 // before the action, which leaves no shared server (kick, ban, softban)
	dmAfter                  // after the case is opened, so the DM carries its number (timeout)
)

// memberAct is one member action as a command runs it, once its checks have passed.
type memberAct struct {
	action  string // the case action, also the failure's subject
	target  snowflake.ID
	reason  string // "" for none
	dm      dmTiming
	dmOn    bool // the moderator left the DM on
	expires *time.Time
	fields  []discord.EmbedField // the DM's fields
	// check runs after the deferral and before the DM and the action, for a Discord read the
	// command needs (/ban: is the user banned already); a refusal is the answer.
	check func(ctx context.Context) (string, error)
	// do makes the Discord calls with the audit log reason. It returns the action the case
	// records (a softban whose ban couldn't be lifted is a ban), and an error only if nothing
	// was done.
	do func(ctx context.Context, audit string) (string, error)
}

// memberCommands are the commands that act on a member through Discord: /timeout, /untimeout,
// /kick, /ban, /softban and /unban.
func (m *Module) memberCommands() []core.Command {
	guildOnly := []discord.InteractionContextType{discord.InteractionContextTypeGuild}
	maxText, maxDuration := cases.MaxReason, 32
	member := discord.ApplicationCommandOptionUser{Name: optMember, Description: optMemberDesc, Required: true}
	user := discord.ApplicationCommandOptionUser{Name: optUser, Description: optUserDesc, Required: true}
	reason := discord.ApplicationCommandOptionString{Name: optReason, Description: optReasonOptDesc, MaxLength: &maxText}
	dm := discord.ApplicationCommandOptionBool{Name: optDM, Description: optDMDesc}
	deleteSpan := func(desc string) discord.ApplicationCommandOptionString {
		return discord.ApplicationCommandOptionString{Name: optDeleteMessages, Description: desc, MaxLength: &maxDuration}
	}
	command := func(name, desc string, h handler.SlashCommandHandler, opts ...discord.ApplicationCommandOption) core.Command {
		return core.Command{
			Create: discord.SlashCommandCreate{Name: name, Description: desc, Contexts: guildOnly, Options: opts},
			Mount:  func(r handler.Router) { r.SlashCommand("/"+name, h) },
		}
	}
	return []core.Command{
		command(cmdTimeout, cmdTimeoutDesc, m.slashTimeout, member, discord.ApplicationCommandOptionString{
			Name: optDuration, Description: optDurationDesc(time.Second, duration.MaxTimeout), Required: true,
			MaxLength: &maxDuration,
		}, reason, dm),
		command(cmdUntimeout, cmdUntimeoutDesc, m.slashUntimeout, member, reason),
		command(cmdKick, cmdKickDesc, m.slashKick, member, reason, dm),
		command(cmdBan, cmdBanDesc, m.slashBan, user, reason, deleteSpan(optDeleteDesc(0, duration.MaxBanDelete, 0)), dm),
		command(cmdSoftban, cmdSoftbanDesc, m.slashSoftban, member, reason,
			deleteSpan(optDeleteDesc(time.Second, duration.MaxBanDelete, softbanDeleteSpan)), dm),
		command(cmdUnban, cmdUnbanDesc, m.slashUnban, user, reason),
	}
}

// slashTimeout answers /timeout <member> <duration> [reason] [dm]: times the member out for
// duration (1s to duration.MaxTimeout), opens a timeout case ending then, and DMs the member after it.
func (m *Module) slashTimeout(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runMember(data, e, cmdTimeout, optMember, targetRules{member: true, hierarchy: true},
		func(guildID snowflake.ID, reason string) (memberAct, string) {
			d, err := duration.Parse(strings.TrimSpace(data.String(optDuration)))
			switch {
			case err != nil:
				return memberAct{}, msgDurationInvalid
			case d < time.Second || d > duration.MaxTimeout:
				return memberAct{}, msgDurationRange(time.Second, duration.MaxTimeout)
			}
			target := data.Snowflake(optMember)
			until := m.now().Add(d)
			return memberAct{
				action: "timeout", target: target, reason: reason, dm: dmAfter, dmOn: dmOption(data), expires: &until,
				fields: []discord.EmbedField{{Name: fieldEnds, Value: msgEnds(until)}},
				do: func(ctx context.Context, audit string) (string, error) {
					return "timeout", m.timeout(ctx, guildID, target, &until, audit)
				},
			}, ""
		})
}

// slashUntimeout answers /untimeout <member> [reason]: lifts the member's timeout and opens an
// untimeout case. It sends no DM. A member who isn't timed out is refused.
func (m *Module) slashUntimeout(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runMember(data, e, cmdUntimeout, optMember, targetRules{member: true, hierarchy: true},
		func(guildID snowflake.ID, reason string) (memberAct, string) {
			if rm, ok := data.OptMember(optMember); ok &&
				(rm.CommunicationDisabledUntil == nil || !rm.CommunicationDisabledUntil.After(m.now())) {
				return memberAct{}, msgNotTimedOut
			}
			target := data.Snowflake(optMember)
			return memberAct{
				action: "untimeout", target: target, reason: reason,
				do: func(ctx context.Context, audit string) (string, error) {
					return "untimeout", m.timeout(ctx, guildID, target, nil, audit)
				},
			}, ""
		})
}

// slashKick answers /kick <member> [reason] [dm]: DMs the member, kicks them and opens a kick
// case.
func (m *Module) slashKick(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runMember(data, e, cmdKick, optMember, targetRules{member: true, hierarchy: true},
		func(guildID snowflake.ID, reason string) (memberAct, string) {
			target := data.Snowflake(optMember)
			return memberAct{
				action: "kick", target: target, reason: reason, dm: dmBefore, dmOn: dmOption(data),
				do: func(ctx context.Context, audit string) (string, error) {
					if err := m.rest.RemoveMember(guildID, target, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
						return "", fmt.Errorf("kick %d: %w", target, err)
					}
					return "kick", nil
				},
			}, ""
		})
}

// slashBan answers /ban <user> [reason] [delete_messages] [dm]: DMs the user, bans them,
// deleting delete_messages (0 to 7d, default 0) of their messages, and opens a ban case. The
// user need not be a member; one who isn't shares no server with the bot, so gets no DM (off).
// A user already banned is refused.
func (m *Module) slashBan(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runMember(data, e, cmdBan, optUser, targetRules{hierarchy: true},
		func(guildID snowflake.ID, reason string) (memberAct, string) {
			span, refusal := deleteSpan(data, 0, 0)
			if refusal != "" {
				return memberAct{}, refusal
			}
			target := data.Snowflake(optUser)
			_, isMember := data.OptMember(optUser)
			return memberAct{
				action: "ban", target: target, reason: reason, dm: dmBefore, dmOn: isMember && dmOption(data),
				check: func(ctx context.Context) (string, error) { return m.banRefusal(ctx, guildID, target) },
				do: func(ctx context.Context, audit string) (string, error) {
					if err := m.rest.AddBan(guildID, target, span, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
						return "", fmt.Errorf("ban %d: %w", target, err)
					}
					return "ban", nil
				},
			}, ""
		})
}

// slashSoftban answers /softban <member> [reason] [delete_messages] [dm]: DMs the member, bans
// them deleting delete_messages (1s to 7d, default 1d) of their messages, lifts the ban, and
// opens a softban case; a ban whose lift fails stands and its case is a ban.
func (m *Module) slashSoftban(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runMember(data, e, cmdSoftban, optMember, targetRules{member: true, hierarchy: true},
		func(guildID snowflake.ID, reason string) (memberAct, string) {
			span, refusal := deleteSpan(data, time.Second, softbanDeleteSpan)
			if refusal != "" {
				return memberAct{}, refusal
			}
			target := data.Snowflake(optMember)
			return memberAct{
				action: "softban", target: target, reason: reason, dm: dmBefore, dmOn: dmOption(data),
				do: func(ctx context.Context, audit string) (string, error) {
					return m.softban(ctx, guildID, target, span, audit)
				},
			}, ""
		})
}

// slashUnban answers /unban <user> [reason]: lifts the user's ban and opens an unban case. It
// sends no DM; a user who isn't banned gets Discord's refusal.
func (m *Module) slashUnban(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return m.runMember(data, e, cmdUnban, optUser, targetRules{unchecked: true},
		func(guildID snowflake.ID, reason string) (memberAct, string) {
			target := data.Snowflake(optUser)
			return memberAct{
				action: "unban", target: target, reason: reason,
				do: func(ctx context.Context, audit string) (string, error) {
					if err := m.rest.DeleteBan(guildID, target, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
						return "", fmt.Errorf("unban %d: %w", target, err)
					}
					return "unban", nil
				},
			}, ""
		})
}

// timeout sets the member's timeout to end at until, or lifts it for nil.
func (m *Module) timeout(ctx context.Context, guildID, target snowflake.ID, until *time.Time, audit string) error {
	if _, err := m.rest.UpdateMember(guildID, target, discord.MemberUpdate{CommunicationDisabledUntil: omit.New(until)},
		rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("timeout of %d: %w", target, err)
	}
	return nil
}

// softban bans the member, deleting span of their messages, and lifts the ban on its own
// deadline. If the lift fails the ban stands: the case is a ban, and the failure is logged.
func (m *Module) softban(ctx context.Context, guildID, target snowflake.ID, span time.Duration, audit string,
) (string, error) {
	if err := m.rest.AddBan(guildID, target, span, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
		return "", fmt.Errorf("softban %d: ban: %w", target, err)
	}
	// The ban stands, so lifting it outlives the interaction's deadline, which the ban may have
	// spent.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingTimeout)
	defer cancel()
	if err := m.rest.DeleteBan(guildID, target, rest.WithReason(audit), rest.WithCtx(ctx)); err != nil {
		m.log.ErrorContext(ctx, "softban: lift ban", slog.Uint64("user", uint64(target)), slog.Any("err", err))
		return "ban", nil
	}
	return "softban", nil
}

// banRefusal is "Already banned." for a user with a ban in the guild, "" for one without.
func (m *Module) banRefusal(ctx context.Context, guildID, target snowflake.ID) (string, error) {
	_, err := m.rest.GetBan(guildID, target, rest.WithCtx(ctx))
	var re *rest.Error
	switch {
	case err == nil:
		return msgAlreadyBanned, nil
	case errors.As(err, &re) && re.Code == rest.JSONErrorCodeUnknownBan:
		return "", nil
	default:
		return "", fmt.Errorf("ban of %d: %w", target, err)
	}
}

// commandPermission is the permission the bot needs for each member action, and its name.
func commandPermission(cmd string) (discord.Permissions, string) {
	switch cmd {
	case cmdTimeout, cmdUntimeout:
		return discord.PermissionModerateMembers, permModerateMembers
	case cmdKick:
		return discord.PermissionKickMembers, permKickMembers
	default:
		return discord.PermissionBanMembers, permBanMembers
	}
}

// botPermissionRefusal is why the bot can't run cmd, "" if it can: it lacks the command's
// permission (server-wide, from its cached roles; Administrator grants all).
func (m *Module) botPermissionRefusal(guildID snowflake.ID, cmd string) (string, error) {
	bot, err := m.botMember(guildID)
	if err != nil {
		return "", err
	}
	perm, name := commandPermission(cmd)
	if !m.caches.MemberPermissions(bot).Has(perm) {
		return msgBotLacks(name), nil
	}
	return "", nil
}

// botMember is the bot's own member from the cache, its roles checked to be cached.
func (m *Module) botMember(guildID snowflake.ID) (discord.Member, error) {
	self := m.self.ID()
	bot, ok := m.caches.Member(guildID, self)
	if !ok {
		return discord.Member{}, fmt.Errorf("bot member %d not cached", self)
	}
	for _, r := range bot.RoleIDs {
		if _, ok := m.caches.Role(guildID, r); !ok {
			return discord.Member{}, fmt.Errorf("role %d of the bot not cached", r)
		}
	}
	return bot, nil
}

// prepare checks a member action's own options and builds it; a refusal is the answer.
type prepare func(guildID snowflake.ID, reason string) (memberAct, string)

// runMember runs a member action command: the staff rule, the target's checks, the reason,
// the command's own options (prep) and the bot's permission, all before anything is sent; then
// the deferral and the action (act).
func (m *Module) runMember(data discord.SlashCommandInteractionData, e *handler.CommandEvent, cmd, opt string,
	rules targetRules, prep prepare,
) error {
	guildID, ok, err := m.staff(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/%s: %w", cmd, err)
	}
	if !ok {
		return answer(e.CreateMessage, ephemeral(msgNotStaff), "refuse /"+cmd)
	}
	refusal, err := m.targetRefusal(guildID, e.Member(), data, opt, rules)
	if err != nil {
		return fmt.Errorf("/%s: %w", cmd, err)
	}
	reason := strings.TrimSpace(data.String(optReason))
	if refusal == "" && cases.CheckReason(reason) != nil {
		refusal = msgReasonTooLong(cases.MaxReason)
	}
	var a memberAct
	if refusal == "" {
		a, refusal = prep(guildID, reason)
	}
	if refusal == "" {
		if refusal, err = m.botPermissionRefusal(guildID, cmd); err != nil {
			return fmt.Errorf("/%s: %w", cmd, err)
		}
	}
	if refusal != "" {
		return answer(e.CreateMessage, ephemeral(refusal), "refuse /"+cmd)
	}
	g, ok := m.caches.Guild(guildID)
	if !ok {
		return fmt.Errorf("/%s: guild %d not cached", cmd, guildID)
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /%s: %w", cmd, err)
	}
	return m.act(e, guildID, g.Name, a)
}

// act carries out a member action after the deferral: the DM first for kick, ban and softban,
// the Discord calls, the case (with the DM's fate, or pending for a DM still to come), the DM
// after it for a timeout, then the post and the answer. An action Discord refuses opens no case;
// the answer says why.
func (m *Module) act(e *handler.CommandEvent, guildID snowflake.ID, server string, a memberAct) error {
	moderator := e.Member().User
	if a.check != nil {
		refusal, err := a.check(e.Ctx)
		if err != nil {
			return fmt.Errorf("/%s: %w", a.action, err)
		}
		if refusal != "" {
			return editAnswer(e.Ctx, e, refusal, "refuse /"+a.action)
		}
	}
	dm := a.initialDM()
	dmContent := cases.DMContent{Action: a.action, Server: server, Body: discordfmt.Escape(a.reason), Fields: a.fields}
	if a.dm == dmBefore && dm == cases.DMPending {
		dm = m.cases.SendDM(e.Ctx, a.target, cases.DMModerator, cases.DMEmbed(dmContent))
	}
	audit := discordfmt.Truncate(msgAuditReason(moderator.Username, a.reason), maxAuditReason)
	done, err := a.do(e.Ctx, audit)
	// What follows outlives the interaction's deadline, which a rate-limited call may have spent:
	// the answer, and once the action stands its case, the timeout's DM and the post.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.Ctx), bookkeepingTimeout)
	defer cancel()
	if err != nil {
		m.log.WarnContext(ctx, "member action failed", slog.String("action", a.action),
			slog.Uint64("user", uint64(a.target)), slog.String("dm", string(dm)), slog.Any("err", err))
		return editAnswer(ctx, e, msgFailed(a.action, causeOf(err), dm == cases.DMSent), "answer /"+a.action)
	}

	c, err := m.cases.Create(ctx, m.db, cases.New{
		GuildID: guildID, Action: done, TargetID: a.target, ModeratorID: moderator.ID, Reason: a.reason,
		ExpiresAt: a.expires, DM: dm,
	})
	if err != nil {
		m.log.ErrorContext(ctx, "open case", slog.String("action", done), slog.Uint64("user", uint64(a.target)),
			slog.Any("err", err))
		return editAnswer(ctx, e, msgNoCase(done), "answer /"+a.action)
	}
	recorded := true
	if a.dm == dmAfter && dm == cases.DMPending {
		dmContent.Case = c.Number
		dm = m.cases.SendDM(ctx, a.target, cases.DMModerator, cases.DMEmbed(dmContent))
		if err = m.cases.SetDM(ctx, m.db, c.ID, dm); err != nil {
			m.log.ErrorContext(ctx, "record DM", slog.Int("case", c.Number), slog.Any("err", err))
			recorded = false
		}
	}
	m.cases.Post(ctx, c.ID, logpost.Post{})
	return editAnswer(ctx, e, actedAnswer(c.Number, a.action, done, dm, recorded), "answer /"+a.action)
}

// initialDM is the case's DM state before any DM is sent: none for an action that sends none,
// off when the moderator (or /ban, for a non-member) turned it off, else pending.
func (a memberAct) initialDM() cases.DM {
	switch {
	case a.dm == dmNever:
		return cases.DMNone
	case a.dmOn:
		return cases.DMPending
	default:
		return cases.DMOff
	}
}

// actedAnswer answers an action carried out: the case, what it records (done, which differs from
// action for a softban left a ban) and the DM's fate, recorded or not.
func actedAnswer(number int, action, done string, dm cases.DM, recorded bool) string {
	switch {
	case !recorded:
		return msgActedUnrecorded(number, done, dm)
	case action == "softban" && done == "ban":
		return msgSoftbanStuck(number, dm)
	default:
		return msgActed(number, done, dm)
	}
}

// causeOf reads why Discord refused an action, for the answer.
func causeOf(err error) failCause {
	var re *rest.Error
	if !errors.As(err, &re) {
		return causeOther
	}
	switch re.Code {
	case rest.JSONErrorCodeLackPermissionsToPerformAction:
		return causePermissions
	case rest.JSONErrorCodeUnknownMember:
		return causeNotMember
	case rest.JSONErrorCodeUnknownBan:
		return causeNotBanned
	case rest.JSONErrorCodeUnknownUser:
		return causeUnknownUser
	default:
		return causeOther
	}
}

// dmOption is the dm option: on unless set to false.
func dmOption(data discord.SlashCommandInteractionData) bool {
	send, set := data.OptBool(optDM)
	return send || !set
}

// deleteSpan reads the delete_messages option: def when absent, else whole seconds from lo to
// duration.MaxBanDelete (Discord deletes whole seconds); a refusal is the answer.
func deleteSpan(data discord.SlashCommandInteractionData, lo, def time.Duration) (time.Duration, string) {
	s, ok := data.OptString(optDeleteMessages)
	if !ok {
		return def, ""
	}
	d, err := duration.Parse(strings.TrimSpace(s))
	switch {
	case err != nil:
		return 0, msgDeleteInvalid
	case d < lo || d > duration.MaxBanDelete:
		return 0, msgDeleteRange(lo, duration.MaxBanDelete)
	case d%time.Second != 0:
		return 0, msgDeleteWholeSeconds
	}
	return d, ""
}

// targetRules are the checks a command applies to its target.
type targetRules struct {
	member    bool // the target must be a member of the guild
	hierarchy bool // a member target's highest role must be below the bot's and the caller's
	unchecked bool // none at all (unban: the target isn't a member)
}

// targetRefusal is why a command refuses its target (the user option opt), "" if it doesn't: the
// caller themselves, a bot, the server owner, a user who isn't a member when rules.member is
// set, staff, and with rules.hierarchy a member whose highest role is at or above the bot's or
// (unless the caller is the owner) the caller's. A target the cache can't apply the rules to is
// an error, never acted on.
func (m *Module) targetRefusal(guildID snowflake.ID, caller *discord.ResolvedMember,
	data discord.SlashCommandInteractionData, opt string, rules targetRules,
) (string, error) {
	if rules.unchecked {
		return "", nil
	}
	target := data.Snowflake(opt)
	if target == caller.User.ID {
		return msgNotSelf, nil
	}
	if u, ok := data.OptUser(opt); ok && (u.Bot || u.System) {
		return msgNotBot, nil
	}
	g, ok := m.caches.Guild(guildID)
	if !ok {
		return "", fmt.Errorf("guild %d not cached", guildID)
	}
	if target == g.OwnerID {
		return msgNotOwner, nil
	}
	rm, ok := data.OptMember(opt)
	if !ok {
		if rules.member {
			return msgNotMember, nil
		}
		return "", nil
	}
	mem, err := core.MemberFromCache(m.caches, guildID, target, &rm.Member)
	if err != nil {
		return "", fmt.Errorf("staff check of %d: %w", target, err)
	}
	if m.shared.Current().IsStaff(mem) {
		return msgNotStaffTarget, nil
	}
	if !rules.hierarchy {
		return "", nil
	}
	return m.hierarchyRefusal(guildID, g.OwnerID, caller, rm.RoleIDs)
}

// hierarchyRefusal is why the role hierarchy keeps a member with roles from being acted on, ""
// if it doesn't: Discord lets neither the bot nor a moderator act on a member whose highest role
// is at or above their own. The server owner is above every role.
func (m *Module) hierarchyRefusal(guildID, ownerID snowflake.ID, caller *discord.ResolvedMember, roles []snowflake.ID,
) (string, error) {
	top, err := m.highestRole(guildID, roles)
	if err != nil {
		return "", err
	}
	bot, err := m.botMember(guildID)
	if err != nil {
		return "", err
	}
	botTop, err := m.highestRole(guildID, bot.RoleIDs)
	if err != nil {
		return "", err
	}
	if !top.below(botTop) {
		return msgAboveBot, nil
	}
	if caller.User.ID == ownerID {
		return "", nil
	}
	callerTop, err := m.highestRole(guildID, caller.RoleIDs)
	if err != nil {
		return "", err
	}
	if !top.below(callerTop) {
		return msgAboveCaller, nil
	}
	return "", nil
}

// roleRank is a role's place in the hierarchy; the zero value is a member without roles, below
// every role (the @everyone role).
type roleRank struct {
	set      bool
	position int
	id       snowflake.ID
}

// below reports whether r is strictly below o. Discord orders roles by position, and roles at
// the same position by ID, the lower (older) ID above.
func (r roleRank) below(o roleRank) bool {
	switch {
	case !o.set:
		return false
	case !r.set:
		return true
	case r.position != o.position:
		return r.position < o.position
	default:
		return r.id > o.id
	}
}

// highestRole is the rank of the highest of roles; the zero rank for none. A role the cache
// doesn't hold is an error.
func (m *Module) highestRole(guildID snowflake.ID, roles []snowflake.ID) (roleRank, error) {
	var top roleRank
	for _, id := range roles {
		r, ok := m.caches.Role(guildID, id)
		if !ok {
			return roleRank{}, fmt.Errorf("role %d not cached", id)
		}
		if rank := (roleRank{set: true, position: r.Position, id: id}); top.below(rank) {
			top = rank
		}
	}
	return top, nil
}
