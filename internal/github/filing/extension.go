package filing

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// The extension an issue is about, searched for and picked before the form's first page (ADR 0026 §5). The
// pick only fills that page in: until it is submitted the form and the extension travel in the custom IDs,
// and nothing is stored.

const (
	maxExtension = 100 // characters of a search
	maxMatches   = 25  // a select's options, and an autocomplete's choices
	// maxPartDescription is an input's description at most, in UTF-16 units: Discord's limit.
	maxPartDescription = 100
)

// extensionID is the search's input.
const extensionID = "extension"

// opening is what a step before the first page leads to: a modal, or else a message.
type opening struct {
	view  view
	modal *discord.ModalCreate
}

// places are where the first page asks for the extension and its language, by part; -1 nowhere.
type places struct{ extension, language int }

// places are sh's. Only a text input can be filled in, and only the field the issue's extension is read from.
func (s *Service) places(ctx context.Context, sh *sheet) (places, error) {
	headings := make([]string, len(sh.form.Elements))
	for i := range sh.form.Elements {
		headings[i] = sh.form.Elements[i].Heading()
	}
	ext, lang, err := s.Index.Fields(ctx, s.Pool, sh.target.id, headings)
	if err != nil {
		return places{}, err //nolint:wrapcheck // named by the index
	}
	part := func(element int) int {
		return slices.IndexFunc(sh.pages[0], func(p issueform.Part) bool {
			return p.Element == element && (p.Kind == issueform.Line || p.Kind == issueform.Text)
		})
	}
	at := places{extension: part(ext), language: part(lang)}
	if at.language == at.extension {
		at.language = -1
	}
	return at, nil
}

// asks reports whether an issue of sh starts with the search for its extension, and what a pick fills in: the
// form's switch is on, its first page has the field, and there are extensions to find.
func (s *Service) asks(ctx context.Context, sh *sheet) (places, bool, error) {
	if !sh.extensionSearch {
		return places{}, false, nil
	}
	if n, valid := s.Extensions.Configured(); !valid || n == 0 {
		return places{}, false, nil
	}
	at, err := s.places(ctx, sh)
	if err != nil || at.extension < 0 {
		return places{}, false, err
	}
	some, err := s.Extensions.Search(ctx, s.Pool, extindex.SearchQuery{Filter: s.Extensions.Filter(), Limit: 1})
	if err != nil {
		return places{}, false, fmt.Errorf("look for extensions: %w", err)
	}
	return at, len(some) > 0, nil
}

// extensionOf is the listed extension typed stands for: a choice's value, or what exactly one is called.
func (s *Service) extensionOf(ctx context.Context, typed string) (extindex.Found, bool, error) {
	filter := s.Extensions.Filter()
	if id, ok := extindex.ParseChoice(typed); ok {
		f, found, err := s.Extensions.Row(ctx, s.Pool, id, filter)
		if err != nil {
			return extindex.Found{}, false, fmt.Errorf("read extension: %w", err)
		}
		return f, found && f.RemovedAt == nil, nil
	}
	rows, err := s.Extensions.Exact(ctx, s.Pool, extindex.ExactQuery{Text: typed, Filter: filter, Limit: 1})
	if err != nil {
		return extindex.Found{}, false, fmt.Errorf("find extension: %w", err)
	}
	if len(rows) == 0 || rows[0].RemovedAt != nil || rows[0].Matches != 1 {
		return extindex.Found{}, false, nil
	}
	return rows[0], true, nil
}

// choiceOf is the value of the choice typed stands for; "" for none.
func (s *Service) choiceOf(ctx context.Context, typed string) (string, error) {
	if typed == "" {
		return "", nil
	}
	f, ok, err := s.extensionOf(ctx, typed)
	if err != nil || !ok {
		return "", err
	}
	return extindex.ChoiceValue(f.ID), nil
}

