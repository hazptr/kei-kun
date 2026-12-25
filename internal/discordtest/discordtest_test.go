package discordtest_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

func TestRestRecordsCalls(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	if err := r.AddBan(1, 2, time.Hour, rest.WithReason("spam + links: 100%"), rest.WithCtx(ctx)); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteMessage(3, 4); err != nil {
		t.Fatal(err)
	}
	msg, err := r.CreateMessage(5, discord.MessageCreate{
		Content: "hi",
		Files:   []*discord.File{discord.NewFile("a.txt", "", strings.NewReader("body"))},
	}, rest.WithCtx(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if msg.ID == 0 || msg.ChannelID != 5 || msg.Content != "hi" {
		t.Errorf("created message = %+v", msg)
	}

	calls := r.Calls()
	if got, want := r.Methods(), []string{"AddBan", "DeleteMessage", "CreateMessage"}; !slices.Equal(got, want) {
		t.Fatalf("methods = %v, want %v", got, want)
	}
	if c := calls[0]; c.GuildID != 1 || c.UserID != 2 || c.DeleteSpan != time.Hour ||
		c.Reason != "spam + links: 100%" || !c.HasDeadline {
		t.Errorf("AddBan call = %+v", c)
	}
	if c := calls[1]; c.ChannelID != 3 || c.MessageID != 4 || c.Reason != "" || c.HasDeadline {
		t.Errorf("DeleteMessage call = %+v", c)
	}
	created := r.Created()
	if len(created) != 1 || created[0].Message.Content != "hi" ||
		!slices.Equal(created[0].Files, []discordtest.File{{Name: "a.txt", Content: "body"}}) {
		t.Errorf("created = %+v", created)
	}
}

func TestRestRecordsUpdateMessage(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	msg, err := r.UpdateMessage(5, 6, discord.NewMessageUpdate().WithEmbeds(discord.Embed{Title: "x"}))
	if err != nil {
		t.Fatal(err)
	}
	if msg.ID != 6 || msg.ChannelID != 5 || len(msg.Embeds) != 1 {
		t.Errorf("updated message = %+v", msg)
	}
	u := r.Updated()
	if len(u) != 1 || u[0].ChannelID != 5 || u[0].MessageID != 6 || u[0].Update.Embeds == nil || len(*u[0].Update.Embeds) != 1 {
		t.Errorf("updated = %+v", u)
	}
	r.Fail(discordtest.MethodUpdateMessage, errors.New("boom"))
	if _, err := r.UpdateMessage(5, 6, discord.NewMessageUpdate()); err == nil {
		t.Error("injected failure not returned")
	}
}

func TestRestFailures(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	errAll, errOne := errors.New("all"), errors.New("one")
	r.FailWhere(discordtest.MethodDeleteMessage, errOne, func(c discordtest.Call) bool { return c.MessageID == 2 })
	r.Fail(discordtest.MethodDeleteMessage, errAll)

	tests := []struct {
		name string
		id   snowflake.ID
		want error
	}{
		{"first matching rule wins", 2, errOne},
		{"catch-all rule", 3, errAll},
	}
	for _, tt := range tests {
		if err := r.DeleteMessage(1, tt.id); !errors.Is(err, tt.want) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
		}
	}
	if _, err := r.UpdateMember(1, 2, discord.MemberUpdate{}); err != nil {
		t.Errorf("other method failed: %v", err)
	}
	if n := len(r.Calls()); n != 3 {
		t.Errorf("recorded %d calls, want 3 (failed ones too)", n)
	}
}

func TestClientKnowsItself(t *testing.T) {
	t.Parallel()
	c := discordtest.Client(&discordtest.Rest{})
	if c.ID() != discordtest.SelfID {
		t.Errorf("ID() = %d, want %d", c.ID(), discordtest.SelfID)
	}
	ev := discordtest.GuildMessage(c, discord.Message{ID: 10, ChannelID: 11, Content: "x"})
	if ev.GuildID != discordtest.GuildID || ev.ChannelID != 11 || ev.MessageID != 10 ||
		ev.Client() != c { //nolint:forbidigo // checks the builder wires the client
		t.Errorf("event = %+v", ev.GenericGuildMessage)
	}
}

func TestSlashThroughRouter(t *testing.T) {
	t.Parallel()
	c := discordtest.Client(&discordtest.Rest{})
	mux := handler.New()
	mux.SlashCommand("/ping", func(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
		return e.CreateMessage(discord.NewMessageCreate().WithContent("pong"))
	})

	ev, got := discordtest.Slash(c, `{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"3",
		"channel_id":"4","data":{"type":1,"id":"5","name":"ping"}}`)
	mux.OnEvent(ev)

	all := got.All()
	if len(all) != 1 || all[0].Type != discord.InteractionResponseTypeCreateMessage {
		t.Fatalf("responses = %+v, want one message", all)
	}
	if mc, ok := all[0].Data.(discord.MessageCreate); !ok || mc.Content != "pong" {
		t.Errorf("response data = %#v, want content pong", all[0].Data)
	}
}

func TestRestGetMember(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.SetMember(discord.Member{User: discord.User{ID: 7}, RoleIDs: []snowflake.ID{8}})

	m, err := r.GetMember(1, 7)
	if err != nil || m.User.ID != 7 || m.GuildID != 1 || !slices.Equal(m.RoleIDs, []snowflake.ID{8}) {
		t.Errorf("GetMember(1, 7) = %+v, %v", m, err)
	}
	if _, err := r.GetMember(1, 9); !errors.Is(err, discordtest.ErrUnknownMember) {
		t.Errorf("GetMember of an unknown user: %v, want ErrUnknownMember", err)
	}
	if c := r.Calls(); len(c) != 2 || c[1].Method != discordtest.MethodGetMember || c[1].GuildID != 1 || c[1].UserID != 9 {
		t.Errorf("calls = %+v", c)
	}
}

func TestRestGetGuild(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	g := discord.RestGuild{Guild: discord.Guild{ID: 1, OwnerID: 7}, Roles: []discord.Role{{ID: 1, Permissions: discord.PermissionViewChannel}}}
	r.SetGuild(g)

	got, err := r.GetGuild(1, false)
	if err != nil || got.OwnerID != 7 || len(got.Roles) != 1 || got.Roles[0].Permissions != discord.PermissionViewChannel {
		t.Errorf("GetGuild(1) = %+v, %v", got, err)
	}
	if _, err := r.GetGuild(2, false); !errors.Is(err, discordtest.ErrUnknownGuild) {
		t.Errorf("GetGuild of an unknown guild: %v, want ErrUnknownGuild", err)
	}
	if c := r.Calls(); len(c) != 2 || c[1].Method != discordtest.MethodGetGuild || c[1].GuildID != 2 {
		t.Errorf("calls = %+v", c)
	}
	r.SetMember(discord.Member{User: discord.User{ID: 7}})
	if _, err := r.GetMember(2, 7); !errors.Is(err, discordtest.ErrUnknownGuild) {
		t.Errorf("GetMember in a guild not set: %v, want ErrUnknownGuild", err)
	}
	if _, err := r.GetMember(1, 7); err != nil {
		t.Errorf("GetMember in the guild set: %v", err)
	}
}

// TestRestNotFound: the fake's 404s are the *rest.Error disgo returns, so code under test
// reads them as it reads Discord's.
func TestRestNotFound(t *testing.T) {
	t.Parallel()
	for _, err := range []error{discordtest.ErrUnknownMember, discordtest.ErrUnknownGuild} {
		var re *rest.Error
		if !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode != http.StatusNotFound {
			t.Errorf("%v: not a 404 *rest.Error", err)
		}
	}
}

func TestRestGetUser(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.SetUser(discord.User{ID: 7, Username: "seven"})

	u, err := r.GetUser(7)
	if err != nil || u.ID != 7 || u.Username != "seven" {
		t.Errorf("GetUser(7) = %+v, %v", u, err)
	}
	if _, err := r.GetUser(9); !errors.Is(err, discordtest.ErrUnknownUser) {
		t.Errorf("GetUser of an unknown user: %v, want ErrUnknownUser", err)
	}
	if c := r.Calls(); len(c) != 2 || c[1].Method != discordtest.MethodGetUser || c[1].UserID != 9 {
		t.Errorf("calls = %+v", c)
	}
}

func TestRestCreateDMChannel(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	ch, err := r.CreateDMChannel(7)
	if err != nil || ch.ID() != 7 || len(ch.Recipients) != 1 || ch.Recipients[0].ID != 7 {
		t.Fatalf("DM channel = %+v, err %v; want channel 7 with user 7", ch, err)
	}
	if calls := r.Calls(); len(calls) != 1 || calls[0].Method != discordtest.MethodCreateDMChannel || calls[0].UserID != 7 {
		t.Errorf("calls = %+v", calls)
	}
	r.Fail(discordtest.MethodCreateDMChannel, errors.New("closed"))
	if _, err := r.CreateDMChannel(8); err == nil {
		t.Error("failed call returned no error")
	}
}

// TestRestOriginalResponse: a response read once is a message until it is deleted, and unknown then.
func TestRestOriginalResponse(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	first, err := r.GetInteractionResponse(1, "a")
	if err != nil {
		t.Fatal(err)
	}
	again, err := r.GetInteractionResponse(1, "a")
	if err != nil || again.ID != first.ID {
		t.Errorf("read again: %+v, %v", again, err)
	}
	if other, err := r.GetInteractionResponse(1, "b"); err != nil || other.ID == first.ID {
		t.Errorf("another interaction: %+v, %v", other, err)
	}
	if _, ok := r.Message(first.ID); !ok {
		t.Error("not a message")
	}
	if err := r.DeleteInteractionResponse(1, "a"); err != nil {
		t.Error(err)
	}
	_, get := r.GetInteractionResponse(1, "a")
	_, edit := r.UpdateInteractionResponse(1, "a", discord.MessageUpdate{})
	for what, err := range map[string]error{"get": get, "edit": edit, "delete": r.DeleteInteractionResponse(1, "a")} {
		if !errors.Is(err, discordtest.ErrUnknownMessage) {
			t.Errorf("%s after the delete: %v", what, err)
		}
	}
}
