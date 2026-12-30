package updates

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/answer"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// typedFile is the file a refused form comes back in.
const typedFile = "update.txt"

// form is the form of an update that says f, titled title. exts are its extensions Discord can offer, all of them
// chosen; about says whether it is about anything, so that it needs a short answer.
func form(p *i18n.Printer, id string, title core.Msg, f *fields, exts []Extension, about bool) discord.ModalCreate {
	parts := []discord.LayoutComponent{
		discord.NewLabel(p.Text(msgFieldTitle()), discord.NewShortTextInput(fieldTitle).WithRequired(true).
			WithMaxLength(max(MaxTitle, discordfmt.Units(f.title))).WithValue(f.title)),
		discord.NewLabel(p.Text(msgFieldText()), discord.NewParagraphTextInput(fieldText).WithRequired(true).
			WithMaxLength(MaxPost-frameRoom()-1).WithValue(f.text)), // with a title of one character
		discord.NewLabel(p.Text(msgFieldShort()), discord.NewParagraphTextInput(fieldShort).WithRequired(about).
			WithMaxLength(max(MaxShort, discordfmt.Units(f.short))).WithValue(f.short)),
	}
	if len(exts) > 0 {
		options := make([]discord.StringSelectMenuOption, len(exts))
		for i, label := range labels(exts) {
			options[i] = discord.NewStringSelectMenuOption(label, exts[i].Pkg).WithDefault(true)
		}
		none := 0
		menu := discord.NewStringSelectMenu(fieldExtensions, "", options...)
		menu.MinValues, menu.MaxValues, menu.Required = &none, len(options), false
		parts = append(parts, discord.NewLabel(p.Text(msgFieldExtensions()), menu))
	}
	return discord.NewModalCreate(id, p.Text(title), parts...)
}

// inForm are those of exts the form of an edit has; the update keeps the others.
func inForm(exts []Extension) []Extension {
	exts = selectable(exts)
	return exts[:min(len(exts), maxChoices)]
}

// packages are the extensions as with their packages alone, which is all inForm goes by.
func packages(as []about) []Extension {
	out := make([]Extension, len(as))
	for i, a := range as {
		out[i] = Extension{Pkg: a.pkg}
	}
	return out
}

// openEdit answers with u's form, filled in, and the extensions add after u's own.
func (m *Module) openEdit(ctx context.Context, p *i18n.Printer, u *update, add []Extension,
	open func(discord.ModalCreate, ...rest.RequestOpt) error,
) error {
	exts, err := m.shownExtensions(ctx, u)
	if err != nil {
		return err
	}
	if err := open(form(p, buttonID(subEdit, u), msgModalEdit(), &u.fields, slices.Concat(inForm(exts), add), len(u.names)+len(add) > 0)); err != nil {
		return fmt.Errorf("open the form of a status update: %w", err)
	}
	return nil
}

// typed is what came back in a form.
type typed struct {
	title, text, short string
	picked             []string // the extensions; none when the form had no choice of them, or came back without it
}

func typedIn(data discord.ModalSubmitInteractionData) typed {
	return typed{title: data.Text(fieldTitle), text: data.Text(fieldText), short: data.Text(fieldShort), picked: data.StringValues(fieldExtensions)}
}

