package botmsg

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/ownpost"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestSend: the message is posted as written, not silent, its row confirmed, and shown with its link.
func TestSend(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, tt := range []struct {
		name string
		ch   snowflake.ID
		in   Input
	}{
		{"text", chanA, textInput("Hello")},
		{"embed", chanB, Input{Embed: &reply.Embed{Title: "Rules"}}},
		{"both", chanA, bothInput("Read this", "Rules")},
		{"text where embeds aren't allowed", plain, textInput("Hello")},
	} {
		id := newID()
		msg, summary := ask[Message](e, sendReq(id, tt.ch, tt.in))
		posts := e.rest.Created()
		p := posts[len(posts)-1]
		if p.ChannelID != tt.ch || p.Message.Content != tt.in.Content || len(p.Message.Embeds) != boolInt(tt.in.Embed != nil) ||
			p.Message.Flags != 0 || !p.Message.EnforceNonce || p.Message.Nonce == "" || len(p.Message.Nonce) > 25 || !p.HasDeadline {
			t.Errorf("%s: posted %+v", tt.name, p.Message)
		}
		if !msg.Confirmed || msg.ID != id || msg.SentBy != staffID || msg.EditedBy != nil || msg.EditedAt != nil ||
			msg.URL != discord.MessageURL(discordtest.GuildID, tt.ch, e.posted(tt.ch)[0].ID) || msg.People[staffID].Name == "" {
			t.Errorf("%s: %+v", tt.name, msg)
		}
		if want := "bot message #c" + tt.ch.String()[17:] + ": send"; summary != want {
			t.Errorf("%s: audit %q, want %q", tt.name, summary, want)
		}
		if got, _ := ask[Message](e, getReq(id)); !got.UpdatedAt.Equal(msg.UpdatedAt) || got.Input.Content != tt.in.Content {
			t.Errorf("%s: read back %+v", tt.name, got)
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestSendTwice: the same request again is answered with the same message, one changed since is told so.
// Neither sends or is in the audit.
func TestSendTwice(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := newID()
	first, _ := ask[Message](e, sendReq(id, chanA, textInput("Hello")))
	for _, q := range []request{sendReq(id, chanA, textInput("Hello")), againReq(id)} {
		if again, summary := ask[Message](e, q); again.URL != first.URL || summary != "" {
			t.Errorf("%s %+v, audit %q, want %+v", q.pattern, again, summary, first)
		}
	}
	for _, q := range []request{
		sendReq(id, chanB, textInput("Hello")), sendReq(id, chanA, textInput("Other")), sendReq(id, chanA, Input{}),
		sendReq(id, chanA, bothInput("Hello", "Rules")),
	} {
		e.wantError("changed since", q, http.StatusConflict, "Already sent to #c50.")
	}
	rec, _ := e.serve(sendReq(id, chanB, textInput("Hello")))
	if got := decode[struct{ Error struct{ Data AlreadySent } }](t, rec, http.StatusConflict).Error.Data.ID; got != id {
		t.Errorf("names %q, want %q", got, id)
	}
	open := e.lost(chanA, textInput("Lost"), true)
	e.wantError("not confirmed", sendReq(open.ID, chanA, textInput("Other")), http.StatusConflict,
		"Already tried in #c50. It may have been posted.")
	ask[Deleted](e, deleteReq(open.ID))
	if n := len(e.posted(chanA)) + len(e.posted(chanB)); n != 1 {
		t.Errorf("%d posts", n)
	}
	e.wantListed("one row", staffID, id)

	// Of one in a channel the viewer can't have, nothing is told.
	other := sendReq(id, chanA, textInput("Hello"))
	hid := newID()
	req := sendReq(hid, hidden, textInput("Secret"))
	req.viewer = ownerID
	ask[Message](e, req)
	other.body = SendMessage{ID: hid, ChannelID: chanA, Message: textInput("Hello")}
	e.wantError("a hidden message's ID", other, http.StatusNotFound)
}

// TestSendTwiceAtOnce: one request to Discord, one row, the same answer. Run it with -race -count.
func TestSendTwiceAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := newID()
	got := make([]Message, 4)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			rec, _ := e.serve(sendReq(id, chanA, bothInput("Hello", "Rules")))
			got[i] = decode[Message](t, rec, http.StatusOK)
		})
	}
	wg.Wait()
	for i := range got {
		if got[i].URL == "" || got[i].URL != got[0].URL || !got[i].UpdatedAt.Equal(got[0].UpdatedAt) {
			t.Errorf("answer %d: %+v, want %+v", i, got[i], got[0])
		}
	}
	if n := len(e.rest.Created()); n != 1 {
		t.Errorf("%d posts", n)
	}
	e.wantListed("one row", staffID, id)
}

