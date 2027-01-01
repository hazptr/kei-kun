package filing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// What a member does in Discord (ADR 0026 §5): the form's window, or several, then one message with all there is to
// look at, and Send. Every step reads the draft again under the presser's own ID, so a custom ID opens nobody
// else's.

const (
	// maxWaiting bounds what is submitted and not sent yet.
	maxWaiting = 200
	// repeatFor is how long the same text isn't filed again, sameTitleFor how long another member's
	// issue of the same title counts as a likely duplicate.
	repeatFor    = 7 * duration.Day
	sameTitleFor = duration.Day
	maxDuplicate = 5
	// maxLook is how many the index is asked for: some may be closed or removed since it saw them.
	maxLook = 2 * maxDuplicate
	// mineShown is how many filings /issue mine lists.
	mineShown = 10
)

const (
	subNew  = "new"
	subMine = "mine"
	optForm = "form"
	optExt  = "extension"
)

// Subcommands are filing's subcommands of /issue.
func (s *Service) Subcommands() []discord.ApplicationCommandOption {
	sub := func(name string, desc core.Msg, opts ...discord.ApplicationCommandOption) discord.ApplicationCommandOption {
		return discord.ApplicationCommandOptionSubCommand{
			Name: name, Description: desc.English(), DescriptionLocalizations: s.Locales.Descriptions(desc), Options: opts,
		}
	}
	return []discord.ApplicationCommandOption{
		sub(subNew, msgCmdNew(), discord.ApplicationCommandOptionString{
			Name: optForm, Description: msgOptForm().English(), DescriptionLocalizations: s.Locales.Descriptions(msgOptForm()),
			Autocomplete: true,
		}, discord.ApplicationCommandOptionString{
			Name: optExt, Description: msgOptExtension().English(), DescriptionLocalizations: s.Locales.Descriptions(msgOptExtension()),
			Autocomplete: true, MaxLength: new(maxExtension),
		}),
		sub(subMine, msgCmdMine()),
	}
}

// CommandCaps are who may use them: everyone, the checks are the handlers' own.
func CommandCaps(command string) map[string]core.CapID {
	return map[string]core.CapID{"/" + command + "/" + subNew: core.Public, "/" + command + "/" + subMine: core.Public}
}

// Offered are when they can do anything: new while members may file and a form is on, mine whatever the
// mode, as it shows what was filed before, and while the settings are invalid. Without a form mine goes
// too, or it would be all there is of /issue on a server that never set up filing.
func (s *Service) Offered(command string) map[string]func() bool {
	forms := func() bool { return s.Settings == nil || len(s.Settings.Current().Forms) > 0 }
	return map[string]func() bool{
		"/" + command + "/" + subNew:  func() bool { return s.mode() != ModeOff && forms() },
		"/" + command + "/" + subMine: forms,
	}
}

// Mount registers the subcommands under command.
func (s *Service) Mount(r handler.Router, command string) {
	r.SlashCommand("/"+command+"/"+subNew, s.slashNew)
	r.Autocomplete("/"+command+"/"+subNew, s.autocompleteNew)
	r.SlashCommand("/"+command+"/"+subMine, s.slashMine)
}

// route is a component's path and its handler.
type route struct {
	path   string
	button handler.ButtonComponentHandler
}

func (s *Service) buttons() []route {
	return []route{
		{pathStart, s.buttonStart},
		{pathOpen + "{" + varDraft + "}/{" + varPage + "}", s.buttonOpen},
		{pathCard + "{" + varDraft + "}", s.buttonChange},
		{pathThis + "{" + varDraft + "}/{" + varNumber + "}", s.buttonThis},
		{pathNext + "{" + varDraft + "}", s.buttonNext},
		{pathPass + "{" + varDraft + "}", s.buttonNext},
		{pathDrop + "{" + varDraft + "}", s.buttonDrop},
		{pathSend + "{" + varDraft + "}/{" + varHash + "}", s.buttonSend},
		{routeAnew + "/{" + varExtension + "}", s.buttonAnew}, // first: the router takes a pattern for its longer paths too
		{routeAnew, s.buttonAnew},
	}
}

const (
	routePick    = pathPick + "/{n}"
	routePickFor = routePick + "/{" + varExtension + "}"
	routePicked  = pathPicked + "{" + varDraft + "}"
	routeAnew    = pathAnew + "{" + varDraft + "}/{" + varRef + "}"
	routePage    = pathPage + "{" + varDraft + "}/{" + varRef + "}/{" + varPage + "}"
)

