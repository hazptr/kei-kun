package logpost_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// fixedClock is the tests' clock: a fixed time.
func fixedClock() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

func embeds(n int) []discord.Embed {
	out := make([]discord.Embed, n)
	for i := range out {
		out[i] = discord.Embed{Title: string(rune('a' + i))}
	}
	return out
}

func TestEnqueue(t *testing.T) {
	t.Parallel()
	role := snowflake.ID(9)
	tests := []struct {
		name    string
		channel snowflake.ID
		post    logpost.Post
		want    []discord.MessageCreate // files are checked by count
	}{
		{name: "log off", channel: 0, post: logpost.Post{Embeds: embeds(1)}},
		{name: "empty post", channel: 5, post: logpost.Post{}},
		{
			name: "embeds, no pings", channel: 5, post: logpost.Post{Embeds: embeds(3)},
			want: []discord.MessageCreate{{Embeds: embeds(3), AllowedMentions: &discord.AllowedMentions{}}},
		},
		{
			name: "split at ten embeds", channel: 5, post: logpost.Post{Content: "c", Embeds: embeds(12)},
			want: []discord.MessageCreate{
				{Content: "c", Embeds: embeds(12)[:10], AllowedMentions: &discord.AllowedMentions{}},
				{Embeds: embeds(12)[10:], AllowedMentions: &discord.AllowedMentions{}},
			},
		},
		{
			name: "content and mentions kept", channel: 5,
			post: logpost.Post{
				Content: "<@&9>", Embeds: embeds(1),
				AllowedMentions: &discord.AllowedMentions{Roles: []snowflake.ID{role}},
			},
			want: []discord.MessageCreate{{
				Content: "<@&9>", Embeds: embeds(1), AllowedMentions: &discord.AllowedMentions{Roles: []snowflake.ID{role}},
			}},
		},
		{
			name: "file only", channel: 5,
			post: logpost.Post{Files: []*discord.File{discord.NewFile("a.txt", "", strings.NewReader("x"))}},
			want: []discord.MessageCreate{{AllowedMentions: &discord.AllowedMentions{}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &discordtest.Rest{}
			p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
			p.Enqueue(t.Context(), tt.channel, tt.post)
			p.Flush(t.Context())
			created := r.Created()
			if len(created) != len(tt.want) {
				t.Fatalf("sent %d messages, want %d", len(created), len(tt.want))
			}
			for i, c := range created {
				if c.ChannelID != tt.channel {
					t.Errorf("message %d in channel %d, want %d", i, c.ChannelID, tt.channel)
				}
				got := *c.Message
				wantFiles := 0
				if i == 0 {
					wantFiles = len(tt.post.Files)
				}
				if len(got.Files) != wantFiles {
					t.Errorf("message %d has %d files, want %d", i, len(got.Files), wantFiles)
				}
				if len(got.Nonce) != 25 || !got.EnforceNonce {
					t.Errorf("message %d: nonce %q, enforced %v", i, got.Nonce, got.EnforceNonce)
				}
				got.Files, got.Nonce, got.EnforceNonce = nil, "", false
				if !reflect.DeepEqual(got, tt.want[i]) {
					t.Errorf("message %d:\n got %+v\nwant %+v", i, got, tt.want[i])
				}
			}
		})
	}
}

func TestEnqueueFailures(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.FailWhere(discordtest.MethodCreateMessage, errors.New("boom"), func(c discordtest.Call) bool {
		return c.Message.Embeds[0].Title == "a"
	})
	var logs strings.Builder
	var posted []snowflake.ID
	p := logpost.New(r, fixedClock, slog.New(slog.NewTextHandler(&logs, nil)))
	p.Enqueue(t.Context(), 5, logpost.Post{
		Embeds:   embeds(11),
		OnPosted: func(_ context.Context, id snowflake.ID) { posted = append(posted, id) },
	})
	p.Flush(t.Context())

	// The first message fails and is logged; the second still goes out. OnPosted is only for
	// the first message, so it isn't called.
	if n := len(r.Created()); n != 2 {
		t.Errorf("sent %d messages, want 2", n)
	}
	if !strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), "channel=5") {
		t.Errorf("logs = %q, want an error naming the channel", logs.String())
	}
	if len(posted) != 0 {
		t.Errorf("OnPosted called with %v", posted)
	}
}

