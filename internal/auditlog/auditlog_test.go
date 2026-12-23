package auditlog

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

func at() time.Time { return time.Unix(1_750_000_000, 0) }

func auditEntry(action discord.AuditLogEvent, changes ...discord.AuditLogChange) discord.AuditLogEntry {
	target := snowflake.ID(7)
	reason := "spam"
	return discord.AuditLogEntry{
		ID:         snowflake.New(at()),
		TargetID:   &target,
		UserID:     9,
		ActionType: action,
		Reason:     &reason,
		Changes:    changes,
	}
}

func timeoutEdit(tb testing.TB, newValue any) discord.AuditLogChange {
	tb.Helper()
	c := discord.AuditLogChange{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil}
	if newValue != nil {
		raw, err := json.Marshal(newValue)
		if err != nil {
			tb.Fatal(err)
		}
		c.NewValue = raw
	}
	return c
}

func TestParse(t *testing.T) {
	t.Parallel()
	// auditEntry's entries are made at at(); a timeout is "set" when it ends after that.
	future := at().Add(time.Hour).UTC()
	past := at().Add(-time.Hour).UTC()
	noTarget := auditEntry(discord.AuditLogEventMemberBanAdd)
	noTarget.TargetID = nil
	noReason := auditEntry(discord.AuditLogEventMemberKick)
	noReason.Reason = nil
	nickThenTimeout := auditEntry(discord.AuditLogEventMemberUpdate,
		discord.AuditLogChange{Key: discord.AuditLogChangeKeyNick, NewValue: []byte(`"x"`)}, timeoutEdit(t, future))

	cases := []struct {
		name       string
		entry      discord.AuditLogEntry
		wantOK     bool
		wantKind   string
		wantReason string
		wantUntil  *time.Time
	}{
		{"ban", auditEntry(discord.AuditLogEventMemberBanAdd), true, "ban", "spam", nil},
		{"unban", auditEntry(discord.AuditLogEventMemberBanRemove), true, "unban", "spam", nil},
		{"kick without reason", noReason, true, "kick", "", nil},
		{"timeout", auditEntry(discord.AuditLogEventMemberUpdate, timeoutEdit(t, future)), true, "timeout", "spam", &future},
		{"timeout after another change", nickThenTimeout, true, "timeout", "spam", &future},
		{"timeout cleared (null)", auditEntry(discord.AuditLogEventMemberUpdate, timeoutEdit(t, nil)), true, "untimeout", "spam", nil},
		{
			"timeout cleared (explicit null)", auditEntry(discord.AuditLogEventMemberUpdate,
				discord.AuditLogChange{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: []byte("null")}),
			true, "untimeout", "spam", nil,
		},
		{"timeout set in the past", auditEntry(discord.AuditLogEventMemberUpdate, timeoutEdit(t, past)), true, "untimeout", "spam", nil},
		{"nick change", auditEntry(discord.AuditLogEventMemberUpdate,
			discord.AuditLogChange{Key: discord.AuditLogChangeKeyNick, NewValue: []byte(`"x"`)}), false, "", "", nil},
		{"member update without changes", auditEntry(discord.AuditLogEventMemberUpdate), false, "", "", nil},
		{"prune", auditEntry(discord.AuditLogEventMemberPrune), false, "", "", nil},
		{"AutoMod timeout", auditEntry(discord.AuditLogAutoModerationUserCommunicationDisabled, timeoutEdit(t, future)), false, "", "", nil},
		{"channel create", auditEntry(discord.AuditLogEventChannelCreate), false, "", "", nil},
		{"no target", noTarget, false, "", "", nil},
	}
	for _, c := range cases {
		a, ok := Parse(c.entry)
		if ok != c.wantOK || a.Kind != c.wantKind || a.Reason != c.wantReason {
			t.Errorf("%s: got %+v ok=%v", c.name, a, ok)
			continue
		}
		if ok && (a.TargetID != 7 || a.ModeratorID != 9) {
			t.Errorf("%s: target %d moderator %d", c.name, a.TargetID, a.ModeratorID)
		}
		if (a.Until == nil) != (c.wantUntil == nil) || (a.Until != nil && !a.Until.Equal(*c.wantUntil)) {
			t.Errorf("%s: until %v, want %v", c.name, a.Until, c.wantUntil)
		}
	}
}
