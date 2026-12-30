package updates

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	"github.com/hazptr/kei-kun/internal/webapi"
)

// What a button does: the first part of its custom ID.
const (
	doPost    = "post"
	doChange  = "change"
	doDiscard = "discard"
	doEnd     = "end"
)

const (
	// answerTimeout bounds what an interaction says at the end, also after its own time.
	answerTimeout = 5 * time.Second
	maxFieldValue = 1024
	// linkedRoom is what the question of /update end has for titles, in UTF-16 code units.
	linkedRoom = 1500
)

// Components implements core.Interactive. The buttons and forms have all they need in their custom IDs, so they work
// after a restart.
func (m *Module) Components(r handler.Router) {
	r.Modal("/"+subNew+"/{id}", m.modalNew)
	r.Modal("/"+subEdit+"/{id}/{base}", m.modalEdit)
	r.ButtonComponent("/"+doPost+"/{id}/{base}", m.buttonPost)
	r.ButtonComponent("/"+doChange+"/{id}/{base}", m.buttonChange)
	r.ButtonComponent("/"+doDiscard+"/{id}/{base}", m.buttonDiscard)
	r.ButtonComponent("/"+doEnd+"/{id}/{base}", m.buttonEnd)
}

// ComponentCaps implements core.Interactive.
func (*Module) ComponentCaps() map[string]core.CapID {
	caps := map[string]core.CapID{"/" + subNew + "/{id}": CapManage}
	for _, do := range []string{subEdit, doPost, doChange, doDiscard, doEnd} {
		caps["/"+do+"/{id}/{base}"] = CapManage
	}
	return caps
}

// answers is where a deferred interaction is answered: edit changes the message it is about, or its own, and follow
// sends another.
type answers struct {
	p      *i18n.Printer
	edit   answer.Update
	follow func(mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// answerContext is a context to answer in, after ctx's end too.
func answerContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), answerTimeout)
}

func (a *answers) show(ctx context.Context, mu discord.MessageUpdate) error {
	return answer.Edit(a.edit, mu, "answer /update", rest.WithCtx(ctx))
}

func (a *answers) say(ctx context.Context, mc discord.MessageCreate) error {
	if _, err := a.follow(mc, rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("answer /update: %w", err)
	}
	return nil
}

// shownMsg is msg, which is made for the dashboard, in a message: a name in it shows as it is.
func shownMsg(p *i18n.Printer, msg core.Msg) string { return discordfmt.Inline(p.Text(msg)) }

// refusals is what err refuses, a line each; false for a failure.
func refusals(p *i18n.Printer, err error) (string, bool) {
	if bad, ok := errors.AsType[webapi.Refusals](err); ok {
		lines := make([]string, len(bad))
		for i, r := range bad {
			lines[i] = shownMsg(p, r.Msg)
		}
		return strings.Join(lines, "\n"), true
	}
	if _, ok := errors.AsType[*writtenError](err); ok {
		return p.Text(msgAlreadyWritten()), true
	}
	for _, r := range []struct {
		err error
		msg core.Msg
	}{
		{errGone, msgGone()},
		{errStale, msgEditStale()},
		{errRemoving, msgRemoving()},
		{errOff, msgOff()},
		{errNotCached, webapi.MsgDiscordUnavailable()},
	} {
		if errors.Is(err, r.err) {
			return p.Text(r.msg), true
		}
	}
	return "", false
}

// logDone logs a change made with /update: no row has who posted or discarded an update.
func (m *Module) logDone(ctx context.Context, what string, id uuid.UUID, title string, by snowflake.ID) {
	m.log.InfoContext(ctx, "status update changed with /update", slog.String("did", what), slog.String("update", id.String()),
		slog.String("title", title), slog.Uint64("by", uint64(by)))
}

// plain is a message of lines alone.
func plain(lines ...string) discord.MessageUpdate {
	mu := answer.Edited(strings.Join(lines, "\n")).ClearComponents()
	mu.Embeds = &[]discord.Embed{}
	return mu
}

