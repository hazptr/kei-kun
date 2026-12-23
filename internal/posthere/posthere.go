// Package posthere puts a member's private answer in the channel when they press Post here (ADR
// 0033): the button, who may press it, one cooldown for all such posts, and the Answers setting of
// the commands that may answer in the channel at once. Nothing is stored: the answer is the message
// the button is on, which Discord sends with the press. A shared package without a module: each
// feature mounts its buttons (Poster) under its own components.
package posthere

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Permissions is what a feature with a Post here button needs (ADR 0009): the posts are the bot's
// own messages, with the answer's embeds and files.
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads |
	discord.PermissionEmbedLinks | discord.PermissionAttachFiles

// Answers is a command's Answers setting.
type Answers string

// Where a command answers.
const (
	// Private answers only the caller, with the button.
	Private Answers = "private"
	// Public answers in the channel, or privately with the button when that isn't possible (Take).
	Public Answers = "public"
)

// Choices are the setting's choices.
func Choices() []settings.Choice {
	return []settings.Choice{{Value: string(Private)}, {Value: string(Public)}}
}

// creator sends a message (the client's REST API).
type creator interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// fetcher downloads an answer's file from Discord's CDN (cdnfetch.Fetcher).
type fetcher interface {
	Fetch(ctx context.Context, rawURL string, maxSize int64, dst cdnfetch.Sink) error
}

// locales pick the printer of each text (i18n.Locales): the button and refusals are the member's,
// the line a post carries the server's.
type locales interface {
	ForServer() *i18n.Printer
	ForInteraction(i discord.Interaction) *i18n.Printer
}

// Deps are the service's dependencies.
type Deps struct {
	REST    creator
	Files   fetcher
	Locales locales
	Now     func() time.Time
	Log     *slog.Logger
}

// Service is the cooldown and the posting shared by every feature's buttons. One per bot; create it
// with New; safe for concurrent use.
type Service struct {
	rest    creator
	files   fetcher
	locales locales
	now     func() time.Time
	log     *slog.Logger
	limits  *limits
	// copies bounds the answers whose files are held at once.
	copies chan struct{}
}

// New returns the service.
func New(d Deps) *Service {
	return &Service{
		rest: d.REST, files: d.Files, locales: d.Locales, now: d.Now, log: d.Log, limits: newLimits(),
		copies: make(chan struct{}, maxCopies),
	}
}

// take starts the cooldown of i's member and channel; while it runs, nil and when it ends.
func (s *Service) take(i discord.Interaction) (*Slot, time.Time) {
	st, until := s.limits.take(i.Channel().ID(), i.User().ID, s.now())
	if st == nil {
		return nil, until
	}
	return &Slot{release: func() { s.limits.release(st) }}, time.Time{}
}

// Slot is a started cooldown.
type Slot struct{ release func() }

// Release gives the cooldown back: nothing was posted. A nil slot has none.
func (s *Slot) Release() {
	if s != nil {
		s.release()
	}
}

// mayPost reports whether i's member may write in its channel, and the bot too, with the
// permissions in need besides, by what Discord sent with i.
func mayPost(i discord.Interaction, need discord.Permissions) bool {
	mem, app := i.Member(), i.AppPermissions()
	if mem == nil || app == nil || !core.CanPostIn(i.Channel(), mem.Permissions) || !core.CanPostIn(i.Channel(), *app) {
		return false
	}
	return app.Has(need|discord.PermissionViewChannel) || app.Has(discord.PermissionAdministrator)
}

// Options are what a feature's button does beyond the shared rules.
type Options struct {
	// Cooldown is a cooldown of the feature's own the posts are under too; nil is none.
	Cooldown Cooldown
	// Answer makes the post at the press instead of copying the shown answer, for one that shows
	// its caller more than others may see; nil copies.
	Answer func(ctx context.Context) (discord.MessageCreate, error)
	// Check is asked at the press whether an answer about the thing with the ID about (Poster.About)
	// may still be posted: nil, ErrNotAllowed, ErrExpired or a failure. nil asks nothing.
	Check func(about int64) error
}

// What Options.Check refuses a press with.
var (
	// ErrNotAllowed is an answer that not everyone may see any more (`Not allowed.`).
	ErrNotAllowed = errors.New("not for everyone")
	// ErrExpired is an answer about something that is gone (`Expired.`).
	ErrExpired = errors.New("gone")
)

