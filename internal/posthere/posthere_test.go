package posthere_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
)

const (
	caller  = snowflake.ID(1<<64 - 1) // the longest custom ID
	other   = snowflake.ID(1215000000000000102)
	channel = snowflake.ID(1215000000000000010)
	second  = snowflake.ID(1215000000000000011)

	canWrite = postheretest.CanWrite
)

// clock is a test's clock, moved by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) move(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// feature is a module with a command, /ask, answering with mc, and the button.
type feature struct {
	p       *posthere.Poster
	answers posthere.Answers
	mc      discord.MessageCreate
}

func (*feature) Name() string { return "demo" }

func (f *feature) Commands() []core.Command {
	return []core.Command{{
		Create: discord.SlashCommandCreate{Name: "ask", Description: "Ask"},
		Caps:   map[string]core.CapID{"/ask": core.Public},
		Mount: func(r handler.Router) {
			r.SlashCommand("/ask", func(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
				return f.p.Answer(e, f.answers, f.mc)
			})
		},
	}}
}

func (f *feature) Components(r handler.Router) { f.p.Mount(r) }

func (f *feature) ComponentCaps() map[string]core.CapID {
	caps := map[string]core.CapID{}
	f.p.Caps(caps)
	return caps
}

// env is one run of the bot with the feature.
type env struct {
	t      *testing.T
	rest   *discordtest.Rest
	client *bot.Client
	files  *postheretest.Files
	clk    *clock
	host   *host.Host
	f      *feature
	log    strings.Builder // the host's, which runs a press inline
}

func newEnv(t *testing.T, o posthere.Options) *env {
	t.Helper()
	return newEnvIn(t, "en", o)
}

// newEnvIn is newEnv with the server's language.
func newEnvIn(t *testing.T, locale string, o posthere.Options) *env {
	t.Helper()
	r := &discordtest.Rest{}
	e := &env{t: t, rest: r, client: discordtest.Client(r), files: &postheretest.Files{}, clk: &clock{t: time.Unix(1_766_000_000, 0)}}
	e.start(locale, o)
	return e
}

// start runs the bot anew: a new service, nothing carried over.
func (e *env) start(locale string, o posthere.Options) {
	e.t.Helper()
	c := i18ntest.Translated(e.t, "de", map[string]string{"posthere.button": "Hier posten", "posthere.asked_by": "-# Gefragt von {name}"})
	pick := i18n.NewLocales(c, core.Fixed(core.Shared{Locale: locale}))
	e.f = &feature{
		p:       postheretest.With(e.t, e.client, pick, e.files, e.clk.now).Poster("demo", "/post", o),
		answers: posthere.Private,
		mc:      discord.MessageCreate{Embeds: []discord.Embed{{Title: "Answer"}}, AllowedMentions: &discord.AllowedMentions{}},
	}
	e.host = host.New(host.Config{
		GuildID: discordtest.GuildID, Locales: pick, Intents: gateway.IntentGuilds, Inline: true,
		Access: accesstest.New(e.t, accesstest.Roles(nil, nil)), Members: e.client.Caches,
	}, slog.New(slog.NewTextHandler(io.MultiWriter(e.t.Output(), &e.log), nil)))
	if err := e.host.Register(e.f); err != nil {
		e.t.Fatal(err)
	}
	if err := e.host.Start(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		if err := e.host.Shutdown(context.WithoutCancel(e.t.Context())); err != nil {
			e.t.Error(err)
		}
	})
}

