package antispam

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// defaultRules is baseConfig with the duplicate rule's defaults.
func defaultRules() Config {
	cfg, d := baseConfig(), DefaultSettings()
	cfg.Dup, cfg.DupMinTextLen = d.Dup, d.DupMinTextLen
	return cfg
}

// noHistory is defaultRules with bans that delete no messages, so a run after one is left to the
// duplicate check (leftovers_test.go has the rest).
func noHistory() Config {
	cfg := defaultRules()
	cfg.HoneypotDeleteSpan = 0
	return cfg
}

// screenshot is an uploaded screenshot, named as every pasted one is.
func screenshot(size int, thumb string) discord.Attachment {
	ct, w, h := "image/png", 1920, 1080
	return discord.Attachment{Filename: "image.png", Size: size, ContentType: &ct, Width: &w, Height: &h, Placeholder: thumb}
}

// TestDuplicateRule: what one member posts, with the default settings, and whether it is a run.
// The reason names the limit it reached.
func TestDuplicateRule(t *testing.T) {
	t.Parallel()
	const (
		byCopies   = "Duplicate spam: same message 5 times within 2m"
		byChannels = "Duplicate spam: same message in 3 channels within 2m"
		gif        = "https://tenor.com/view/cat-dance-gif-1234567"
		question   = "How do I add a repository to the app?"
	)
	// in posts the texts in one channel, a second apart.
	in := func(texts ...string) []discord.Message {
		out := make([]discord.Message, len(texts))
		for i, s := range texts {
			out[i] = message(i+1, chanA, s)
		}
		return out
	}
	// at posts text in chanA at each second.
	at := func(text string, seconds ...int) []discord.Message {
		out := make([]discord.Message, len(seconds))
		for i, s := range seconds {
			out[i] = message(s, chanA, text)
		}
		return out
	}
	// over posts text in each channel.
	over := func(text string, channels ...snowflake.ID) []discord.Message {
		out := make([]discord.Message, len(channels))
		for i, ch := range channels {
			out[i] = message(i+1, ch, text)
		}
		return out
	}
	files := func(atts ...discord.Attachment) []discord.Message {
		out := in(make([]string, len(atts))...)
		for i := range atts {
			out[i].Attachments = []discord.Attachment{atts[i]}
		}
		return out
	}
	times := func(n int, s string) []string { return slices.Repeat([]string{s}, n) }
	shot := screenshot(5000, "same")
	trace := func(n int) string {
		return fmt.Sprintf("java.lang.IllegalStateException: request %d\n%s", n, strings.Repeat("  at https://example.com/a/b(Source.kt:42)\n", 50))
	}
	tests := []struct {
		name string
		msgs []discord.Message
		want string // the reason, "" for no run
	}{
		{"five in one channel", in(times(5, dupText)...), byCopies},
		{"four in one channel", in(times(4, dupText)...), ""},
		{"three and two over two channels", over(dupText, chanA, chanA, chanB, chanA, chanB), byCopies},
		{"two and two over two channels", over(dupText, chanA, chanB, chanA, chanB), ""},
		{"three channels", over(dupText, chanA, chanB, chanC), byChannels},
		{"the fifth copy is in the third channel", over(dupText, chanA, chanA, chanB, chanB, chanC), byChannels},
		{"the first copy just outside the window", at(dupText, 0, 30, 60, 90, 121), ""},
		{"the first copy at the window's edge", at(dupText, 0, 30, 60, 90, 120), byCopies},
		{"one copy every 16 seconds", at(dupText, 0, 16, 32, 48, 64), byCopies},
		{"the same GIF", in(times(5, gif)...), byCopies},
		{"the same ping", in(times(5, "<@1215000000000000099>")...), byCopies},
		{"the same screenshot", files(shot, shot, shot, shot, shot), byCopies},
		{"one question in three channels", over(question, chanA, chanB, chanC), byChannels},

		{"an advert as a command mention", over("</FREE NITRO claim now at discord.gg/abcdef before midnight:1215000000000000098>", chanA, chanB, chanC), byChannels},

		{"different screenshots", files(screenshot(1, "a"), screenshot(2, "b"), screenshot(3, "c"), screenshot(4, "d"), screenshot(5, "e")), ""},
		{"the same screenshot four times", files(shot, shot, shot, shot), ""},
		{"a log in pieces", in(trace(1), trace(2), trace(3), trace(4), trace(5)), ""},
		{"a list of 50 links", in(strings.Repeat("https://example.com/guide\n", 50)), ""},
		{"one line as five messages", in("so I opened the app again", "and then went to settings", "but there was nothing there",
			"so I reinstalled the app", "and now it is working fine"), ""},
		{"thanks", in(times(5, "thanks")...), ""},
		{"same here", in(times(5, "same here")...), ""},
		{"+1", in(times(5, "+1")...), ""},
		{"one server emoji", in(times(5, "<:very_happy_cat:1215000000000000098>")...), ""},
		{"five server emoji", in(times(5, strings.Repeat("<a:party:1215000000000000098>", 5))...), ""},
		{"one emoji of many characters", in(times(5, strings.Repeat("👩🏽‍❤️‍💋‍👨🏽", 3))...), ""},
		{"one channel mention in three channels", over("<#1215000000000000097>", chanA, chanB, chanC), ""},
		{"one message delivered five times", at(dupText, 1, 1, 1, 1, 1), ""},
		{"posted and corrected", in(question, question, question+" Thanks!", question+" Thank you!", question), ""},
		{"one question in two channels", over(question, chanA, chanB), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, defaultRules())
			for _, m := range tt.msgs {
				h.send(m)
			}
			if tt.want == "" {
				if got := h.rest.Methods(); len(got) != 0 {
					t.Errorf("calls %v, want none", got)
				}
				return
			}
			cs := h.cases(t)
			if len(cs) != 1 || cs[0].Action != string(ActionTimeout) || *cs[0].Reason != tt.want {
				t.Fatalf("cases %+v, want one timeout: %s", cs, tt.want)
			}
			if n := countCalls(h.rest, discordtest.MethodUpdateMember); n != 1 {
				t.Errorf("%d timeouts, want 1", n)
			}
			if n := len(deletedIDs(h)); n != len(tt.msgs) {
				t.Errorf("%d copies deleted, want %d", n, len(tt.msgs))
			}
			if n := len(h.rest.Created()); n != 1 {
				t.Errorf("%d alerts, want 1", n)
			}
		})
	}
}