// Components registers the buttons, the pickers and the modal on the github module's router.
func (s *Service) Components(r handler.Router) {
	for _, b := range s.buttons() {
		r.ButtonComponent(b.path, b.button)
	}
	r.SelectMenuComponent(routePickFor, s.selectForm) // first: the router takes a pattern for its longer paths too
	r.SelectMenuComponent(routePick, s.selectForm)
	r.SelectMenuComponent(routePicked, s.selectExtension)
	r.Modal(routePage, s.modalPage)
}

// ComponentCaps are who may use them: everyone, each only for their own draft.
func (s *Service) ComponentCaps() map[string]core.CapID {
	out := map[string]core.CapID{}
	for _, path := range []string{routePick, routePickFor, routePicked, routePage} {
		out[path] = core.Public
	}
	for _, b := range s.buttons() {
		out[b.path] = core.Public
	}
	return out
}

// person is who uses an interaction.
type person struct {
	id     snowflake.ID
	shown  issueform.Reporter // as an issue may name them
	joined time.Time
	member core.Member
}

// personOf is the member of an interaction; one the caches can't resolve is in no scope.
func (s *Service) personOf(ctx context.Context, u discord.User, rm *discord.ResolvedMember) person {
	p := person{
		id: u.ID, shown: issueform.Reporter{Name: u.EffectiveName(), Username: u.Username, ID: uint64(u.ID)}, member: core.Member{UserID: u.ID},
	}
	if rm == nil {
		return p
	}
	if rm.Nick != nil && *rm.Nick != "" {
		p.shown.Name = *rm.Nick
	}
	if rm.JoinedAt != nil {
		p.joined = *rm.JoinedAt
	}
	m, err := core.MemberFromCache(s.Caches, s.GuildID, u.ID, &rm.Member)
	if err != nil {
		s.Log.WarnContext(ctx, "member's roles not cached", slog.Any("err", err))
		return p
	}
	p.member = m
	return p
}

// mode is the mode in force: off while the settings are invalid.
func (s *Service) mode() Mode {
	if s.Settings == nil {
		return ModeOff
	}
	return s.Settings.Current().Mode
}

// allowed refuses who may not file at all; the zero Msg: p may.
func (s *Service) allowed(ctx context.Context, q db.DBTX, p *person) (core.Msg, error) {
	if s.mode() == ModeOff {
		return msgOff(), nil
	}
	if s.outside(&p.member) {
		return msgNotAllowed(), nil
	}
	blocked, err := isBlocked(ctx, q, s.GuildID, p.id, s.stamp())
	if err != nil || !blocked {
		return core.Msg{}, err
	}
	return msgNotAllowed(), nil
}

// outside reports whether only selected members may file and m is none.
func (s *Service) outside(m *core.Member) bool {
	return s.mode() == ModeTrusted && !s.Access.In(*m, ScopeOnly)
}

// within refuses who is past a limit now (ADR 0026 §8), naming it and when it ends; the zero Msg: p
// isn't. full is the answer while too much waits.
func (s *Service) within(ctx context.Context, q db.DBTX, p *person, full core.Msg) (core.Msg, error) {
	if !s.Access.In(p.member, ScopeTrusted) {
		if m, err := s.memberLimits(ctx, q, p); err != nil || m.ID != "" {
			return m, err
		}
	}
	waits, err := countOpen(ctx, q, s.GuildID)
	if err != nil {
		return core.Msg{}, err
	}
	if waits.count >= maxWaiting {
		return full, nil
	}
	return core.Msg{}, nil
}

// memberLimits refuses a p who is too new or has submitted as many as a member may.
func (s *Service) memberLimits(ctx context.Context, q db.DBTX, p *person) (core.Msg, error) {
	set, now := s.Settings.Current(), s.stamp()
	if ok := p.id.Time().Add(set.AccountAge); now.Before(ok) {
		return msgAccountTooNew(when(ok)), nil
	}
	if ok := p.joined.Add(set.MemberAge); set.MemberAge > 0 && now.Before(ok) {
		return msgMemberTooNew(when(ok)), nil
	}
	times, err := submittedBy(ctx, q, s.GuildID, p.id, now.Add(-duration.Day), int32(set.MemberDaily)) //nolint:gosec // at most maxMemberDaily
	if err != nil {
		return core.Msg{}, err
	}
	if until, reached := limited(times, set.MemberDaily, duration.Day, now); reached {
		return msgMemberLimit(set.MemberDaily, when(until)), nil
	}
	return core.Msg{}, nil
}

