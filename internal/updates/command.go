package updates

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/answer"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// /update (ADR 0044 §3): new and edit open the form (modal.go), whose answer is a private preview for a draft
// (preview.go), and end asks first. All of it is under updates.manage.

// The command, its subcommands and options: also the interaction paths and data keys.
const (
	cmdUpdate    = "update"
	subNew       = "new"
	subEdit      = "edit"
	subEnd       = "end"
	optUpdate    = "update"
	optExtension = "extension"
)

const (
	maxChoices = 25
	// maxChoice is Discord's limit of a choice's name and value, and of a select option's, in UTF-16 code units.
	maxChoice = 100
	// minName is what a name keeps of a choice whose package is long.
	minName = 20
)

// extensionOptions are the options of /update new and edit, one per extension the post's last line names.
func extensionOptions() []string {
	out := make([]string, MaxShown)
	for i := range out {
		out[i] = optExtension
		if i > 0 {
			out[i] += strconv.Itoa(i + 1)
		}
	}
	return out
}

// Commands implements core.Commander.
func (m *Module) Commands() []core.Command {
	longest := maxChoice
	option := func(name string, desc core.Msg, required bool) discord.ApplicationCommandOption {
		return discord.ApplicationCommandOptionString{
			Name: name, Description: desc.English(), DescriptionLocalizations: m.locales.Descriptions(desc),
			Required: required, Autocomplete: true, MaxLength: &longest,
		}
	}
	sub := func(name string, desc core.Msg, opts ...discord.ApplicationCommandOption) discord.ApplicationCommandOption {
		return discord.ApplicationCommandOptionSubCommand{
			Name: name, Description: desc.English(), DescriptionLocalizations: m.locales.Descriptions(desc), Options: opts,
		}
	}
	names := extensionOptions()
	extensions := make([]discord.ApplicationCommandOption, len(names))
	for i, name := range names {
		extensions[i] = option(name, msgOptExtension(), false)
	}
	caps, offered := map[string]core.CapID{}, map[string]func() bool{}
	for _, s := range []string{subNew, subEdit, subEnd} {
		caps["/"+cmdUpdate+"/"+s] = CapManage
		offered["/"+cmdUpdate+"/"+s] = m.hasChannel
	}
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name: cmdUpdate, Description: msgCmdUpdate().English(), DescriptionLocalizations: m.locales.Descriptions(msgCmdUpdate()),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				sub(subNew, msgSubNew(), extensions...),
				sub(subEdit, msgSubEdit(), append([]discord.ApplicationCommandOption{option(optUpdate, msgOptUpdate(), true)}, extensions...)...),
				sub(subEnd, msgSubEnd(), option(optUpdate, msgOptUpdate(), true)),
			},
		},
		Caps: caps, Offered: offered,
		Mount: func(r handler.Router) {
			r.SlashCommand("/"+cmdUpdate+"/"+subNew, m.slashNew)
			r.SlashCommand("/"+cmdUpdate+"/"+subEdit, m.slashEdit)
			r.SlashCommand("/"+cmdUpdate+"/"+subEnd, m.slashEnd)
			r.Autocomplete("/"+cmdUpdate+"/"+subNew, m.completeExtension)
			r.Autocomplete("/"+cmdUpdate+"/"+subEdit, m.completeEdit)
			r.Autocomplete("/"+cmdUpdate+"/"+subEnd, m.completeUpdate(StateUp))
		},
	}}
}

// hasChannel reports whether the settings name a channel to post in.
func (m *Module) hasChannel() bool { return m.settings.Current().Channel != 0 }

// completeEdit completes the option of /update edit that is typed in.
func (m *Module) completeEdit(e *handler.AutocompleteEvent) error {
	if e.Data.Focused().Name != optUpdate {
		return m.completeExtension(e)
	}
	return m.completeUpdate(StateUp, StateDraft)(e)
}

// completeExtension completes an extension's name.
func (m *Module) completeExtension(e *handler.AutocompleteEvent) error {
	var found []Extension
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	if err := db.Read(ctx, m.pool, func(q db.DBTX) (err error) {
		found, err = m.search(ctx, q, discordfmt.Plain(e.Data.String(e.Data.Focused().Name)))
		return err
	}); err != nil {
		return fmt.Errorf("/update autocomplete: %w", err)
	}
	found = selectable(found)
	choices := []discord.AutocompleteChoice{}
	for i, label := range labels(found) {
		choices = append(choices, discord.AutocompleteChoiceString{Name: label, Value: found[i].Pkg})
	}
	return completed(e, choices)
}

