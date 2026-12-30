package botmsg

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/ownpost"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestRoutes: every route needs botmsg.send, and those that call Discord have the time for it.
func TestRoutes(t *testing.T) {
	t.Parallel()
	s, err := webapi.Collect(&Module{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Cap != CapSend || len(s.Endpoints) != 7 {
		t.Errorf("section under %s with %d routes", s.Cap, len(s.Endpoints))
	}
	for _, ep := range s.Endpoints {
		var want time.Duration
		if ep.Method != http.MethodGet {
			want = 25 * time.Second
		}
		if ep.Cap != CapSend || ep.Timeout != want {
			t.Errorf("%s %s: %s, %v", ep.Method, ep.Path, ep.Cap, ep.Timeout)
		}
	}
	if turnTimeout+ownpost.CallTimeout+answerIn > changeTimeout {
		t.Error("a request that waited its turn has no time for a call")
	}
}

// TestWho: a sender has the channels they can write in themselves: the picker, sending, the list and
// each message. The owner and Administrators have all.
func TestWho(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	seen := []snowflake.ID{chanB, chanA, voice, hidden, readOnly, mute, plain}
	for _, tt := range []struct {
		viewer        snowflake.ID
		sees, targets []snowflake.ID
	}{
		{staffID, []snowflake.ID{chanB, chanA, voice, readOnly, mute, plain}, []snowflake.ID{chanB, chanA, mute, plain}},
		{ownerID, seen, []snowflake.ID{chanB, chanA, hidden, readOnly, mute, plain}},
		{adminID, seen, []snowflake.ID{chanB, chanA, hidden, readOnly, mute, plain}},
	} {
		got, _ := ask[Channels](e, request{method: http.MethodGet, pattern: PathChannels, viewer: tt.viewer})
		var sees, targets []snowflake.ID
		for _, ch := range got.Channels {
			sees = append(sees, ch.ID)
		}
		for _, to := range got.Targets {
			targets = append(targets, to.ChannelID)
			want := map[snowflake.ID][2][]string{
				mute: {{"Send Messages"}, {"Send Messages"}}, plain: {{}, {"Embed Links"}},
			}[to.ChannelID]
			if !slices.Equal(to.Missing, want[0]) || !slices.Equal(to.MissingEmbed, want[1]) {
				t.Errorf("%d misses %q, for an embed %q", to.ChannelID, to.Missing, to.MissingEmbed)
			}
		}
		if !slices.Equal(sees, tt.sees) || !slices.Equal(targets, tt.targets) {
			t.Errorf("%d sees %v and sends to %v", tt.viewer, sees, targets)
		}
	}

	const no = "channelId: Channel not available."
	for _, ch := range []snowflake.ID{hidden, readOnly, voice, thread, unknown} {
		e.wantError("staff send to "+ch.String(), sendReq(newID(), ch, textInput("Hello")), http.StatusUnprocessableEntity, no)
	}
	e.wantError("the bot can't write", sendReq(newID(), mute, textInput("Hello")), http.StatusUnprocessableEntity, "channelId: Missing: Send Messages.")
	e.wantError("the bot can't embed", sendReq(newID(), plain, bothInput("a", "b")), http.StatusUnprocessableEntity, "channelId: Missing: Embed Links.")
	e.wantError("two reasons", sendReq(newID(), voice, Input{}), http.StatusUnprocessableEntity, no, "content: Text or embed missing.")
	if n := len(e.rest.Methods()); n != 0 {
		t.Errorf("%d calls for refused messages", n)
	}

	var ids []string
	for _, ch := range []snowflake.ID{hidden, readOnly} {
		req := sendReq(newID(), ch, textInput("Hello"))
		req.viewer = ownerID
		msg, _ := ask[Message](e, req)
		ids = append([]string{msg.ID}, ids...)
		e.advance(time.Second)
		for _, q := range []request{getReq(msg.ID), editReq(&msg, textInput("x")), deleteReq(msg.ID), againReq(msg.ID)} {
			e.wantError("staff "+q.method, q, http.StatusNotFound)
		}
	}
	e.wantListed("none of theirs", staffID)
	e.wantListed("the owner", ownerID, ids...)
	e.wantListed("an Administrator", adminID, ids...)
}

// TestLostRights: a sender who may no longer write in the channel has its messages no more, until they may.
func TestLostRights(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msg := e.send(chanA, textInput("Hello"))
	e.client.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: discord.PermissionViewChannel})
	e.wantListed("without Send Messages", staffID)
	e.wantError("read", getReq(msg.ID), http.StatusNotFound)
	e.wantListed("the owner", ownerID, msg.ID)
}

