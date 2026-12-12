package mod

import (
	"fmt"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Every member-facing string of the commands, kept here so they can move to message IDs. Command
// and option names are also the interaction paths and data keys.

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

	// Why /warn refuses its target.
	msgNotSelf        = "Not for yourself."
	msgNotBot         = "Not for bots."
	msgNotMember      = "Not a member."
	msgNotStaffTarget = "Not for staff."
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

// msgWarned answers /warn with what became of the DM.
func msgWarned(number int, dm cases.DM) string {
	switch dm {
	case cases.DMSent:
		return fmt.Sprintf("Case %d: warning, DM sent.", number)
	case cases.DMFailed:
		return fmt.Sprintf("Case %d: warning, DM failed.", number)
	default:
		return fmt.Sprintf("Case %d: warning, DM off.", number)
	}
}

// msgWarnedUnrecorded answers /warn when the DM's fate couldn't be recorded on the case.
func msgWarnedUnrecorded(number int, dm cases.DM) string {
	if dm == cases.DMSent {
		return fmt.Sprintf("Case %d: warning, DM sent, result not recorded.", number)
	}
	return fmt.Sprintf("Case %d: warning, DM failed, result not recorded.", number)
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