func completed(e *handler.AutocompleteEvent, choices []discord.AutocompleteChoice) error {
	if err := e.AutocompleteResult(choices); err != nil {
		return fmt.Errorf("/update autocomplete: answer: %w", err)
	}
	return nil
}

// selectable are those of exts Discord can offer: the value of a choice is the package, which may be longer.
func selectable(exts []Extension) []Extension {
	return slices.DeleteFunc(slices.Clone(exts), func(x Extension) bool { return len(x.Pkg) > maxChoice })
}

// labels are exts as choices: the name and the language, and the package of those that have both in common.
func labels(exts []Extension) []string {
	type shown struct{ name, lang string }
	n := map[shown]int{}
	for _, x := range exts {
		n[shown{x.Name, x.Lang}]++
	}
	out := make([]string, len(exts))
	for i, x := range exts {
		end := ""
		if x.Lang != "" {
			end = dot + x.Lang
		}
		if n[shown{x.Name, x.Lang}] > 1 {
			pkg := x.Pkg
			if over := discordfmt.Units(end+dot+pkg) + minName - maxChoice; over > 0 { // the end tells packages apart
				pkg = "…" + pkg[over+1:]
			}
			end += dot + pkg
		}
		out[i] = discordfmt.Cut(x.Name, maxChoice-discordfmt.Units(end), asIs) + end
	}
	return out
}

func asIs(s string) string { return s }

// completeUpdate completes the title of an update in states.
func (m *Module) completeUpdate(states ...State) handler.AutocompleteHandler {
	return func(e *handler.AutocompleteEvent) error {
		ctx, cancel := db.Bound(e.Ctx)
		defer cancel()
		us, err := titles(ctx, m.pool, m.guild, states...)
		if err != nil {
			return fmt.Errorf("/update autocomplete: %w", err)
		}
		words := strings.Fields(extmatch.Normalize(e.Data.String(optUpdate)))
		p := m.locales.ForInteraction(e.AutocompleteInteraction)
		choices := []discord.AutocompleteChoice{}
		for i := range us {
			title := extmatch.Normalize(us[i].title)
			if len(choices) == maxChoices || slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(title, w) }) {
				continue
			}
			choices = append(choices, discord.AutocompleteChoiceString{Name: titleLabel(p, &us[i]), Value: us[i].id.String()})
		}
		return completed(e, choices)
	}
}

// titleLabel is u as a choice: its title, whether it is a draft, and when it was changed last.
func titleLabel(p *i18n.Printer, u *update) string {
	end := dot + u.updatedAt.UTC().Format("2006-01-02 15:04") + " UTC"
	if u.state == StateDraft {
		end = dot + p.Text(msgChoiceDraft()) + end
	}
	return discordfmt.Cut(u.title, maxChoice-discordfmt.Units(end), asIs) + end
}

// slashNew answers /update new: the form, with the extensions given.
func (m *Module) slashNew(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if !m.hasChannel() { // the member's list of commands is old
		return answer.Text(e.CreateMessage, p.Text(msgChannelNone()), "answer /update new")
	}
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	exts, no, err := m.given(ctx, data)
	if err != nil {
		return fmt.Errorf("/update new: %w", err)
	}
	if no.ID != "" {
		return answer.Text(e.CreateMessage, p.Text(no), "answer /update new")
	}
	if err := e.Modal(form(p, newID(uuid.New()), msgModalNew(), &fields{}, exts, len(exts) > 0)); err != nil {
		return fmt.Errorf("open the form of /update new: %w", err)
	}
	return nil
}

// given are the extensions of the options of /update new or edit, each once: a choice's package, or a name as it was
// typed. no says why one isn't any.
func (m *Module) given(ctx context.Context, data discord.SlashCommandInteractionData) (exts []Extension, no core.Msg, err error) {
	var typed []string
	for _, name := range extensionOptions() {
		typed = append(typed, discordfmt.Plain(data.String(name)))
	}
	typed = unique(typed)
	listed, err := m.extensions(ctx, typed)
	if err != nil {
		return nil, core.Msg{}, err
	}
	for _, t := range typed {
		x, ok := listed[t]
		if !ok {
			if x, no, err = m.byName(ctx, t); err != nil || no.ID != "" {
				return nil, no, err
			}
		}
		if !slices.ContainsFunc(exts, func(had Extension) bool { return had.Pkg == x.Pkg }) {
			exts = append(exts, x)
		}
	}
	return exts, core.Msg{}, nil
}

