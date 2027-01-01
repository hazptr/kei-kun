package filing

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// The extension an issue is about (ADR 0026 §5): the form's own field says it. Where that names none that is
// listed, the message before sending offers the closest ones, and a pick writes its name into the field. It is
// worked out from the draft each time, so nothing about it is stored.

const (
	maxExtension = 100 // characters of the command's option
	maxChoices   = 25  // an autocomplete's
	maxOffered   = 10  // extensions found by what was typed
	maxTypos     = 5   // extensions of a close name
	// maxSearched is how many rows are read for maxOffered names: an extension may be in several repositories.
	maxSearched = 50
	// maxName bounds how far into an answer the brackets of an extension's name are looked for, and maxBrackets how
	// many: a name has at most 100 characters.
	maxName     = 200
	maxBrackets = 4
)

// question asks which extension the member meant by typed; without options it isn't asked.
type question struct {
	typed   string
	options []option
}

// option is a listed extension to pick.
type option struct {
	id   int64
	name string
}

// field is which element of sh asks for the extension, in a text the bot can write into; -1 for none.
func (s *Service) field(ctx context.Context, q db.DBTX, sh *sheet) (int, error) {
	headings := make([]string, len(sh.form.Elements))
	for i := range sh.form.Elements {
		headings[i] = sh.form.Elements[i].Heading()
	}
	i, err := s.Index.Field(ctx, q, sh.target.id, headings)
	if err != nil || i < 0 {
		return -1, err //nolint:wrapcheck // named by the index
	}
	if e := &sh.form.Elements[i]; !e.Asked() || (e.Type != issueform.Input && e.Type != issueform.Textarea) {
		return -1, nil
	}
	return i, nil
}