// TestCopiesOfTwoMembers: two members' copies don't add up.
func TestCopiesOfTwoMembers(t *testing.T) {
	t.Parallel()
	h := newHarness(t, defaultRules())
	for i := range 8 {
		h.send(messageFrom(i+1, userID+snowflake.ID(i%2), chanA, dupText))
	}
	if got := h.rest.Methods(); len(got) != 0 {
		t.Errorf("calls %v, want none", got)
	}
}

const pictureText = "text beside the picture, number "

// The bursts of one spammer, messages from n on: a text five times, a picture five times under
// different texts, one honeypot message.
func textBurst(n int) []discord.Message {
	out := make([]discord.Message, 5)
	for i := range out {
		out[i] = message(n+i, chanA, dupText)
	}
	return out
}

func pictureBurst(n int) []discord.Message {
	out := make([]discord.Message, 5)
	for i := range out {
		out[i] = message(n+i, chanB, fmt.Sprint(pictureText, i))
		out[i].Attachments = []discord.Attachment{screenshot(5000, "spam")}
	}
	return out
}

func honeypotBurst(n int) []discord.Message {
	return []discord.Message{message(n, honeypotCh, spamText)}
}

// memberActions lists the bans and timeouts tried, in order.
func (h *harness) memberActions() []string {
	return slices.DeleteFunc(h.rest.Methods(), func(m string) bool {
		return m != discordtest.MethodAddBan && m != discordtest.MethodUpdateMember
	})
}

