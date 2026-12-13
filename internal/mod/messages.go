package mod

import (
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
)

// Every member-facing string of the commands, kept here so they can move to message IDs. Command
// and option names are also the interaction paths and data keys.

// The dashboard's Moderation section: its title and its refusals.
const (
	sectionTitle  = "Moderation"
	msgNotFound   = "Not found."
	msgBadParam   = "Invalid parameter: %s." // the parameter's name
	msgBadRange   = "From must be before To."
	msgBadCursor  = "Invalid cursor."
	msgTooManyIDs = "At most %d values of %s." // the limit, the parameter's name
	msgQueryShort = "Search needs 3 letters or digits in a row, a member, or a range of at most 90 days."
)

// Commands and their options.
const (
	cmdCase        = "case"
	cmdCaseDesc    = "One moderation case"
	optNumber      = "number"
	optNumberDesc  = "Case number"
	cmdHistory     = "history"
	cmdHistoryDesc = "A member's moderation cases"
	optMember      = "member"
	optMemberDesc  = "Member"
	buttonPrevious = "Previous"
	buttonNext     = "Next"
	msgNotStaff    = "Not staff."

	cmdReason     = "reason"
	cmdReasonDesc = "Set a case's reason"
	optCase       = "case"
	optReason     = "reason"
	optReasonDesc = "Reason"
	cmdNote       = "note"
	cmdNoteDesc   = "Add a note about a member"
	optText       = "text"
	optTextDesc   = "Note"
	cmdWarn       = "warn"
	cmdWarnDesc   = "Warn a member"
	optDM         = "dm"
	optDMDesc     = "DM the member (default: on)"

	cmdTimeout        = "timeout"
	cmdTimeoutDesc    = "Time a member out"
	cmdUntimeout      = "untimeout"
	cmdUntimeoutDesc  = "Remove a member's timeout"
	cmdKick           = "kick"
	cmdKickDesc       = "Kick a member"
	cmdBan            = "ban"
	cmdBanDesc        = "Ban a user"
	cmdSoftban        = "softban"
	cmdSoftbanDesc    = "Ban and unban a member, deleting their messages"
	cmdUnban          = "unban"
	cmdUnbanDesc      = "Unban a user"
	optUser           = "user"
	optUserDesc       = "User"
	optDuration       = "duration"
	optDeleteMessages = "delete_messages"
	optReasonOptDesc  = "Reason, also in the audit log"

	// Why a command refuses its target.
	msgNotSelf        = "Not for yourself."
	msgNotBot         = "Not for bots."
	msgNotMember      = "Not a member."
	msgNotStaffTarget = "Not for staff."
	msgNotOwner       = "Not for the server owner."
	msgAboveBot       = "Role not below the bot's."
	msgAboveCaller    = "Role not below yours."
	msgNotTimedOut    = "Not timed out."
	msgAlreadyBanned  = "Already banned."

	// Invalid durations.
	msgDurationInvalid    = "Duration: invalid."
	msgDeleteInvalid      = "Delete messages: invalid."
	msgDeleteWholeSeconds = "Delete messages: whole seconds."

	// fieldEnds is the timeout DM's field with the timeout's end.
	fieldEnds = "Ends"
)

// Empty reasons and notes, after trimming.
const (
	msgReasonEmpty = "Reason: empty."
	msgNoteEmpty   = "Note: empty."
)

// msgReasonTooLong refuses a reason over maxChars characters.
func msgReasonTooLong(maxChars int) string {
	return fmt.Sprintf("Reason: over %d characters.", maxChars)
}

// msgNoteTooLong refuses a note over maxChars characters.
func msgNoteTooLong(maxChars int) string { return fmt.Sprintf("Note: over %d characters.", maxChars) }

// msgReasonUpdated answers /reason.
func msgReasonUpdated(number int) string { return fmt.Sprintf("Case %d: reason updated.", number) }

// msgNoted answers /note.
func msgNoted(number int) string { return fmt.Sprintf("Case %d: note.", number) }

// msgActed answers /warn and the member actions: the case, its action and what became of the
// DM; an action that sends none (unban, untimeout) says only the case.
func msgActed(number int, action string, dm cases.DM) string {
	label := cases.ActionLabel(action)
	switch dm {
	case cases.DMNone:
		return fmt.Sprintf("Case %d: %s.", number, label)
	case cases.DMSent:
		return fmt.Sprintf("Case %d: %s, DM sent.", number, label)
	case cases.DMFailed:
		return fmt.Sprintf("Case %d: %s, DM failed.", number, label)
	case cases.DMSkipped:
		return fmt.Sprintf("Case %d: %s, DM skipped.", number, label)
	default:
		return fmt.Sprintf("Case %d: %s, DM off.", number, label)
	}
}

