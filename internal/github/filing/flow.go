package filing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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

// What a member does in Discord (ADR 0026 §5): the form's pages, likely duplicates, the preview,
// submit. Every step reads the draft again under the presser's own ID, so a custom ID opens nobody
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
		{pathEdit + "{" + varDraft + "}", s.buttonTitle},
		{pathCard + "{" + varDraft + "}", s.buttonCard},
		{pathThis + "{" + varDraft + "}/{" + varNumber + "}", s.buttonThis},
		{pathNext + "{" + varDraft + "}", s.buttonNext},
		{pathPass + "{" + varDraft + "}", s.buttonPass},
		{pathDrop + "{" + varDraft + "}", s.buttonDrop},
		{pathSend + "{" + varDraft + "}/{" + varHash + "}", s.buttonSend},
		{pathSearch + "{" + varRef + "}", s.buttonSearch},
		{pathUnlisted + "{" + varRef + "}", s.buttonUnlisted},
		{pathKnown + "{" + varRef + "}/{" + varExtension + "}", s.buttonKnown},
	}
}

const (
	routePick    = pathPick + "/{n}"
	routePickFor = routePick + "/{" + varExtension + "}"
	routePicked  = pathPicked + "{" + varRef + "}"
	routeFind    = pathFind + "{" + varRef + "}"
	routeTitle   = pathTitle + "{" + varDraft + "}"
	routePage    = pathPage + "{" + varDraft + "}/{" + varRef + "}/{" + varPage + "}"
)

// Components registers the buttons, the pickers and the modals on the github module's router.
func (s *Service) Components(r handler.Router) {
	for _, b := range s.buttons() {
		r.ButtonComponent(b.path, b.button)
	}
	r.SelectMenuComponent(routePickFor, s.selectForm) // first: the router takes a pattern for its longer paths too
	r.SelectMenuComponent(routePick, s.selectForm)
	r.SelectMenuComponent(routePicked, s.selectExtension)
	r.Modal(routeFind, s.modalSearch)
	r.Modal(routePage, s.modalPage)
	r.Modal(routeTitle, s.modalTitle)
}