// TestSendRefused: what Discord refuses leaves no row, and the same form can send again.
func TestSendRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	reason := discordtest.RESTError(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody)
	var re *rest.Error
	if !errors.As(reason, &re) {
		t.Fatal("no REST error")
	}
	re.Message = "Invalid Form Body"
	req := sendReq(newID(), chanA, textInput("Hello"))
	e.rest.failNext(discordtest.MethodCreateMessage, reason)
	e.wantError("refused", req, http.StatusUnprocessableEntity, ": Discord: Invalid Form Body")
	e.wantListed("refused", staffID)

	e.rest.failNext(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel))
	e.wantError("channel gone meanwhile", req, http.StatusUnprocessableEntity, "channelId: Channel not available.")
	e.wantListed("channel gone", staffID)

	if msg, _ := ask[Message](e, req); !msg.Confirmed {
		t.Error("not sent after a refusal")
	}
}

// TestSendUnconfirmed: without an answer the message stays, not confirmed; Send if missing finds the one that
// landed, else posts it, once.
func TestSendUnconfirmed(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		landed bool
		want   []string // the calls of Send if missing
	}{
		{"landed", true, []string{discordtest.MethodGetMessages}},
		{"not landed", false, []string{discordtest.MethodGetMessages, discordtest.MethodCreateMessage}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, in := range []Input{textInput("Hello  there\n"), {Embed: &reply.Embed{Title: "Rules"}}, bothInput("Hello", "Rules")} {
				e := newEnv(t)
				msg := e.lost(chanA, in, tt.landed)
				if tt.landed {
					// What Discord gives back: trimmed, with a preview before the embed.
					p := e.posted(chanA)[0]
					p.Content = strings.TrimSpace(p.Content)
					p.Embeds = append([]discord.Embed{{Type: discord.EmbedTypeLink, Title: "x"}}, p.Embeds...)
					e.rest.SetMessage(p)
				}
				e.advance(time.Hour)
				if dup, _ := ask[Message](e, sendReq(msg.ID, chanA, in)); dup.Confirmed {
					t.Error("the form's second press confirmed it")
				}
				var again Message
				if got := e.calls(func() { again, _ = ask[Message](e, againReq(msg.ID)) }); !slices.Equal(got, tt.want) {
					t.Errorf("calls %q, want %q", got, tt.want)
				}
				if posts := e.posted(chanA); !again.Confirmed || len(posts) != 1 || again.URL != discord.MessageURL(discordtest.GuildID, chanA, posts[0].ID) {
					t.Errorf("%+v, %d posts", again, len(posts))
				}
				// One more press does nothing.
				if got := e.calls(func() { ask[Message](e, againReq(msg.ID)) }); len(got) != 0 {
					t.Errorf("calls once confirmed %q", got)
				}
			}
		})
	}
}