func TestOnPosted(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	var posted []snowflake.ID
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	p.Enqueue(t.Context(), 5, logpost.Post{
		Embeds:   embeds(1),
		OnPosted: func(_ context.Context, id snowflake.ID) { posted = append(posted, id) },
	})
	p.Flush(t.Context())
	if len(posted) != 1 || posted[0] == 0 {
		t.Errorf("OnPosted got %v, want the message ID", posted)
	}
}

// TestMayShare: a post that may share a message gets its own, and its ID, unless more than ten posts wait:
// then none waits longer for it.
func TestMayShare(t *testing.T) {
	t.Parallel()
	for posts, want := range map[int][2]int{10: {10, 10}, 11: {2, 1}, 25: {7, 5}} { // messages, IDs
		r := &discordtest.Rest{}
		ids := 0
		p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
		for range posts {
			p.Enqueue(t.Context(), 5, logpost.Post{
				Embeds: embeds(1), MayShare: true, OnPosted: func(context.Context, snowflake.ID) { ids++ },
			})
		}
		p.Flush(t.Context())
		if got := [2]int{len(r.Created()), ids}; got != want {
			t.Errorf("%d posts: %v messages and IDs, want %v", posts, got, want)
		}
	}
}

// TestMayShareAlone: a post whose neighbour doesn't fit its message goes out alone, and gets the ID however many wait.
func TestMayShareAlone(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	ids := 0
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	for range 12 {
		p.Enqueue(t.Context(), 5, logpost.Post{
			Embeds: []discord.Embed{embedOf(strings.Repeat("x", 4000))}, MayShare: true,
			OnPosted: func(context.Context, snowflake.ID) { ids++ },
		})
	}
	p.Flush(t.Context())
	if n := len(r.Created()); n != 12 || ids != 12 {
		t.Errorf("%d messages, %d IDs, want 12 of each", n, ids)
	}
}

// TestEditNow: the edit is sent at once, pings nobody, and a failure is the caller's, not a failed post.
func TestEditNow(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	if err := p.EditNow(t.Context(), 5, 77, discord.MessageUpdate{Embeds: &[]discord.Embed{embedOf("a")}}); err != nil {
		t.Fatal(err)
	}
	up := r.Updated()
	if len(up) != 1 || up[0].ChannelID != 5 || up[0].MessageID != 77 ||
		!reflect.DeepEqual(up[0].Update.AllowedMentions, &discord.AllowedMentions{}) {
		t.Errorf("sent %+v", up)
	}
	r.Fail(discordtest.MethodUpdateMessage, errors.New("boom"))
	if err := p.EditNow(t.Context(), 5, 77, discord.MessageUpdate{}); err == nil {
		t.Error("a refused edit returned no error")
	}
	if h := p.Health(t.Context()); len(h.Problems) != 0 || h.Queues[0].Failed != 0 {
		t.Errorf("health %+v", h)
	}
}

func embedOf(desc string) discord.Embed { return discord.Embed{Description: desc} }

// counted is an embed of 3100 characters, each part needed to pass 3000: two don't fit one
// message unless a part goes uncounted.
func counted() discord.Embed {
	return discord.Embed{
		Title:  strings.Repeat("t", 100),
		Fields: []discord.EmbedField{{Name: strings.Repeat("n", 500), Value: strings.Repeat("v", 1000)}},
		Footer: &discord.EmbedFooter{Text: strings.Repeat("f", 750)},
		Author: &discord.EmbedAuthor{Name: strings.Repeat("a", 750)},
	}
}

