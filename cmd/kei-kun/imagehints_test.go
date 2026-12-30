package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/autoresp"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/tagtext"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// stepOnly is a module's chain step alone, so nothing of it runs in the background.
type stepOnly struct {
	m interface {
		core.Module
		core.Trigger
	}
}

func (s stepOnly) Name() string { return s.m.Name() }

func (s stepOnly) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	return s.m.OnMessage(ctx, msg)
}

// takesOf keeps what a taker wants of the last message.
type takesOf struct {
	imagetext.Taker
	last *imagetext.Take
}

func (k takesOf) TakeText(msg *core.Message) imagetext.Take {
	*k.last = k.Taker.TakeText(msg)
	return *k.last
}

// imageChain is the chain's steps that answer messages and the image reader's, in the bot's order, over
// the real modules: rules, the tag "cf" and the saved command "spam". The extensions Example Scans and
// Other Reader have an open issue each; Old Toons has a status update alone.
type imageChain struct {
	t      *testing.T
	h      *host.Host
	rest   *discordtest.Rest
	client *bot.Client
	auto   *autoresp.Module
	gh     *github.Module
	takes  [2]imagetext.Take // the rules' and the hints', of the last message
	sent   int
}

const imageHelper = snowflake.ID(1215000000000000071) // a role that may use the saved command

func newImageChain(t *testing.T, rules ...autoresp.RuleInput) *imageChain {
	t.Helper()
	c := &imageChain{t: t, rest: &discordtest.Rest{}}
	c.client = discordtest.Client(c.rest)
	c.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: 1}})
	c.client.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID})
	c.client.Caches.AddRole(discord.Role{ID: imageHelper, GuildID: discordtest.GuildID, Position: 1})
	pool, guild, log := testdb.Pool(t), discordtest.GuildID, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	pick := i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(core.Shared{Locale: "en"}))
	acc := accesstest.New(t, accesstest.Roles(nil, nil), accesstest.Declaring("mod", mod.Capabilities(), nil), accesstest.Declaring("tags", tags.Capabilities(), nil),
		accesstest.Declaring("access", access.Capabilities(), nil),
		accesstest.Declaring(autoresp.Name, autoresp.Capabilities(), autoresp.Scopes()), accesstest.Declaring("github", github.Capabilities(), github.Scopes()))
	issues, updates := imageCatalog()
	images := runningReader(t)
	idx := extindex.New(core.Fixed(extindex.DefaultSettings()), nil, pool, guild, nil, time.Now, log)

	saved := mod.New(mod.Deps{
		Settings: core.Fixed(mod.Settings{SavedCommands: []mod.SavedCommand{{Name: "spam", Command: mod.ActionKick, Roles: []snowflake.ID{imageHelper}}}}),
		GuildID:  guild, Access: acc, Caches: c.client.Caches, Prefix: func() (string, bool) { return "!", true }, Now: time.Now, Log: log,
	})
	tag := tags.New(tags.Deps{
		Settings: core.Fixed(tags.Settings{Prefix: "!"}), Pool: pool, GuildID: guild, REST: c.rest, Access: acc, Caches: c.client.Caches,
		Locales: pick, People: noPeople{}, Would: &shadowlogtest.Log{}, Now: time.Now, Log: log,
	})
	c.auto = autoresp.New(autoresp.Deps{
		Pool: pool, GuildID: guild, REST: c.rest, Access: acc, Caches: c.client.Caches, Locales: pick, People: noPeople{}, Images: images, Issues: issues, Updates: updates,
		Index: idx, Tags: tagtext.Off{}, Would: &shadowlogtest.Log{}, Now: time.Now, Log: log,
	})
	gs := github.DefaultSettings()
	gs.Repositories = []github.Repository{{Repo: "example-org/app", Match: github.MatchOn}}
	gs.Hints, gs.HintChannels = github.HintsOn, []snowflake.ID{shadowChat}
	c.gh = github.New(github.Deps{
		Settings: core.Fixed(gs), Pool: pool, GuildID: guild, Token: "tok", Issues: issues, Updates: updates,
		Discord: github.Discord{Access: acc, REST: c.rest, Caches: c.client.Caches}, Would: &shadowlogtest.Log{}, Now: time.Now, Log: log,
	})
	images.SetTakers(takesOf{c.auto, &c.takes[0]}, takesOf{c.gh, &c.takes[1]})

	postTo(t, tag, tags.PathTags, tags.CreateTag{Name: "cf", Content: "Cloudflare"})
	tag.Health(t.Context()) // loads the tags
	for i := range rules {
		postTo(t, c.auto, autoresp.PathRules, rules[i])
	}
	c.auto.Health(t.Context())

	steps := []stepOnly{{saved}, {tag}, {c.auto}, {c.gh}, {images}}
	c.h = host.New(host.Config{
		GuildID: guild, Locales: pick, Intents: gateway.IntentGuilds | gateway.IntentGuildMessages | gateway.IntentMessageContent, Inline: true, Access: acc, Members: c.client.Caches,
	}, log)
	chain := make([]core.Trigger, len(steps))
	for i, s := range steps {
		if err := c.h.Register(s); err != nil {
			t.Fatal(err)
		}
		chain[i] = s
	}
	if err := c.h.Chain(chain...); err != nil {
		t.Fatal(err)
	}
	if err := c.h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return c
}