// TestOneActionPerSpammer: of a member's honeypot hit and runs, one acts and alerts, whichever
// comes first and whether each action is done before the next is queued or all wait together. The
// other runs only delete their copies. A honeypot hit after a finished timeout still bans.
func TestOneActionPerSpammer(t *testing.T) {
	t.Parallel()
	const (
		ban, timeout = discordtest.MethodAddBan, discordtest.MethodUpdateMember
		banned       = "Honeypot: banned"
		timedOut     = "Duplicate spam: timed out"
	)
	type bursts = []func(n int) []discord.Message
	tests := []struct {
		name        string
		bursts      bursts
		waiting     bool // all are queued before the first runs
		want        []string
		wantAlerts  []string
		wantDeletes int
	}{
		{"honeypot, then text", bursts{honeypotBurst, textBurst}, false, []string{ban}, []string{banned}, 5},
		{"honeypot, then text, waiting", bursts{honeypotBurst, textBurst}, true, []string{ban}, []string{banned}, 5},
		{"text, then honeypot, waiting", bursts{textBurst, honeypotBurst}, true, []string{ban}, []string{banned}, 5},
		{"text, honeypot, picture, waiting", bursts{textBurst, honeypotBurst, pictureBurst}, true, []string{ban}, []string{banned}, 10},
		{"text, then picture", bursts{textBurst, pictureBurst}, false, []string{timeout}, []string{timedOut}, 10},
		{"text, then picture, waiting", bursts{textBurst, pictureBurst}, true, []string{timeout}, []string{timedOut}, 10},
		{"text, picture, then honeypot", bursts{textBurst, pictureBurst, honeypotBurst}, false, []string{timeout, ban}, []string{timedOut, banned}, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, noHistory())
			release := func() {}
			if tt.waiting {
				release = h.holdMember(t)
			}
			for i, b := range tt.bursts {
				for _, m := range b(1 + 10*i) {
					h.svc.host.OnEvent(discordtest.GuildMessage(h.client, m))
				}
				if !tt.waiting {
					h.svc.flush()
				}
			}
			release()
			h.svc.flush()

			if got := h.memberActions(); !slices.Equal(got, tt.want) {
				t.Errorf("actions %v, want %v", got, tt.want)
			}
			if n := len(h.cases(t)); n != len(tt.want) {
				t.Errorf("%d cases, want %d", n, len(tt.want))
			}
			created := h.rest.Created()
			titles := make([]string, 0, len(created))
			for _, c := range created {
				titles = append(titles, alertOf(c).Title)
			}
			if !slices.Equal(titles, tt.wantAlerts) {
				t.Errorf("alerts %q, want %q", titles, tt.wantAlerts)
			}
			if n := deletedMessages(h.rest); n != tt.wantDeletes {
				t.Errorf("%d messages deleted, want %d", n, tt.wantDeletes)
			}
			if n := len(h.logs.Errors()); n != 0 {
				t.Errorf("%d errors logged", n)
			}
		})
	}
}

// holdMember keeps userID's actions waiting until the returned function runs.
func (h *harness) holdMember(tb testing.TB) (release func()) {
	tb.Helper()
	open := make(chan struct{})
	h.svc.m.queue.Enqueue(tb.Context(), actionq.Item{Key: userID, Name: "hold", Run: func(context.Context) error {
		<-open
		return nil
	}})
	return func() { close(open) }
}

