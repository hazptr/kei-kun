package botmsg

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/reply"
)

const (
	openRole   = snowflake.ID(1215000000000000033) // mentionable
	closedRole = snowflake.ID(1215000000000000034) // not
	pingers    = snowflake.ID(1215000000000000035) // staff who may ping every role
)

// addPingRoles caches a role everyone may ping and one not.
func (e *env) addPingRoles() {
	e.client.Caches.AddRole(discord.Role{ID: openRole, GuildID: discordtest.GuildID, Name: "news", Position: 2, Color: 7, Mentionable: true})
	e.client.Caches.AddRole(discord.Role{ID: closedRole, GuildID: discordtest.GuildID, Name: "helpers", Position: 1})
}

// letPing gives staff, or the bot, Mention Everyone in every channel.
func (e *env) letPing(sender, self bool) {
	g := discordtest.GuildID
	if sender {
		e.client.Caches.AddRole(discord.Role{ID: pingers, GuildID: g, Permissions: discord.PermissionMentionEveryone})
		e.client.Caches.AddMember(discord.Member{User: discord.User{ID: staffID}, GuildID: g, RoleIDs: []snowflake.ID{pingers}})
	}
	if self {
		e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: g, Position: 5, Permissions: Permissions | discord.PermissionMentionEveryone})
	}
}

func pingReq(id string, ch, role snowflake.ID, in Input) request {
	q := sendReq(id, ch, in)
	q.body = SendMessage{ID: id, ChannelID: ch, Message: in, PingRoleID: &role}
	return q
}

func pingAgainReq(id string, role snowflake.ID) request {
	q := againReq(id)
	q.body = SendIfMissing{PingRoleID: &role}
	return q
}

// wantMentions fails unless am allows roles and nothing else.
func wantMentions(t *testing.T, what string, am *discord.AllowedMentions, roles ...snowflake.ID) {
	t.Helper()
	if am == nil || len(am.Parse)+len(am.Users) != 0 || am.RepliedUser || !slices.Equal(am.Roles, roles) {
		t.Errorf("%s: mentions allowed %+v, want the roles %v", what, am, roles)
	}
}

// TestPing: the picked role alone is pinged, over the text, when it is sent and never again.
func TestPing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.addPingRoles()
	in := bothInput(fmt.Sprintf("# News\n@everyone <@&%d> <@%d>", closedRole, otherID), "@here")
	msg, summary := ask[Message](e, pingReq(newID(), chanA, openRole, in))
	if want := "bot message #c50: send, ping @news"; summary != want {
		t.Errorf("audit %q, want %q", summary, want)
	}
	if msg.Ping == nil || *msg.Ping != (Ping{RoleID: openRole, Name: "news"}) || msg.Input.Content != in.Content {
		t.Errorf("answered %+v", msg)
	}
	sent := e.rest.Created()[0].Message
	if want := fmt.Sprintf("<@&%d>\n%s", openRole, in.Content); sent.Content != want {
		t.Errorf("posted %q, want %q", sent.Content, want)
	}
	wantMentions(t, "sent", sent.AllowedMentions, openRole)

	in.Content = "Changed"
	msg, _ = ask[Message](e, editReq(&msg, in))
	edited := e.rest.Updated()[0].Update
	if want := fmt.Sprintf("<@&%d>\nChanged", openRole); *edited.Content != want || msg.Input.Content != "Changed" || msg.Ping == nil {
		t.Errorf("edited to %q, want %q: %+v", *edited.Content, want, msg)
	}
	wantMentions(t, "edited", edited.AllowedMentions)

	ask[Message](e, pingReq(newID(), chanA, openRole, Input{Embed: &reply.Embed{Title: "Rules"}}))
	if got := e.rest.Created()[1].Message.Content; got != discord.RoleMention(openRole) {
		t.Errorf("over an embed: %q", got)
	}
	e.client.Caches.RemoveRole(discordtest.GuildID, openRole)
	if got, _ := ask[Message](e, getReq(msg.ID)); got.Ping == nil || got.Ping.Name != "" {
		t.Errorf("a deleted role: %+v", got.Ping)
	}
}

// TestWhoPings: a role everyone may ping, or both the sender and the bot may ping every role there. The picker's
// answer says the same.
func TestWhoPings(t *testing.T) {
	t.Parallel()
	const no, missing = "pingRoleId: You can't ping this role here.", "pingRoleId: Missing: Mention Everyone."
	for _, tt := range []struct {
		role         snowflake.ID
		sender, self bool
		want         string
	}{
		{openRole, false, false, ""},
		{openRole, false, true, ""},
		{openRole, true, false, ""},
		{openRole, true, true, ""},
		{closedRole, false, false, no},
		{closedRole, false, true, no},
		{closedRole, true, false, missing},
		{closedRole, true, true, ""},
	} {
		t.Run(fmt.Sprintf("%d %v %v", tt.role, tt.sender, tt.self), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.addPingRoles()
			e.letPing(tt.sender, tt.self)
			got, _ := ask[Channels](e, request{method: http.MethodGet, pattern: PathChannels})
			to := got.Targets[slices.IndexFunc(got.Targets, func(to Target) bool { return to.ChannelID == chanA })]
			if to.Pings != tt.sender || (len(to.MissingPing) == 0) != tt.self {
				t.Errorf("target %+v", to)
			}
			if i := slices.IndexFunc(got.Roles, func(r Role) bool { return r.ID == tt.role }); i < 0 || got.Roles[i].Mentionable != (tt.role == openRole) {
				t.Errorf("roles %+v", got.Roles)
			}
			if slices.ContainsFunc(got.Roles, func(r Role) bool { return r.ID == discordtest.GuildID }) {
				t.Error("@everyone offered")
			}
			q := pingReq(newID(), chanA, tt.role, textInput("Hello"))
			if tt.want != "" {
				e.wantError("send", q, http.StatusUnprocessableEntity, tt.want)
				if n := len(e.rest.Methods()); n != 0 {
					t.Errorf("%d calls", n)
				}
				return
			}
			ask[Message](e, q)
			wantMentions(t, "sent", e.rest.Created()[0].Message.AllowedMentions, tt.role)
		})
	}
}