// matches are the listed extensions typed may mean, the best first; none for a text without a word, which the
// index would match with every one, and for a choice's value.
func (s *Service) matches(ctx context.Context, pr *i18n.Printer, typed string) ([]extindex.Found, error) {
	if _, ok := extindex.ParseChoice(typed); ok || extmatch.Normalize(typed) == "" {
		return nil, nil
	}
	return s.findExtensions(ctx, pr, typed)
}

// findExtensions are the first extensions the index finds for typed, "" any, in pr's order.
func (s *Service) findExtensions(ctx context.Context, pr *i18n.Printer, typed string) ([]extindex.Found, error) {
	rows, err := s.Extensions.Search(ctx, s.Pool, extindex.SearchQuery{Text: typed, Filter: s.Extensions.Filter(), Limit: maxMatches})
	if err != nil {
		return nil, fmt.Errorf("search extensions: %w", err)
	}
	extindex.SortChoices(pr.Tag(), rows)
	return rows, nil
}

// open starts an issue of sh about the extension typed stands for: with its known issues when there are any
// and the member hasn't seen them, else with the first page. Without one it starts with the search, where the
// form has it.
func (s *Service) open(ctx context.Context, pr *i18n.Printer, p *person, sh *sheet, typed string, seen bool) (opening, error) {
	at, asks, err := s.asks(ctx, sh)
	switch {
	case err != nil:
		return opening{}, err
	case !asks:
		return s.blank(pr, sh), nil
	case typed == "":
		return opening{modal: new(searchModal(pr, sh))}, nil
	}
	ext, ok, err := s.extensionOf(ctx, typed)
	if err != nil {
		return opening{}, err
	}
	if !ok {
		rows, err := s.matches(ctx, pr, typed)
		return opening{view: matchesView(pr, sh.ref, rows)}, err
	}
	if !seen {
		known, err := s.openIssues(ctx, p.id, sh, ext.Package.Pkg)
		if err != nil {
			return opening{}, err
		}
		if len(known) > 0 {
			return opening{view: knownView(pr, sh, &ext, known)}, nil
		}
	}
	return opening{modal: new(s.filled(pr, sh, at, &ext.Package))}, nil
}

// blank is the first page of sh with nothing filled in.
func (s *Service) blank(pr *i18n.Printer, sh *sheet) opening {
	return opening{modal: new(s.modal(pr, sh, newDraft(sh.offer), 0, noDraft))}
}

// openIssues are the open issues of sh's repository about the extension pkg; none where it isn't searched.
func (s *Service) openIssues(ctx context.Context, user snowflake.ID, sh *sheet, pkg string) ([]Duplicate, error) {
	found, _, err := s.Index.Similar(ctx, s.Pool, &Look{Repo: sh.target.id, Pkg: pkg, Limit: maxLook})
	if err != nil || len(found) == 0 {
		return nil, err //nolint:wrapcheck // named by the index
	}
	if found, err = s.asKnown(ctx, s.Pool, user, sh.target.id, "", found); err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(f Duplicate) bool { return f.Closed })
	return found[:min(len(found), maxDuplicate)], nil
}

// filled is the first page of sh with the extension p at at.
func (s *Service) filled(pr *i18n.Printer, sh *sheet, at places, p *extindex.Package) discord.ModalCreate {
	page, d := sh.pages[0], newDraft(sh.offer)
	fill := func(part int, text string) { d.kept[sh.keys[page[part].Element]] = issueform.Kept{Text: text} }
	fill(at.extension, extensionName(p))
	if l := languageName(p); l != "" && at.language >= 0 {
		fill(at.language, l)
	}
	describe(pr, page, at.extension, extindex.ShownVersion(p))
	return s.modal(pr, sh, d, 0, noDraft)
}

