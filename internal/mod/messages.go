package mod

import (
	"fmt"
	"strconv"
	"time"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// The commands' names and options: the interaction paths and data keys, the same in every
// language. Their descriptions and every other text are catalog messages (locales/en/mod.json).
const (
	cmdCase      = "case"
	cmdHistory   = "history"
	cmdReason    = "reason"
	cmdNote      = "note"
	cmdWarn      = "warn"
	cmdTimeout   = "timeout"
	cmdUntimeout = "untimeout"
	cmdKick      = "kick"
	cmdBan       = "ban"
	cmdTempban   = "tempban"
	cmdSoftban   = "softban"
	cmdUnban     = "unban"
	cmdPurge     = ActionPurge
	cmdSlowmode  = ActionSlowmode
	cmdLock      = ActionLock
	cmdUnlock    = ActionUnlock
	cmdLockdown  = ActionLockdown
	subStart     = "start"
	subEnd       = "end"
	// cmdPurgeHere is the message command's name in English: its path and its key.
	cmdPurgeHere = "Purge to here"

	optNumber         = "number"
	optCase           = "case"
	optMember         = "member"
	optUser           = "user"
	optReason         = "reason"
	optText           = "text"
	optDM             = "dm"
	optDuration       = "duration"
	optDeleteMessages = "delete_messages"
	optCount          = "count"
	optOnly           = "only"
	optContains       = "contains"
	optBefore         = "before"
	optAfter          = "after"
	optDelay          = "delay"
	optChannel        = "channel"
	optFor            = "for"
)

// failCause is why Discord refused a member action, as the answer names it: a key of
// mod.failed's select.
type failCause string

// Causes the answer names; causeOther names none.
const (
	causeOther       failCause = "other"
	causePermissions failCause = "permissions"
	causeNotMember   failCause = "not_member"
	causeNotBanned   failCause = "not_banned"
	causeUnknownUser failCause = "unknown_user"
)

// Answer is what a command answers about o, and the dashboard about one that failed: o.Msg if the
// action has its own; else the case and the DM's fate; for an action Discord didn't carry out what
// failed and why, or that it gave no clear answer; for one whose case or DM couldn't be recorded,
// that.
func (o Outcome) Answer() core.Msg {
	number := strconv.Itoa(o.Case)
	sent := "no"
	if o.DM == cases.DMSent {
		sent = "yes"
	}
	switch {
	case refused(o.Msg):
		return o.Msg
	case o.Unanswered():
		return msgNoAnswer(o.Asked, sent)
	case !o.Done:
		return msgFailed(o.Asked, string(causeOf(o.Err)), sent)
	case o.Asked == ActionReason:
		return msgReasonUpdated(number)
	case o.Change == ChangeEnd:
		return msgEndChanged(number)
	case o.Change == ChangePermanent:
		return msgWasTemporary(number)
	case o.Case == 0:
		return msgNoCase(o.Action)
	case o.DMUnrecorded:
		return msgActedUnrecorded(number, o.Action, string(o.DM))
	case o.LiftErr != nil:
		lift := "unknown"
		if discorderr.Classify(o.LiftErr).Definite() {
			lift = "failed"
		}
		return msgSoftbanStuck(number, lift, string(o.DM))
	default:
		return msgActed(number, o.Action, string(o.DM))
	}
}

// auditSummary is o in the dashboard's audit trail: an action about user done from a page, or tried
// and refused or not clearly answered by Discord.
func (o Outcome) auditSummary(user string) core.Msg {
	switch {
	case refused(o.Audit):
		return o.Audit
	case o.Unanswered():
		return msgAuditNoAnswer(o.Asked, user)
	case !o.Done:
		return msgAuditFailed(o.Asked, user)
	case o.Asked == ActionReason:
		return msgAuditReason(strconv.Itoa(o.Case))
	case o.Case == 0:
		return msgAuditActedNoCase(o.Action, user)
	default:
		return msgAuditActed(o.Action, user, strconv.Itoa(o.Case))
	}
}

// caseNotFound is the refusal of a number without a case.
func caseNotFound(number int) core.Msg { return msgCaseNotFound(strconv.Itoa(number)) }

// logReason is the audit log reason of a member action: who took it, and the reason if any.
func logReason(moderator, reason string) core.Msg {
	if reason == "" {
		return msgLogReasonNone(moderator)
	}
	return msgLogReason(moderator, reason)
}

// endsText is a DM's Ends field: the date and the relative time, both Discord's markup.
func endsText(at time.Time) string {
	return fmt.Sprintf("%s (%s)", discordfmt.Full(at), discordfmt.Relative(at))
}

// historyLine is one case in /history: its title, the date it was opened, its reason.
func historyLine(title string, openedUnix int64, reason string) string {
	return fmt.Sprintf("**%s** · <t:%d:d> · %s", title, openedUnix, reason)
}