// ask runs /ask by member in ch and returns the answer.
func (e *env) ask(by, ch snowflake.ID, perms, app discord.Permissions, locale string) discord.MessageCreate {
	e.t.Helper()
	ev, got := discordtest.Slash(e.client, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},"app_permissions":"%d","locale":%q,
		"member":{"user":{"id":"%d","username":"someone"},"roles":[],"joined_at":"2026-01-01T00:00:00Z","permissions":"%d"},
		"data":{"type":1,"id":"4","name":"ask"}}`, discordtest.GuildID, ch, discordtest.GuildID, app, locale, by, perms))
	e.host.OnEvent(ev)
	all := got.All()
	if len(all) != 1 {
		e.t.Fatalf("responses = %+v, want one", all)
	}
	mc, ok := all[0].Data.(discord.MessageCreate)
	if !ok {
		e.t.Fatalf("response %#v", all[0].Data)
	}
	return mc
}

// shown is a private answer with an embed and the button, as Discord sends it with a press.
func (e *env) shown() discord.Message {
	e.t.Helper()
	mc := e.ask(caller, channel, canWrite, canWrite, "en-US")
	return postheretest.Shown(&mc)
}

// press presses the button on m as k says; zero values are the caller, the channel and enough
// permissions.
func (e *env) press(m discord.Message, k postheretest.Click) *discordtest.Responses {
	e.t.Helper()
	k.Message = m
	if k.By == 0 {
		k.By = caller
	}
	if k.Channel == 0 {
		k.Channel = channel
	}
	if k.Perms == 0 && k.App == 0 {
		k.Perms, k.App = canWrite, canWrite
	}
	ev, got := postheretest.Press(e.t, e.client, &k)
	e.host.OnEvent(ev)
	return got
}

// refused checks that got is one private refusal beginning with want, with nothing posted.
func (e *env) refused(got *discordtest.Responses, want string, posts int) {
	e.t.Helper()
	text, err := postheretest.Refusal(got)
	if err != nil || !strings.HasPrefix(text, want) {
		e.t.Errorf("answer %q, %v, want %q", text, err, want)
	}
	if n := len(e.rest.Created()); n != posts {
		e.t.Errorf("%d posts, want %d", n, posts)
	}
}

// label is the label of rows' button with the custom ID id, and whether it is disabled.
func label(rows []discord.LayoutComponent, id string) (string, bool) {
	for _, l := range rows {
		if row, ok := l.(discord.ActionRowComponent); ok {
			for _, c := range row.Components {
				if b, ok := c.(discord.ButtonComponent); ok && b.CustomID == id {
					return b.Label, b.Disabled
				}
			}
		}
	}
	return "", false
}

// TestPress: a press posts the answer as the bot's message in the channel, under who asked, pinging
// nobody, and turns the button into a disabled Posted; the text, the answer's own embeds without
// the link previews Discord added, the files and the other controls go along.
func TestPress(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	e.f.mc = discord.MessageCreate{
		Content: "See <@5> https://example.org", Flags: discord.MessageFlagSuppressEmbeds,
		Embeds: []discord.Embed{{Title: "Answer", Color: 7, Image: &discord.EmbedResource{URL: "https://example.org/i.png"}}},
		Components: []discord.LayoutComponent{
			discord.NewActionRow(discord.NewStringSelectMenu("/demo/pick", "Member", discord.NewStringSelectMenuOption("a", "1"))),
			discord.NewActionRow(discord.NewSecondaryButton("Previous", "/demo/prev"), discord.NewSecondaryButton("Next", "/demo/next")),
		},
		Files: []*discord.File{discord.NewFile("card.png", "Rank 2", strings.NewReader("PNG"))},
	}
	m := e.shown()
	id := postheretest.Button(m.Components)
	if !m.Flags.Has(discord.MessageFlagEphemeral) || id == "" || len(id) > 100 || len(m.Components) != 2 {
		t.Fatalf("private answer %+v, want the button (%q) in the last row", m, id)
	}
	e.files.Set(postheretest.FileURL("card.png"), "PNG bytes")
	m.Embeds = append(m.Embeds, discord.Embed{Type: discord.EmbedTypeLink, Title: "Example", URL: "https://example.org"})
	m.Embeds[0].Type, m.Embeds[0].Image.ProxyURL = discord.EmbedTypeRich, "https://media.example/i.png"

	got := e.press(m, postheretest.Click{Name: "*Some* one"}).All()
	if len(got) != 1 || got[0].Type != discord.InteractionResponseTypeUpdateMessage {
		t.Fatalf("responses %+v, want the message updated", got)
	}
	mu, ok := got[0].Data.(discord.MessageUpdate)
	if !ok || mu.Components == nil || len(*mu.Components) != 2 {
		t.Fatalf("update %+v", got[0].Data)
	}
	if text, off := label(*mu.Components, id); text != "Posted" || !off {
		t.Errorf("button %q, disabled %v, want Posted, disabled", text, off)
	}
	posts := e.rest.Created()
	if len(posts) != 1 || posts[0].ChannelID != channel || !posts[0].HasDeadline {
		t.Fatalf("posts %+v, want one in the channel", posts)
	}
	mc := posts[0].Message
	if want := "See <@5> https://example.org\n-# Asked by \\*Some\\* one"; mc.Content != want {
		t.Errorf("content %q, want %q", mc.Content, want)
	}
	if am := mc.AllowedMentions; am == nil || len(am.Parse)+len(am.Users)+len(am.Roles) > 0 || am.RepliedUser {
		t.Errorf("mentions %+v, want none allowed", am)
	}
	if mc.Flags != discord.MessageFlagSuppressEmbeds {
		t.Errorf("flags %v, want the previews suppressed and not ephemeral", mc.Flags)
	}
	if len(mc.Embeds) != 1 || mc.Embeds[0].Title != "Answer" || mc.Embeds[0].Color != 7 || mc.Embeds[0].Type != "" ||
		mc.Embeds[0].Image == nil || mc.Embeds[0].Image.URL != "https://example.org/i.png" || mc.Embeds[0].Image.ProxyURL != "" {
		t.Errorf("embeds %+v, want the answer's alone, as sent", mc.Embeds)
	}
	if f := posts[0].Files; len(f) != 1 || f[0].Name != "card.png" || f[0].Content != "PNG bytes" || mc.Files[0].Description != "Rank 2" {
		t.Errorf("files %+v, want the card with its description", f)
	}
	if text, _ := label(mc.Components, id); text != "" || len(mc.Components) != 2 {
		t.Errorf("controls %+v, want the rest without the button", mc.Components)
	}
	if text, _ := label(mc.Components, "/demo/next"); text != "Next" {
		t.Error("Next is gone from the post")
	}
}

// TestPressAfterRestart: another run of the bot, with nothing kept, posts the answer that was shown,
// though the command would answer something else by now.
func TestPressAfterRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	m := e.shown()
	e.start("en", posthere.Options{})
	e.f.mc.Embeds = []discord.Embed{{Title: "Newer"}}
	e.press(m, postheretest.Click{})
	if posts := e.rest.Created(); len(posts) != 1 || posts[0].Message.Embeds[0].Title != "Answer" {
		t.Fatalf("posts %+v, want the answer shown", posts)
	}
}

// TestPressRefused: another member, a caller who may no longer write, a bot that can't write, embed
// or attach, and an incomplete button: nothing is posted, nothing is counted, and the button stays.
func TestPressRefused(t *testing.T) {
	t.Parallel()
	const threads = discord.PermissionSendMessagesInThreads
	for _, c := range []struct {
		name string
		k    postheretest.Click
		want string
		file bool
	}{
		{name: "another member", k: postheretest.Click{By: other, Perms: canWrite, App: canWrite}, want: "Not allowed."},
		{name: "an administrator", k: postheretest.Click{By: other, Perms: discord.PermissionsAll, App: canWrite}, want: "Not allowed."},
		{name: "lost the right to write", k: postheretest.Click{Perms: canWrite &^ discord.PermissionSendMessages, App: canWrite}, want: "Can't post here."},
		{name: "not in threads", k: postheretest.Click{Thread: true, Perms: canWrite &^ threads, App: canWrite}, want: "Can't post here."},
		{name: "bot can't write", k: postheretest.Click{Perms: canWrite, App: canWrite &^ discord.PermissionSendMessages}, want: "Can't post here."},
		{name: "bot not in threads", k: postheretest.Click{Thread: true, Perms: canWrite, App: canWrite &^ threads}, want: "Can't post here."},
		{name: "bot can't see", k: postheretest.Click{Perms: canWrite, App: canWrite &^ discord.PermissionViewChannel}, want: "Can't post here."},
		{name: "bot can't embed", k: postheretest.Click{Perms: canWrite, App: canWrite &^ discord.PermissionEmbedLinks}, want: "Can't post here."},
		{name: "bot can't attach", k: postheretest.Click{Perms: canWrite, App: canWrite &^ discord.PermissionAttachFiles}, want: "Can't post here.", file: true},
		{name: "no caller", k: postheretest.Click{Button: "/demo/post/0/1", Perms: canWrite, App: canWrite}, want: "Error."},
		{name: "embeds out of range", k: postheretest.Click{Button: "/demo/post/3w5e11264sgsf/11", Perms: canWrite, App: canWrite}, want: "Error."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, posthere.Options{})
			if c.file {
				e.f.mc.Files = []*discord.File{discord.NewFile("card.png", "", strings.NewReader("PNG"))}
				e.files.Set(postheretest.FileURL("card.png"), "PNG")
			}
			m := e.shown()
			e.refused(e.press(m, c.k), c.want, 0)
			// The rightful press still works: nothing was counted.
			e.press(m, postheretest.Click{})
			if n := len(e.rest.Created()); n != 1 {
				t.Errorf("then %d posts, want 1", n)
			}
		})
	}
}

// TestPressCooldown: one post per 3 s in a channel, whoever presses, and one per 15 s by a member,
// wherever; the refusal says when the later one ends. A second press of the same answer is refused the
// same way, and a refused press starts neither.
func TestPressCooldown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	ok := postheretest.Click{}
	m := e.shown()
	mc := e.ask(other, channel, canWrite, canWrite, "en-US")
	theirs := postheretest.Shown(&mc)
	start := e.clk.now()
	wait := func(d time.Duration) string { return fmt.Sprintf("Too soon. Try again <t:%d:R>.", start.Add(d).Unix()) }
	e.press(m, ok)
	e.clk.move(2 * time.Second)
	e.refused(e.press(m, ok), wait(15*time.Second), 1) // twice
	e.refused(e.press(theirs, postheretest.Click{By: other}), wait(3*time.Second), 1)
	e.refused(e.press(m, postheretest.Click{Channel: second}), wait(15*time.Second), 1)
	e.clk.move(time.Second)
	e.press(theirs, postheretest.Click{By: other})
	if n := len(e.rest.Created()); n != 2 {
		t.Fatalf("%d posts, want another member's 3 s later", n)
	}
	e.clk.move(11 * time.Second)
	e.refused(e.press(m, postheretest.Click{Channel: second}), wait(15*time.Second), 2)
	e.clk.move(time.Second)
	e.press(m, ok)
	if n := len(e.rest.Created()); n != 3 {
		t.Errorf("%d posts, want one more after 15 s", n)
	}
}

// TestPressLockedThread: in a locked thread both the member and the bot need Manage Threads; an
// archived one opens for any message, so it takes no more than writing there.
func TestPressLockedThread(t *testing.T) {
	t.Parallel()
	const manages = canWrite | discord.PermissionManageThreads
	for _, c := range []struct {
		name       string
		locked     bool
		perms, app discord.Permissions
		posted     bool
	}{
		{"locked", true, canWrite, manages, false},
		{"locked, the bot can't", true, manages, canWrite, false},
		{"locked, both can", true, manages, manages, true},
		{"archived", false, canWrite, canWrite, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, posthere.Options{})
			got := e.press(e.shown(), postheretest.Click{Thread: true, Locked: c.locked, Archived: true, Perms: c.perms, App: c.app})
			if !c.posted {
				e.refused(got, "Can't post here.", 0)
			} else if n := len(e.rest.Created()); n != 1 {
				t.Errorf("%d posts, want 1", n)
			}
		})
	}
}

// followUps are the private messages after the press's answer.
func (e *env) followUps() []string {
	e.t.Helper()
	var out []string
	for _, c := range e.rest.Calls() {
		if c.Method == discordtest.MethodCreateFollowupMessage {
			if !c.Message.Flags.Has(discord.MessageFlagEphemeral) || c.CtxDone {
				e.t.Errorf("follow-up %+v, want it private and in time", c)
			}
			out = append(out, c.Message.Content)
		}
	}
	return out
}

// TestPressFileExpired: a file Discord no longer gives out is said plainly, once: the button stays
// disabled, and the cooldown is given back.
func TestPressFileExpired(t *testing.T) {
	t.Parallel()
	for _, gone := range []error{cdnfetch.ErrGone, &cdnfetch.StatusError{Code: http.StatusForbidden}} {
		e := newEnv(t, posthere.Options{})
		e.f.mc.Files = []*discord.File{discord.NewFile("card.png", "", strings.NewReader("PNG"))}
		m := e.shown()
		e.files.Fail(gone)
		e.press(m, postheretest.Click{})
		if got := e.followUps(); !slices.Equal(got, []string{"Expired."}) {
			t.Errorf("%v: follow-ups %q, want Expired.", gone, got)
		}
		edits := e.rest.Edits()
		if len(edits) != 1 || edits[0].Components == nil {
			t.Fatalf("%v: edits %+v, want one", gone, edits)
		}
		if text, off := label(*edits[0].Components, postheretest.Button(m.Components)); text != "Expired" || !off {
			t.Errorf("%v: button %q, disabled %v, want Expired, disabled", gone, text, off)
		}
		e.f.mc.Files = nil
		e.press(e.shown(), postheretest.Click{})
		if n := len(e.rest.Created()); n != 1 {
			t.Errorf("%v: then %d posts, want 1: the cooldown was given back", gone, n)
		}
	}
}

// TestPressAtShutdown: a post cut short by the bot's end still brings the button back.
func TestPressAtShutdown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	e.f.mc.Files = []*discord.File{discord.NewFile("card.png", "", strings.NewReader("PNG"))}
	m := e.shown()
	started := make(chan struct{})
	e.files.Hang(started)
	ev, _ := postheretest.Press(t, e.client, &postheretest.Click{Message: m, By: caller, Channel: channel, Perms: canWrite, App: canWrite})
	var wg sync.WaitGroup
	wg.Go(func() { e.host.OnEvent(ev) })
	<-started
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	_ = e.host.Shutdown(ended) // out of time at once
	wg.Wait()
	i := slices.IndexFunc(e.rest.Calls(), func(c discordtest.Call) bool { return c.Method == discordtest.MethodUpdateInteractionResponse })
	if i < 0 {
		t.Fatal("the button never came back")
	}
	if c := e.rest.Calls()[i]; c.CtxDone || !c.HasDeadline {
		t.Errorf("the restoring edit ran on a context that had ended (%v) or had no deadline (%v)", c.CtxDone, !c.HasDeadline)
	}
}

// TestPressTwiceAfterUnknown: a second press of an answer whose post may have happened carries the
// same enforced nonce, so Discord doesn't double it; another page of the answer has its own.
func TestPressTwiceAfterUnknown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	e.f.mc.Files = []*discord.File{discord.NewFile("card.png", "", strings.NewReader("PNG"))}
	e.files.Set(postheretest.FileURL("card.png"), "PNG")
	m := e.shown()
	m.ID, m.Attachments[0].ID = 1<<64-1, 1<<64-1
	for range 2 {
		e.press(m, postheretest.Click{})
		e.clk.move(time.Minute)
	}
	m.Attachments[0].ID = 7
	e.press(m, postheretest.Click{})
	posts := e.rest.Created()
	if len(posts) != 3 {
		t.Fatalf("%d posts, want 3", len(posts))
	}
	first, again, page := posts[0].Message, posts[1].Message, posts[2].Message
	if n := first.Nonce; n == "" || len(n) > 25 || !first.EnforceNonce || again.Nonce != n || page.Nonce == n {
		t.Errorf("nonces %q, %q, %q, want the first two the same, at most 25 long and enforced", n, again.Nonce, page.Nonce)
	}
}

// TestPressCheck: a feature's Check decides at the press by what the answer is about.
func TestPressCheck(t *testing.T) {
	t.Parallel()
	var (
		asked  int64
		answer error
	)
	e := newEnv(t, posthere.Options{Check: func(about int64) error { asked = about; return answer }})
	e.f.p = e.f.p.About(1<<63 - 1)
	m := e.shown()
	if id := postheretest.Button(m.Components); id == "" || len(id) > 100 {
		t.Fatalf("button %q", id)
	}
	for _, c := range []struct {
		err  error
		want string
	}{{posthere.ErrNotAllowed, "Not allowed."}, {posthere.ErrExpired, "Expired."}, {errors.New("no index"), "Error."}} {
		answer = c.err
		e.refused(e.press(m, postheretest.Click{}), c.want, 0)
	}
	answer = nil
	e.press(m, postheretest.Click{})
	if n := len(e.rest.Created()); n != 1 || asked != 1<<63-1 {
		t.Errorf("%d posts about %d, want 1 with no cooldown started before", n, asked)
	}
}

// TestPressTwiceAtOnce: of presses at the same time, one posts.
func TestPressTwiceAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	m := e.shown()
	var wg sync.WaitGroup
	for range 8 {
		ev, _ := postheretest.Press(t, e.client, &postheretest.Click{Message: m, By: caller, Channel: channel, Perms: canWrite, App: canWrite})
		wg.Go(func() { e.host.OnEvent(ev) })
	}
	wg.Wait()
	if n := len(e.rest.Created()); n != 1 {
		t.Errorf("%d posts, want 1", n)
	}
}

// forbidden is Discord's refusal for missing permissions.
func forbidden() error {
	return &rest.Error{Code: rest.JSONErrorCodeLackPermissionsToPerformAction, Response: &http.Response{StatusCode: http.StatusForbidden}}
}

// TestPressFails: a post that fails brings the button back. One that certainly didn't happen gives
// the cooldown back; one that may have happened keeps it.
func TestPressFails(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		fail func(e *env)
		want string // the follow-up
		free bool
	}{
		{"refused", func(e *env) { e.rest.Fail(discordtest.MethodCreateMessage, forbidden()) }, "Can't post here.", true},
		{"download failed", func(e *env) { e.files.Fail(errors.New("cut")) }, "Error. Logged.", true},
		{"unknown outcome", func(e *env) { e.rest.Fail(discordtest.MethodCreateMessage, errors.New("cut")) }, "Error. Logged.", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, posthere.Options{})
			e.f.mc.Files = []*discord.File{discord.NewFile("card.png", "", strings.NewReader("PNG"))}
			e.files.Set(postheretest.FileURL("card.png"), "PNG")
			m := e.shown()
			c.fail(e)
			e.press(m, postheretest.Click{})
			edits := e.rest.Edits()
			if len(edits) != 1 || edits[0].Components == nil {
				t.Fatalf("edits %+v, want the button back", edits)
			}
			if text, off := label(*edits[0].Components, postheretest.Button(m.Components)); text != "Post here" || off {
				t.Errorf("button %q, disabled %v, want Post here", text, off)
			}
			follow := slices.DeleteFunc(e.rest.Calls(), func(c discordtest.Call) bool { return c.Method != discordtest.MethodCreateFollowupMessage })
			if len(follow) != 1 || follow[0].Message.Content != c.want || !follow[0].Message.Flags.Has(discord.MessageFlagEphemeral) {
				t.Errorf("follow-ups %+v, want %q, private", follow, c.want)
			}
			text, _ := postheretest.Refusal(e.press(m, postheretest.Click{}))
			if free := !strings.HasPrefix(text, "Too soon."); free != c.free {
				t.Errorf("then %q, want the cooldown given back %v", text, c.free)
			}
			if strings.Contains(e.log.String(), "card.png") {
				t.Errorf("the file's name in the log:\n%s", e.log.String())
			}
		})
	}
}

// TestPressUnanswered: a press Discord no longer takes the answer of posts nothing.
func TestPressUnanswered(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	m := e.shown()
	ev, got := postheretest.Press(t, e.client, &postheretest.Click{Message: m, By: caller, Channel: channel, Perms: canWrite, App: canWrite})
	got.Fail(errors.New("interaction lost"))
	e.host.OnEvent(ev)
	if n := len(e.rest.Created()); n != 0 {
		t.Fatalf("%d posts, want none", n)
	}
	e.press(m, postheretest.Click{})
	if n := len(e.rest.Created()); n != 1 {
		t.Errorf("then %d posts, want 1: the cooldown was given back", n)
	}
}

// TestAnswerPublic: Public answers in the channel, without the button; while the member or the bot
// can't write there, or the cooldown runs, the same answer comes privately with the button.
func TestAnswerPublic(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name       string
		answers    posthere.Answers
		perms, app discord.Permissions
		asked      bool // someone else asked there a moment ago
		public     bool
	}{
		{"private", posthere.Private, canWrite, canWrite, false, false},
		{"public", posthere.Public, canWrite, canWrite, false, true},
		{"public, administrators", posthere.Public, discord.PermissionAdministrator, discord.PermissionAdministrator, false, true},
		{"public, member can't write", posthere.Public, discord.PermissionViewChannel, canWrite, false, false},
		{"public, bot can't write", posthere.Public, canWrite, discord.PermissionViewChannel, false, false},
		{"public, cooldown", posthere.Public, canWrite, canWrite, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, posthere.Options{})
			e.f.answers = c.answers
			if c.asked {
				e.ask(other, channel, canWrite, canWrite, "en-US")
			}
			mc := e.ask(caller, channel, c.perms, c.app, "en-US")
			if private := mc.Flags.Has(discord.MessageFlagEphemeral); private == c.public || (postheretest.Button(mc.Components) != "") == c.public ||
				len(mc.Embeds) != 1 || mc.Content != "" {
				t.Errorf("answer %+v, want public %v and otherwise the button", mc, c.public)
			}
		})
	}
}

// TestAnswerThenPress: a public answer and a press share the cooldown.
func TestAnswerThenPress(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	m := e.shown()
	e.f.answers = posthere.Public
	e.ask(other, channel, canWrite, canWrite, "en-US")
	e.refused(e.press(m, postheretest.Click{}), "Too soon.", 0)
}

// TestLanguage: the button is in the member's language, the post's line in the server's.
func TestLanguage(t *testing.T) {
	t.Parallel()
	e := newEnvIn(t, "de", posthere.Options{})
	mc := e.ask(caller, channel, canWrite, canWrite, "en-US")
	m := postheretest.Shown(&mc)
	e.press(m, postheretest.Click{Name: "Someone"})
	if posts := e.rest.Created(); len(posts) != 1 || posts[0].Message.Content != "-# Gefragt von Someone" {
		t.Errorf("posts %+v, want the line in German", posts)
	}
	e = newEnvIn(t, "en", posthere.Options{})
	mc = e.ask(caller, channel, canWrite, canWrite, "de")
	if text, _ := label(mc.Components, "/demo/post/3w5e11264sgsf/1"); text != "Hier posten" {
		t.Errorf("button %q in %+v, want German", text, mc.Components)
	}
}

// TestLongAnswer: a full message is cut so that the line fits.
func TestLongAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{})
	e.f.mc = discord.MessageCreate{Content: strings.Repeat("a", 2000)}
	e.press(e.shown(), postheretest.Click{Name: strings.Repeat("*", 32)})
	posts := e.rest.Created()
	if len(posts) != 1 || discordfmt.Units(posts[0].Message.Content) > 2000 || !strings.Contains(posts[0].Message.Content, "\n-# Asked by ") {
		t.Errorf("posts %+v, want 2000 units at most with the line", posts)
	}
}

// TestOpenCodeBlock: a code block the answer leaves open, or the cut does, is closed before the line.
func TestOpenCodeBlock(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"```go\nx", "```\n" + strings.Repeat("a", 1992) + "```", strings.Repeat("a", 1960) + "\n```\nx"} {
		e := newEnv(t, posthere.Options{})
		e.f.mc = discord.MessageCreate{Content: text}
		e.press(e.shown(), postheretest.Click{Name: "Someone"})
		posts := e.rest.Created()
		if len(posts) != 1 {
			t.Fatalf("%d posts", len(posts))
		}
		got := posts[0].Message.Content
		if discordfmt.Units(got) > 2000 || strings.Count(got, "```")%2 != 0 || !strings.HasSuffix(got, "\n-# Asked by Someone") {
			t.Errorf("post %q (%d units), want the block closed above the line", got, discordfmt.Units(got))
		}
	}
}

