package cases

import (
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Every member-facing string of the case embed, kept here so they can move to message IDs.

// Field names of the case embed.
const (
	fieldMember       = "Member"
	fieldModerator    = "Moderator"
	fieldSource       = "Source"
	fieldExpires      = "Expires"
	fieldActive       = "Active"
	fieldEnded        = "Ended"
	fieldDM           = "DM"
	fieldReason       = "Reason"
	fieldReasonEdited = "Reason edited"
	valueInactive     = "No"
	valueNoReason     = "None"
	valueUnknown      = "Unknown"
	valueDMPending    = "Pending"
	valueDMSent       = "Sent"
	valueDMFailed     = "Failed"
	valueDMOff        = "Off"
	valueDMSkipped    = "Skipped"
	sourceAntispam    = "Anti-spam"
	sourceAuditLog    = "Audit log"
	sourceExpiry      = "Expiry"
	footerDashboard   = "via dashboard"
)

// actionLabels names each action for people; an action not listed is shown as stored.
func actionLabels() map[string]string {
	return map[string]string{
		"warn": "warning", "note": "note", "timeout": "timeout", "untimeout": "timeout removed", "kick": "kick",
		"ban": "ban", "tempban": "temporary ban", "unban": "unban", "softban": "softban",
	}
}

// msgTitle is a case's title: "Case 42: warning".
func msgTitle(number int, actionLabel string) string {
	return fmt.Sprintf("Case %d: %s", number, actionLabel)
}

// msgExpires is the Expires field: the date and the relative time.
func msgExpires(at time.Time) string {
	return fmt.Sprintf("%s (%s)", discordfmt.Full(at), discordfmt.Relative(at))
}

// msgEnded is the Ended field: how a temporary ban ended and the case that ended it, if any:
// "Permanent, case 47".
func msgEnded(e End) string {
	how := map[string]string{EndOver: "Over", EndLifted: "Lifted", EndChanged: "Changed", EndPermanent: "Permanent"}[e.How]
	if how == "" {
		how = e.How
	}
	if e.Case == 0 {
		return how
	}
	return fmt.Sprintf("%s, case %d", how, e.Case)
}

// msgDMTitle is a DM's title: the action and the server, "Warning · Some server". An action
// not listed is shown as stored.
func msgDMTitle(action, server string) string {
	switch action {
	case "warn":
		return fmt.Sprintf("Warning · %s", server)
	case "timeout":
		return fmt.Sprintf("Timeout · %s", server)
	case "untimeout":
		return fmt.Sprintf("Timeout removed · %s", server)
	case "kick":
		return fmt.Sprintf("Kick · %s", server)
	case "ban":
		return fmt.Sprintf("Ban · %s", server)
	case "tempban":
		return fmt.Sprintf("Temporary ban · %s", server)
	case "unban":
		return fmt.Sprintf("Unban · %s", server)
	case "softban":
		return fmt.Sprintf("Softban · %s", server)
	case "note":
		return fmt.Sprintf("Note · %s", server)
	default:
		return fmt.Sprintf("%s · %s", action, server)
	}
}

// msgDMFooter is a DM's footer: "Case 42", the caller's footer, both ("Case 42 · <footer>"), or
// "" for neither.
func msgDMFooter(number int, footer string) string {
	switch {
	case number != 0 && footer != "":
		return fmt.Sprintf("Case %d · %s", number, footer)
	case number != 0:
		return fmt.Sprintf("Case %d", number)
	default:
		return footer
	}
}

// msgReasonEdited is the Reason edited field: who and when.
func msgReasonEdited(by snowflake.ID, at time.Time) string {
	return fmt.Sprintf("<@%d> %s", by, discordfmt.Full(at))
}
