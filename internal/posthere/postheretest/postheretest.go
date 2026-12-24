// Package postheretest builds the Post here service for a feature's tests and presses its button:
// Shown is a private answer as Discord sends it back with the press, Press the press itself.
package postheretest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere"
)

// CanWrite are the permissions of someone who may write in a channel and its threads, embeds and
// files included.
const CanWrite = posthere.Permissions

// Files are the files on Discord's CDN, by URL.
type Files struct {
	mu   sync.Mutex
	held map[string]string
	fail error
	wait chan<- struct{}
}

// Set puts body at url.
func (f *Files) Set(url, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held == nil {
		f.held = map[string]string{}
	}
	f.held[url] = body
}

// Fail makes every later download fail with err; nil ends it.
func (f *Files) Fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = err
}

// Hang makes the next download send on started and then wait for its context to end.
func (f *Files) Hang(started chan<- struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wait = started
}

// Fetch writes the file at url to dst (cdnfetch.Fetcher).
func (f *Files) Fetch(ctx context.Context, url string, maxSize int64, dst cdnfetch.Sink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.wait != nil {
		f.wait <- struct{}{}
		<-ctx.Done()
	}
	body, ok := f.held[url]
	switch {
	case ctx.Err() != nil:
		return ctx.Err() //nolint:wrapcheck // a fake passing on the context's error
	case f.fail != nil:
		return f.fail
	case !ok:
		return cdnfetch.ErrGone
	case int64(len(body)) > maxSize:
		return cdnfetch.ErrTooLarge
	}
	_, err := dst.Write([]byte(body))
	return err //nolint:wrapcheck // the buffer's own
}

// New is the service over c's REST with the shipped texts, its files files (nil: none) and its
// clock now.
func New(tb testing.TB, c *bot.Client, files *Files, now func() time.Time) *posthere.Service {
	tb.Helper()
	return With(tb, c, i18n.NewLocales(i18ntest.Catalog(tb), core.Fixed(core.Shared{Locale: "en"})), files, now)
}

// Locales pick the texts' printers (i18n.Locales).
type Locales interface {
	ForServer() *i18n.Printer
	ForInteraction(i discord.Interaction) *i18n.Printer
}

// With is New with the locales pick.
func With(tb testing.TB, c *bot.Client, pick Locales, files *Files, now func() time.Time) *posthere.Service {
	tb.Helper()
	if files == nil {
		files = &Files{}
	}
	return posthere.New(posthere.Deps{
		REST: c.Rest, Files: files, Locales: pick, Now: now, Log: slog.New(slog.NewTextHandler(tb.Output(), nil)),
	})
}

// Shown is mc, a private answer, as Discord sends it with a press: its files are attachments,
// whose bytes are at FileURL.
func Shown(mc *discord.MessageCreate) discord.Message {
	m := discord.Message{ID: 9001, Content: mc.Content, Embeds: mc.Embeds, Components: mc.Components, Flags: mc.Flags}
	for i, f := range mc.Files {
		alt := f.Description
		m.Attachments = append(m.Attachments, discord.Attachment{
			ID: snowflake.ID(100 + i), Filename: f.Name, Description: &alt, URL: FileURL(f.Name),
		})
	}
	return m
}

// FileURL is where Shown puts the file name.
func FileURL(name string) string {
	return "https://cdn.discordapp.com/ephemeral-attachments/1/2/" + name + "?ex=1&is=2&hm=3"
}

// buttonID is how a Post here button's custom ID begins and ends (posthere.Poster.Button), whatever
// the language of its label.
var buttonID = regexp.MustCompile(`^/[a-z]+/post(-[a-z]+)?/[0-9a-z]+/\d+(/\d+)?$`)

// Button is the custom ID of the pressable Post here button among rows; "" without one.
func Button(rows []discord.LayoutComponent) string {
	for _, l := range rows {
		row, ok := l.(discord.ActionRowComponent)
		if !ok {
			continue
		}
		for _, c := range row.Components {
			if b, ok := c.(discord.ButtonComponent); ok && !b.Disabled && buttonID.MatchString(b.CustomID) {
				return b.CustomID
			}
		}
	}
	return ""
}

// Click is one press.
type Click struct {
	Message discord.Message
	Button  string // the custom ID; "" is the message's Post here button
	By      snowflake.ID
	Name    string // the member's nickname; "" none
	Channel snowflake.ID
	Thread  bool
	// Locked and Archived are the thread's state.
	Locked, Archived bool
	// Perms are the member's permissions in the channel, App the bot's.
	Perms, App discord.Permissions
	Locale     string // "" is en-US
}

// Press is the interaction of k.
func Press(tb testing.TB, c *bot.Client, k *Click) (*events.InteractionCreate, *discordtest.Responses) {
	tb.Helper()
	button := k.Button
	if button == "" {
		if button = Button(k.Message.Components); button == "" {
			tb.Fatalf("no Post here button in %+v", k.Message.Components)
		}
	}
	locale, kind := k.Locale, discord.ChannelTypeGuildText
	if locale == "" {
		locale = "en-US"
	}
	if k.Thread {
		kind = discord.ChannelTypeGuildPublicThread
	}
	nick := "null"
	if k.Name != "" {
		nick = fmt.Sprintf("%q", k.Name)
	}
	return discordtest.Interaction(c, fmt.Sprintf(`{"type":3,"id":"3","application_id":"%d","token":"t","guild_id":"%d","channel_id":"%d",
		"channel":{"id":"%d","type":%d,"guild_id":"%d","name":"general","thread_metadata":{"locked":%t,"archived":%t}},"app_permissions":"%d",
		"member":{"user":{"id":"%d","username":"user%d"},"nick":%s,"roles":[],"joined_at":"2026-01-01T00:00:00Z","permissions":"%d"},
		"locale":%q,"data":{"component_type":2,"custom_id":%q},"message":%s}`,
		discordtest.SelfID, discordtest.GuildID, k.Channel, k.Channel, kind, discordtest.GuildID, k.Locked, k.Archived, k.App, k.By, k.By%1000, nick, k.Perms,
		locale, button, messageJSON(tb, &k.Message)))
}

// messageJSON is m as Discord writes it.
func messageJSON(tb testing.TB, m *discord.Message) string {
	tb.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		tb.Fatal(err)
	}
	return string(b)
}

// Refusal is the text of the private answer to a refused press.
func Refusal(got *discordtest.Responses) (string, error) {
	all := got.All()
	if len(all) != 1 {
		return "", fmt.Errorf("%d responses", len(all))
	}
	mc, ok := all[0].Data.(discord.MessageCreate)
	if !ok || all[0].Type != discord.InteractionResponseTypeCreateMessage || !mc.Flags.Has(discord.MessageFlagEphemeral) {
		return "", errors.New("not a private answer")
	}
	return strings.TrimSpace(mc.Content), nil
}