// ownCooldown is a feature's cooldown that runs or not.
type ownCooldown struct {
	until    time.Time
	taken    int
	released int
}

func (c *ownCooldown) Take(_ snowflake.ID, now time.Time) (release func(), until time.Time) {
	if now.Before(c.until) {
		return nil, c.until
	}
	c.taken++
	return func() { c.released++ }, time.Time{}
}

// TestOwnCooldown: a feature's own cooldown holds a post too, and gives the shared one back.
func TestOwnCooldown(t *testing.T) {
	t.Parallel()
	own := &ownCooldown{}
	e := newEnv(t, posthere.Options{Cooldown: own})
	own.until = e.clk.now().Add(5 * time.Second)
	m := e.shown()
	ok := postheretest.Click{}
	e.refused(e.press(m, ok), fmt.Sprintf("Too soon. Try again <t:%d:R>.", own.until.Unix()), 0)
	e.clk.move(5 * time.Second)
	e.rest.FailWhere(discordtest.MethodCreateMessage, forbidden(), func(discordtest.Call) bool { return own.released == 0 })
	e.press(m, ok)
	if own.taken != 1 || own.released != 1 {
		t.Errorf("taken %d, released %d, want 1 and 1 after a refused post", own.taken, own.released)
	}
	e.press(m, ok)
	if n := len(e.rest.Created()); n != 2 || own.taken != 2 || own.released != 1 {
		t.Errorf("%d tries, taken %d, released %d", n, own.taken, own.released)
	}
}

// TestOwnAnswer: a feature's own post replaces the copy, under the same line and rules.
func TestOwnAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, posthere.Options{Answer: func(context.Context) (discord.MessageCreate, error) {
		return discord.MessageCreate{Embeds: []discord.Embed{{Title: "For everyone"}}, AllowedMentions: &discord.AllowedMentions{Users: []snowflake.ID{other}}}, nil
	}})
	e.press(e.shown(), postheretest.Click{})
	posts := e.rest.Created()
	if len(posts) != 1 || posts[0].Message.Embeds[0].Title != "For everyone" || len(posts[0].Message.AllowedMentions.Users) != 0 {
		t.Errorf("posts %+v, want the feature's, pinging nobody", posts)
	}
}