// TestRestart: a row whose post a restart cut off is one without an answer.
func TestRestart(t *testing.T) {
	t.Parallel()
	for _, landed := range []bool{true, false} {
		e := newEnv(t)
		id := newID()
		parsed, _ := parseID(id)
		at := e.m.now()
		msg := message{id: parsed, channel: chanA, body: reply.Body{Content: "Hello"}, sentBy: staffID, sentAt: at, updatedAt: at}
		if err := insert(t.Context(), e.pool, discordtest.GuildID, &msg); err != nil {
			t.Fatal(err)
		}
		if landed {
			if _, err := e.rest.CreateMessage(chanA, msg.body.Create(ownpost.Nonce(msg.id))); err != nil {
				t.Fatal(err)
			}
		}
		e.advance(time.Hour)
		if again, _ := ask[Message](e, againReq(id)); !again.Confirmed || len(e.posted(chanA)) != 1 || len(e.rest.Created()) != 1 {
			t.Errorf("landed %v: %+v, %d posts", landed, again, len(e.posted(chanA)))
		}
	}
}

// TestFind: only the message itself is taken for it, among more than a page of newer ones and after a
// second attempt that landed.
func TestFind(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	other := e.send(chanA, textInput("Hello")) // the same text, another row's
	e.advance(time.Second)
	post := func(set func(m *discord.Message)) {
		id := snowflake.New(e.clk.Now()) + snowflake.ID(len(e.posted(chanA)))
		m := discord.Message{ID: id, ChannelID: chanA, Author: discord.User{ID: discordtest.SelfID, Bot: true}, Content: "Hello"}
		set(&m)
		e.rest.SetMessage(m)
	}
	post(func(m *discord.Message) { m.Flags = discord.MessageFlagSuppressNotifications }) // a sticky
	post(func(m *discord.Message) { m.MessageReference = &discord.MessageReference{} })   // a tag's answer
	post(func(m *discord.Message) { m.Content = "Hello!" })
	msg := e.lost(chanA, textInput("Hello"), false)
	e.rest.lose(discordtest.MethodCreateMessage)
	e.advance(10 * time.Minute)
	if second, _ := ask[Message](e, againReq(msg.ID)); second.Confirmed {
		t.Fatal("a second attempt without an answer is confirmed")
	}
	landed := e.posted(chanA)[0].ID
	e.advance(time.Minute)
	for i := range 150 {
		e.rest.SetMessage(discord.Message{
			ID: snowflake.New(e.clk.Now()) + snowflake.ID(i), ChannelID: chanA, Author: discord.User{ID: otherID}, Content: "Hello",
		})
	}
	again, _ := ask[Message](e, againReq(msg.ID))
	if want := discord.MessageURL(discordtest.GuildID, chanA, landed); again.URL != want || again.URL == other.URL {
		t.Errorf("found %q, want %q", again.URL, want)
	}
	if n := len(e.rest.Created()); n != 2 {
		t.Errorf("%d posts, want the other one and one attempt", n)
	}
}

// TestSendAgainFails: whatever comes of it, the row and its text stay.
func TestSendAgainFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msg := e.lost(chanA, textInput("Hello"), false)
	e.rest.failNext(discordtest.MethodGetMessages, errLost)
	if again, _ := ask[Message](e, againReq(msg.ID)); again.Confirmed || len(e.posted(chanA)) != 0 {
		t.Error("posted without looking")
	}
	e.rest.failNext(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction))
	rec, _ := e.serve(againReq(msg.ID))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("refused: %d", rec.Code)
	}
	e.wantListed("kept", staffID, msg.ID)
	e.client.Caches.RemoveChannel(chanA)
	e.wantError("channel deleted", againReq(msg.ID), http.StatusUnprocessableEntity, "channelId: Channel not available.")
}

// TestGoneClient: a phone that goes offline after the press doesn't cut the post short.
func TestGoneClient(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.held = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	id := newID()
	var wg sync.WaitGroup
	wg.Go(func() { e.serveCtx(ctx, sendReq(id, chanA, textInput("Hello"))) })
	<-e.rest.held
	cancel()
	e.rest.held <- struct{}{}
	wg.Wait()
	if c := e.rest.Created(); len(c) != 1 || c[0].CtxDone || !c[0].HasDeadline {
		t.Errorf("the request's end ended the call: %+v", c)
	}
	if msg, _ := ask[Message](e, getReq(id)); !msg.Confirmed {
		t.Error("not confirmed")
	}
}

