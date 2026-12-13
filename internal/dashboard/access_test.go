package dashboard_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// The guild of the access tests: its owner, a role with Administrator, a staff role (Staff's in
// staffAccess), a role with every other permission, and @everyone.
const (
	ownerID     snowflake.ID = 10
	adminID     snowflake.ID = 11
	staffID     snowflake.ID = 12
	memberID    snowflake.ID = 13
	pendingID   snowflake.ID = 14
	strangerID  snowflake.ID = 15
	managerID   snowflake.ID = 16
	adminRole   snowflake.ID = 201
	staffRole   snowflake.ID = 202
	managerRole snowflake.ID = 203
)

func ptr[T any](v T) *T { return &v }

// accessGuild is discordtest.Rest seeded with the guild and its members.
func accessGuild() *discordtest.Rest {
	r := &discordtest.Rest{}
	r.SetGuild(discord.RestGuild{
		Guild: discord.Guild{ID: testGuild, OwnerID: ownerID},
		Roles: []discord.Role{
			{ID: testGuild, Permissions: discord.PermissionViewChannel | discord.PermissionSendMessages},
			{ID: adminRole, Permissions: discord.PermissionAdministrator},
			{ID: staffRole, Permissions: discord.PermissionKickMembers},
			{ID: managerRole, Permissions: discord.PermissionsAll &^ discord.PermissionAdministrator},
		},
	})
	r.SetMember(discord.Member{User: discord.User{ID: ownerID, Username: "owner", Avatar: ptr("own")}})
	r.SetMember(discord.Member{
		User: discord.User{ID: adminID, Username: "admin", GlobalName: ptr("Admin Global")}, RoleIDs: []snowflake.ID{adminRole},
	})
	r.SetMember(discord.Member{
		User:    discord.User{ID: staffID, Username: "staff", GlobalName: ptr("Staff Global"), Avatar: ptr("stf")},
		Nick:    ptr("Staff Nick"),
		RoleIDs: []snowflake.ID{staffRole},
	})
	r.SetMember(discord.Member{User: discord.User{ID: memberID, Username: "member"}})
	r.SetMember(discord.Member{User: discord.User{ID: managerID, Username: "manager"}, RoleIDs: []snowflake.ID{managerRole}})
	r.SetMember(discord.Member{User: discord.User{ID: pendingID, Username: "pending"}, RoleIDs: []snowflake.ID{staffRole}, Pending: true})
	return r
}

// staffAccess is the access document of the access tests: staffRole is Staff.
func staffAccess() *accesstest.Doc {
	return accesstest.NewDoc(accesstest.Roles([]snowflake.ID{staffRole}, nil))
}