// unrecognized is d's answer for the extension and the key it is kept by, when it names none that is listed; ""
// when it does or says nothing, and on a form that doesn't ask about it.
func (s *Service) unrecognized(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (key, typed string, err error) {
	if !sh.extensionSearch {
		return "", "", nil
	}
	i, err := s.field(ctx, q, sh)
	if err != nil || i < 0 {
		return "", "", err
	}
	key = sh.keys[i]
	typed = strings.TrimSpace(d.kept[key].Text)
	if s.Index.Names(typed) {
		return "", "", nil
	}
	for _, r := range readings(typed) {
		// Whatever the display filter hides is listed all the same.
		rows, err := s.Extensions.Exact(ctx, q, extindex.ExactQuery{Text: r, Limit: 1})
		if err != nil {
			return "", "", fmt.Errorf("find extension: %w", err)
		}
		if len(rows) > 0 && rows[0].RemovedAt == nil {
			return "", "", nil
		}
	}
	return key, typed, nil
}

// question is what to ask about d's extension.
func (s *Service) question(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (question, error) {
	_, typed, err := s.unrecognized(ctx, q, sh, d)
	if err != nil {
		return question{}, err
	}
	texts := slices.DeleteFunc(readings(typed), func(r string) bool { return !searchable(r) })
	if len(texts) == 0 {
		return question{}, nil
	}
	filter := s.Extensions.Filter()
	for _, t := range texts {
		rows, serr := s.Extensions.Search(ctx, q, extindex.SearchQuery{Text: t, Filter: filter, Limit: maxSearched})
		if serr != nil {
			return question{}, fmt.Errorf("search extensions: %w", serr)
		}
		if found := options(rows, typed, maxOffered); len(found) > 0 {
			return question{typed, found}, nil
		}
	}
	rows, err := s.Extensions.Close(ctx, q, extindex.CloseQuery{Texts: texts, Filter: filter, Limit: maxSearched})
	if err != nil {
		return question{}, fmt.Errorf("find extensions of a close name: %w", err)
	}
	return question{typed, options(rows, typed, maxTypos)}, nil
}

// options are the first names among rows, each once, that can be written before typed.
func options(rows []extindex.Found, typed string, most int) []option {
	var out []option
	seen := map[string]bool{}
	for i := range rows {
		name := extensionName(&rows[i].Package)
		key := extmatch.Normalize(name)
		if key == "" || seen[key] || discordfmt.Units(corrected(name, typed)) > maxTextInput {
			continue
		}
		seen[key] = true
		if out = append(out, option{rows[i].ID, name}); len(out) == most {
			break
		}
	}
	return out
}

// corrected is the answer typed with the name of the extension it stands for. Nothing typed is lost: it may hold a
// version.
func corrected(name, typed string) string { return name + " (" + typed + ")" }

var (
	versions = regexp.MustCompile(`(?i)(?:\bv(?:er(?:sion)?)?[.:]?\s*)?\d+(?:\.\d+)+`)
	brackets = regexp.MustCompile(`\([^()]*\)|\[[^\[\]]*\]`)
)

// readings are the texts in typed that may be an extension's name, as typed first: up to each bracket, without
// version numbers, and without brackets too. Those without a letter are left out.
func readings(typed string) []string {
	all := []string{typed}
	for at, r := range typed {
		if at > maxName || len(all) > maxBrackets {
			break
		}
		if r == '(' {
			all = append(all, typed[:at])
		}
	}
	plain := versions.ReplaceAllString(typed, " ")
	all = append(all, plain, brackets.ReplaceAllString(plain, " "))
	var out []string
	seen := map[string]bool{}
	for _, t := range all {
		if key := extmatch.Normalize(t); strings.ContainsFunc(key, unicode.IsLetter) && !seen[key] {
			seen[key] = true
			out = append(out, strings.TrimSpace(t))
		}
	}
	return out
}

// searchable reports whether text has a word of two letters: the words of "n/a" begin half of all names.
func searchable(text string) bool {
	return slices.ContainsFunc(strings.Fields(extmatch.Normalize(text)), func(w string) bool {
		n := 0
		for _, r := range w {
			if unicode.IsLetter(r) {
				n++
			}
		}
		return n > 1
	})
}

// extensionName is p's name as the issue's title is given it: without the prefix of an old index.
func extensionName(p *extindex.Package) string {
	return cmp.Or(append(extmatch.Names(p.Name, nil), extindex.ShownName(p))...)
}

// listed is the name of the listed extension a choice stands for; "" for none.
func (s *Service) listed(ctx context.Context, q db.DBTX, choice string) (string, error) {
	id, ok := extindex.ParseChoice(choice)
	if !ok {
		return "", nil
	}
	f, ok, err := s.Extensions.Row(ctx, q, id, s.Extensions.Filter())
	if err != nil {
		return "", fmt.Errorf("read extension: %w", err)
	}
	if !ok || f.RemovedAt != nil {
		return "", nil
	}
	return extensionName(&f.Package), nil
}

// first is the first page of sh, its field for the extension filled in with ext, a choice or a text: the
// command's option.
func (s *Service) first(ctx context.Context, pr *i18n.Printer, sh *sheet, ext string) (discord.ModalCreate, error) {
	d := newDraft(sh.offer)
	if _, choice := extindex.ParseChoice(ext); choice {
		name, err := s.listed(ctx, s.Pool, ext)
		if err != nil {
			return discord.ModalCreate{}, err
		}
		ext = name
	}
	if ext != "" {
		i, err := s.field(ctx, s.Pool, sh)
		if err != nil {
			return discord.ModalCreate{}, err
		}
		if i >= 0 { // on another page it isn't shown, and nothing is stored
			d.kept[sh.keys[i]] = issueform.Kept{Text: storable(ext)}
		}
	}
	return s.modal(pr, sh, d, 0, noDraft), nil
}

// selectExtension writes the extension picked into the draft. The answer may have changed since the list was
// shown: one that names an extension now stays as it is.
func (s *Service) selectExtension(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
	return s.change(e, "extension picker", func(ctx context.Context, q db.DBTX, pr *i18n.Printer, p *person, sh *sheet, d *draft) (view, error) {
		name, err := s.listed(ctx, q, picked(data))
		if err != nil {
			return view{}, err
		}
		key, typed, err := s.unrecognized(ctx, q, sh, d)
		if err != nil {
			return view{}, err
		}
		text := corrected(name, typed)
		if name == "" || typed == "" || discordfmt.Units(text) > maxTextInput {
			return s.show(ctx, q, pr, p, sh, d, lead{})
		}
		d.kept[key] = issueform.Kept{Text: text}
		return s.keep(ctx, q, pr, p, sh, d, lead{line: msgReviewPicked(discordfmt.Inline(name))})
	})
}

// extensionChoices are the autocomplete's choices for typed, as /ext's.
func (s *Service) extensionChoices(ctx context.Context, pr *i18n.Printer, typed string) ([]discord.AutocompleteChoice, error) {
	rows, err := s.Extensions.Search(ctx, s.Pool, extindex.SearchQuery{Text: typed, Filter: s.Extensions.Filter(), Limit: maxChoices})
	if err != nil {
		return nil, fmt.Errorf("search extensions: %w", err)
	}
	extindex.SortChoices(pr.Tag(), rows)
	out := make([]discord.AutocompleteChoice, len(rows))
	for i := range rows {
		out[i] = discord.AutocompleteChoiceString{Name: extindex.ChoiceName(pr.Text, &rows[i]), Value: extindex.ChoiceValue(rows[i].ID)}
	}
	return out, nil
}