// preview is u, a draft, as its post would be now, with what the post doesn't show.
func (m *Module) preview(ctx context.Context, p *i18n.Printer, u *update) (discord.MessageUpdate, error) {
	exts, err := m.shownExtensions(ctx, u)
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	now := *u
	now.postedAt = m.now()
	mu := answer.Edited(now.body(m.updated()))
	var fs []discord.EmbedField
	field := func(name core.Msg, value string, esc func(string) string) {
		if value != "" {
			fs = append(fs, discord.EmbedField{Name: p.Text(name), Value: discordfmt.Cut(value, maxFieldValue, esc)})
		}
	}
	var names []string
	for _, a := range u.names {
		if a.pkg == "" {
			names = append(names, a.name)
		}
	}
	field(msgFieldShort(), u.short, asIs)
	field(msgFieldExtensions(), strings.Join(labels(exts), ", "), discordfmt.Inline)
	field(msgFieldNames(), strings.Join(names, ", "), discordfmt.Inline)
	mu.Embeds = &[]discord.Embed{}
	if len(fs) > 0 {
		notes := discord.Embed{Fields: fs}
		if len(u.names) == 0 { // it has a short answer alone
			notes.Description = p.Text(msgNobodyTold())
		}
		mu.Embeds = &[]discord.Embed{notes}
	}
	return mu.AddActionRow(
		discord.NewSuccessButton(p.Text(msgButtonPost()), buttonID(doPost, u)),
		discord.NewSecondaryButton(p.Text(msgButtonEdit()), buttonID(doChange, u)),
		discord.NewDangerButton(p.Text(msgButtonDiscard()), buttonID(doDiscard, u)),
	), nil
}

// shows is u after a change: a draft's preview, or what became of the post; up says the first line of one that is
// up, given its link.
func (m *Module) shows(ctx context.Context, p *i18n.Printer, u *update, up func(url string) core.Msg) (discord.MessageUpdate, error) {
	var lines []string
	add := func(msg core.Msg) { lines = append(lines, p.Text(msg)) }
	switch u.status() {
	case StatusDraft:
		return m.preview(ctx, p, u)
	case StatusUp:
		add(up(discord.MessageURL(m.guild, u.post.channel, u.post.message)))
		if u.outdated(m.updated()) {
			add(msgNotUpdated())
		}
		if u.unpublished() {
			add(msgNotPublished())
		}
	case StatusNotConfirmed:
		add(msgNotConfirmed())
	case StatusGone:
		add(msgPostGone())
	case StatusRemoving:
		add(msgEndedRemoving())
	case StatusEnded:
		add(msgEnded())
	}
	if why := m.problem(u).why; why.ID != "" {
		lines = append(lines, shownMsg(p, why))
	}
	return plain(lines...), nil
}

// state is u as it is.
func (m *Module) state(ctx context.Context, p *i18n.Printer, u *update) (discord.MessageUpdate, error) {
	return m.shows(ctx, p, u, msgPosted)
}

// saved is u after its form was saved.
func (m *Module) saved(ctx context.Context, p *i18n.Printer, u *update) (discord.MessageUpdate, error) {
	mu, err := m.shows(ctx, p, u, msgSavedAt)
	if s := u.status(); err == nil && s != StatusDraft && s != StatusUp {
		return plain(p.Text(msgSaved()), *mu.Content), nil
	}
	return mu, err
}

// question asks whether to end u, which is up. It names the updates whose links to the post are dead then.
func (m *Module) question(ctx context.Context, p *i18n.Printer, u *update) (discord.MessageUpdate, error) {
	linked, err := links(ctx, m.pool, m.guild, u)
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	lines := []string{p.Text(msgEndConfirm(discordfmt.Inline(u.title)))}
	if u.post.message != 0 {
		lines = append(lines, discord.MessageURL(m.guild, u.post.channel, u.post.message))
	}
	var names []string
	for i, room := 0, linkedRoom; i < len(linked); i++ {
		name := discordfmt.Inline(linked[i].Title)
		if room -= discordfmt.Units(name) + 2; room < 0 {
			names = append(names, p.Text(core.MsgHealthMore(len(linked)-i)))
			break
		}
		names = append(names, name)
	}
	if len(names) > 0 {
		lines = append(lines, p.Text(msgEndLinked(strings.Join(names, ", "))))
	}
	return plain(lines...).AddActionRow(discord.NewDangerButton(p.Text(msgButtonEnd()), buttonID(doEnd, u))), nil
}

// view is an update as a message has it.
type view func(ctx context.Context, p *i18n.Printer, u *update) (discord.MessageUpdate, error)

// renew shows the update id with v where err says that it isn't what the message shows.
func (m *Module) renew(ctx context.Context, a *answers, id uuid.UUID, err error, v view) error {
	if !errors.Is(err, errGone) && !errors.Is(err, errStale) {
		return nil
	}
	u, err := load(ctx, m.pool, m.guild, id)
	if errors.Is(err, errGone) {
		return a.show(ctx, plain(a.p.Text(msgGone())))
	}
	if err != nil {
		return err
	}
	mu, err := v(ctx, a.p, &u)
	if err != nil {
		return err
	}
	return a.show(ctx, mu)
}