// TestNewAccess: the member and the guild from REST: name, avatar, roles, server-wide
// permissions and the owner flag; only a non-member or pending screening is refused (what the
// member holds is the access service's).
func TestNewAccess(t *testing.T) {
	t.Parallel()
	r := accessGuild()
	a := dashboard.NewAccess(r, testGuild)
	everyone := discord.PermissionViewChannel | discord.PermissionSendMessages
	for _, tt := range []struct {
		name    string
		user    snowflake.ID
		want    dashboard.Staff
		refused bool
	}{
		{"owner", ownerID, dashboard.Staff{Name: "owner", Avatar: "own", Admin: true, Owner: true, Permissions: everyone}, false},
		{"Administrator", adminID, dashboard.Staff{
			Name: "Admin Global", Admin: true, RoleIDs: []snowflake.ID{adminRole}, Permissions: everyone | discord.PermissionAdministrator,
		}, false},
		{"staff role", staffID, dashboard.Staff{
			Name: "Staff Nick", Avatar: "stf", RoleIDs: []snowflake.ID{staffRole}, Permissions: everyone | discord.PermissionKickMembers,
		}, false},
		{"member", memberID, dashboard.Staff{Name: "member", Permissions: everyone}, false},
		{"every permission but Administrator", managerID, dashboard.Staff{
			Name: "manager", RoleIDs: []snowflake.ID{managerRole}, Permissions: everyone | discord.PermissionsAll&^discord.PermissionAdministrator,
		}, false},
		{"pending screening", pendingID, dashboard.Staff{}, true},
		{"not a member", strangerID, dashboard.Staff{}, true},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		got, err := a.Check(ctx, tt.user)
		cancel()
		if tt.refused {
			if !errors.Is(err, dashboard.ErrRefused) {
				t.Errorf("%s: err = %v, want ErrRefused", tt.name, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: %+v, %v; want %+v", tt.name, got, err, tt.want)
		}
	}
	for _, c := range r.Calls() {
		if c.GuildID != testGuild || !c.HasDeadline {
			t.Errorf("call %+v: want guild %d with the caller's deadline", c, testGuild)
		}
	}
}

// TestStaffMember: the owner's member carries GuildOwnerID, so the access service passes them
// without an Administrator role; anyone else's doesn't.
func TestStaffMember(t *testing.T) {
	t.Parallel()
	caps := testCaps(t, staffAccess())
	owner := dashboard.Staff{Owner: true}.Member(ownerID)
	if !owner.OwnerOrAdmin() || !caps.Can(owner, dashboard.CapSetup) {
		t.Errorf("owner %+v: not OwnerOrAdmin or refused dashboard.setup", owner)
	}
	staff := dashboard.Staff{RoleIDs: []snowflake.ID{staffRole}}.Member(staffID)
	if staff.OwnerOrAdmin() || !caps.Can(staff, dashboard.CapUse) || caps.Can(staff, dashboard.CapSetup) {
		t.Errorf("staff %+v: wrong answers", staff)
	}
}

// TestNewAccessDiscordFailing: a REST failure other than Unknown Member or Unknown User is
// never a refusal: a 403, a 5xx, a transport error, and the 404 Unknown Guild of a bot that
// isn't in the guild.
func TestNewAccessDiscordFailing(t *testing.T) {
	t.Parallel()
	status := func(code int, json rest.JSONErrorCode) error {
		return &rest.Error{Response: &http.Response{StatusCode: code, Status: http.StatusText(code)}, Code: json, Message: "x"}
	}
	for _, down := range []error{
		errors.New("dial tcp: connection refused"),
		status(http.StatusForbidden, rest.JSONErrorCodeMissingAccess),
		status(http.StatusInternalServerError, 0),
		status(http.StatusBadGateway, 0),
	} {
		for _, method := range []string{discordtest.MethodGetMember, discordtest.MethodGetGuild} {
			r := accessGuild()
			r.Fail(method, down)
			_, err := dashboard.NewAccess(r, testGuild).Check(t.Context(), staffID)
			if !errors.Is(err, down) || errors.Is(err, dashboard.ErrRefused) {
				t.Errorf("%s failing with %v: err = %v", method, down, err)
			}
		}
	}
	r := &discordtest.Rest{} // the bot is in another guild only: GetMember is 404 Unknown Guild
	r.SetGuild(discord.RestGuild{Guild: discord.Guild{ID: testGuild + 1, OwnerID: staffID}})
	r.SetMember(discord.Member{User: discord.User{ID: staffID}})
	_, err := dashboard.NewAccess(r, testGuild).Check(t.Context(), staffID)
	if !errors.Is(err, discordtest.ErrUnknownGuild) || errors.Is(err, dashboard.ErrRefused) {
		t.Errorf("unknown guild: err = %v, want a failure, not a refusal", err)
	}
	// Unknown User (10013) is a refusal like Unknown Member.
	r = accessGuild()
	r.Fail(discordtest.MethodGetMember, status(http.StatusNotFound, rest.JSONErrorCodeUnknownUser))
	if _, err := dashboard.NewAccess(r, testGuild).Check(t.Context(), staffID); !errors.Is(err, dashboard.ErrRefused) {
		t.Errorf("unknown user: err = %v, want ErrRefused", err)
	}
}