// file is t to copy from.
func (t *typed) file(p *i18n.Printer) string {
	var b strings.Builder
	for _, f := range []struct {
		label core.Msg
		text  string
	}{{msgFieldTitle(), t.title}, {msgFieldText(), t.text}, {msgFieldShort(), t.short}} {
		if f.text != "" {
			b.WriteString(p.Text(f.label) + ":\n" + f.text + "\n\n")
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// over is t over u, whose other names, publishing and extensions the form didn't have stay. A picked one u isn't about
// was given with the command, and comes after u's own.
func (t *typed) over(u *update) Input {
	in := Input{Title: t.title, Text: t.text, Short: t.short, Publish: u.publish}
	for _, a := range u.names {
		if a.pkg == "" {
			in.Names = append(in.Names, a.name)
		}
	}
	all := packages(u.extensions(MaxExtensions))
	had := inForm(all)
	for _, x := range all {
		if !slices.Contains(had, x) || slices.Contains(t.picked, x.Pkg) {
			in.Extensions = append(in.Extensions, x.Pkg)
		}
	}
	in.Extensions = append(in.Extensions, t.picked...) // clean takes each once, where it is first
	return in
}

// modalNew saves the form of /update new as a draft. The form has the draft's ID, so sending it again after a lost
// answer writes no second one.
func (m *Module) modalNew(e *handler.ModalEvent) error {
	id, ok := parseID(e.Vars["id"])
	return m.submitted(e, id, func(ctx context.Context, by snowflake.ID, t *typed) (update, bool, error) {
		if !ok {
			return update{}, false, errGone
		}
		return m.write(ctx, id, by, &Input{Title: t.title, Text: t.text, Short: t.short, Extensions: t.picked, Publish: true})
	})
}

// modalEdit saves the form of an edit, and the post follows.
func (m *Module) modalEdit(e *handler.ModalEvent) error {
	id, base, ok := versionOf(e.Vars)
	return m.submitted(e, id, func(ctx context.Context, by snowflake.ID, t *typed) (update, bool, error) {
		if !ok {
			return update{}, false, errGone
		}
		in, err := m.merged(ctx, id, base, t)
		if err != nil {
			return update{}, false, err
		}
		return m.rewrite(ctx, id, by, base, &in)
	})
}

// merged is t over the update id as it was at base.
func (m *Module) merged(ctx context.Context, id uuid.UUID, base time.Time, t *typed) (Input, error) {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	u, err := load(ctx, m.pool, m.guild, id)
	if err != nil {
		return Input{}, err
	}
	if changedSince(&u, base) {
		return Input{}, errStale
	}
	return t.over(&u), nil
}

// submitted saves a form with save and answers with the update id: in the preview the form was opened from, or in a
// message of its own. Whatever goes wrong, what was typed comes back as a file. It is saved also when Discord's answer
// to the deferral is lost, and whatever ends the interaction: the form may be closed by then.
func (m *Module) submitted(e *handler.ModalEvent, id uuid.UUID,
	save func(ctx context.Context, by snowflake.ID, t *typed) (u update, did bool, err error),
) error {
	a := answers{p: m.locales.ForInteraction(e.ModalSubmitInteraction), edit: e.UpdateInteractionResponse, follow: e.CreateFollowupMessage}
	inPreview := e.Message != nil
	acknowledge := func() error { return e.DeferCreateMessage(true) }
	if inPreview {
		acknowledge = func() error { return e.DeferUpdateMessage() }
	}
	if err := acknowledge(); err != nil {
		m.log.WarnContext(e.Ctx, "form of a status update not deferred", slog.String("update", id.String()), slog.Any("err", err))
	}
	t := typedIn(e.Data)
	saving, stop := context.WithTimeout(context.WithoutCancel(e.Ctx), changeTimeout)
	defer stop()
	u, did, err := save(saving, e.User().ID, &t)
	ctx, cancel := answerContext(e.Ctx)
	defer cancel()
	if err == nil {
		if did {
			m.logDone(ctx, "saved", id, u.title, e.User().ID)
		}
		var mu discord.MessageUpdate
		if mu, err = m.saved(ctx, a.p, &u); err == nil {
			return a.show(ctx, mu)
		}
	}
	why, known := refusals(a.p, err)
	if !known {
		m.log.ErrorContext(ctx, "form of a status update failed", slog.String("update", id.String()), slog.Any("err", err))
		why = a.p.Text(msgFailed())
	}
	file := discord.NewFile(typedFile, "", strings.NewReader(t.file(a.p)))
	if !inPreview {
		mu := answer.Edited(why)
		mu.Files = []*discord.File{file}
		return a.show(ctx, mu)
	}
	mc := answer.Private(why)
	mc.Files = []*discord.File{file}
	if serr := a.say(ctx, mc); serr != nil {
		return serr
	}
	return m.renew(ctx, &a, id, err, m.state)
}