// imageCatalog is what the bot knows of extensions.
func imageCatalog() (*extissues.Service, *extstatus.Service) {
	issues, updates := extissues.New(), extstatus.New()
	snap := extissues.NewSnapshot(extissues.NewCatalog([]extmatch.Extension{
		{Pkg: "example.scans", Names: []string{"Example Scans"}}, {Pkg: "example.reader", Names: []string{"Other Reader"}},
	}, nil), true)
	for i, name := range []string{"Example Scans", "Other Reader"} {
		snap.Add(&extissues.Issue{Key: "example-org/app", Repo: "example-org/app", Number: 1 + i, Title: name + ": no pages", Updated: time.Now()}, "")
	}
	issues.Publish(snap)
	updates.Publish(extstatus.NewSnapshot([]extstatus.Update{{
		ID: "a", Names: []extstatus.Name{{Name: "Old Toons"}}, Short: "Use the site.", Channel: 7, URL: discord.MessageURL(discordtest.GuildID, 7, 8), At: time.Now(),
	}}))
	return issues, updates
}

// runningReader is the image service with its reader found running, by the check its job makes.
func runningReader(t *testing.T) *imagetext.Service {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "ocr.sock")
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "1.0.0"})
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	s := imagetext.New(imagetext.Deps{Socket: socket, Now: time.Now, Log: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, j := range s.Jobs() {
			if j.Name == "check" {
				_ = j.Run(ctx)
			}
		}
	}()
	running := waitUpTo(30*time.Second, func() bool { return s.State() == imagetext.StateRunning })
	cancel()
	<-done
	if !running {
		t.Fatal("reader not running")
	}
	return s
}

// say has author post content with a screenshot, which says lines once a taker wants it. It reports whether one did.
func (c *imageChain) say(author snowflake.ID, content string, lines ...string) (read bool) {
	c.t.Helper()
	side, typ := 800, "image/png"
	c.takes = [2]imagetext.Take{}
	c.sent++
	c.h.OnEvent(discordtest.GuildMessage(c.client, discord.Message{
		ID: snowflake.New(time.Now()) + snowflake.ID(c.sent), ChannelID: shadowChat, Content: content, CreatedAt: time.Now(),
		Author: discord.User{ID: author, Username: "someone"}, Member: &discord.Member{RoleIDs: []snowflake.ID{imageHelper}},
		Attachments: []discord.Attachment{{Filename: "a.png", ContentType: &typ, Size: 1000, Width: &side, Height: &side, URL: "a.png"}},
	}))
	text := imagetext.Text{}
	for _, l := range lines {
		text.Lines = append(text.Lines, imagetext.Line{Text: l, Confidence: 0.9})
	}
	for _, take := range c.takes {
		if !take.Image {
			continue
		}
		read = true
		if take.Read(c.t.Context(), imagetext.FromImage, text) {
			break
		}
	}
	return read
}

