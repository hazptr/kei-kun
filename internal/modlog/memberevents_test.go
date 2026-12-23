package modlog

import (
	"reflect"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/auditlog"
)

func boolPtr(b bool) *bool { return &b }

func flagsPtr(f discord.MemberFlags) *discord.MemberFlags { return &f }

func TestJoinedEvent(t *testing.T) {
	t.Parallel()
	avatar := "abc"
	joinedAt := clock().Add(-2 * time.Second)
	tests := []struct {
		name string
		m    discord.Member
		want memberEvent
	}{
		{
			name: "plain",
			m:    discord.Member{User: discord.User{ID: authorID, Username: authorName}},
			want: memberEvent{
				GuildID: guildID, UserID: authorID, Kind: EventJoined, Names: memberNames{Username: authorName},
				Flags: flagsPtr(0), Pending: boolPtr(false), EventAt: clock(),
			},
		},
		{
			name: "join time from Discord",
			m:    discord.Member{User: discord.User{ID: authorID, Username: authorName}, JoinedAt: &joinedAt},
			want: memberEvent{
				GuildID: guildID, UserID: authorID, Kind: EventJoined, Names: memberNames{Username: authorName},
				Flags: flagsPtr(0), Pending: boolPtr(false), EventAt: joinedAt,
			},
		},
		{
			name: "rejoin past verification, screening pending",
			m: discord.Member{
				User:    discord.User{ID: authorID, Username: authorName, GlobalName: strPtr("One"), Avatar: &avatar},
				Flags:   discord.MemberFlagDidRejoin | discord.MemberFlagBypassesVerification,
				Pending: true,
			},
			want: memberEvent{
				GuildID: guildID, UserID: authorID, Kind: EventJoined,
				Names: memberNames{Username: authorName, GlobalName: strPtr("One")}, Avatar: &avatar,
				Flags: flagsPtr(discord.MemberFlagDidRejoin | discord.MemberFlagBypassesVerification), Pending: boolPtr(true),
				EventAt: clock(),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := joinedEvent(guildID, tt.m, clock()); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("joinedEvent =\n %+v\nwant\n %+v", got, tt.want)
			}
		})
	}
}

func TestLeftEvent(t *testing.T) {
	t.Parallel()
	u := discord.User{ID: authorID, Username: authorName, GlobalName: strPtr("")}
	tests := []struct {
		name   string
		cached discord.Member
		want   memberNames
	}{
		{"cached with a nickname", discord.Member{User: u, Nick: strPtr("nick")}, memberNames{Username: authorName, Nick: strPtr("nick")}},
		{"cached, empty nickname", discord.Member{User: u, Nick: strPtr("")}, memberNames{Username: authorName}},
		{"not cached", discord.Member{}, memberNames{Username: authorName}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := memberEvent{GuildID: guildID, UserID: authorID, Kind: EventLeft, Names: tt.want, EventAt: clock()}
			if got := leftEvent(guildID, u, tt.cached, clock()); !reflect.DeepEqual(got, want) {
				t.Errorf("leftEvent =\n %+v\nwant\n %+v", got, want)
			}
		})
	}
}

func TestRenamedEvent(t *testing.T) {
	t.Parallel()
	user := discord.User{ID: authorID, Username: authorName}
	renamedUser := discord.User{ID: authorID, Username: "user_two"}
	withGlobal := discord.User{ID: authorID, Username: authorName, GlobalName: strPtr("One")}
	tests := []struct {
		name          string
		old, cur      discord.Member
		before, after *memberNames // nil: no row
	}{
		{name: "not cached", cur: discord.Member{User: user, Nick: strPtr("n")}},
		{
			name: "roles, avatar and screening only",
			old:  discord.Member{User: user, RoleIDs: []snowflake.ID{roleA}, Pending: true},
			cur:  discord.Member{User: user, RoleIDs: []snowflake.ID{roleB}, Avatar: strPtr("x")},
		},
		{name: "empty nickname to none", old: discord.Member{User: user, Nick: strPtr("")}, cur: discord.Member{User: user}},
		{
			name: "nickname set", old: discord.Member{User: user}, cur: discord.Member{User: user, Nick: strPtr("n")},
			before: &memberNames{Username: authorName}, after: &memberNames{Username: authorName, Nick: strPtr("n")},
		},
		{
			name: "nickname cleared", old: discord.Member{User: user, Nick: strPtr("n")}, cur: discord.Member{User: user},
			before: &memberNames{Username: authorName, Nick: strPtr("n")}, after: &memberNames{Username: authorName},
		},
		{
			name: "username", old: discord.Member{User: user}, cur: discord.Member{User: renamedUser},
			before: &memberNames{Username: authorName}, after: &memberNames{Username: "user_two"},
		},
		{
			name: "display name", old: discord.Member{User: user}, cur: discord.Member{User: withGlobal},
			before: &memberNames{Username: authorName}, after: &memberNames{Username: authorName, GlobalName: strPtr("One")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := renamedEvent(guildID, tt.old, tt.cur, clock())
			if tt.after == nil {
				if ok {
					t.Errorf("renamedEvent = %+v, want no row", got)
				}
				return
			}
			want := memberEvent{GuildID: guildID, UserID: authorID, Kind: EventRenamed, Names: *tt.after, Before: tt.before, EventAt: clock()}
			if !ok || !reflect.DeepEqual(got, want) {
				t.Errorf("renamedEvent = %+v, %v\nwant %+v", got, ok, want)
			}
		})
	}
}

func TestAuditEvent(t *testing.T) {
	t.Parallel()
	entryID := snowflake.New(sentAt(100))
	known := person{Names: memberNames{Username: authorName, Nick: strPtr("n")}, Avatar: strPtr("abc")}
	tests := []struct {
		name   string
		a      auditlog.Action
		target person
		want   *memberEvent
	}{
		{
			name: "kick, target known", a: auditlog.Action{Kind: "kick", TargetID: authorID, ModeratorID: moderatorID, Reason: "rude"},
			target: known,
			want: &memberEvent{
				Kind: EventKicked, Names: memberNames{Username: authorName, Nick: strPtr("n")}, Avatar: strPtr("abc"),
				ModeratorID: moderatorID, Reason: strPtr("rude"),
			},
		},
		{
			name: "ban, target unknown", a: auditlog.Action{Kind: "ban", TargetID: authorID, ModeratorID: moderatorID},
			want: &memberEvent{Kind: EventBanned, ModeratorID: moderatorID},
		},
		{
			name: "unban", a: auditlog.Action{Kind: "unban", TargetID: authorID, ModeratorID: moderatorID},
			want: &memberEvent{Kind: EventUnbanned, ModeratorID: moderatorID},
		},
		{name: "timeout", a: auditlog.Action{Kind: "timeout", TargetID: authorID}},
		{name: "untimeout", a: auditlog.Action{Kind: "untimeout", TargetID: authorID}, target: known},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := auditEvent(guildID, entryID, tt.a, tt.target)
			if tt.want == nil {
				if ok {
					t.Errorf("auditEvent = %+v, want no row", got)
				}
				return
			}
			want := *tt.want
			want.GuildID, want.UserID, want.AuditEntryID, want.EventAt = guildID, authorID, entryID, sentAt(100)
			got.EventAt = got.EventAt.UTC() // the snowflake's time is local
			if !ok || !reflect.DeepEqual(got, want) {
				t.Errorf("auditEvent =\n %+v, %v\nwant\n %+v", got, ok, want)
			}
		})
	}
}