// TestList: newest first, by pages, with what the page shows.
func TestList(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	want := make([]string, 0, 5)
	for i := range 5 {
		if i != 3 { // two at the same time go by ID
			e.advance(time.Second)
		}
		want = append(want, e.send(chanA, textInput("Hello")).ID)
	}
	if want[2] > want[3] {
		want[2], want[3] = want[3], want[2]
	}
	slices.Reverse(want)
	var got []string
	q := listReq()
	q.query = "limit=2"
	for pages := 1; ; pages++ {
		page, _ := ask[Messages](e, q)
		for i := range page.Items {
			got = append(got, page.Items[i].ID)
		}
		if page.Next == "" {
			if pages != 3 {
				t.Errorf("%d pages", pages)
			}
			break
		}
		q.query = "limit=2&before=" + page.Next
	}
	if !slices.Equal(got, want) {
		t.Errorf("listed %q, want %q", got, want)
	}
	q.query = "before=x"
	e.wantError("a bad cursor", q, http.StatusBadRequest)

	e.advance(time.Second)
	in := bothInput("", "Rules")
	in.Embed.Color = 7
	e.lost(chanB, in, false)
	page, _ := ask[Messages](e, listReq())
	row := page.Items[0]
	if row.Channel != "c51" || row.ChannelID != chanB || row.Title != "Rules" || row.Preview != "Be kind" || row.Color != 7 || row.Confirmed ||
		row.SentBy != staffID || !row.SentAt.Equal(e.clk.Now()) || page.People[staffID].Name == "" || !page.Items[1].Confirmed {
		t.Errorf("row %+v", row)
	}
}

// TestEdit: the edit goes to Discord and into the row; a later one from the old page is a conflict.
func TestEdit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := e.send(chanA, bothInput("Hello", "Rules"))
	e.advance(time.Minute)
	q := editReq(&first, textInput("Bye"))
	q.viewer = adminID
	got, summary := ask[Message](e, q)
	if p := e.posted(chanA)[0]; p.Content != "Bye" || len(p.Embeds) != 0 {
		t.Errorf("Discord shows %+v", p)
	}
	if got.Input.Content != "Bye" || got.Input.Embed != nil || got.SentBy != staffID || got.EditedBy == nil || *got.EditedBy != adminID ||
		got.EditedAt == nil || !got.EditedAt.Equal(e.clk.Now()) || !got.SentAt.Equal(first.SentAt) || got.People[adminID].Name == "" ||
		summary != "bot message #c50: edit" {
		t.Errorf("%+v, audit %q", got, summary)
	}
	if n := len(e.calls(func() {
		e.wantError("stale", editReq(&first, textInput("x")), http.StatusConflict, "Message changed since you opened it.")
	})); n != 0 {
		t.Errorf("%d calls for a stale edit", n)
	}

	// Without a clear answer nothing is stored, and saving again does no harm.
	e.rest.lose(discordtest.MethodUpdateMessage)
	e.wantError("no answer", editReq(&got, textInput("Hi")), http.StatusBadGateway, "No answer from Discord.")
	if now, _ := ask[Message](e, getReq(got.ID)); now.Input.Content != "Bye" || !now.UpdatedAt.Equal(got.UpdatedAt) {
		t.Errorf("stored without an answer: %+v", now)
	}
	if again, _ := ask[Message](e, editReq(&got, textInput("Hi"))); again.Input.Content != "Hi" || e.posted(chanA)[0].Content != "Hi" {
		t.Errorf("saved again: %+v", again)
	}

	open := e.lost(chanA, textInput("Hello"), false)
	e.wantError("not confirmed", editReq(&open, textInput("x")), http.StatusConflict, "Message changed since you opened it.")
}