// wish is what a member starts with.
type wish struct {
	ref   string // the form picked; "" none
	typed string // the form named with the command
	ext   string // the extension named with it: a choice's value, or a text
	drop  string // the draft to delete for it
}

// opening is what a start leads to: a modal, or else a message.
type opening struct {
	view  view
	modal *discord.ModalCreate
}

// slashNew answers /issue new.
func (s *Service) slashNew(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	o, err := s.begin(ctx, s.Locales.ForInteraction(e.ApplicationCommandInteraction), &p, wish{typed: data.String(optForm), ext: data.String(optExt)})
	switch {
	case err != nil:
		return fmt.Errorf("/issue new: %w", err)
	case o.modal != nil:
		return answered(e.Modal(*o.modal), "/issue new")
	}
	return answered(e.CreateMessage(o.view.create()), "/issue new")
}

// startFrom answers a component as /issue new.
func (s *Service) startFrom(e *handler.ComponentEvent, what string, w wish) error {
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	o, err := s.begin(ctx, s.Locales.ForInteraction(e.ComponentInteraction), &p, w)
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w", what, err)
	case o.modal != nil:
		return answered(e.Modal(*o.modal), what)
	}
	return respond(e, &e.Message, &o.view, what)
}

// buttonStart answers the button staff posted.
func (s *Service) buttonStart(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.startFrom(e, "issue button", wish{})
}

// selectForm starts an issue of the form picked.
func (s *Service) selectForm(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
	return s.startFrom(e, "form picker", wish{ref: picked(data), ext: carriedExtension(e)})
}

// buttonAnew deletes the draft there is and starts what the member wanted when it was shown.
func (s *Service) buttonAnew(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	w := wish{ref: e.Vars[varRef], ext: carriedExtension(e), drop: e.Vars[varDraft]}
	if w.ref == noForm {
		w.ref = ""
	}
	return s.startFrom(e, "start anew", w)
}

// carriedExtension is the command's extension as the custom ID has it (withExtension).
func carriedExtension(e *handler.ComponentEvent) string {
	ext, _ := url.PathUnescape(e.Vars[varExtension]) // one that isn't the bot's is none
	return ext
}

// picked is the value a select was answered with.
func picked(data discord.SelectMenuInteractionData) string {
	if menu, ok := data.(discord.StringSelectMenuInteractionData); ok && len(menu.Values) > 0 {
		return menu.Values[0]
	}
	return ""
}

// begin is the first page of the form p wants, or the forms to pick from; a refusal, or the draft there is, when
// it doesn't start. A draft is deleted only for a start that isn't refused.
func (s *Service) begin(ctx context.Context, pr *i18n.Printer, p *person, w wish) (opening, error) {
	say := func(m core.Msg) opening { return opening{view: text(pr, m)} }
	if m, err := s.allowed(ctx, s.Pool, p); err != nil || m.ID != "" {
		return say(m), err
	}
	all, err := s.offers(ctx, s.Pool)
	if err != nil {
		return opening{}, err
	}
	o := offered(all, w.ref)
	if w.ref == "" {
		o = chosenOffer(all, w.typed)
	}
	if v, left, lerr := s.left(ctx, pr, p, o, w); lerr != nil || left {
		return opening{view: v}, lerr
	}
	if len(all) == 0 || (o == nil && w.ref != "") {
		return say(msgFormGone()), nil
	}
	if m, werr := s.within(ctx, s.Pool, p, msgFull()); werr != nil || m.ID != "" {
		return say(m), werr
	}
	next, gone, err := s.window(ctx, pr, all, o, w.ext)
	if err != nil || gone {
		return next, err
	}
	if w.drop != "" {
		err = s.deleteDraft(ctx, s.Pool, p.id, w.drop)
	}
	return next, err
}

