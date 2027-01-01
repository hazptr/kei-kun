package filing

import (
	"slices"
	"strconv"
	"strings"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// Discord's limits of a modal.
const (
	maxModalTitle = 45
	maxTextInput  = 4000
	maxIssueTitle = 256
	maxHint       = 100 // a text input's placeholder, an option's label
)

// titleID is the title's input; the other inputs are "<element key>-<first option>".
const titleID = "title"

func inputID(key string, from int) string { return key + "-" + strconv.Itoa(from) }

// modal is page n of sh, filled in with what d has. fresh is the draft's ID, or noDraft.
func (s *Service) modal(pr *i18n.Printer, sh *sheet, d *draft, n int, id string) discord.ModalCreate {
	title := sh.name
	if len(sh.pages) > 1 {
		count := " (" + strconv.Itoa(n+1) + "/" + strconv.Itoa(len(sh.pages)) + ")"
		title = discordfmt.Cut(sh.name, maxModalTitle-len(count), asIs) + count
	}
	parts := make([]discord.LayoutComponent, len(sh.pages[n]))
	for i := range sh.pages[n] {
		parts[i] = sh.component(pr, &sh.pages[n][i], d)
	}
	return discord.NewModalCreate(pageID(id, sh.ref, n), discordfmt.Cut(title, maxModalTitle, asIs), parts...)
}

func asIs(s string) string { return s }

func titleInput(pr *i18n.Printer, value string) discord.LabelComponent {
	return discord.NewLabel(pr.Text(msgFieldTitle()),
		discord.NewShortTextInput(titleID).WithRequired(true).WithMaxLength(maxIssueTitle).WithValue(value))
}

// titleModal changes the title draft id is filed under.
func titleModal(pr *i18n.Printer, id, title string) discord.ModalCreate {
	return discord.NewModalCreate(idPrefix+pathTitle+id, pr.Text(msgButtonTitle()), titleInput(pr, title))
}

// component is one part of a page.
func (sh *sheet) component(pr *i18n.Printer, p *issueform.Part, d *draft) discord.LayoutComponent {
	if p.Kind == issueform.Show {
		return discord.NewTextDisplay(p.Text)
	}
	if p.Element == issueform.TitleField {
		value := d.title
		if value == "" {
			value = discordfmt.Cut(sh.form.Title, maxIssueTitle, asIs)
		}
		return titleInput(pr, value)
	}
	e, key := &sh.form.Elements[p.Element], sh.keys[p.Element]
	kept, answered := d.kept[key]
	l := discord.LabelComponent{Label: p.Label, Description: p.Description}
	switch p.Kind {
	case issueform.Select:
		l.Component = selectMenu(e, inputID(key, p.From), p, kept, answered)
	case issueform.Boxes:
		l.Component = boxes(e, inputID(key, p.From), p, kept)
	default:
		in := discord.NewShortTextInput(inputID(key, p.From))
		if p.Kind == issueform.Text {
			in = discord.NewParagraphTextInput(inputID(key, p.From))
		}
		if !answered {
			kept.Text = e.Value
		}
		if p.Kind == issueform.Line { // a line takes no line end
			kept.Text = strings.ReplaceAll(kept.Text, "\n", " ")
		}
		l.Component = in.WithRequired(e.Required).WithMaxLength(maxTextInput).WithValue(discordfmt.Cut(kept.Text, maxTextInput, asIs)).
			WithPlaceholder(discordfmt.Cut(strings.Join(strings.Fields(e.Placeholder), " "), maxHint, asIs))
	}
	return l
}

// optionLabel is option n of e as a choice: numbered when its text stands in full above.
func optionLabel(e *issueform.Element, n int) string {
	label := strings.TrimSpace(e.Options[n].Label)
	if e.Numbered(n) {
		label = strconv.Itoa(n+1) + ". " + strings.Join(strings.Fields(label), " ")
	}
	return discordfmt.Cut(label, maxHint, asIs)
}

func selectMenu(e *issueform.Element, id string, p *issueform.Part, kept issueform.Kept, answered bool) discord.StringSelectMenuComponent {
	keys := e.OptionKeys()
	options := make([]discord.StringSelectMenuOption, p.Count)
	chosen := false
	for i := range options {
		n := p.From + i
		on := slices.Contains(kept.Picked, keys[n]) || (!answered && n == e.Default)
		on = on && (e.Multiple || !chosen)
		chosen = chosen || on
		options[i] = discord.NewStringSelectMenuOption(optionLabel(e, n), keys[n]).WithDefault(on)
	}
	menu := discord.NewStringSelectMenu(id, "", options...)
	least, most := 0, 1
	if e.Multiple {
		most = p.Count
	}
	if e.Required && p.Count == len(e.Options) { // else another of its selects may have the choice
		least = 1
	}
	required := least > 0
	menu.MinValues, menu.MaxValues, menu.Required = &least, most, required
	return menu
}

func boxes(e *issueform.Element, id string, p *issueform.Part, kept issueform.Kept) discord.CheckboxGroupComponent {
	keys := e.OptionKeys()
	least := 0
	options := make([]discord.CheckboxGroupOption, p.Count)
	for i := range options {
		n := p.From + i
		options[i] = discord.NewCheckboxGroupOption(keys[n], optionLabel(e, n))
		options[i].Default = slices.Contains(kept.Picked, keys[n])
		if e.Options[n].Required {
			least++
		}
	}
	return discord.CheckboxGroupComponent{CustomID: id, Required: least > 0, Options: options, MinValues: &least, MaxValues: p.Count}
}

// take puts what was submitted into d. An input of a form that changed since the modal was opened goes
// to the element that kept its name; the rest is left out.
func (sh *sheet) take(d *draft, data discord.ModalSubmitInteractionData) {
	if v, ok := data.OptText(titleID); ok && storable(v) != d.title {
		d.title, d.titleKept = storable(v), false
	}
	for i, key := range sh.keys {
		e := &sh.form.Elements[i]
		switch e.Type {
		case issueform.Input, issueform.Textarea:
			if v, ok := data.OptText(inputID(key, 0)); ok {
				d.kept[key] = issueform.Kept{Text: storable(v)}
			}
		case issueform.Dropdown, issueform.Checkboxes:
			sh.pick(d, e, key, data)
		case issueform.Markdown, issueform.Upload:
		}
	}
}

// pick puts the options chosen of e into d. A page may hold only some of e's options; the others keep
// their choice.
func (sh *sheet) pick(d *draft, e *issueform.Element, key string, data discord.ModalSubmitInteractionData) {
	options := e.OptionKeys()
	before := d.kept[key].Picked
	picked := before
	found := false
	for _, page := range sh.pages {
		for _, p := range page {
			if p.Kind != issueform.Select && p.Kind != issueform.Boxes || sh.keys[p.Element] != key {
				continue
			}
			c, ok := data.Component(inputID(key, p.From))
			if !ok {
				continue
			}
			found = true
			asked := options[p.From : p.From+p.Count]
			picked = slices.DeleteFunc(slices.Clone(picked), func(o string) bool { return slices.Contains(asked, o) })
			picked = append(picked, chosen(c)...)
		}
	}
	if !found {
		return
	}
	kept := issueform.Kept{}
	for _, o := range options { // in the form's order, and only its own
		if slices.Contains(picked, o) {
			kept.Picked = append(kept.Picked, o)
		}
	}
	if e.Type == issueform.Dropdown && !e.Multiple && len(kept.Picked) > 1 { // a new choice in another select replaces the last
		if anew := slices.DeleteFunc(slices.Clone(kept.Picked), func(o string) bool { return slices.Contains(before, o) }); len(anew) > 0 {
			kept.Picked = anew
		}
	}
	d.kept[key] = kept
}

// chosen are the values of a select or checkbox group.
func chosen(c discord.InteractiveComponent) []string {
	switch c := c.(type) {
	case discord.StringSelectMenuComponent:
		return c.Values
	case discord.CheckboxGroupComponent:
		return c.Values
	}
	return nil
}
