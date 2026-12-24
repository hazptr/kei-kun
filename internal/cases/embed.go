package cases

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// maxReason bounds the reason as an embed shows it (Discord's field limit is 1024).
const maxReason = 1024

// ActionLabel names a case's action for people: "warning", "temporary ban". An action it
// doesn't know is shown as stored.
func ActionLabel(action string) string {
	if l, ok := actionLabels()[action]; ok {
		return l
	}
	return action
}

// actionColor is the embed colour of an action: red for bans, orange for kicks and timeouts,
// yellow for warnings, green for lifting one, grey for notes.
func actionColor(action string) int {
	switch action {
	case "ban", "tempban", "softban":
		return discordfmt.ColorRed
	case "kick", "timeout":
		return discordfmt.ColorOrange
	case "warn":
		return discordfmt.ColorYellow
	case "unban", "untimeout":
		return discordfmt.ColorGreen
	default:
		return discordfmt.ColorGrey
	}
}

// sourceLabel names where a case that staff didn't open came from, "" for a slash command (the
// common case) and for the dashboard, which the footer names.
func sourceLabel(source string) string {
	switch source {
	case SourceAntispam:
		return sourceAntispam
	case SourceAudit:
		return sourceAuditLog
	case SourceExpiry:
		return sourceExpiry
	default:
		return ""
	}
}

// dmLabel names what became of a case's DM, "" for a case without one.
func dmLabel(dm DM) string {
	switch dm {
	case DMPending:
		return valueDMPending
	case DMSent:
		return valueDMSent
	case DMFailed:
		return valueDMFailed
	case DMOff:
		return valueDMOff
	case DMSkipped:
		return valueDMSkipped
	default:
		return ""
	}
}

// Title is a case's one-line name: "Case 42: warning".
func Title(c Case) string {
	return msgTitle(c.Number, ActionLabel(c.Action))
}

// ReasonText is a case's reason as embeds show it: escaped, at most n runes, "None" if empty.
func ReasonText(c Case, n int) string {
	if c.Reason == "" {
		return valueNoReason
	}
	return discordfmt.Truncate(discordfmt.EscapeText(c.Reason), n)
}

// Embed is a case as its mod-log post and /case show it: title, member, moderator, where it came
// from, when it expires (or how it ended, Close), what became of its DM, the reason and its last edit, the time it was
// taken (Case.At), and in the footer that staff opened it on the dashboard. It reads nothing but c, so the
// same case always gives the same embed.
func Embed(c Case) discord.Embed {
	moderator := valueUnknown
	if c.ModeratorID != 0 {
		moderator = discordfmt.UserLine(c.ModeratorID, "")
	}
	e := discord.NewEmbed().
		WithTitle(Title(c)).
		WithColor(actionColor(c.Action)).
		AddField(fieldMember, discordfmt.UserLine(c.TargetID, ""), true).
		AddField(fieldModerator, moderator, true)
	if src := sourceLabel(c.Source); src != "" {
		e = e.AddField(fieldSource, src, true)
	}
	if c.End.How != "" {
		e = e.AddField(fieldEnded, msgEnded(c.End), true)
	} else {
		if c.ExpiresAt != nil {
			e = e.AddField(fieldExpires, msgExpires(*c.ExpiresAt), true)
		}
		if !c.Active {
			e = e.AddField(fieldActive, valueInactive, true)
		}
	}
	if dm := dmLabel(c.DM); dm != "" {
		e = e.AddField(fieldDM, dm, true)
	}
	e = e.AddField(fieldReason, ReasonText(c, maxReason), false)
	if c.ReasonEditedAt != nil {
		e = e.AddField(fieldReasonEdited, msgReasonEdited(c.ReasonEditedBy, *c.ReasonEditedAt), false)
	}
	if c.Source == SourceDashboard {
		e = e.WithFooter(footerDashboard, "")
	}
	return e.WithTimestamp(c.At())
}