// TestOneActionAfterFailure: a ban that failed or that Discord refused holds back no run, whichever was
// queued first, and each alerts. A timeout that failed for a passing reason holds back none either; after
// a refused one the next run only deletes its copies. No copy stays up.
func TestOneActionAfterFailure(t *testing.T) {
	t.Parallel()
	const ban, timeout = discordtest.MethodAddBan, discordtest.MethodUpdateMember
	tests := []struct {
		name  string
		first func(n int) []discord.Message
		then  func(n int) []discord.Message
		fail  string
		code  int
		want  []string
	}{
		{"ban fails", honeypotBurst, pictureBurst, ban, http.StatusBadGateway, []string{ban, timeout}},
		{"ban refused", honeypotBurst, pictureBurst, ban, http.StatusForbidden, []string{ban, timeout}},
		{"ban behind the run fails", pictureBurst, honeypotBurst, ban, http.StatusBadGateway, []string{ban, timeout}},
		{"ban behind the run refused", pictureBurst, honeypotBurst, ban, http.StatusForbidden, []string{ban, timeout}},
		{"timeout fails", textBurst, pictureBurst, timeout, http.StatusBadGateway, []string{timeout, timeout}},
		{"timeout refused", textBurst, pictureBurst, timeout, http.StatusForbidden, []string{timeout}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, defaultRules())
			h.rest.Fail(tt.fail, discordtest.RESTError(tt.code, 0))
			release := h.holdMember(t)
			for _, m := range append(tt.first(1), tt.then(11)...) {
				h.svc.host.OnEvent(discordtest.GuildMessage(h.client, m))
			}
			release()
			h.svc.flush()
			if got := h.memberActions(); !slices.Equal(got, tt.want) {
				t.Errorf("actions %v, want %v", got, tt.want)
			}
			if n := len(h.rest.Created()); n != len(tt.want) {
				t.Errorf("%d alerts, want %d", n, len(tt.want))
			}
			wantDeletes := 5
			if tt.fail == timeout {
				wantDeletes = 10
			}
			if n := deletedMessages(h.rest); n != wantDeletes {
				t.Errorf("%d messages deleted, want %d", n, wantDeletes)
			}
		})
	}
}

// TestRunWaitsForOneBan: a run goes behind a waiting ban once. That ban failing and another waiting by
// the run's next turn, the run acts, so failing bans don't hold it back for good.
func TestRunWaitsForOneBan(t *testing.T) {
	t.Parallel()
	const ban, timeout = discordtest.MethodAddBan, discordtest.MethodUpdateMember
	h := newHarness(t, defaultRules())
	h.rest.Fail(ban, discordtest.RESTError(http.StatusBadGateway, 0))
	send := func(msgs []discord.Message) {
		for _, m := range msgs {
			h.svc.host.OnEvent(discordtest.GuildMessage(h.client, m))
		}
	}
	release := h.holdMember(t)
	send(textBurst(1))
	send(honeypotBurst(11))
	// Between the first ban and the run, which will be behind it: the time the workers are busy.
	between, busy := make(chan struct{}), make(chan struct{})
	h.svc.m.queue.Enqueue(t.Context(), actionq.Item{Key: userID, Name: "busy", Run: func(context.Context) error {
		close(between)
		<-busy
		return nil
	}})
	release()
	waitFor(t, between, "the first ban")
	send(honeypotBurst(12))
	close(busy)
	h.svc.flush()
	if got, want := h.memberActions(), []string{ban, timeout, ban}; !slices.Equal(got, want) {
		t.Errorf("actions %v, want %v", got, want)
	}
	if n := len(deletedIDs(h)); n != 5 {
		t.Errorf("%d copies deleted, want 5", n)
	}
	if n := len(h.cases(t)); n != 1 {
		t.Errorf("%d cases, want the timeout's", n)
	}
}

// TestOneActionForAMinute: a minute after the action another run acts again, also when a run in
// between only deleted its copies.
func TestOneActionForAMinute(t *testing.T) {
	t.Parallel()
	h := newHarness(t, defaultRules())
	send := func(msgs []discord.Message) {
		for _, m := range msgs {
			h.send(m)
		}
	}
	send(textBurst(1))
	h.clock.Advance(recentFor - time.Second)
	send(pictureBurst(60))
	if n := len(h.memberActions()); n != 1 {
		t.Fatalf("%d actions within the minute, want 1", n)
	}
	h.clock.Advance(2 * time.Second)
	send(textBurst(70))
	if n := len(h.memberActions()); n != 2 {
		t.Errorf("%d actions after the minute, want 2", n)
	}
}