// describe adds the newest version to the description of page's part n where both fit. One that is too long is
// in a text of its own above the part, and is left alone.
func describe(pr *i18n.Printer, page issueform.Page, n int, version string) {
	part := &page[n]
	if slices.ContainsFunc(page[:n], func(p issueform.Part) bool { return p.Element == part.Element }) {
		return
	}
	version = discordfmt.Plain(version)
	text := pr.Text(msgNewest(version))
	if part.Description != "" {
		text = pr.Text(msgNewestAfter(part.Description, version))
	}
	if discordfmt.Units(text) <= maxPartDescription {
		part.Description = text
	}
}

// extensionName is p's name as the issue's title is given it: without the prefix of an old index.
func extensionName(p *extindex.Package) string {
	return cmp.Or(append(extmatch.Names(p.Name, nil), extindex.ShownName(p))...)
}

// languageName is the English name of p's language; "" for several, none or an unknown one.
func languageName(p *extindex.Package) string {
	shown := extindex.ShownLang(p.Langs)
	tag, err := language.Parse(shown)
	if err != nil || tag.IsRoot() || shown == "all" { // which is a language's code too
		return ""
	}
	return display.English.Tags().Name(tag)
}

// begun is form ref for a step before its first page; else the view p gets instead.
func (s *Service) begun(ctx context.Context, pr *i18n.Printer, p *person, ref string) (*sheet, *view, error) {
	all, v, err := s.begin(ctx, p, pr)
	if err != nil || v != nil {
		return nil, v, err
	}
	var sh *sheet
	if o := offered(all, ref); o != nil {
		if sh, err = s.sheet(ctx, s.Pool, o); err != nil {
			return nil, nil, err
		}
	}
	if sh == nil {
		return nil, new(text(pr, msgFormGone())), nil
	}
	return sh, nil, nil
}