// ComponentCaps are who may use them: everyone, each only for their own draft.
func (s *Service) ComponentCaps() map[string]core.CapID {
	out := map[string]core.CapID{}
	for _, path := range []string{routePick, routePickFor, routePicked, routeFind, routePage, routeTitle} {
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
// isn't.
func (s *Service) within(ctx context.Context, q db.DBTX, p *person) (core.Msg, error) {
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
		return msgFull(), nil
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

// starter is an interaction that starts an issue: /issue new, or the button staff posted.
type starter interface {
	CreateMessage(mc discord.MessageCreate, opts ...rest.RequestOpt) error
	Modal(mc discord.ModalCreate, opts ...rest.RequestOpt) error
}

// slashNew answers /issue new.
func (s *Service) slashNew(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := s.personOf(e.Ctx, e.User(), e.Member())
	return s.startIssue(e.Ctx, e, s.Locales.ForInteraction(e.ApplicationCommandInteraction), &p, data.String(optForm), data.String(optExt), "/issue new")
}

// buttonStart answers the button staff posted as /issue new, in a message of the member's own.
func (s *Service) buttonStart(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	p := s.personOf(e.Ctx, e.User(), e.Member())
	return s.startIssue(e.Ctx, e, s.Locales.ForInteraction(e.ComponentInteraction), &p, "", "", "issue button")
}

// startIssue answers e with p's draft when there is one, else with what an issue of the form named and about
// the extension ext starts with, or the forms to pick from.
func (s *Service) startIssue(ctx context.Context, e starter, pr *i18n.Printer, p *person, form, ext, what string) error {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	all, v, err := s.begin(ctx, p, pr)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if v != nil {
		return answered(e.CreateMessage(v.create()), what)
	}
	o := chosenOffer(all, form)
	if o == nil {
		if ext, err = s.choiceOf(ctx, ext); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		pick := pickView(pr, all, ext)
		return answered(e.CreateMessage(pick.create()), what)
	}
	sh, err := s.sheet(ctx, s.Pool, o)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if sh == nil {
		none := text(pr, msgFormGone())
		return answered(e.CreateMessage(none.create()), what)
	}
	first, err := s.open(ctx, pr, p, sh, ext, false)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if first.modal != nil {
		return answered(e.Modal(*first.modal), what)
	}
	return answered(e.CreateMessage(first.view.create()), what)
}

// begin is what a new issue starts from: the forms offered, or a view when it doesn't start: a refusal,
// or the draft there is.
func (s *Service) begin(ctx context.Context, p *person, pr *i18n.Printer) ([]offer, *view, error) {
	say := func(m core.Msg) *view { v := text(pr, m); return &v }
	if m, err := s.allowed(ctx, s.Pool, p); err != nil || m.ID != "" {
		return nil, say(m), err
	}
	all, err := s.offers(ctx, s.Pool)
	if err != nil {
		return nil, nil, err
	}
	d, err := s.draftOf(ctx, s.Pool, p.id)
	if err != nil {
		return nil, nil, err
	}
	if d != nil {
		sh, serr := s.sheetOf(ctx, s.Pool, d)
		if serr != nil {
			return nil, nil, serr
		}
		if sh != nil {
			v := cardView(pr, sh, d, core.Msg{})
			return nil, &v, nil
		}
	}
	if len(all) == 0 {
		return nil, say(msgNoForms()), nil
	}
	m, err := s.within(ctx, s.Pool, p)
	if err != nil {
		return nil, nil, err
	}
	if m.ID != "" {
		return nil, say(m), nil
	}
	return all, nil, nil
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
			v = text(pr, msgDraftGone())
			return nil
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
	return answerModal(e, &v, "page")
}

// answerModal answers a modal with v: one opened from the member's own message changes that, and one from the
// button staff posted leaves it.
func answerModal(e *handler.ModalEvent, v *view, what string) error {
	if e.Message != nil && e.Message.Flags.Has(discord.MessageFlagEphemeral) {
		return answered(e.UpdateMessage(v.update()), what)
	}
	return answered(e.CreateMessage(v.create()), what)
}

func (s *Service) submitPage(ctx context.Context, pr *i18n.Printer, p *person, id, ref string, data discord.ModalSubmitInteractionData) (view, error) {
	store := func(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (view, error) {
		sh.take(d, data)
		return s.keep(ctx, q, pr, p, sh, d)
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

// keep stores d as changed and shows what comes next.
func (s *Service) keep(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft) (view, error) {
	if d.size() > maxAnswers {
		return text(pr, msgTooLong()), nil
	}
	ok, err := s.putDraft(ctx, q, p.id, d)
	if err != nil {
		return view{}, err
	}
	if !ok {
		return text(pr, msgFull()), nil
	}
	return s.next(ctx, q, pr, p, sh, d)
}

// next is what follows d as it is: its card while a page is missing, likely duplicates the member
// hasn't gone past, the preview.
func (s *Service) next(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft) (view, error) {
	en, err := s.entry(ctx, q, sh, d)
	if err != nil {
		return view{}, err
	}
	return s.nextAs(ctx, q, pr, p, sh, d, &en)
}

// nextAs is next for d filed as en.
func (s *Service) nextAs(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft, en *entry) (view, error) {
	for _, st := range sh.steps(d) {
		if !st.done() {
			return cardView(pr, sh, d, core.Msg{}), nil
		}
	}
	found, searched, err := s.duplicates(ctx, q, p.id, sh, d, en)
	if err != nil {
		return view{}, err
	}
	if len(found) > 0 && (d.passed == nil || *d.passed != en.title) {
		return duplicatesView(pr, sh, d, found), nil
	}
	return s.preview(ctx, q, pr, p, sh, d, en.title, searched)
}

// preview renders d under title for the member to agree to.
func (s *Service) preview(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft, title string, searched bool) (view, error) {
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
	r, err := s.render(sh, d, title, &a, p.shown)
	if err != nil {
		return cardView(pr, sh, d, renderMsg(err)), nil
	}
	return previewView(pr, r, d, title, searched), nil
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
func (s *Service) duplicates(ctx context.Context, q db.DBTX, user snowflake.ID, sh *sheet, d *draft, en *entry) (found []Duplicate, searched bool, err error) {
	look := Look{
		Repo: sh.target.id, Title: strings.TrimSpace(strings.TrimPrefix(d.title, strings.TrimSpace(sh.form.Title))),
		Body: en.written.Body, Limit: maxLook,
	}
	if sh.closedWithin > 0 {
		after := s.stamp().Add(-sh.closedWithin)
		look.ClosedAfter = &after
	}
	similar, searched, err := s.Index.Similar(ctx, q, &look)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // named by the index
	}
	found, err = s.asKnown(ctx, q, user, sh.target.id, storable(en.written.Title), similar)
	if err != nil {
		return nil, false, err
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
	return found[:min(len(found), maxDuplicate)], searched, nil
}

// asKnown are the issues indexed of repository repo as the bot knows them, after those that others than user
// filed under title lately ("" none): what it closed or removed since the index saw it counts as that.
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
	pr := s.Locales.ForInteraction(e.ComponentInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	var modal *discord.ModalCreate
	v, err := s.onDraft(ctx, pr, &p, e.Vars[varDraft], func(_ context.Context, _ db.DBTX, sh *sheet, d *draft) (view, error) {
		n, ok := numberVar(e, varPage)
		if !ok || n >= len(sh.pages) { // the form got shorter
			return cardView(pr, sh, d, core.Msg{}), nil
		}
		m := s.modal(pr, sh, d, n, d.id)
		modal = &m
		return view{}, nil
	})
	if err != nil {
		return fmt.Errorf("open page: %w", err)
	}
	if modal != nil {
		return answered(e.Modal(*modal), "page button")
	}
	return answered(e.UpdateMessage(v.update()), "page button")
}

// buttonTitle opens the title the draft is filed under.
func (s *Service) buttonTitle(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	pr := s.Locales.ForInteraction(e.ComponentInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	var modal *discord.ModalCreate
	v, err := s.onDraft(ctx, pr, &p, e.Vars[varDraft], func(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (view, error) {
		en, err := s.entry(ctx, q, sh, d)
		modal = new(titleModal(pr, d.id, en.title))
		return view{}, err
	})
	if err != nil {
		return fmt.Errorf("open title: %w", err)
	}
	if modal != nil {
		return answered(e.Modal(*modal), "title button")
	}
	return answered(e.UpdateMessage(v.update()), "title button")
}

// modalTitle files the draft under the title submitted, as it is, and shows what comes next.
func (s *Service) modalTitle(e *handler.ModalEvent) error {
	pr := s.Locales.ForInteraction(e.ModalSubmitInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	v, err := s.onDraft(ctx, pr, &p, e.Vars[varDraft], func(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (view, error) {
		d.title, d.titleKept = storable(e.Data.Text(titleID)), true
		return s.keep(ctx, q, pr, &p, sh, d)
	})
	if err != nil {
		return fmt.Errorf("store title: %w", err)
	}
	return answered(e.UpdateMessage(v.update()), "title")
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

func (s *Service) buttonCard(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.change(e, "edit draft", func(_ context.Context, _ db.DBTX, pr *i18n.Printer, _ *person, sh *sheet, d *draft) (view, error) {
		return cardView(pr, sh, d, core.Msg{}), nil
	})
}

// buttonNext goes on from a card whose pages are done.
func (s *Service) buttonNext(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.change(e, "preview", s.next)
}

// buttonPass goes on past the duplicates shown.
func (s *Service) buttonPass(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.change(e, "file anyway", func(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft) (view, error) {
		en, err := s.entry(ctx, q, sh, d)
		if err != nil {
			return view{}, err
		}
		if err := s.passDraft(ctx, q, p.id, d, en.title); err != nil {
			return view{}, err
		}
		return s.nextAs(ctx, q, pr, p, sh, d, &en)
	})
}

// buttonThis ends the draft: the member's issue is there already.
func (s *Service) buttonThis(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.change(e, "take duplicate", func(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft) (view, error) {
		n, ok := numberVar(e, varNumber)
		if !ok || n == 0 {
			return cardView(pr, sh, d, core.Msg{}), nil
		}
		return text(pr, msgAlready(issueLink(sh.target.name, n))), s.deleteDraft(ctx, q, p.id, d.id)
	})
}

// buttonDrop discards the draft, whatever became of its form.
func (s *Service) buttonDrop(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	if err := s.deleteDraft(ctx, s.Pool, e.User().ID, e.Vars[varDraft]); err != nil {
		return err
	}
	v := text(s.Locales.ForInteraction(e.ComponentInteraction), msgDiscarded())
	return answered(e.UpdateMessage(v.update()), "discard")
}

// submission is what a press of Submit came to.
type submission struct {
	number   int64  // queued now, by this press
	why      reason // it has to wait
	again    bool   // queued by an earlier press: that one's message shows the rest
	replaces bool   // view takes the place of the preview; else it is a message of its own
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
			s.addCard(sub.number, e.ComponentInteraction, pr, sub.why) // before the job can see the filing
		}
		return err
	})
	if err != nil {
		s.dropCard(sub.number)
		return fmt.Errorf("submit issue: %w", err)
	}
	if sub.number == 0 {
		switch {
		case sub.again:
			return answered(e.DeferUpdateMessage(), "submit")
		case sub.replaces:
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
		return s.ended(ctx, q, pr, p, id)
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
	r, v, err := s.agreed(ctx, q, pr, p, sh, d, hash)
	if err != nil || r == nil {
		return submission{view: v, replaces: true}, err
	}
	if m, err := s.within(ctx, q, p); err != nil || m.ID != "" {
		return refuse(m), err
	}
	if m, rerr := s.repeated(ctx, q, r); rerr != nil || m.ID != "" {
		return refuse(m), rerr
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
	return submission{number: d.number, why: why, replaces: true, view: text(pr, outcome(&filing{status: statusQueued, reason: why}))}, nil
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

// ended answers a press on a draft that is gone: submitted already, or expired.
func (s *Service) ended(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, id string) (submission, error) {
	f, ok, err := filingOfDraft(ctx, q, s.GuildID, p.id, id)
	switch {
	case err != nil:
		return submission{}, err
	case !ok:
		return submission{view: text(pr, msgDraftGone()), replaces: true}, nil
	case f.status.ended():
		return submission{view: resultView(pr, &f), replaces: true}, nil
	}
	return submission{again: true}, nil
}

// agreed is d rendered again; nil, with what to show instead, when it isn't what hash stands for.
func (s *Service) agreed(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft, hash string) (*rendered, view, error) {
	for _, st := range sh.steps(d) {
		if !st.done() {
			return nil, cardView(pr, sh, d, core.Msg{}), nil
		}
	}
	en, err := s.entry(ctx, q, sh, d)
	if err != nil {
		return nil, view{}, err
	}
	a, ok, err := readAccount(ctx, q, s.GuildID)
	if err != nil {
		return nil, view{}, err
	}
	if !ok {
		return nil, text(pr, msgFormGone()), nil
	}
	if d.number != 0 {
		r, rerr := s.render(sh, d, en.title, &a, p.shown)
		if rerr != nil {
			return nil, cardView(pr, sh, d, renderMsg(rerr)), nil
		}
		if r.hash == hash {
			return r, view{}, nil
		}
	}
	_, searched, err := s.duplicates(ctx, q, p.id, sh, d, &en)
	if err != nil {
		return nil, view{}, err
	}
	v, err := s.preview(ctx, q, pr, p, sh, d, en.title, searched)
	return nil, v, err
}