// TestCopiesAfterDeleteOnly: the later copies of a run that only deleted are deleted too, without an
// alert, as long as the action it left the member to holds, and no longer.
func TestCopiesAfterDeleteOnly(t *testing.T) {
	t.Parallel()
	for name, first := range map[string]func(n int) []discord.Message{"honeypot": honeypotBurst, "run": textBurst} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, noHistory())
			send := func(msgs ...discord.Message) {
				for _, m := range msgs {
					h.send(m)
				}
			}
			send(first(1)...)
			h.clock.Advance(recentFor - 5*time.Second)
			send(pictureBurst(56)...)
			before := deletedMessages(h.rest)
			send(pictureBurst(61)[0])
			if n := deletedMessages(h.rest) - before; n != 1 {
				t.Errorf("%d messages deleted for a later copy, want 1", n)
			}
			if n := len(h.rest.Created()); n != 1 {
				t.Errorf("%d alerts within the minute, want 1", n)
			}
			h.clock.Advance(6 * time.Second)
			send(pictureBurst(66)...)
			if n := len(h.memberActions()); n != 2 {
				t.Errorf("%d actions after the minute, want 2", n)
			}
		})
	}
}

// TestAppAnswersToOthers: answers of a member's app to other members' clicks are no copies of
// theirs; those to their own are.
func TestAppAnswersToOthers(t *testing.T) {
	t.Parallel()
	for by, want := range map[snowflake.ID]int{clicker: 0, userID: 1} {
		h := newHarness(t, defaultRules())
		h.client.Caches.AddMember(discord.Member{
			GuildID: guildID, User: discord.User{ID: userID, Username: username}, RoleIDs: []snowflake.ID{plainRole},
		})
		for i := range 5 {
			h.send(appMessage(i+1, chanA, dupText, by, userInstalled()))
		}
		if n := len(h.memberActions()); n != want {
			t.Errorf("clicks by %d: %d actions, want %d", by, n, want)
		}
	}
}

// TestDeletedByTheBan: copies the ban removed already are no failure; another failed delete is.
func TestDeletedByTheBan(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		err      error
		wantErrs int
	}{
		{"gone", discordtest.ErrUnknownMessage, 0},
		{"failed", errors.New("500 Internal Server Error"), 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, noHistory())
			h.rest.Fail(discordtest.MethodDeleteMessage, tt.err)
			for _, m := range append(honeypotBurst(1), textBurst(2)...) {
				h.send(m)
			}
			if n := failedActions(t, h.svc.m); n != tt.wantErrs {
				t.Errorf("%d failed actions, want %d", n, tt.wantErrs)
			}
		})
	}
}

// TestOneActionShadow: Shadow alerts once, as On would, and keeps the rest in the shadow log.
func TestOneActionShadow(t *testing.T) {
	t.Parallel()
	cfg := defaultRules()
	cfg.Shadow = true
	h := newHarness(t, cfg)
	for _, m := range append(textBurst(1), pictureBurst(11)...) {
		h.send(m)
	}
	if got := h.rest.Methods(); !slices.Equal(got, []string{discordtest.MethodCreateMessage}) {
		t.Errorf("calls %v, want one alert", got)
	}
	users := []snowflake.ID{userID}
	h.would.Want(
		t,
		shadowlog.Entry{
			Kind: shadowlog.KindTimeout, Channel: chanA, Message: messageID(5), Content: dupText, Users: users,
			Detail: shadowlog.Detail{Duration: "10m", Messages: 5},
		},
		shadowlog.Entry{
			Kind: shadowlog.KindDelete, Channel: chanB, Message: messageID(15), Content: pictureText + "4", Users: users,
			Detail: shadowlog.Detail{Messages: 5},
		},
	)
}

// TestHoneypotShadow: in Shadow a honeypot hit holds back the run's alert, as the ban would in On.
func TestHoneypotShadow(t *testing.T) {
	t.Parallel()
	cfg := defaultRules()
	cfg.Shadow = true
	h := newHarness(t, cfg)
	for _, m := range append(honeypotBurst(1), textBurst(2)...) {
		h.send(m)
	}
	if got := h.alerts(t); !slices.Equal(got, []string{"Honeypot: ban skipped (Shadow)"}) {
		t.Errorf("alerts %q, want the honeypot's", got)
	}
	kinds := make([]shadowlog.Kind, 0, 2)
	for _, e := range h.would.Take() {
		kinds = append(kinds, e.Kind)
	}
	if want := []shadowlog.Kind{shadowlog.Kind(ActionBan), shadowlog.KindDelete}; !slices.Equal(kinds, want) {
		t.Errorf("shadow log %v, want %v", kinds, want)
	}
}