// pressed does what a button says to the update as it was shown, and shows the result in its message. A refusal
// comes on its own: the message stays, brought up to date with v when it wasn't. title is of the update act changed, ""
// for none.
func (m *Module) pressed(e *handler.ComponentEvent, what string, v view,
	act func(ctx context.Context, p *i18n.Printer, id uuid.UUID, base time.Time) (mu discord.MessageUpdate, title string, err error),
) error {
	if err := e.DeferUpdateMessage(); err != nil {
		return fmt.Errorf("defer a button of /update: %w", err)
	}
	a := answers{p: m.locales.ForInteraction(e.ComponentInteraction), edit: e.UpdateInteractionResponse, follow: e.CreateFollowupMessage}
	id, base, ok := versionOf(e.Vars)
	mu, title, err := discord.MessageUpdate{}, "", errGone
	if ok {
		mu, title, err = act(e.Ctx, a.p, id, base)
	}
	ctx, cancel := answerContext(e.Ctx)
	defer cancel()
	if err == nil {
		if title != "" {
			m.logDone(ctx, what, id, title, e.User().ID)
		}
		return a.show(ctx, mu)
	}
	why, known := refusals(a.p, err)
	if !known {
		return err
	}
	if !errors.Is(err, errGone) { // the message says it then
		if serr := a.say(ctx, answer.Private(why)); serr != nil {
			return serr
		}
	}
	return m.renew(ctx, &a, id, err, v)
}

// changedTo is what a button gives for u, which it changed if did.
func (m *Module) changedTo(ctx context.Context, p *i18n.Printer, u *update, did bool) (mu discord.MessageUpdate, title string, err error) {
	if did {
		title = u.title
	}
	mu, err = m.state(ctx, p, u)
	return mu, title, err
}

// buttonPost posts a draft as it was shown.
func (m *Module) buttonPost(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return m.pressed(e, "posted", m.state, func(ctx context.Context, p *i18n.Printer, id uuid.UUID, base time.Time) (discord.MessageUpdate, string, error) {
		u, posted, err := m.put(ctx, id, base)
		if err != nil {
			return discord.MessageUpdate{}, "", err
		}
		return m.changedTo(ctx, p, &u, posted)
	})
}

// buttonDiscard deletes a draft as it was shown.
func (m *Module) buttonDiscard(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return m.pressed(e, "discarded", m.state, func(ctx context.Context, p *i18n.Printer, id uuid.UUID, base time.Time) (discord.MessageUpdate, string, error) {
		title, err := m.drop(ctx, id, base)
		if err != nil && !errors.Is(err, errGone) { // pressed twice
			return discord.MessageUpdate{}, "", err
		}
		return plain(p.Text(msgDiscarded())), title, nil
	})
}

// buttonEnd ends an update as it was asked about.
func (m *Module) buttonEnd(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	again := func(ctx context.Context, p *i18n.Printer, u *update) (discord.MessageUpdate, error) {
		if u.state != StateUp {
			return m.state(ctx, p, u)
		}
		return m.question(ctx, p, u)
	}
	return m.pressed(e, "ended", again, func(ctx context.Context, p *i18n.Printer, id uuid.UUID, base time.Time) (discord.MessageUpdate, string, error) {
		u, ended, err := m.finish(ctx, id, e.User().ID, base)
		if err != nil {
			return discord.MessageUpdate{}, "", err
		}
		return m.changedTo(ctx, p, &u, ended)
	})
}

// buttonChange opens a draft's form with what it says now. A form can't follow a deferred answer.
func (m *Module) buttonChange(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	p := m.locales.ForInteraction(e.ComponentInteraction)
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	id, _, ok := versionOf(e.Vars)
	u, err := update{}, errGone
	if ok {
		u, err = load(ctx, m.pool, m.guild, id)
	}
	switch {
	case errors.Is(err, errGone):
		return updated(e, plain(p.Text(msgGone())))
	case err != nil:
		return err
	case u.state != StateDraft:
		mu, err := m.state(ctx, p, &u)
		if err != nil {
			return err
		}
		return updated(e, mu)
	}
	return m.openEdit(ctx, p, &u, nil, e.Modal)
}

func updated(e *handler.ComponentEvent, mu discord.MessageUpdate) error {
	if err := e.UpdateMessage(mu); err != nil {
		return fmt.Errorf("answer /update: %w", err)
	}
	return nil
}