func TestCoalesce(t *testing.T) {
	t.Parallel()
	one := func(title string) logpost.Post { return logpost.Post{Embeds: []discord.Embed{{Title: title}}} }
	long := strings.Repeat("x", 3500)
	tests := []struct {
		name  string
		posts []logpost.Post
		want  []int // embeds per message, in order
	}{
		{name: "single posts merge", posts: []logpost.Post{one("a"), one("b"), one("c")}, want: []int{3}},
		{
			name:  "ten per message",
			posts: []logpost.Post{one("1"), one("2"), one("3"), one("4"), one("5"), one("6"), one("7"), one("8"), one("9"), one("10"), one("11"), one("12")},
			want:  []int{10, 2},
		},
		{
			name:  "a post isn't split to fill a message",
			posts: []logpost.Post{{Embeds: embeds(4)}, {Embeds: embeds(7)}},
			want:  []int{4, 7},
		},
		{
			name:  "a post over ten embeds stays on its own",
			posts: []logpost.Post{{Embeds: embeds(12)}, one("a")},
			want:  []int{10, 2, 1},
		},
		{
			name:  "content breaks the run",
			posts: []logpost.Post{one("a"), {Content: "c", Embeds: embeds(1)}, one("b"), one("c")},
			want:  []int{1, 1, 2},
		},
		{
			name: "mentions, files and OnPosted get their own message",
			posts: []logpost.Post{
				one("a"),
				{Embeds: embeds(1), AllowedMentions: &discord.AllowedMentions{}},
				{Embeds: embeds(1), Files: []*discord.File{discord.NewFile("f.txt", "", strings.NewReader("x"))}},
				{Embeds: embeds(1), OnPosted: func(context.Context, snowflake.ID) {}},
				one("b"),
			},
			want: []int{1, 1, 1, 1, 1},
		},
		{
			name:  "fields, footer and author count towards 6000",
			posts: []logpost.Post{{Embeds: []discord.Embed{counted()}}, {Embeds: []discord.Embed{counted()}}},
			want:  []int{1, 1},
		},
		{
			name:  "6000 characters per message",
			posts: []logpost.Post{{Embeds: []discord.Embed{embedOf(long)}}, {Embeds: []discord.Embed{embedOf(long)}}, one("a")},
			want:  []int{1, 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &discordtest.Rest{}
			p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
			var all []discord.Embed
			for _, post := range tt.posts {
				all = append(all, post.Embeds...)
				p.Enqueue(t.Context(), 5, post)
			}
			p.Flush(t.Context())

			created := r.Created()
			got := make([]int, 0, len(created))
			var sent []discord.Embed
			for _, c := range created {
				got = append(got, len(c.Message.Embeds))
				sent = append(sent, c.Message.Embeds...)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("embeds per message = %v, want %v", got, tt.want)
			}
			if !reflect.DeepEqual(sent, all) {
				t.Error("embeds sent out of order or changed")
			}
		})
	}
}

func TestChannelsAreSeparate(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	p.Enqueue(t.Context(), 7, logpost.Post{Embeds: embeds(1)})
	p.Enqueue(t.Context(), 5, logpost.Post{Embeds: embeds(1)})
	p.Enqueue(t.Context(), 7, logpost.Post{Embeds: embeds(1)})
	p.Flush(t.Context())
	created := r.Created()
	if len(created) != 2 || created[0].ChannelID != 7 || len(created[0].Message.Embeds) != 2 || created[1].ChannelID != 5 {
		t.Errorf("created = %+v, want two embeds in 7, then one in 5", created)
	}
}

func TestQueueLimit(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	var logs strings.Builder
	p := logpost.New(r, fixedClock, slog.New(slog.NewTextHandler(&logs, nil)))
	for range 1005 {
		p.Enqueue(t.Context(), 5, logpost.Post{Embeds: embeds(1)})
	}
	if h := p.Health(t.Context()); h.Queues[0].Dropped != 5 || logpost.LastDrop(p) != "queue full" {
		t.Errorf("health = %+v, want 5 dropped, queue full", h)
	}
	// One warning for the first drop; the other four wait for the minute to pass.
	if n := strings.Count(logs.String(), "log posts dropped"); n != 1 {
		t.Errorf("%d drop warnings, want 1: %s", n, logs.String())
	}
	p.Flush(t.Context())
	n := 0
	for _, c := range r.Created() {
		n += len(c.Message.Embeds)
	}
	if n != 1000 {
		t.Errorf("sent %d posts, want the 1000 queued", n)
	}
}