// msgActedUnrecorded answers when the DM's fate couldn't be recorded on the case.
func msgActedUnrecorded(number int, action string, dm cases.DM) string {
	label := cases.ActionLabel(action)
	switch dm {
	case cases.DMSent:
		return fmt.Sprintf("Case %d: %s, DM sent, result not recorded.", number, label)
	case cases.DMSkipped:
		return fmt.Sprintf("Case %d: %s, DM skipped, result not recorded.", number, label)
	default:
		return fmt.Sprintf("Case %d: %s, DM failed, result not recorded.", number, label)
	}
}

// msgSoftbanStuck answers a softban whose ban stands because lifting it failed: the case is a
// ban.
func msgSoftbanStuck(number int, dm cases.DM) string {
	switch dm {
	case cases.DMSent:
		return fmt.Sprintf("Case %d: ban, unban failed, DM sent.", number)
	case cases.DMFailed:
		return fmt.Sprintf("Case %d: ban, unban failed, DM failed.", number)
	case cases.DMSkipped:
		return fmt.Sprintf("Case %d: ban, unban failed, DM skipped.", number)
	default:
		return fmt.Sprintf("Case %d: ban, unban failed, DM off.", number)
	}
}

// msgNoCase answers an action that was carried out but whose case couldn't be opened.
func msgNoCase(action string) string {
	return fmt.Sprintf("Case not opened: %s done.", cases.ActionLabel(action))
}

// failCause is why Discord refused a member action, as the answer names it.
type failCause int

// Causes the answer names; causeOther names none.
const (
	causeOther failCause = iota
	causePermissions
	causeNotMember
	causeNotBanned
	causeUnknownUser
)

// msgFailed answers a member action Discord refused: what failed and why, and whether the
// member was already sent the DM (kick, ban and softban DM first).
func msgFailed(action string, cause failCause, dmSent bool) string {
	what := map[string]string{
		"timeout": "Timeout", "untimeout": "Timeout removal", "kick": "Kick", "ban": "Ban", "softban": "Softban",
		"unban": "Unban",
	}[action]
	why := map[failCause]string{
		causePermissions: ": missing permissions", causeNotMember: ": not a member", causeNotBanned: ": not banned",
		causeUnknownUser: ": unknown user",
	}[cause]
	if dmSent {
		return fmt.Sprintf("%s failed%s. DM already sent.", what, why)
	}
	return fmt.Sprintf("%s failed%s.", what, why)
}

// optDurationDesc describes /timeout's duration option, lo to hi.
func optDurationDesc(lo, hi time.Duration) string {
	return fmt.Sprintf("Length, %s to %s: 10m, 1h, 1d", duration.Format(lo), duration.Format(hi))
}

// optDeleteDesc describes a ban's delete_messages option, lo to hi, def when not given.
func optDeleteDesc(lo, hi, def time.Duration) string {
	return fmt.Sprintf("Delete their messages of the last %s to %s (default: %s)", duration.Format(lo),
		duration.Format(hi), duration.Format(def))
}

// msgBotLacks refuses a member action the bot lacks the permission (perm, Discord's name) for.
func msgBotLacks(perm string) string { return fmt.Sprintf("Bot lacks %s.", perm) }

// msgDurationRange refuses a timeout length outside lo to hi.
func msgDurationRange(lo, hi time.Duration) string {
	return fmt.Sprintf("Duration: %s to %s.", duration.Format(lo), duration.Format(hi))
}

// msgDeleteRange refuses a message deletion span outside lo to hi.
func msgDeleteRange(lo, hi time.Duration) string {
	return fmt.Sprintf("Delete messages: %s to %s.", duration.Format(lo), duration.Format(hi))
}

// msgAuditReason is the audit log reason of a member action: who ran the command, and the reason
// if any.
func msgAuditReason(moderator, reason string) string {
	if reason == "" {
		return fmt.Sprintf("By %s", moderator)
	}
	return fmt.Sprintf("By %s: %s", moderator, reason)
}

// msgEnds is the timeout DM's Ends field: the date and the relative time.
func msgEnds(at time.Time) string {
	return fmt.Sprintf("%s (%s)", discordfmt.Full(at), discordfmt.Relative(at))
}

// msgCaseNotFound answers /case for a number with no case.
func msgCaseNotFound(number int) string { return fmt.Sprintf("Case %d: not found.", number) }

// msgHistoryTitle is the /history title with the member's case count.
func msgHistoryTitle(total int) string {
	if total == 1 {
		return "History: 1 case"
	}
	return fmt.Sprintf("History: %d cases", total)
}

// msgHistoryMember is the /history line naming the member.
func msgHistoryMember(target snowflake.ID) string {
	return fmt.Sprintf("Member: %s", discordfmt.UserLine(target, ""))
}

// msgHistoryLine is one case in /history: its title, the date it was opened, its reason.
func msgHistoryLine(title string, openedUnix int64, reason string) string {
	return fmt.Sprintf("**%s** · <t:%d:d> · %s", title, openedUnix, reason)
}

// msgPage is the /history footer.
func msgPage(page, last int) string { return fmt.Sprintf("Page %d of %d", page, last) }