// TestEditLocked: an edit needs Embed Links for an embed, but no Send Messages.
func TestEditLocked(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msg := e.send(chanA, textInput("Hello"))
	e.client.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: discord.PermissionViewChannel})
	e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Position: 5})
	q := editReq(&msg, textInput("Bye"))
	q.viewer = ownerID
	got, _ := ask[Message](e, q)
	if got.Input.Content != "Bye" {
		t.Errorf("%+v", got)
	}
	q = editReq(&got, bothInput("", "Rules"))
	q.viewer = ownerID
	e.wantError("embed", q, http.StatusUnprocessableEntity, "channelId: Missing: Embed Links.")
}

// TestDelete: the message goes in Discord and from the list.
func TestDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msg := e.send(chanA, textInput("Hello"))
	e.rest.failNext(discordtest.MethodDeleteMessage, errLost)
	e.wantError("no answer", deleteReq(msg.ID), http.StatusBadGateway, "No answer from Discord.")
	e.wantListed("kept", staffID, msg.ID)
	if _, summary := ask[Deleted](e, deleteReq(msg.ID)); summary != "bot message #c50: delete" || len(e.posted(chanA)) != 0 {
		t.Errorf("audit %q, %d posts", summary, len(e.posted(chanA)))
	}
	e.wantListed("deleted", staffID)
	e.wantError("again", deleteReq(msg.ID), http.StatusNotFound)

	// Not confirmed: looked for first. Without an answer to that the row stays.
	for _, landed := range []bool{true, false} {
		msg = e.lost(chanA, textInput("Hello"), landed)
		e.rest.failNext(discordtest.MethodGetMessages, errLost)
		e.wantError("no look", deleteReq(msg.ID), http.StatusBadGateway, "No answer from Discord.")
		ask[Deleted](e, deleteReq(msg.ID))
		if n := len(e.posted(chanA)); n != 0 {
			t.Errorf("landed %v: %d posts left", landed, n)
		}
		e.wantListed("dropped", staffID)
	}

	// Without Read Message History the look finds nothing, whatever is there.
	msg = e.lost(chanA, textInput("Hello"), true)
	e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Permissions: Permissions.Remove(discord.PermissionReadMessageHistory)})
	if calls := e.calls(func() {
		e.wantError("can't look", deleteReq(msg.ID), http.StatusUnprocessableEntity, "channelId: Missing: Read Message History.")
	}); len(calls) != 0 {
		t.Errorf("calls %q", calls)
	}
	e.wantListed("kept", staffID, msg.ID)
}

// TestDeletedInDiscord: the delete events drop the row; one missed is noticed at the next change.
func TestDeletedInDiscord(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msgs := make([]Message, 5)
	ids := make([]snowflake.ID, 5)
	for i := range msgs {
		e.advance(time.Second)
		msgs[i] = e.send(chanA, textInput("Hello"))
		ids[i] = e.posted(chanA)[0].ID
	}
	var subs core.Subscriptions
	e.m.Listen(&subs)
	sent := []bot.Event{
		discordtest.GuildMessageDelete(e.client, discordtest.GuildID, chanA, ids[0]),
		discordtest.BulkDelete(e.client, discordtest.GuildID, chanA, 1, ids[1], ids[2]),
	}
	if len(subs.List()) != len(sent) {
		t.Fatalf("%d subscriptions, the test sends %d events", len(subs.List()), len(sent))
	}
	done := e.rest.Forbid(t) // the seam test of ADR 0014 §2
	for _, ev := range sent {
		for _, s := range subs.List() {
			if s.Event == reflect.TypeOf(ev) {
				if err := s.Handle(t.Context(), ev); err != nil {
					t.Error(err)
				}
			}
		}
	}
	done()
	e.wantListed("after the events", staffID, msgs[4].ID, msgs[3].ID)

	e.rest.RemoveMessage(ids[3])
	e.wantError("save", editReq(&msgs[3], textInput("x")), http.StatusNotFound)
	e.wantListed("noticed at Save", staffID, msgs[4].ID)
	e.rest.RemoveMessage(ids[4])
	ask[Deleted](e, deleteReq(msgs[4].ID))
	e.wantListed("noticed at Delete", staffID)
}