// TestEnqueueAfterCtxEnded: a cancelled context (shutdown) refuses the post; an expired
// deadline (a handler whose ban waited out its timeout) still sends its alert.
func TestEnqueueAfterCtxEnded(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	p.Enqueue(cancelled, 5, logpost.Post{Content: "cancelled"})
	expired, cancel2 := context.WithDeadline(t.Context(), fixedClock().Add(-time.Hour))
	defer cancel2()
	p.Enqueue(expired, 5, logpost.Post{Content: "ban failed"})
	p.Flush(t.Context())
	if c := r.Created(); len(c) != 1 || c[0].Message.Content != "ban failed" {
		t.Errorf("sent %+v, want only the post whose deadline expired", c)
	}
	h := p.Health(t.Context())
	if h.Queues[0].Dropped != 1 || logpost.LastDrop(p) != "context cancelled" {
		t.Errorf("health = %+v, want one drop for the cancelled context", h)
	}
}

// TestOnPostedPanics: a panic in OnPosted is counted as a failed message and logged with its
// stack; the sender carries on with the next post.
func TestOnPostedPanics(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	var logs strings.Builder
	p := logpost.New(r, fixedClock, slog.New(slog.NewTextHandler(&logs, nil)))
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "a", OnPosted: func(context.Context, snowflake.ID) { panic("boom") }}) //nolint:forbidigo // the panic under test
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "b"})
	p.Flush(t.Context())
	if n := len(r.Created()); n != 2 {
		t.Errorf("sent %d messages, want both", n)
	}
	h := p.Health(t.Context())
	if h.Queues[0].Failed != 1 || healthtest.Figure(&h, "Sent") != "1" {
		t.Errorf("health = %+v, want one failed and one sent", h)
	}
	if !strings.Contains(logs.String(), "post log panicked") || !strings.Contains(logs.String(), "stack=") {
		t.Errorf("logs = %s, want the panic with its stack", logs.String())
	}
}

// TestJobAndClose runs the send job like the host does: posts go out on its senders, posts
// enqueued after its context ended are still accepted, and Close sends them.
func TestJobAndClose(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	jobs := p.Jobs()
	if len(jobs) != 1 || jobs[0].Name != "send" {
		t.Fatalf("jobs = %+v", jobs)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- jobs[0].Run(ctx) }()
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "before"})
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "after"})

	if err := p.Close(t.Context()); err != nil {
		t.Fatalf("Close = %v", err)
	}
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "closed"})
	created := r.Created()
	got := make([]string, 0, len(created))
	for _, c := range created {
		if !c.HasDeadline || c.CtxDone {
			t.Errorf("message %q sent with deadline %v, ended context %v", c.Message.Content, c.HasDeadline, c.CtxDone)
		}
		got = append(got, c.Message.Content)
	}
	if !reflect.DeepEqual(got, []string{"before", "after"}) {
		t.Errorf("sent %q, want before and after", got)
	}
	if d := p.Health(t.Context()).Queues[0].Dropped; d != 1 {
		t.Errorf("dropped = %d, want the post after Close", d)
	}
}

func TestCloseWithoutJob(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "x"})
	if err := p.Close(t.Context()); err != nil || len(r.Created()) != 1 {
		t.Errorf("Close = %v after %d messages, want nil after one", err, len(r.Created()))
	}
	if err := p.Close(t.Context()); err != nil {
		t.Errorf("second Close = %v", err)
	}
}

func TestCloseDeadline(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	started := r.Block(discordtest.MethodCreateMessage)
	var logs strings.Builder
	p := logpost.New(r, fixedClock, slog.New(slog.NewTextHandler(&logs, nil)))
	jobCtx, cancelJob := context.WithCancel(t.Context())
	jobDone := make(chan struct{})
	go func() {
		defer close(jobDone)
		if err := p.Jobs()[0].Run(jobCtx); err != nil {
			t.Errorf("Run = %v", err)
		}
	}()
	defer func() {
		cancelJob()
		<-jobDone
	}()
	for _, c := range []string{"a", "b", "c"} {
		p.Enqueue(t.Context(), 5, logpost.Post{Content: c})
	}
	<-started // "a" is being sent; "b" and "c" are queued

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := p.Close(ctx)
	// "b" and "c" were queued; "a" was being sent when the deadline cut it.
	if err == nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "3 log posts discarded") {
		t.Errorf("Close = %v, want the deadline and three discarded", err)
	}
	if !strings.Contains(logs.String(), "shutdown discarded log posts") {
		t.Errorf("logs = %s, want the discard logged", logs.String())
	}
}