// byName is the one extension named name; no says why there is none.
func (m *Module) byName(ctx context.Context, name string) (x Extension, no core.Msg, err error) {
	var found []Extension
	if err := db.Read(ctx, m.pool, func(q db.DBTX) (err error) {
		found, err = m.search(ctx, q, name)
		return err
	}); err != nil {
		return Extension{}, core.Msg{}, err
	}
	found = slices.DeleteFunc(selectable(found), func(x Extension) bool { return !strings.EqualFold(discordfmt.Plain(x.Name), name) })
	switch len(found) {
	case 0:
		return Extension{}, msgExtensionUnknown(discordfmt.Inline(name)), nil
	case 1:
		return found[0], core.Msg{}, nil
	}
	return Extension{}, msgSeveralNamed(discordfmt.Inline(name)), nil
}

// named is the update in states that value names: a choice's ID, or a title as it was typed.
func (m *Module) named(ctx context.Context, value string, states ...State) (u update, no core.Msg, err error) {
	id, ok := parseID(strings.TrimSpace(value))
	if !ok {
		title := discordfmt.Plain(value)
		us, terr := titles(ctx, m.pool, m.guild, states...)
		if terr != nil {
			return update{}, core.Msg{}, terr
		}
		us = slices.DeleteFunc(us, func(u update) bool { return !strings.EqualFold(u.title, title) })
		switch len(us) {
		case 0:
			return update{}, webapi.MsgNotFound(), nil
		case 1:
			id = us[0].id
		default:
			return update{}, msgSeveralNamed(discordfmt.Inline(title)), nil
		}
	}
	u, err = load(ctx, m.pool, m.guild, id)
	switch {
	case errors.Is(err, errGone):
		return update{}, msgGone(), nil
	case err != nil:
		return update{}, core.Msg{}, err
	case slices.Contains(states, u.state):
		return u, core.Msg{}, nil
	case u.state == StateEnded:
		return update{}, msgEnded(), nil
	}
	return update{}, webapi.MsgNotFound(), nil
}

// slashEdit answers /update edit: the form, filled in, with the extensions given.
func (m *Module) slashEdit(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	u, no, err := m.named(ctx, data.String(optUpdate), StateUp, StateDraft)
	if err != nil {
		return fmt.Errorf("/update edit: %w", err)
	}
	var exts []Extension
	if no.ID == "" {
		if exts, no, err = m.given(ctx, data); err != nil {
			return fmt.Errorf("/update edit: %w", err)
		}
	}
	if no.ID == "" {
		exts, no = added(&u, exts)
	}
	if no.ID != "" {
		return answer.Text(e.CreateMessage, p.Text(no), "answer /update edit")
	}
	return m.openEdit(ctx, p, &u, exts, e.Modal)
}

// added are those of given that u isn't about yet; no says why its form can't have them.
func added(u *update, given []Extension) (exts []Extension, no core.Msg) {
	own := u.extensions(MaxExtensions)
	exts = slices.DeleteFunc(given, func(x Extension) bool {
		return slices.ContainsFunc(own, func(a about) bool { return a.pkg == x.Pkg })
	})
	switch {
	case len(own)+len(exts) > MaxExtensions:
		return nil, msgExtensionsMany(MaxExtensions)
	case len(inForm(packages(own)))+len(exts) > maxChoices:
		return nil, msgFormFull(maxChoices)
	}
	return exts, core.Msg{}
}

// slashEnd answers /update end: whether to, with the updates that link to the post.
func (m *Module) slashEnd(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	u, no, err := m.named(ctx, data.String(optUpdate), StateUp)
	if err != nil {
		return fmt.Errorf("/update end: %w", err)
	}
	if no.ID != "" {
		return answer.Text(e.CreateMessage, p.Text(no), "answer /update end")
	}
	asks, err := m.question(ctx, p, &u)
	if err != nil {
		return fmt.Errorf("/update end: %w", err)
	}
	mc := answer.Private(*asks.Content)
	mc.Components = *asks.Components
	return answer.Send(e.CreateMessage, mc, "answer /update end")
}

// The custom IDs, each under "/updates": what they are about, and the version of it that was shown.

func newID(id uuid.UUID) string { return "/" + Name + "/" + subNew + "/" + id.String() }

// buttonID is do's ID for u as it is now.
func buttonID(do string, u *update) string {
	return "/" + Name + "/" + do + "/" + u.id.String() + "/" + strconv.FormatInt(u.updatedAt.UnixMicro(), 10)
}

// versionOf is what buttonID wrote.
func versionOf(vars map[string]string) (id uuid.UUID, base time.Time, ok bool) {
	id, ok = parseID(vars["id"])
	at, err := strconv.ParseInt(vars["base"], 10, 64)
	return id, time.UnixMicro(at).UTC(), ok && err == nil
}
