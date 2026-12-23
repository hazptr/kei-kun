// Package auditlog reads the moderation actions in Discord's audit log: bans, unbans, kicks and
// timeouts, whoever took them. modlog logs them and mod opens cases for them.
package auditlog

import (
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
)

// The kinds of Action, by the names their cases have.
const (
	KindBan       = "ban"
	KindUnban     = "unban"
	KindKick      = "kick"
	KindTimeout   = "timeout"
	KindUntimeout = "untimeout"
)

// Action is a moderation action read from an audit log entry.
type Action struct {
	Kind        string // a Kind constant
	TargetID    snowflake.ID
	ModeratorID snowflake.ID // zero for an entry without an actor
	Reason      string
	Until       *time.Time // timeout end
}

// EntryTypes are the types of the entries Parse reads. A prune, and a timeout by AutoMod, have types
// of their own, which it doesn't.
func EntryTypes() []discord.AuditLogEvent {
	return []discord.AuditLogEvent{
		discord.AuditLogEventMemberKick, discord.AuditLogEventMemberBanAdd, discord.AuditLogEventMemberBanRemove,
		discord.AuditLogEventMemberUpdate,
	}
}

// Key keys an audit entry's event by its target, 0 (round-robin) without one.
func Key(e *events.GuildAuditLogEntryCreate) snowflake.ID {
	if e.AuditLogEntry.TargetID == nil {
		return 0
	}
	return *e.AuditLogEntry.TargetID
}

// Parse extracts a moderation action from an audit log entry; ok is false for entries that aren't
// one.
func Parse(e discord.AuditLogEntry) (Action, bool) {
	if e.TargetID == nil {
		return Action{}, false
	}
	a := Action{TargetID: *e.TargetID, ModeratorID: e.UserID}
	if e.Reason != nil {
		a.Reason = *e.Reason
	}
	switch e.ActionType {
	case discord.AuditLogEventMemberBanAdd:
		a.Kind = KindBan
	case discord.AuditLogEventMemberBanRemove:
		a.Kind = KindUnban
	case discord.AuditLogEventMemberKick:
		a.Kind = KindKick
	case discord.AuditLogEventMemberUpdate:
		kind, until, ok := timeoutChange(e)
		if !ok {
			return Action{}, false
		}
		a.Kind, a.Until = kind, until
	default:
		return Action{}, false
	}
	return a, true
}

// timeoutChange reads a member update entry's timeout change: KindTimeout with its end when the new
// value lies after the entry was made, otherwise KindUntimeout. ok is false when the entry doesn't
// change the timeout.
func timeoutChange(e discord.AuditLogEntry) (kind string, until *time.Time, ok bool) {
	for _, c := range e.Changes {
		if c.Key != discord.AuditLogChangeKeyCommunicationDisabledUntil {
			continue
		}
		if len(c.NewValue) > 0 && string(c.NewValue) != "null" {
			var t time.Time
			if err := c.UnmarshalNewValue(&t); err == nil {
				until = &t
			}
		}
		if until != nil && until.After(e.ID.Time()) {
			return KindTimeout, until, true
		}
		return KindUntimeout, nil, true
	}
	return "", nil, false
}