// window is the first page of o about the extension ext, the list of all to pick from without o, or that the form
// is gone.
func (s *Service) window(ctx context.Context, pr *i18n.Printer, all []offer, o *offer, ext string) (next opening, gone bool, err error) {
	if o == nil {
		return opening{view: pickView(pr, all, ext)}, false, nil
	}
	sh, err := s.sheet(ctx, s.Pool, o)
	if err != nil {
		return opening{}, false, err
	}
	if sh == nil {
		return opening{view: text(pr, msgFormGone())}, true, nil
	}
	m, err := s.first(ctx, pr, sh, ext)
	return opening{modal: &m}, false, err
}

// left shows the draft p still has, with a button to start with o, nil any form, instead; false when there is none
// whose form is offered but the one w deletes.
func (s *Service) left(ctx context.Context, pr *i18n.Printer, p *person, o *offer, w wish) (v view, left bool, err error) {
	ref := noForm
	if o != nil {
		ref = o.ref
	}
	err = s.inTx(ctx, func(q db.DBTX) error {
		d, derr := s.draftOf(ctx, q, p.id)
		if derr != nil || d == nil || d.id == w.drop {
			return derr
		}
		if d, derr = s.lockDraft(ctx, q, p.id, d.id); derr != nil || d == nil {
			return derr
		}
		sh, derr := s.sheetOf(ctx, q, d)
		if derr != nil || sh == nil {
			return derr
		}
		left = true
		v, derr = s.show(ctx, q, pr, p, sh, d, lead{line: msgReviewLeft(), unfinished: msgReviewLeft(), restart: withExtension(idPrefix+pathAnew+d.id+"/"+ref, w.ext)})
		return derr
	})
	return v, left, err
}

// sheetOf is d's form; nil while it isn't offered.
func (s *Service) sheetOf(ctx context.Context, q db.DBTX, d *draft) (*sheet, error) {
	all, err := s.offers(ctx, q)
	if err != nil {
		return nil, err
	}
	o := offered(all, refOf(d.repo, d.file))
	if o == nil {
		return nil, nil //nolint:nilnil // not offered is an answer
	}
	return s.sheet(ctx, q, o)
}

// chosenOffer is the only offer, or the one typed names: a choice's value, or a form's name.
func chosenOffer(all []offer, typed string) *offer {
	if len(all) == 1 {
		return &all[0]
	}
	if o := offered(all, typed); o != nil {
		return o
	}
	var found *offer
	for i := range all {
		if typed != "" && strings.EqualFold(all[i].name, strings.TrimSpace(typed)) {
			if found != nil {
				return nil // two repositories have it
			}
			found = &all[i]
		}
	}
	return found
}

// autocompleteNew offers what was typed of the option the member is in.
func (s *Service) autocompleteNew(e *handler.AutocompleteEvent) error {
	p := s.personOf(e.Ctx, e.User(), e.Member())
	choices := []discord.AutocompleteChoice{}
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	m, err := s.allowed(ctx, s.Pool, &p)
	if err != nil {
		return fmt.Errorf("/issue new autocomplete: %w", err)
	}
	if m.ID == "" {
		if e.Data.Focused().Name == optExt {
			choices, err = s.extensionChoices(ctx, s.Locales.ForInteraction(e.AutocompleteInteraction), e.Data.String(optExt))
		} else {
			choices, err = s.formChoices(ctx, e.Data.String(optForm))
		}
		if err != nil {
			return fmt.Errorf("/issue new autocomplete: %w", err)
		}
	}
	return answered(e.AutocompleteResult(choices), "/issue new autocomplete")
}

