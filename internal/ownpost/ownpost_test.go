package ownpost

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/reply"
)

const (
	channel = snowflake.ID(1215000000000000050)
	other   = snowflake.ID(1215000000000000051)
)

// sentAt is when the tests' post was sent.
func sentAt() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }

// self is a message of the bot's in channel, sent after sentAt by after.
func self(after time.Duration, content string, embeds ...discord.Embed) discord.Message {
	return discord.Message{
		ID: snowflake.New(sentAt().Add(after)), ChannelID: channel, Author: discord.User{ID: discordtest.SelfID, Bot: true},
		Content: content, Embeds: embeds,
	}
}

func TestFind(t *testing.T) {
	t.Parallel()
	card := discord.Embed{Type: discord.EmbedTypeRich, Title: "Title"}
	preview := discord.Embed{Type: discord.EmbedTypeRich, Title: "A page"}
	text, both := reply.Body{Content: "Hello"}, reply.Body{Content: "Hello", Embed: &reply.Embed{Title: "Title"}}
	with := func(set func(m *discord.Message)) discord.Message {
		m := self(time.Second, "Hello")
		set(&m)
		return m
	}
	tests := []struct {
		name string
		body reply.Body
		msg  discord.Message
		want bool
	}{
		{"the text", text, self(time.Second, "Hello"), true},
		{"a link's preview", text, self(time.Second, "Hello", preview), true},
		{"another text", text, self(time.Second, "Hello!"), false},
		{"Discord's clock behind", text, self(-scanSlack+time.Second, "Hello"), true},
		{"before", text, self(-scanSlack-time.Second, "Hello"), false},
		{"another channel", text, with(func(m *discord.Message) { m.ChannelID = other }), false},
		{"another author", text, with(func(m *discord.Message) { m.Author.ID = other }), false},
		{"silent", text, with(func(m *discord.Message) { m.Flags = discord.MessageFlagSuppressNotifications }), false},
		{"an answer", text, with(func(m *discord.Message) { m.MessageReference = &discord.MessageReference{} }), false},
		{"text and embed", both, self(time.Second, "Hello", card), true},
		{"with a preview", both, self(time.Second, "Hello", preview, card), true},
		{"without its embed", both, self(time.Second, "Hello"), false},
		{"another embed", both, self(time.Second, "Hello", preview), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &discordtest.Rest{}
			r.SetMessage(tt.msg)
			ids, err := Find(t.Context(), r, channel, discordtest.SelfID, tt.body, sentAt())
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(ids, tt.msg.ID); got != tt.want || len(ids) > 1 {
				t.Errorf("found %v, want found %v", ids, tt.want)
			}
		})
	}
}

// TestFindAll: every post that says it, the oldest first.
func TestFindAll(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	want := make([]snowflake.ID, 0, 3)
	for i := range 3 {
		m := self(time.Duration(i)*time.Minute, "Hello")
		r.SetMessage(m)
		want = append(want, m.ID)
	}
	got, err := Find(t.Context(), r, channel, discordtest.SelfID, reply.Body{Content: "Hello"}, sentAt())
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("found %v, %v; want %v", got, err, want)
	}
}

// refusing is Discord refusing to list messages.
type refusing struct{ err error }

func (r refusing) GetMessages(_, _, _, _ snowflake.ID, _ int, _ ...rest.RequestOpt) ([]discord.Message, error) {
	return nil, r.err
}

func TestFindFails(t *testing.T) {
	t.Parallel()
	want := discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess)
	ids, err := Find(t.Context(), refusing{want}, channel, discordtest.SelfID, reply.Body{Content: "Hello"}, sentAt())
	if !errors.Is(err, want) || ids != nil {
		t.Errorf("%v, %v; want the call's error", ids, err)
	}
}

// TestCall: a call ends with its context, and has a deadline of its own.
func TestCall(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := &discordtest.Rest{}
	for _, ctx := range []context.Context{t.Context(), ctx} {
		if err := Call(ctx, func(opt rest.RequestOpt) error {
			_, err := r.CreateMessage(channel, discord.MessageCreate{Content: "Hello"}, opt)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	c := r.Created()
	if len(c) != 2 || !c[0].HasDeadline || c[0].CtxDone || !c[1].CtxDone {
		t.Errorf("calls: %+v", c)
	}
}

// TestSave: what Discord did is recorded though the call's context has ended.
func TestSave(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	want := errors.New("no connection")
	err := Save(ctx, func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
			t.Errorf("deadline %v, %v", ok, ctx.Err())
		}
		return want
	})
	if !errors.Is(err, want) {
		t.Errorf("got %v, want %v", err, want)
	}
}

func TestNonce(t *testing.T) {
	t.Parallel()
	a, b := uuid.New(), uuid.New()
	if n := Nonce(a); n != Nonce(a) || n == Nonce(b) || len(n) > 25 {
		t.Errorf("nonces %q, %q", n, Nonce(b))
	}
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		err    error
		gone   bool
		reason string
	}{
		{"message", discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownMessage), true, "Not Found"},
		{"channel", discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel), true, "Not Found"},
		{"404 without a code", discordtest.RESTError(http.StatusNotFound, 0), false, "Not Found"},
		{"access", discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess), false, "Forbidden"},
		{"Discord's words", &rest.Error{Message: "Cannot send"}, false, "Cannot send"},
		{"timeout", context.DeadlineExceeded, false, ""},
	}
	for _, tt := range tests {
		if gone, reason := Gone(tt.err), Reason(tt.err); gone != tt.gone || reason != tt.reason {
			t.Errorf("%s: %v, %q; want %v, %q", tt.name, gone, reason, tt.gone, tt.reason)
		}
	}
}