// TestPingRefused: @everyone and @here have no way in, whoever asks, and a channel's own overwrites count.
func TestPingRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.addPingRoles()
	e.letPing(true, true)
	for _, viewer := range []snowflake.ID{staffID, ownerID, adminID} {
		for _, role := range []snowflake.ID{discordtest.GuildID, 1215000000000000999} {
			q := pingReq(newID(), chanA, role, textInput("Hello"))
			q.viewer = viewer
			e.wantError("ping "+role.String(), q, http.StatusUnprocessableEntity, "pingRoleId: You can't ping this role here.")
		}
	}
	rec, _ := e.serve(pingReq(newID(), chanA, 0, textInput("Hello")))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("role 0: %d", rec.Code)
	}
	addChannel[discord.GuildTextChannel](t, e.client, chanA, discord.ChannelTypeGuildText, fmt.Sprintf(
		`"permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"}]`, pingers, discord.PermissionMentionEveryone))
	e.wantError("denied in the channel", pingReq(newID(), chanA, closedRole, textInput("Hello")), http.StatusUnprocessableEntity,
		"pingRoleId: You can't ping this role here.")
	ask[Message](e, pingReq(newID(), chanB, closedRole, textInput("Hello")))
	e.wantError("nothing but a ping", pingReq(newID(), chanA, openRole, Input{}), http.StatusUnprocessableEntity, "content: Text or embed missing.")
	if n := len(e.rest.Created()); n != 1 {
		t.Errorf("%d posts", n)
	}
}

// TestPingOnce: one ping for a message, whatever is pressed again; another role is another message.
func TestPingOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.addPingRoles()
	id := newID()
	q := pingReq(id, chanA, openRole, textInput("Hello"))
	ask[Message](e, q)
	ask[Message](e, q)
	e.wantError("without the ping", sendReq(id, chanA, textInput("Hello")), http.StatusConflict, "Already sent to #c50.")
	if n := len(e.rest.Created()); n != 1 {
		t.Fatalf("%d posts", n)
	}

	for _, landed := range []bool{true, false} {
		if landed {
			e.rest.lose(discordtest.MethodCreateMessage)
		} else {
			e.rest.failNext(discordtest.MethodCreateMessage, errLost)
		}
		before := len(e.rest.Created())
		id := newID()
		open, _ := ask[Message](e, pingReq(id, chanA, openRole, textInput("Lost")))
		if open.Confirmed || open.Ping == nil {
			t.Fatalf("%+v", open)
		}
		// Who asks for it again pings, so must be able to.
		e.client.Caches.AddRole(discord.Role{ID: openRole, GuildID: discordtest.GuildID, Name: "news"})
		e.wantError("no right to ping", pingAgainReq(id, openRole), http.StatusUnprocessableEntity, "pingRoleId: You can't ping this role here.")
		e.addPingRoles()
		// Nor does it ping a role the page didn't show.
		const stale = "Message changed since you opened it."
		e.wantError("no ping shown", againReq(id), http.StatusConflict, stale)
		e.wantError("another shown", pingAgainReq(id, closedRole), http.StatusConflict, stale)
		if rec, _ := e.serve(pingAgainReq(id, 0)); rec.Code != http.StatusBadRequest {
			t.Errorf("role 0: %d", rec.Code)
		}
		for _, want := range []string{"bot message #c50: send, ping @news", ""} {
			if msg, summary := ask[Message](e, pingAgainReq(id, openRole)); !msg.Confirmed || summary != want {
				t.Errorf("landed %v: %+v, audit %q, want %q", landed, msg, summary, want)
			}
		}
		posts := e.rest.Created()[before:]
		if len(posts) != 1 {
			t.Fatalf("landed %v: %d posts", landed, len(posts))
		}
		wantMentions(t, "sent again", posts[0].Message.AllowedMentions, openRole)
		ask[Deleted](e, deleteReq(id))
	}
}

// TestPingLimit: the mention counts to the text's 2000, on an edit too.
func TestPingLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.addPingRoles()
	room := MaxContent - len(discord.RoleMention(openRole)) - 1
	fits, over := textInput(strings.Repeat("x", room)), textInput(strings.Repeat("x", room+1))
	msg, _ := ask[Message](e, pingReq(newID(), chanA, openRole, fits))
	if n := len(e.rest.Created()[0].Message.Content); n != MaxContent {
		t.Errorf("posted %d characters", n)
	}
	const want = "content: Text over 2,000 characters."
	e.wantError("send", pingReq(newID(), chanA, openRole, over), http.StatusUnprocessableEntity, want)
	e.wantError("edit", editReq(&msg, over), http.StatusUnprocessableEntity, want)
	ask[Message](e, editReq(&msg, fits))
}
