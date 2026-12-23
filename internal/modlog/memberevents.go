package modlog

import (
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/auditlog"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// memberNames are a person's names at one time: the user's username and display name, and
// their nickname in the server. An empty display name or nickname is none (nil).
type memberNames struct {
	Username   string  `json:"username"`
	GlobalName *string `json:"global_name"`
	Nick       *string `json:"nick"`
}

// memberEvent is one member_events row to write. Zero IDs and nil pointers are stored as NULL.
type memberEvent struct {
	GuildID      snowflake.ID
	UserID       snowflake.ID
	Kind         string
	Names        memberNames // after the change for renamed
	Avatar       *string     // the user's avatar hash, not a server avatar
	Flags        *discord.MemberFlags
	Pending      *bool // joined: screening pending at the join, not kept current
	ModeratorID  snowflake.ID
	AuditEntryID snowflake.ID
	Reason       *string
	Before       *memberNames // renamed only
	EventAt      time.Time
}

// folded is the names as the search over people who left matches them (names_folded): the three
// names joined, then normalised as the member search normalises names (extmatch.Normalize).
func (n memberNames) folded() string {
	s := n.Username
	for _, p := range []*string{n.GlobalName, n.Nick} {
		if p != nil {
			s += " " + *p
		}
	}
	return extmatch.Normalize(s)
}

// namesOf is the names of a user and, when cached, their member.
func namesOf(u discord.User, nick *string) memberNames {
	return memberNames{Username: u.Username, GlobalName: nonEmpty(u.GlobalName), Nick: nonEmpty(nick)}
}

// nonEmpty is p, or nil when it points to "": Discord sends both for "none".
func nonEmpty(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

// joinedEvent is the row for a member joining, with the flags and screening state the join
// carries (a rejoin, a verification bypass), at Discord's join time; at, the arrival, when the
// event has none.
func joinedEvent(guildID snowflake.ID, m discord.Member, at time.Time) memberEvent {
	flags, pending := m.Flags, m.Pending
	if m.JoinedAt != nil {
		at = *m.JoinedAt
	}
	return memberEvent{
		GuildID: guildID, UserID: m.User.ID, Kind: EventJoined, Names: namesOf(m.User, m.Nick), Avatar: m.User.Avatar,
		Flags: &flags, Pending: &pending, EventAt: at,
	}
}

// leftEvent is the row for a member leaving (a kick or ban also removes them); cached is the
// member from the cache, zero when they weren't cached, which gives the nickname. The remove
// event carries no time, so at is the arrival (ADR 0013 §7, its limits).
func leftEvent(guildID snowflake.ID, u discord.User, cached discord.Member, at time.Time) memberEvent {
	return memberEvent{GuildID: guildID, UserID: u.ID, Kind: EventLeft, Names: namesOf(u, cached.Nick), Avatar: u.Avatar, EventAt: at}
}

// renamedEvent is the row for a change of nickname, username or display name between the
// cached member old and cur; ok is false when none changed or old wasn't cached (zero), as the
// member update post does. Roles and avatars aren't recorded: Discord's audit log has roles.
func renamedEvent(guildID snowflake.ID, old, cur discord.Member, at time.Time) (memberEvent, bool) {
	if old.User.ID == 0 {
		return memberEvent{}, false
	}
	before, after := namesOf(old.User, old.Nick), namesOf(cur.User, cur.Nick)
	if before.Username == after.Username && strPtrEq(before.GlobalName, after.GlobalName) && strPtrEq(before.Nick, after.Nick) {
		return memberEvent{}, false
	}
	return memberEvent{
		GuildID: guildID, UserID: cur.User.ID, Kind: EventRenamed, Names: after, Avatar: cur.User.Avatar,
		Before: &before, EventAt: at,
	}, true
}

// person is who a row names: their names and avatar hash; zero when unknown.
type person struct {
	Names  memberNames
	Avatar *string
}

// auditEvent is the row for a kick, ban or unban audit entry, at the entry's time (its ID);
// ok is false for other actions (timeouts: Discord has them). target is the target's names
// as the module found them, zero when it didn't.
func auditEvent(guildID, entryID snowflake.ID, a auditlog.Action, target person) (memberEvent, bool) {
	var kind string
	switch a.Kind {
	case auditlog.KindKick:
		kind = EventKicked
	case auditlog.KindBan:
		kind = EventBanned
	case auditlog.KindUnban:
		kind = EventUnbanned
	default:
		return memberEvent{}, false
	}
	return memberEvent{
		GuildID: guildID, UserID: a.TargetID, Kind: kind, Names: target.Names, Avatar: target.Avatar,
		ModeratorID: a.ModeratorID, AuditEntryID: entryID, Reason: nonEmpty(&a.Reason), EventAt: entryID.Time(),
	}, true
}