func TestHealth(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	now := fixedClock()
	p := logpost.New(r, func() time.Time { return now }, slog.New(slog.DiscardHandler))

	fresh := p.Health(t.Context())
	if h := fresh; h.Worst() != core.StateOK || healthtest.Problems(&h) != "" {
		t.Errorf("fresh: %+v", h)
	}
	r.FailWhere(discordtest.MethodCreateMessage, errors.New("boom"), func(c discordtest.Call) bool {
		return c.Message.Content == "fail"
	})
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "fail"})
	p.Flush(t.Context())
	failed := p.Health(t.Context())
	if h := failed; healthtest.Problems(&h) != "channel 5: The last log post couldn't be sent" ||
		h.Queues[0].Failed != 1 {
		t.Errorf("after a failure: %+v", h)
	}
	p.Enqueue(t.Context(), 6, logpost.Post{Content: "ok"})
	p.Flush(t.Context())
	if h := p.Health(t.Context()); h.Worst() != core.StateDegraded {
		t.Errorf("after a success in another channel: %+v", h)
	}
	now = now.Add(24 * time.Hour)
	if h := p.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("a day after the channel's last post: %+v", h)
	}
	now = fixedClock()
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "ok"})
	if h := p.Health(t.Context()); h.Queues[0].Waiting != 1 {
		t.Errorf("queued: %+v", h)
	}
	p.Flush(t.Context())
	if h := p.Health(t.Context()); h.Worst() != core.StateOK || healthtest.Figure(&h, "Sent") != "2" {
		t.Errorf("after a success: %+v", h)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.Enqueue(ctx, 5, logpost.Post{Content: "dropped"})
	dropping := p.Health(t.Context())
	if h := dropping; h.Worst() != core.StateDegraded || logpost.LastDrop(p) != "context cancelled" {
		t.Errorf("after a drop: %+v", h)
	}
	now = now.Add(time.Minute)
	if h := p.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("a minute after the drop: %+v", h)
	}
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "waiting"})
	healthtest.Golden(t, []healthtest.Case{
		{Name: "fresh", Health: fresh},
		{Name: "a post failed", Health: failed},
		{Name: "a post dropped", Health: dropping},
		{Name: "a post waiting", Health: p.Health(t.Context())},
	})
}

// TestHealthLogChannels: a failure in a chat channel, or in a log channel until it isn't one any more, is no
// problem of the logs'.
func TestHealthLogChannels(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.Fail(discordtest.MethodCreateMessage, errors.New("boom"))
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	logs := []snowflake.ID{5}
	p.LogChannels(func() []snowflake.ID { return logs })
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "log"})
	p.Enqueue(t.Context(), 6, logpost.Post{Content: "chat"})
	p.Flush(t.Context())
	if h := p.Health(t.Context()); healthtest.Problems(&h) != "channel 5: The last log post couldn't be sent" {
		t.Errorf("problems %q, want the log channel's only", healthtest.Problems(&h))
	}
	logs = []snowflake.ID{7}
	if h := p.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("another log channel set: %+v", h)
	}
}