// TestDeletedChannel: its messages stay, for who sent them, the owner and Administrators, to copy and delete.
func TestDeletedChannel(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	req := sendReq(newID(), hidden, textInput("Hello"))
	req.viewer = ownerID
	msg, _ := ask[Message](e, req)
	e.advance(time.Second)
	open := e.lost(chanA, textInput("Hello"), true)
	e.client.Caches.RemoveChannel(hidden)
	e.client.Caches.RemoveChannel(chanA)
	e.wantListed("their own", staffID, open.ID)
	e.wantListed("another sender", otherID)
	for _, all := range []snowflake.ID{ownerID, adminID} {
		e.wantListed("all", all, open.ID, msg.ID)
	}
	for _, q := range []request{getReq(msg.ID), deleteReq(msg.ID), editReq(&msg, textInput("x")), againReq(msg.ID)} {
		e.wantError("someone else's: "+q.method, q, http.StatusNotFound)
	}
	owned := func(q request) request { q.viewer = ownerID; return q }
	for _, id := range []string{msg.ID, open.ID} {
		got, _ := ask[Message](e, owned(getReq(id)))
		if got.Channel != "" || got.URL != "" || got.Input.Content != "Hello" {
			t.Errorf("%+v", got)
		}
	}
	calls := e.calls(func() {
		e.wantError("edit", owned(editReq(&msg, textInput("x"))), http.StatusUnprocessableEntity, "channelId: Channel not available.")
		if _, summary := ask[Deleted](e, owned(deleteReq(msg.ID))); summary != "bot message "+hidden.String()+": delete" {
			t.Errorf("audit %q", summary)
		}
		ask[Deleted](e, deleteReq(open.ID))
	})
	if len(calls) != 0 {
		t.Errorf("calls %q in deleted channels", calls)
	}
	e.wantListed("deleted", ownerID)
}

// TestOutage: while the server isn't cached whole a channel may be a hidden one.
func TestOutage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msg := e.send(chanA, textInput("Hello"))
	mem := e.member(staffID)
	e.client.Caches.RemoveGuild(discordtest.GuildID)
	e.client.Caches.RemoveChannel(chanA)
	for _, q := range []request{listReq(), getReq(msg.ID), deleteReq(msg.ID), sendReq(newID(), chanA, textInput("x"))} {
		q.session = &mem
		e.wantError(q.method, q, http.StatusServiceUnavailable)
	}
}

// TestBadIDs: an ID that isn't one as the form makes it names no message and starts none.
func TestBadIDs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, id := range []string{"", "x", "5", "00000000-0000-0000-0000-000000000000", newID() + "0"} {
		e.wantError("send "+id, sendReq(id, chanA, textInput("Hello")), http.StatusBadRequest)
		e.wantError("read "+id, getReq(id), http.StatusNotFound)
	}
	e.wantError("unknown", getReq(newID()), http.StatusNotFound)
	id := newID() // the form's has no dashes
	if msg, _ := ask[Message](e, sendReq(strings.ReplaceAll(id, "-", ""), chanA, textInput("Hello"))); msg.ID != id {
		t.Errorf("sent as %s, answered %s", id, msg.ID)
	}
}

// TestMissingMeanwhile: a permission taken away between the check and the call is named.
func TestMissingMeanwhile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	denied := discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction)
	msg := message{channel: mute}
	err := e.m.failure(t.Context(), "x", &msg, denied)
	if err == nil || err.Error() != "refused: Missing: Send Messages." {
		t.Errorf("%v", err)
	}
}