// Cooldown is a feature's own cooldown.
type Cooldown interface {
	// Take starts the cooldown for a post in ch at now; while it runs, release is nil and until is
	// when it ends. release gives it back: nothing was posted.
	Take(ch snowflake.ID, now time.Time) (release func(), until time.Time)
}

// Poster is one kind of Post here button of one module.
type Poster struct {
	s      *Service
	module string
	route  string
	o      Options
	about  int64
}

// Poster returns the buttons of module (its Name) under route ("/post", unique within the module's
// components). The module mounts them (Mount, Caps).
func (s *Service) Poster(module, route string, o Options) *Poster {
	return &Poster{s: s, module: module, route: route, o: o}
}

// Take reports whether the answer to i goes in its channel at once: a is Public, the member and the
// bot may write there and the cooldown has ended, which the answer then starts. Otherwise it goes
// to the caller alone, with a button. The slot is given back (Slot.Release) when nothing was posted.
func (p *Poster) Take(i discord.Interaction, a Answers) (*Slot, bool) {
	if a != Public || !mayPost(i, 0) {
		return nil, false
	}
	slot, _ := p.s.take(i)
	return slot, slot != nil
}

// About is p for an answer about the thing with the ID id, which its button carries to Options.Check.
func (p *Poster) About(id int64) *Poster {
	out := *p
	out.about = id
	return &out
}

// pattern is the buttons' path below the module's mount: the caller, the answer's embeds and, with a
// Check, what it is about.
func (p *Poster) pattern() string {
	if p.o.Check != nil {
		return p.route + "/{caller}/{embeds}/{about}"
	}
	return p.route + "/{caller}/{embeds}"
}

// Mount registers the buttons, in the module's Components.
func (p *Poster) Mount(r handler.Router) { r.ButtonComponent(p.pattern(), p.press) }

// Caps adds the buttons to the module's ComponentCaps: public at the gate, the press checks its
// member.
func (p *Poster) Caps(caps map[string]core.CapID) { caps[p.pattern()] = core.Public }

// Button is the button for a private answer to i with embeds embeds: Discord adds those it makes
// of the answer's links, which aren't the answer's.
func (p *Poster) Button(i discord.Interaction, embeds int) discord.ButtonComponent {
	id := "/" + p.module + p.route + "/" + strconv.FormatUint(uint64(i.User().ID), 36) + "/" + strconv.Itoa(embeds)
	if p.o.Check != nil {
		id += "/" + strconv.FormatInt(p.about, 10)
	}
	return discord.NewSecondaryButton(p.s.locales.ForInteraction(i).Text(msgButton()), id)
}

// AddTo is rows with the button last in their last row of buttons, or in a row of its own.
func (p *Poster) AddTo(rows []discord.LayoutComponent, i discord.Interaction, embeds int) []discord.LayoutComponent {
	b := p.Button(i, embeds)
	if len(rows) > 0 {
		if row, ok := rows[len(rows)-1].(discord.ActionRowComponent); ok && len(row.Components) < maxRow && allButtons(row) {
			out := append([]discord.LayoutComponent(nil), rows...)
			out[len(out)-1] = discord.NewActionRow(append(append([]discord.ActionRowSubComponent(nil), row.Components...), b)...)
			return out
		}
	}
	return append(append([]discord.LayoutComponent(nil), rows...), discord.NewActionRow(b))
}

// maxRow is Discord's limit of buttons in a row.
const maxRow = 5

func allButtons(row discord.ActionRowComponent) bool {
	for _, c := range row.Components {
		if _, ok := c.(discord.ButtonComponent); !ok {
			return false
		}
	}
	return true
}

// Answer answers e with mc: in the channel when a and Take allow it, else to the caller alone with
// the button.
func (p *Poster) Answer(e *handler.CommandEvent, a Answers, mc discord.MessageCreate) error {
	slot, public := p.Take(e.ApplicationCommandInteraction, a)
	if !public {
		mc.Flags = mc.Flags.Add(discord.MessageFlagEphemeral)
		mc.Components = p.AddTo(mc.Components, e.ApplicationCommandInteraction, len(mc.Embeds))
	}
	if err := e.CreateMessage(mc); err != nil {
		slot.Release()
		return err //nolint:wrapcheck // the feature names its command
	}
	return nil
}