// TestEnqueueEdit: an edit waits behind the posts queued before it, is never coalesced with
// them, is built when it is sent and pings nobody unless it says so.
func TestEnqueueEdit(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	state := "queued"
	p.Enqueue(t.Context(), 5, logpost.Post{Embeds: embeds(1)})
	p.EnqueueEdit(t.Context(), 5, logpost.Edit{MessageID: 77, Update: func(context.Context) (discord.MessageUpdate, error) {
		return discord.NewMessageUpdate().WithContent(state), nil
	}})
	p.Enqueue(t.Context(), 5, logpost.Post{Embeds: embeds(1)})
	state = "sent"
	p.Flush(t.Context())

	if got, want := r.Methods(), []string{"CreateMessage", "UpdateMessage", "CreateMessage"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	u := r.Updated()[0]
	if u.ChannelID != 5 || u.MessageID != 77 || !u.HasDeadline {
		t.Errorf("edit = %+v, want message 77 in channel 5 with a deadline", u)
	}
	if u.Update.Content == nil || *u.Update.Content != "sent" {
		t.Errorf("edit content = %v, want the state when it was sent", u.Update.Content)
	}
	if !reflect.DeepEqual(u.Update.AllowedMentions, &discord.AllowedMentions{}) {
		t.Errorf("allowed mentions = %+v, want none", u.Update.AllowedMentions)
	}
}

func TestEnqueueEditDropped(t *testing.T) {
	t.Parallel()
	update := func(context.Context) (discord.MessageUpdate, error) { return discord.NewMessageUpdate(), nil }
	for _, tt := range []struct {
		name    string
		channel snowflake.ID
		edit    logpost.Edit
	}{
		{"log off", 0, logpost.Edit{MessageID: 1, Update: update}},
		{"no message", 5, logpost.Edit{Update: update}},
		{"no update", 5, logpost.Edit{MessageID: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &discordtest.Rest{}
			p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
			p.EnqueueEdit(t.Context(), tt.channel, tt.edit)
			p.Flush(t.Context())
			if calls := r.Methods(); len(calls) != 0 {
				t.Errorf("calls = %v, want none", calls)
			}
			if h := p.Health(t.Context()); h.Worst() != core.StateOK || h.Queues[0].Dropped != 0 {
				t.Errorf("health = %+v, want OK with nothing dropped", h)
			}
		})
	}
}

// TestEditFailures: an edit that can't be built is skipped, one that fails or panics is
// logged, and each counts as a failed message; the posts behind them still go out.
func TestEditFailures(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.FailWhere(discordtest.MethodUpdateMessage, errors.New("404 Unknown Message"), func(c discordtest.Call) bool {
		return c.MessageID == 2
	})
	var logs strings.Builder
	p := logpost.New(r, fixedClock, slog.New(slog.NewTextHandler(&logs, nil)))
	p.EnqueueEdit(t.Context(), 5, logpost.Edit{MessageID: 1, Update: func(context.Context) (discord.MessageUpdate, error) {
		return discord.MessageUpdate{}, errors.New("no such case")
	}})
	p.EnqueueEdit(t.Context(), 5, logpost.Edit{MessageID: 2, Update: func(context.Context) (discord.MessageUpdate, error) {
		return discord.NewMessageUpdate().WithContent("x"), nil
	}})
	p.EnqueueEdit(t.Context(), 5, logpost.Edit{MessageID: 3, Update: func(context.Context) (discord.MessageUpdate, error) {
		panic("boom") //nolint:forbidigo // the panic under test
	}})
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "after"})
	p.Flush(t.Context())

	if got, want := r.Methods(), []string{"UpdateMessage", "CreateMessage"}; !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
	for _, msg := range []string{"build log edit", "edit log", "edit log panicked"} {
		if !strings.Contains(logs.String(), `msg="`+msg+`"`) {
			t.Errorf("no %q record in:\n%s", msg, logs.String())
		}
	}
	h := p.Health(t.Context())
	if healthtest.Figure(&h, "Sent") != "1" || h.Queues[0].Failed != 3 {
		t.Errorf("health = %s, want 1 sent and 3 failed", healthtest.Text(&h))
	}
}

// TestEditGone: Discord's Unknown Message runs OnGone and is logged, but is no failure.
func TestEditGone(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.Fail(discordtest.MethodUpdateMessage, &rest.Error{Code: rest.JSONErrorCodeUnknownMessage, Message: "Unknown Message"})
	var logs strings.Builder
	p := logpost.New(r, fixedClock, slog.New(slog.NewTextHandler(&logs, nil)))
	gone := 0
	p.EnqueueEdit(t.Context(), 5, logpost.Edit{
		MessageID: 7,
		Update:    func(context.Context) (discord.MessageUpdate, error) { return discord.NewMessageUpdate(), nil },
		OnGone:    func(context.Context) { gone++ },
	})
	p.Flush(t.Context())
	if gone != 1 {
		t.Errorf("OnGone ran %d times, want 1", gone)
	}
	if !strings.Contains(logs.String(), `level=WARN msg="edit log: message gone"`) {
		t.Errorf("no warning in:\n%s", logs.String())
	}
	if h := p.Health(t.Context()); h.Worst() != core.StateOK || h.Queues[0].Failed != 0 {
		t.Errorf("health = %+v, want OK with no failed message", h)
	}
}