// TestOneActionConcurrent: members' runs and an app's honeypot message for them reach the chain on
// different shards at once: each member gets one ban, at most one timeout before it, never one
// after, and every copy is deleted.
func TestOneActionConcurrent(t *testing.T) {
	t.Parallel()
	const members = 20
	r := &fakeREST{timeout: func(context.Context) error { return nil }}
	tc := clocktest.New(clock())
	m, _, client := fakeModuleClient(r, nil, tc.Now)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = m.queue.Job().Run(ctx) }()
	send := func(msg discord.Message) {
		if _, err := m.OnMessage(ctx, &core.Message{Event: discordtest.GuildMessage(nil, msg)}); err != nil {
			t.Error(err)
		}
	}
	done := make(chan struct{})
	for i := range members {
		user := userID + snowflake.ID(1000+i)
		client.Caches.AddMember(discord.Member{GuildID: guildID, User: discord.User{ID: user}, RoleIDs: []snowflake.ID{plainRole}})
		go func() {
			for _, msg := range append(textBurst(1), pictureBurst(11)...) {
				msg.ID += snowflake.ID(i)
				msg.Author.ID = user
				send(msg)
			}
			done <- struct{}{}
		}()
		go func() {
			msg := appMessage(30, honeypotCh, spamText, user, owners{discord.ApplicationIntegrationTypeUserInstall: user})
			msg.ID += snowflake.ID(i)
			send(msg)
			done <- struct{}{}
		}()
	}
	for range 2 * members {
		waitFor(t, done, "the messages")
	}
	waitFor(t, m.queue.Settled(), "the actions")
	tc.Advance(recentFor) // copies the ban came before the fifth of
	m.deleteLeftovers(ctx)
	waitFor(t, m.queue.Settled(), "the leftovers")

	calls := map[string][]string{}
	for _, c := range r.callLog() {
		method, user, _ := strings.Cut(c, " ")
		calls[user] = append(calls[user], method)
	}
	if len(calls) != members {
		t.Errorf("%d members acted on, want %d", len(calls), members)
	}
	const ban, timeout = discordtest.MethodAddBan, discordtest.MethodUpdateMember
	for user, got := range calls {
		if !slices.Equal(got, []string{ban}) && !slices.Equal(got, []string{timeout, ban}) {
			t.Errorf("member %s: %v, want a ban, after at most one timeout", user, got)
		}
	}
	// The ten copies and the app's honeypot message, which a ban's deletes leave up.
	// No delete event comes, so the sweep may delete some again.
	if n := len(slices.Compact(sorted(r.deletedIDs()))); n != 11*members {
		t.Errorf("%d messages deleted, want %d", n, 11*members)
	}
}

// TestCopyGoneAlready: copies staff deleted before the bot did are no failure, those of the run and late ones
// alike, and the alert has no error.
func TestCopyGoneAlready(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.rest.Fail(discordtest.MethodDeleteMessage, discordtest.ErrUnknownMessage)
	sendDuplicates(h)
	h.send(message(4, chanA, dupText)) // a late copy
	if got := deletedIDs(h); len(got) != 4 {
		t.Errorf("deletes tried of %v, want all four", got)
	}
	if n := failedActions(t, h.svc.m); n != 0 {
		t.Errorf("%d failed actions, want none", n)
	}
	created := h.rest.Created()
	if len(created) != 1 {
		t.Fatalf("posted %d messages, want the alert", len(created))
	}
	for _, f := range alertOf(created[0]).Fields {
		if f.Name == "Errors" {
			t.Errorf("errors %q, want none", f.Value)
		}
	}
}