// answers are the messages the bot sent, once its queues are empty: a response's text, "hint" for a hint from an image.
func (c *imageChain) answers() string {
	c.t.Helper()
	for _, drain := range []func(context.Context) error{c.auto.Drain, c.gh.Drain} {
		if err := drain(c.t.Context()); err != nil {
			c.t.Fatal(err)
		}
	}
	var out []string
	for _, call := range c.rest.Created() {
		mc := call.Message
		if len(mc.Embeds) == 1 && mc.Embeds[0].Footer != nil && mc.Embeds[0].Footer.Text == "From the image" {
			out = append(out, "hint")
		} else {
			out = append(out, mc.Content)
		}
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// TestImageOfAnsweredMessage: through the chain and both takers, a rule that answered a member's text leaves the
// image to the hints, unless it deletes the message. A tag call and a saved command keep theirs.
func TestImageOfAnsweredMessage(t *testing.T) {
	t.Parallel()
	rule := func(change func(r *autoresp.RuleInput)) autoresp.RuleInput {
		r := autoresp.RuleInput{Name: "app", MatchType: autoresp.MatchContains, Pattern: "the other app", Response: "Answer", Cooldown: "0s", Enabled: true}
		if change != nil {
			change(&r)
		}
		return r
	}
	deletes := func(r *autoresp.RuleInput) { r.DeleteMessage = true }
	const text = "exa is broken, the other app works"
	for _, tt := range []struct {
		name   string
		rules  []autoresp.RuleInput
		before string // another member's message first
		text   string
		screen []string
		read   bool
		want   string
	}{
		{name: "no rule matches", rules: []autoresp.RuleInput{rule(nil)}, text: "exa is broken", read: true, want: "hint"},
		{name: "answered", rules: []autoresp.RuleInput{rule(nil)}, text: text, read: true, want: "Answer, hint"},
		{name: "answered, two on the screen", rules: []autoresp.RuleInput{rule(nil)}, text: text, screen: []string{"Example Scans", "Other Reader"}, read: true, want: "Answer"},
		{name: "answered, another named in the text", rules: []autoresp.RuleInput{rule(nil)}, text: text + " like Other Reader", want: "Answer"},
		{
			name: "a rule for the image too", rules: []autoresp.RuleInput{rule(nil), rule(func(r *autoresp.RuleInput) {
				r.Name, r.Pattern, r.Response, r.ReadImages = "image", "HTTP error 403", "Second", true
			})}, text: text, read: true, want: "Answer, hint",
		},
		{
			name: "in the rule's cooldown", rules: []autoresp.RuleInput{rule(func(r *autoresp.RuleInput) { r.Cooldown = "1h" })},
			before: "the other app", text: text, read: true, want: "Answer, hint",
		},
		{name: "a rule that deletes", rules: []autoresp.RuleInput{rule(deletes)}, text: text, want: "Answer"},
		{
			name: "a rule that deletes, in its cooldown", rules: []autoresp.RuleInput{rule(func(r *autoresp.RuleInput) { deletes(r); r.Cooldown = "1h" })},
			before: "the other app", text: text, want: "Answer",
		},
		{name: "a tag call", text: "!cf", want: ""},
		{name: "a saved command", text: "!spam <@1215000000000000072>", want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newImageChain(t, tt.rules...)
			if tt.before != "" {
				c.say(shadowMember+1, tt.before)
			}
			screen := tt.screen
			if screen == nil {
				screen = []string{"Example Scans", "HTTP error 403"}
			}
			if read := c.say(shadowMember, tt.text, screen...); read != tt.read {
				t.Errorf("image read: %v, want %v", read, tt.read)
			}
			if got := c.answers(); got != tt.want {
				t.Errorf("answers %q, want %q", got, tt.want)
			}
		})
	}
}

// TestImageAfterToldUpdate: who was told of an update by a response isn't told it again by the hint from the image
// they post next; another member is.
func TestImageAfterToldUpdate(t *testing.T) {
	t.Parallel()
	for author, want := range map[snowflake.ID]int{shadowMember: 0, shadowMember + 1: 1} {
		c := newImageChain(t, autoresp.RuleInput{Name: "down", MatchType: autoresp.MatchContains, Pattern: "is down", Response: "Answer", Cooldown: "0s", Enabled: true})
		if c.say(shadowMember, "Old Toons is down", "Old Toons") {
			t.Error("the image of a text that names the extension was read")
		}
		if !c.say(author, "", "Old Toons") {
			t.Error("the image alone wasn't read")
		}
		got := c.answers()
		if !strings.Contains(got, "Status update: Old Toons") || strings.Count(got, "hint") != want {
			t.Errorf("answers %q, want the update in the response and %d hints", got, want)
		}
	}
}