// TestTurns: a request that can't have its turn does nothing, and the token comes back whatever happens.
func TestTurns(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.sending <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/x", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.m.begin(r); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err %v", err)
	}
	<-e.m.sending
	e.serve(sendReq(newID(), voice, textInput("Hello")))
	e.serve(againReq(newID()))
	e.serve(deleteReq(newID()))
	if n := len(e.m.sending); n != 0 {
		t.Errorf("%d tokens held", n)
	}
}

// TestNoPings: whatever a message mentions, sent or edited, it allows no mention.
func TestNoPings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := bothInput("@everyone @here <@&1215000000000000031> <@1215000000000000021>", "@everyone")
	in.Embed.Description = "<@&1215000000000000031> <@1215000000000000021>"
	msg := e.send(chanA, in)
	in.Content += "!"
	ask[Message](e, editReq(&msg, in))
	edits := e.rest.Updated()
	if len(edits) != 1 {
		t.Fatalf("%d edits", len(edits))
	}
	for _, am := range []*discord.AllowedMentions{e.rest.Created()[0].Message.AllowedMentions, edits[0].Update.AllowedMentions} {
		if am == nil || len(am.Parse)+len(am.Roles)+len(am.Users) != 0 || am.RepliedUser {
			t.Errorf("mentions allowed: %+v", am)
		}
	}
}

// TestLimits: Discord's limits and what is blank, on send and on edit.
func TestLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msg := e.send(chanA, textInput("Hello"))
	field := func(n int) reply.EmbedField { return reply.EmbedField{Name: "n", Value: strings.Repeat("x", n)} }
	embed := func(last int) *reply.Embed {
		return &reply.Embed{Description: strings.Repeat("x", 4000), Fields: []reply.EmbedField{field(1023), field(last)}}
	}
	for _, tt := range []struct {
		name string
		in   Input
		want string // "" is taken
	}{
		{"2000 characters", textInput(strings.Repeat("x", 2000)), ""},
		{"2001 characters", textInput(strings.Repeat("x", 2001)), "content: Text over 2,000 characters."},
		{"1001 of two units", textInput(strings.Repeat("😀", 1001)), "content: Text over 2,000 characters."},
		{"embed of 6000", Input{Embed: embed(975)}, ""},
		{"embed of 6001", Input{Embed: embed(976)}, "embed: "},
		{"blank embed, text", Input{Content: "Hi", Embed: &reply.Embed{Color: 5}}, ""},
		{"embed, blank text", Input{Content: " \n", Embed: &reply.Embed{Title: "Rules"}}, ""},
		{"both blank", Input{Content: " ", Embed: &reply.Embed{Title: " "}}, "content: Text or embed missing."},
		{"nothing", Input{}, "content: Text or embed missing."},
	} {
		for _, q := range []request{sendReq(newID(), chanA, tt.in), editReq(&msg, tt.in)} {
			rec, _ := e.serve(q)
			if tt.want == "" {
				got := decode[Message](t, rec, http.StatusOK)
				if q.method == http.MethodPatch {
					msg = got
				}
				if strings.TrimSpace(tt.in.Content) != got.Input.Content {
					t.Errorf("%s: content %q", tt.name, got.Input.Content)
				}
				continue
			}
			fields := decode[webapi.Envelope](t, rec, http.StatusUnprocessableEntity).Error.Fields
			if len(fields) != 1 || !strings.HasPrefix(fields[0].Field+": "+fields[0].Message, tt.want) {
				t.Errorf("%s: %+v, want %q", tt.name, fields, tt.want)
			}
		}
	}
}