// TestFollowUpWhileClosing: a post's OnPosted may queue a follow-up while Close drains; the
// drain sends it. Other posts offered after Close are dropped.
func TestFollowUpWhileClosing(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "first", OnPosted: func(ctx context.Context, id snowflake.ID) {
		p.EnqueueEdit(ctx, 5, logpost.Edit{MessageID: id, Update: func(context.Context) (discord.MessageUpdate, error) {
			return discord.NewMessageUpdate().WithContent("edited"), nil
		}})
	}})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := p.Close(ctx); err != nil {
		t.Fatal(err)
	}
	p.Enqueue(t.Context(), 5, logpost.Post{Content: "late"})
	if got, want := r.Methods(), []string{"CreateMessage", "UpdateMessage"}; !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
}

// opaqueReader is a file reader that doesn't report its length.
type opaqueReader struct{}

func (opaqueReader) Read([]byte) (int, error) { return 0, io.EOF }

func TestSize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		post logpost.Post
		want int
	}{
		{name: "content", post: logpost.Post{Content: "héllo"}, want: logpost.PostOverhead + 6},
		{
			name: "embeds", post: logpost.Post{Embeds: []discord.Embed{
				{
					Title: "t", Description: "dd", URL: "u",
					Fields: []discord.EmbedField{{Name: "n", Value: "vvv"}},
					Footer: &discord.EmbedFooter{Text: "f", IconURL: "i"},
					Author: &discord.EmbedAuthor{Name: "a", URL: "u", IconURL: "i"},
					Image:  &discord.EmbedResource{URL: "img"}, Thumbnail: &discord.EmbedResource{URL: "th"},
				},
				{},
			}},
			want: logpost.PostOverhead + 2*logpost.EmbedOverhead + 1 + 2 + 1 + 1 + 3 + 2 + 3 + 3 + 2,
		},
		{
			name: "file with a length", post: logpost.Post{Files: []*discord.File{
				discord.NewFile("a.txt", "d", strings.NewReader(strings.Repeat("x", 1000))),
			}},
			want: logpost.PostOverhead + 5 + 1 + 1000,
		},
		{
			name: "file without a length", post: logpost.Post{Files: []*discord.File{discord.NewFile("a", "", opaqueReader{})}},
			want: logpost.PostOverhead + 1 + logpost.UnknownFileSize,
		},
		{
			name: "file without a reader", post: logpost.Post{Files: []*discord.File{{Name: "a"}, nil}},
			want: logpost.PostOverhead + 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := logpost.Size(tt.post); got != tt.want {
				t.Errorf("Size = %d, want %d", got, tt.want)
			}
		})
	}
	t.Run("edit", func(t *testing.T) {
		t.Parallel()
		e := logpost.Edit{MessageID: 1, Update: func(context.Context) (discord.MessageUpdate, error) {
			return discord.MessageUpdate{}, nil
		}}
		if got := logpost.EditSize(e); got != logpost.PostOverhead {
			t.Errorf("EditSize = %d, want the overhead only", got)
		}
	})
}

// filePost is a post with one file of n bytes; the text is shared, so many cost little.
func filePost(text string, n int) logpost.Post {
	return logpost.Post{Files: []*discord.File{discord.NewFile("f", "", strings.NewReader(text[:n]))}}
}