// before answers a component of a step before form ref's first page with what fn makes of it.
func (s *Service) before(e *handler.ComponentEvent, what, ref string,
	fn func(ctx context.Context, pr *i18n.Printer, p *person, sh *sheet) (opening, error),
) error {
	pr := s.Locales.ForInteraction(e.ComponentInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	sh, v, err := s.begun(ctx, pr, &p, ref)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if v != nil {
		return answered(e.UpdateMessage(v.update()), what)
	}
	o, err := fn(ctx, pr, &p, sh)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if o.modal != nil {
		return answered(e.Modal(*o.modal), what)
	}
	return answered(e.UpdateMessage(o.view.update()), what)
}

// picked is the value a select was answered with.
func picked(data discord.SelectMenuInteractionData) string {
	if menu, ok := data.(discord.StringSelectMenuInteractionData); ok && len(menu.Values) > 0 {
		return menu.Values[0]
	}
	return ""
}

// selectForm starts an issue of the form picked, about the extension named with the command, if any.
func (s *Service) selectForm(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
	return s.before(e, "form picker", picked(data), func(ctx context.Context, pr *i18n.Printer, p *person, sh *sheet) (opening, error) {
		return s.open(ctx, pr, p, sh, e.Vars[varExtension], false)
	})
}

// selectExtension goes on with the extension picked.
func (s *Service) selectExtension(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
	return s.before(e, "extension picker", e.Vars[varRef], func(ctx context.Context, pr *i18n.Printer, p *person, sh *sheet) (opening, error) {
		return s.open(ctx, pr, p, sh, picked(data), false)
	})
}

// buttonSearch opens the search again.
func (s *Service) buttonSearch(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.before(e, "search again", e.Vars[varRef], func(ctx context.Context, pr *i18n.Printer, p *person, sh *sheet) (opening, error) {
		return s.open(ctx, pr, p, sh, "", false)
	})
}

// buttonUnlisted opens the first page for an extension the search doesn't find.
func (s *Service) buttonUnlisted(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.before(e, "extension not listed", e.Vars[varRef], func(_ context.Context, pr *i18n.Printer, _ *person, sh *sheet) (opening, error) {
		return s.blank(pr, sh), nil
	})
}

// buttonKnown goes on past the extension's known issues.
func (s *Service) buttonKnown(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	return s.before(e, "known issues", e.Vars[varRef], func(ctx context.Context, pr *i18n.Printer, p *person, sh *sheet) (opening, error) {
		return s.open(ctx, pr, p, sh, e.Vars[varExtension], true)
	})
}

// modalSearch answers the search with what it found.
func (s *Service) modalSearch(e *handler.ModalEvent) error {
	pr := s.Locales.ForInteraction(e.ModalSubmitInteraction)
	p := s.personOf(e.Ctx, e.User(), e.Member())
	ctx, cancel := s.bound(e.Ctx)
	defer cancel()
	sh, v, err := s.begun(ctx, pr, &p, e.Vars[varRef])
	if err != nil {
		return fmt.Errorf("extension search: %w", err)
	}
	if v == nil {
		rows, err := s.matches(ctx, pr, e.Data.Text(extensionID))
		if err != nil {
			return fmt.Errorf("extension search: %w", err)
		}
		v = new(matchesView(pr, sh.ref, rows))
	}
	return answerModal(e, v, "extension search")
}

// extensionChoices are the autocomplete's choices for typed, as /ext's.
func (s *Service) extensionChoices(ctx context.Context, pr *i18n.Printer, typed string) ([]discord.AutocompleteChoice, error) {
	rows, err := s.findExtensions(ctx, pr, typed)
	out := make([]discord.AutocompleteChoice, len(rows))
	for i := range rows {
		out[i] = discord.AutocompleteChoiceString{Name: extindex.ChoiceName(pr.Text, &rows[i]), Value: extindex.ChoiceValue(rows[i].ID)}
	}
	return out, err
}

// searchModal asks for the extension to look for.
func searchModal(pr *i18n.Printer, sh *sheet) discord.ModalCreate {
	return discord.NewModalCreate(idPrefix+pathFind+sh.ref, discordfmt.Cut(sh.name, maxModalTitle, asIs),
		discord.NewLabel(pr.Text(msgPickExtension()), discord.NewShortTextInput(extensionID).WithRequired(true).WithMaxLength(maxExtension)))
}

// matchesView has the member pick one of rows for form ref.
func matchesView(pr *i18n.Printer, ref string, rows []extindex.Found) view {
	buttons := buttonRows(
		discord.NewSecondaryButton(pr.Text(msgButtonSearch()), idPrefix+pathSearch+ref),
		discord.NewSecondaryButton(pr.Text(msgButtonUnlisted()), idPrefix+pathUnlisted+ref))
	if len(rows) == 0 {
		v := text(pr, msgExtensionNone())
		v.rows = buttons
		return v
	}
	options := make([]discord.StringSelectMenuOption, len(rows))
	for i := range rows {
		options[i] = discord.NewStringSelectMenuOption(extindex.ChoiceName(pr.Text, &rows[i]), extindex.ChoiceValue(rows[i].ID))
	}
	menu := discord.NewActionRow(discord.NewStringSelectMenu(idPrefix+pathPicked+ref, pr.Text(msgPickExtension()), options...))
	return view{rows: append([]discord.LayoutComponent{menu}, buttons...)}
}

// knownView shows the open issues about ext before the member writes another.
func knownView(pr *i18n.Printer, sh *sheet, ext *extindex.Found, known []Duplicate) view {
	embed := discord.NewEmbed().WithTitle(discordfmt.Truncate(pr.Text(msgKnownTitle(discordfmt.Inline(extensionName(&ext.Package)))), maxEmbedTitle)).
		WithColor(discordfmt.ColorYellow).WithDescription(duplicateLines(pr, sh.target.name, known))
	return view{embed: &embed, rows: buttonRows(
		discord.NewPrimaryButton(pr.Text(msgButtonContinue()), idPrefix+pathKnown+sh.ref+"/"+extindex.ChoiceValue(ext.ID)),
		discord.NewSecondaryButton(pr.Text(msgButtonSearch()), idPrefix+pathSearch+sh.ref))}
}