// formChoices are the forms whose name or repository holds typed.
func (s *Service) formChoices(ctx context.Context, typed string) ([]discord.AutocompleteChoice, error) {
	all, err := s.offers(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	typed = strings.ToLower(strings.TrimSpace(typed))
	choices := []discord.AutocompleteChoice{}
	for i := range all {
		name := discordfmt.Plain(all[i].name) + " · " + all[i].target.name
		if len(choices) < 25 && strings.Contains(strings.ToLower(name), typed) {
			choices = append(choices, discord.AutocompleteChoiceString{Name: discordfmt.Cut(name, maxHint, asIs), Value: all[i].ref})
		}
	}
	return choices, nil
}

// slashMine answers /issue mine, whatever the mode.
func (s *Service) slashMine(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	fs, err := memberFilings(ctx, s.Pool, s.GuildID, e.User().ID, mineShown)
	if err != nil {
		return fmt.Errorf("/issue mine: %w", err)
	}
	v := mineView(s.Locales.ForInteraction(e.ApplicationCommandInteraction), fs)
	return answered(e.CreateMessage(v.create()), "/issue mine")
}

func answered(err error, what string) error {
	if err != nil {
		return fmt.Errorf("answer %s: %w", what, err)
	}
	return nil
}

// onDraft runs fn in a transaction that holds p's draft id, with its form. A draft that is gone, a
// form that isn't offered now and a member who may not file get their answer instead.
func (s *Service) onDraft(ctx context.Context, pr *i18n.Printer, p *person, id string,
	fn func(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (view, error),
) (view, error) {
	var v view
	err := s.inTx(ctx, func(q db.DBTX) error {
		d, err := s.lockDraft(ctx, q, p.id, id)
		if err != nil {
			return err
		}
		if d == nil {
			var sub submission
			sub, err = s.ended(ctx, q, pr, p.id, id, msgDraftGone())
			v = sub.view
			return err
		}
		if m, aerr := s.allowed(ctx, q, p); aerr != nil || m.ID != "" {
			v = text(pr, m)
			return aerr
		}
		sh, err := s.sheetOf(ctx, q, d)
		if err != nil {
			return err
		}
		if sh == nil {
			v = text(pr, msgFormGone())
			return nil
		}
		v, err = fn(ctx, q, sh, d)
		return err
	})
	return v, err
}

// modalPage stores a page's answers and shows what comes next.
func (s *Service) modalPage(e *handler.ModalEvent) error {
	pr := s.Locales.ForInteraction(e.ModalSubmitInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	v, err := s.submitPage(ctx, pr, &p, e.Vars[varDraft], e.Vars[varRef], e.Data)
	if err != nil {
		return fmt.Errorf("store page: %w", err)
	}
	return respond(e, e.Message, &v, "page")
}

// responder is an interaction on a message, or of a modal.
type responder interface {
	CreateMessage(mc discord.MessageCreate, opts ...rest.RequestOpt) error
	UpdateMessage(mu discord.MessageUpdate, opts ...rest.RequestOpt) error
}

// respond answers e with v: one from the member's own message on changes that, and one from the button staff
// posted leaves it.
func respond(e responder, on *discord.Message, v *view, what string) error {
	if on != nil && on.Flags.Has(discord.MessageFlagEphemeral) {
		return answered(e.UpdateMessage(v.update()), what)
	}
	return answered(e.CreateMessage(v.create()), what)
}

func (s *Service) submitPage(ctx context.Context, pr *i18n.Printer, p *person, id, ref string, data discord.ModalSubmitInteractionData) (view, error) {
	store := func(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (view, error) {
		sh.take(d, data)
		return s.keep(ctx, q, pr, p, sh, d, lead{})
	}
	if id != noDraft {
		return s.onDraft(ctx, pr, p, id, store)
	}
	if m, err := s.allowed(ctx, s.Pool, p); err != nil || m.ID != "" {
		return text(pr, m), err
	}
	var v view
	err := s.inTx(ctx, func(q db.DBTX) error {
		all, err := s.offers(ctx, q)
		if err != nil {
			return err
		}
		v = text(pr, msgFormGone())
		o := offered(all, ref)
		if o == nil {
			return nil
		}
		sh, err := s.sheet(ctx, q, o)
		if err != nil || sh == nil {
			return err
		}
		v, err = store(ctx, q, sh, newDraft(o))
		return err
	})
	return v, err
}

// lead is what a draft's message begins with.
type lead struct {
	line core.Msg // in place of the line that it isn't sent yet; the zero Msg: that one
	// unfinished stands above what is missing or too long, where it can't be sent as it is; the zero Msg: nothing.
	unfinished core.Msg
	restart    string // the custom ID that deletes the draft and starts anew; "" none
}

// keep stores d as changed and shows it.
func (s *Service) keep(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft, l lead) (view, error) {
	if d.size() > maxAnswers {
		return longView(pr, d, msgTooLong(), lead{}), nil
	}
	ok, err := s.putDraft(ctx, q, p.id, d)
	if err != nil {
		return view{}, err
	}
	if !ok {
		return text(pr, msgFull()), nil
	}
	return s.show(ctx, q, pr, p, sh, d, l)
}

// show is d as it is: the pages still to fill in, or else the one message before sending.
func (s *Service) show(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft, l lead) (view, error) {
	if steps := sh.steps(d); unfinished(steps) {
		return pagesView(pr, sh, d, steps, l), nil
	}
	en, err := s.entry(ctx, q, sh, d)
	if err != nil {
		return view{}, err
	}
	a, ok, err := readAccount(ctx, q, s.GuildID)
	if err != nil {
		return view{}, err
	}
	if !ok { // its targets went with it
		return text(pr, msgFormGone()), nil
	}
	if merr := s.markDraft(ctx, q, p.id, d); merr != nil {
		return view{}, merr
	}
	r, err := s.render(sh, d, en.title, &a, p.shown)
	if err != nil {
		return longView(pr, d, renderMsg(err), l), nil
	}
	found, err := s.duplicates(ctx, q, p.id, sh, d, &en)
	if err != nil {
		return view{}, err
	}
	ask, err := s.question(ctx, q, sh, d)
	if err != nil {
		return view{}, err
	}
	return reviewView(pr, &review{rendered: r, draft: d, title: en.title, confirms: sh.form.Confirms(), found: found, ask: ask}, l), nil
}

// renderMsg is why an issue can't be written.
func renderMsg(err error) core.Msg {
	if errors.Is(err, issueform.ErrTitleTooLong) {
		return msgTitleTooLong()
	}
	return msgTooLong()
}

// duplicates are issues that may be about d's, filed as en: other members' of the same title, then the index's
// for the typed title, as an added name's words would count among those an issue has to share;
// closed ones last, and only as far back as the form shows them.
func (s *Service) duplicates(ctx context.Context, q db.DBTX, user snowflake.ID, sh *sheet, d *draft, en *entry) ([]Duplicate, error) {
	look := Look{
		Repo: sh.target.id, Title: strings.TrimSpace(strings.TrimPrefix(d.title, strings.TrimSpace(sh.form.Title))),
		Body: en.written.Body, Limit: maxLook,
	}
	if sh.closedWithin > 0 {
		after := s.stamp().Add(-sh.closedWithin)
		look.ClosedAfter = &after
	}
	similar, err := s.Index.Similar(ctx, q, &look)
	if err != nil {
		return nil, err //nolint:wrapcheck // named by the index
	}
	found, err := s.asKnown(ctx, q, user, sh.target.id, storable(en.written.Title), similar)
	if err != nil {
		return nil, err
	}
	open, closed := make([]Duplicate, 0, len(found)), []Duplicate(nil)
	for _, f := range found {
		switch {
		case !f.Closed:
			open = append(open, f)
		case sh.closedWithin > 0:
			closed = append(closed, f)
		}
	}
	found = slices.Concat(open, closed)
	return found[:min(len(found), maxDuplicate)], nil
}

// asKnown are the issues indexed of repository repo as the bot knows them, after those that others than user
// filed under title lately: what it closed or removed since the index saw it counts as that.
func (s *Service) asKnown(ctx context.Context, q db.DBTX, user snowflake.ID, repo int64, title string, indexed []Duplicate) ([]Duplicate, error) {
	numbers := make([]int32, len(indexed))
	for i, f := range indexed {
		numbers[i] = int32(f.Number) //nolint:gosec // the index stores them as INT
	}
	filed, err := knownIssues(ctx, q, s.GuildID, user, repo, title, s.stamp().Add(-sameTitleFor), numbers)
	if err != nil {
		return nil, err
	}
	var found []Duplicate
	of := map[int]known{}
	for _, k := range filed {
		of[k.Number] = k
		if k.sameTitle {
			found = append(found, k.Duplicate)
		}
	}
	for _, f := range indexed {
		k, ok := of[f.Number]
		if k.sameTitle || k.removed {
			continue
		}
		if ok {
			f.Closed = k.Closed
		}
		found = append(found, f)
	}
	return found, nil
}

// buttonOpen opens a page of the draft.
func (s *Service) buttonOpen(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	n, ok := numberVar(e, varPage)
	return s.openPage(e, "page button", func(sh *sheet) int {
		if !ok || n >= len(sh.pages) { // the form got shorter
			return -1
		}
		return n
	})
}

// buttonChange opens the draft to change it: its page, or the list of its pages.
func (s *Service) buttonChange(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.openPage(e, "change draft", func(sh *sheet) int {
		if len(sh.pages) > 1 {
			return -1
		}
		return 0
	})
}

// openPage opens the page of the draft that which names, filled in; -1 the list of them.
func (s *Service) openPage(e *handler.ComponentEvent, what string, which func(sh *sheet) int) error {
	pr := s.Locales.ForInteraction(e.ComponentInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	var modal *discord.ModalCreate
	v, err := s.onDraft(ctx, pr, &p, e.Vars[varDraft], func(_ context.Context, _ db.DBTX, sh *sheet, d *draft) (view, error) {
		if n := which(sh); n >= 0 {
			m := s.modal(pr, sh, d, n, d.id)
			modal = &m
			return view{}, nil
		}
		if steps := sh.steps(d); unfinished(steps) {
			return pagesView(pr, sh, d, steps, lead{}), nil
		}
		return partsView(pr, sh, d), nil
	})
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if modal != nil {
		return answered(e.Modal(*modal), what)
	}
	return answered(e.UpdateMessage(v.update()), what)
}

// numberVar is a number in the custom ID; false when it isn't one.
func numberVar(e *handler.ComponentEvent, name string) (int, bool) {
	n, err := strconv.Atoi(e.Vars[name])
	return n, err == nil && n >= 0
}

// change answers a button with the view fn makes of the draft.
func (s *Service) change(e *handler.ComponentEvent, what string,
	fn func(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft) (view, error),
) error {
	pr := s.Locales.ForInteraction(e.ComponentInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	v, err := s.onDraft(ctx, pr, &p, e.Vars[varDraft], func(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (view, error) {
		return fn(ctx, q, pr, &p, sh, d)
	})
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return answered(e.UpdateMessage(v.update()), what)
}

// buttonNext shows the draft as it is: back from its pages, or from an issue that isn't the same.
func (s *Service) buttonNext(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.change(e, "show draft", s.showPlain)
}

func (s *Service) showPlain(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft) (view, error) {
	return s.show(ctx, q, pr, p, sh, d, lead{})
}

// buttonThis tells the member that theirs is there already. The draft stays, as they may have pressed it by mistake.
func (s *Service) buttonThis(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.change(e, "take duplicate", func(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft) (view, error) {
		n, ok := numberVar(e, varNumber)
		if !ok || n == 0 {
			return s.showPlain(ctx, q, pr, p, sh, d)
		}
		return sameView(pr, sh, d, n), nil
	})
}

// buttonDrop deletes the draft, whatever became of its form: a button of messages from before.
func (s *Service) buttonDrop(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	var sub submission
	err := s.inTx(ctx, func(q db.DBTX) error {
		user, id := e.User().ID, e.Vars[varDraft]
		err := s.deleteDraft(ctx, q, user, id) // first: it waits for a Send that runs
		if err == nil {
			sub, err = s.ended(ctx, q, s.Locales.ForInteraction(e.ComponentInteraction), user, id, msgDiscarded())
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("discard: %w", err)
	}
	return answered(e.UpdateMessage(sub.view.update()), "discard")
}

// submission is what a press of Send came to.
type submission struct {
	number   int64  // queued now, by this press
	why      reason // it has to wait
	replaces bool   // view takes the place of the message; else it is a message of its own
	view     view
}

// buttonSend submits the draft (ADR 0026 §9).
func (s *Service) buttonSend(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	pr := s.Locales.ForInteraction(e.ComponentInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	var sub submission
	err := s.inTx(ctx, func(q db.DBTX) error {
		var err error
		sub, err = s.submit(ctx, q, pr, &p, e.Vars[varDraft], e.Vars[varHash])
		if sub.number != 0 && err == nil {
			s.addCard(sub.number, e.ComponentInteraction, pr, sub.why != "") // before the job can see the filing
		}
		return err
	})
	if err != nil {
		s.dropCard(sub.number)
		return fmt.Errorf("submit issue: %w", err)
	}
	if sub.number == 0 {
		if sub.replaces {
			return answered(e.UpdateMessage(sub.view.update()), "submit")
		}
		return answered(e.CreateMessage(sub.view.create()), "submit")
	}
	s.kickSend()
	if err := e.UpdateMessage(sub.view.update()); err != nil {
		s.dropCard(sub.number) // the issue is queued all the same: the member gets a DM
		return answered(err, "submit")
	}
	s.readyCard(sub.number)
	return nil
}

// submit queues p's draft id if it still reads as hash says: what the member saw is what is filed.
func (s *Service) submit(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, id, hash string) (submission, error) {
	refuse := func(m core.Msg) submission { return submission{view: text(pr, m)} }
	if err := lockFilings(ctx, q, s.GuildID); err != nil {
		return submission{}, err
	}
	d, err := s.lockDraft(ctx, q, p.id, id)
	if err != nil {
		return submission{}, err
	}
	if d == nil {
		return s.ended(ctx, q, pr, p.id, id, msgDraftGone())
	}
	if m, aerr := s.allowed(ctx, q, p); aerr != nil || m.ID != "" {
		return refuse(m), aerr
	}
	sh, err := s.sheetOf(ctx, q, d)
	if err != nil {
		return submission{}, err
	}
	if sh == nil {
		return refuse(msgFormGone()), nil
	}
	r, same, err := s.agreed(ctx, q, p, sh, d, hash)
	if err != nil {
		return submission{}, err
	}
	if !same {
		v, err := s.show(ctx, q, pr, p, sh, d, lead{line: msgReviewChanged(), unfinished: msgReviewFormChanged()})
		return submission{view: v, replaces: true}, err
	}
	if m, err := s.within(ctx, q, p, msgFullKept()); err != nil || m.ID != "" {
		return refuse(m), err
	}
	if m, rerr := s.repeated(ctx, q, r); rerr != nil || m.ID != "" {
		if rerr == nil { // it would be in the way of the next one, and be refused again
			rerr = s.deleteDraft(ctx, q, p.id, d.id)
		}
		return submission{view: text(pr, m), replaces: true}, rerr
	}
	return s.queue(ctx, q, pr, p, d, r)
}

// queue stores r, p's draft d as agreed to, to be sent, and says so, or why it has to wait.
func (s *Service) queue(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, d *draft, r *rendered) (submission, error) {
	why, err := s.waits(ctx, q, d.repo)
	if err != nil {
		return submission{}, err
	}
	if err := insertFiling(ctx, q, s.GuildID, p.id, d, r, why, s.stamp()); err != nil {
		return submission{}, err
	}
	if err := s.deleteDraft(ctx, q, p.id, d.id); err != nil {
		return submission{}, err
	}
	return submission{number: d.number, why: why, replaces: true, view: text(pr, outcomeFor(&filing{status: statusQueued, reason: why}))}, nil
}

// repeated refuses an issue whose text was submitted before, whoever did.
func (s *Service) repeated(ctx context.Context, q db.DBTX, r *rendered) (core.Msg, error) {
	f, repeats, err := repeatOf(ctx, q, s.GuildID, r.repeat, s.stamp().Add(-repeatFor))
	switch {
	case err != nil || !repeats:
		return core.Msg{}, err
	case f.status == statusFiled:
		return msgAlready(issueLink(f.repo, f.issue)), nil
	}
	return msgAlreadyWaiting(), nil
}

// ended answers a press on user's draft id, which is gone: what became of it once it was sent, as from another message
// about it, or else gone. While it waits Send answers with a message of its own, as the press that sent it may have
// been on the same one, and would be covered up.
func (s *Service) ended(ctx context.Context, q db.DBTX, pr *i18n.Printer, user snowflake.ID, id string, gone core.Msg) (submission, error) {
	f, ok, err := filingOfDraft(ctx, q, s.GuildID, user, id)
	switch {
	case err != nil:
		return submission{}, err
	case !ok:
		return submission{view: text(pr, gone), replaces: true}, nil
	case f.status.ended():
		return submission{view: resultView(pr, &f), replaces: true}, nil
	}
	return submission{view: text(pr, msgAlreadyWaiting())}, nil
}

// agreed is d written again; false when it isn't what hash stands for any more.
func (s *Service) agreed(ctx context.Context, q db.DBTX, p *person, sh *sheet, d *draft, hash string) (*rendered, bool, error) {
	if d.number == 0 || unfinished(sh.steps(d)) {
		return nil, false, nil
	}
	en, err := s.entry(ctx, q, sh, d)
	if err != nil {
		return nil, false, err
	}
	a, ok, err := readAccount(ctx, q, s.GuildID)
	if err != nil || !ok {
		return nil, false, err
	}
	r, err := s.render(sh, d, en.title, &a, p.shown)
	if err != nil {
		return nil, false, nil //nolint:nilerr // too long now: show says so
	}
	return r, r.hash == hash, nil
}