// TestByteBudget: under mixed sizes a channel holds posts until the next would take it past
// the budget; that post is dropped (new, like a full count), smaller ones still fit, other
// channels have their own budget, and sending gives the budget back.
func TestByteBudget(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	now := fixedClock()
	p := logpost.New(r, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	big := strings.Repeat("x", 4<<20)
	large := func() logpost.Post { return filePost(big, 3<<20) }
	small := logpost.Post{Embeds: embeds(1)}
	sl, ss := logpost.Size(large()), logpost.Size(small)

	// Five large (15 MiB and a bit) and smalls in between, then a sixth large that can't fit.
	want := 0
	for range 5 {
		p.Enqueue(t.Context(), 5, large())
		p.Enqueue(t.Context(), 5, small)
		want += sl + ss
	}
	if got := logpost.QueuedBytes(p, 5); got != want {
		t.Fatalf("queued %d bytes, want %d", got, want)
	}
	p.Enqueue(t.Context(), 5, large())
	if h := p.Health(t.Context()); h.Queues[0].Dropped != 1 || logpost.LastDrop(p) != "queue size limit" ||
		h.Queues[0].Waiting != 10 || h.Queues[0].Bytes != core.Size(want) {
		t.Errorf("after the sixth large post: %+v", h)
	}
	// What is left under the budget still takes smaller posts, up to it.
	medium := func() logpost.Post { return filePost(big, 64<<10) }
	sm := logpost.Size(medium())
	fits := (logpost.MaxQueueBytes - want) / sm
	for range fits + 1 {
		p.Enqueue(t.Context(), 5, medium())
	}
	if got := logpost.QueuedBytes(p, 5); got != want+fits*sm || got > logpost.MaxQueueBytes {
		t.Errorf("queued %d bytes, want %d, within %d", got, want+fits*sm, logpost.MaxQueueBytes)
	}
	if h := p.Health(t.Context()); h.Queues[0].Dropped != 2 {
		t.Errorf("the post past the budget: %+v", h)
	}
	// Another channel has its own budget.
	p.Enqueue(t.Context(), 7, large())
	if got := logpost.QueuedBytes(p, 7); got != sl {
		t.Errorf("channel 7 holds %d bytes, want %d", got, sl)
	}

	p.Flush(t.Context())
	if a, b := logpost.QueuedBytes(p, 5), logpost.QueuedBytes(p, 7); a != 0 || b != 0 {
		t.Errorf("after sending: %d and %d bytes queued, want none", a, b)
	}
	files := 0
	for _, c := range r.Created() {
		files += len(c.Message.Files)
	}
	if files != 6+fits {
		t.Errorf("sent %d files, want the %d file posts accepted", files, 6+fits)
	}
	now = now.Add(time.Minute)
	if h := p.Health(t.Context()); h.Worst() != core.StateOK || h.Queues[0].Bytes != 0 {
		t.Errorf("drained, a minute on: %+v", h)
	}
}

// TestByteBudgetOversizePost: a post bigger than the whole budget goes into an empty queue, so it
// is sent rather than refused forever, and nothing joins it until it has gone.
func TestByteBudgetOversizePost(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	huge := filePost(strings.Repeat("x", logpost.MaxQueueBytes+1), logpost.MaxQueueBytes+1)
	p.Enqueue(t.Context(), 5, huge)
	p.Enqueue(t.Context(), 5, logpost.Post{Embeds: embeds(1)})
	if h := p.Health(t.Context()); h.Queues[0].Waiting != 1 || h.Queues[0].Dropped != 1 {
		t.Errorf("health = %+v, want the oversize post queued and the next dropped", h)
	}
	p.Flush(t.Context())
	p.Enqueue(t.Context(), 5, logpost.Post{Embeds: embeds(1)})
	if h := p.Health(t.Context()); h.Queues[0].Waiting != 1 {
		t.Errorf("health = %+v, want room again once sent", h)
	}
}

// TestByteBudgetConcurrent: posts queued from many goroutines while the senders run leave the
// accounting at zero once everything is sent (run with -race).
func TestByteBudgetConcurrent(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	p := logpost.New(r, fixedClock, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		_ = p.Jobs()[0].Run(ctx)
		close(done)
	}()
	text := strings.Repeat("x", 64<<10)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 50 {
				ch := snowflake.ID(5 + g%2)
				if i%5 == 0 {
					p.Enqueue(t.Context(), ch, filePost(text, (i+1)*1000))
				} else {
					p.Enqueue(t.Context(), ch, logpost.Post{Embeds: embeds(1 + i%3)})
				}
			}
		})
	}
	wg.Wait()
	cancel()
	<-done
	if err := p.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if a, b := logpost.QueuedBytes(p, 5), logpost.QueuedBytes(p, 6); a != 0 || b != 0 {
		t.Errorf("after Close: %d and %d bytes queued, want none", a, b)
	}
	if h := p.Health(t.Context()); h.Queues[0].Bytes != 0 || h.Queues[0].Dropped != 0 {
		t.Errorf("health = %+v", h)
	}
}
