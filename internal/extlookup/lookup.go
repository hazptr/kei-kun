// Package extlookup answers /ext (ADR 0010 §13, ADR 0017 §1): autocomplete and
// answers over the extension index, read through extindex's calls, with the open issues field
// from the shared snapshot (extissues), and an extension's recent changes, read from GitHub.
package extlookup

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/posthere"
)

// /ext (ADR 0010 §13). Command and option names are also the interaction
// paths and data keys; descriptions are localised with the module's i18n slice.
const (
	cmdExt      = "ext"
	cmdExtDesc  = "Look up an extension"
	optName     = "name"
	optNameDesc = "Extension name or package"
)

// Bounds of /ext.
const (
	maxQuery   = 100 // characters of name: a choice's value is at most 100 too
	maxChoices = 25  // Discord's limit on autocomplete choices
	maxListed  = 10  // packages a free-text answer lists
)

// Name is the module's name and settings group.
const Name = "extlookup"

// index is what /ext reads of the extension index (extindex.Service).
type index interface {
	Search(ctx context.Context, q db.DBTX, in extindex.SearchQuery) ([]extindex.Found, error)
	Exact(ctx context.Context, q db.DBTX, in extindex.ExactQuery) ([]extindex.Found, error)
	Row(ctx context.Context, q db.DBTX, id int64, f extindex.Filter) (extindex.Found, bool, error)
	Filter() extindex.Filter
	Sources() []string
	Configured() (n int, valid bool)
}

// IssueFinder finds the open issues that name the extension pkg, in memory (ADR 0011 §8, §10):
// extissues.Service. ok is false when there is nothing to count.
type IssueFinder interface {
	OpenIssues(pkg string) (is extissues.Issues, ok bool)
	RemovedWith(pkg string) []extissues.Issue
}

// Module answers /ext from the extension index.
type Module struct {
	settings core.Source[Settings]
	idx      index
	pool     *pgxpool.Pool
	issues   IssueFinder
	postHere *posthere.Poster
	history  *history // nil without a GitHub token
}

var (
	_ core.Commander    = (*Module)(nil)
	_ core.Interactive  = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
)

// Deps are what the module works with.
type Deps struct {
	Settings core.Source[Settings]
	Index    index         // the extension index
	Pool     *pgxpool.Pool // runs the index's reads in a read-only transaction
	Issues   IssueFinder   // finds /ext's open issues
	PostHere *posthere.Service
	GitHub   changeReader // GitHub's API with Token (githubapi.Client)
	// Token is the GitHub token, "" when none is configured: there are no recent changes then.
	Token string
	Now   func() time.Time
	Log   *slog.Logger
}

// New returns the module.
func New(d Deps) *Module {
	m := &Module{
		settings: d.Settings, idx: d.Index, pool: d.Pool, issues: d.Issues,
		postHere: d.PostHere.Poster(Name, "/post", posthere.Options{}),
	}
	if d.Token != "" {
		m.history = newHistory(d.GitHub, d.Now, d.Log.With(slog.String("module", Name)))
	}
	return m
}

// Permissions is what the module's posted answers need.
const Permissions = posthere.Permissions

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Components implements core.Interactive: Post here and the recent changes.
func (m *Module) Components(r handler.Router) {
	m.postHere.Mount(r)
	r.ButtonComponent(patternMore, m.moreChanges) // first: the router takes a pattern for its longer paths too
	r.ButtonComponent(patternChanges, m.recentChanges)
}

// ComponentCaps implements core.Interactive.
func (m *Module) ComponentCaps() map[string]core.CapID {
	caps := map[string]core.CapID{patternChanges: core.Public, patternMore: core.Public}
	m.postHere.Caps(caps)
	return caps
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// IssueFinder is the finder /ext asks for open issues, as New was given it.
// main's wiring is checked through it.
func (m *Module) IssueFinder() IssueFinder { return m.issues }

// Commands implements core.Commander: /ext, open to everyone, guild only.
func (m *Module) Commands() []core.Command {
	nameLen := maxQuery
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name:        cmdExt,
			Description: cmdExtDesc,
			Contexts:    []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionString{
					Name: optName, Description: optNameDesc, Required: true, Autocomplete: true, MaxLength: &nameLen,
				},
			},
		},
		Caps: map[string]core.CapID{"/" + cmdExt: core.Public},
		Offered: map[string]func() bool{"/" + cmdExt: func() bool {
			n, _ := m.idx.Configured()
			return n > 0
		}},
		Mount: func(r handler.Router) {
			r.SlashCommand("/"+cmdExt, m.slashExt)
			r.Autocomplete("/"+cmdExt, m.autocomplete)
		},
	}}
}

// typed is the name option as matched: NULs removed (Postgres refuses them in text), trimmed.
func typed(opt string) string { return strings.TrimSpace(strings.ReplaceAll(opt, "\x00", "")) }

// autocomplete offers the listed packages the typed name matches, at most 25 (ADR 0010
// §13): none without repositories (extindex.Service.Search).
func (m *Module) autocomplete(e *handler.AutocompleteEvent) error {
	choices := []discord.AutocompleteChoice{}
	if e.Data.Focused().Name == optName {
		var rows []extindex.Found
		ctx, cancel := db.Bound(e.Ctx)
		defer cancel()
		err := db.Read(ctx, m.pool, func(q db.DBTX) error {
			var err error
			rows, err = m.idx.Search(ctx, q, extindex.SearchQuery{
				Text: typed(e.Data.String(optName)), Filter: m.idx.Filter(), Limit: maxChoices,
			})
			return err //nolint:wrapcheck // the index names the read; wrapped below
		})
		if err != nil {
			return fmt.Errorf("/ext autocomplete: %w", err)
		}
		choices = choiceList(core.Msg.English, interactionTag(e.Locale()), rows)
	}
	if err := e.AutocompleteResult(choices); err != nil {
		return fmt.Errorf("/ext autocomplete: answer: %w", err)
	}
	return nil
}

// interactionTag is the language of the member's client, English when it doesn't parse.
func interactionTag(l discord.Locale) language.Tag {
	tag, err := language.Parse(string(l))
	if err != nil {
		return language.English
	}
	return tag
}

// choiceList sorts rows by rank, then name in the locale's collation, then repository name and
// pkg, as choices: `<name> · <lang> · <version> · <repository>` in at most 100 units, value the
// row's id.
func choiceList(text func(core.Msg) string, tag language.Tag, rows []extindex.Found) []discord.AutocompleteChoice {
	coll := collate.New(tag)
	var buf collate.Buffer
	keys := make(map[int64][]byte, len(rows))
	for i := range rows {
		keys[rows[i].ID] = bytes.Clone(coll.KeyFromString(&buf, extindex.ShownName(&rows[i].Package)))
		buf.Reset()
	}
	slices.SortStableFunc(rows, func(a, b extindex.Found) int {
		return cmp.Or(cmp.Compare(a.Rank, b.Rank), bytes.Compare(keys[a.ID], keys[b.ID]),
			cmp.Compare(extindex.ShownRepo(a.Repo), extindex.ShownRepo(b.Repo)), cmp.Compare(a.Package.Pkg, b.Package.Pkg))
	})
	out := make([]discord.AutocompleteChoice, len(rows))
	for i := range rows {
		out[i] = discord.AutocompleteChoiceString{
			Name: choiceName(text, &rows[i]), Value: choicePrefix + strconv.FormatInt(rows[i].ID, 10),
		}
	}
	return out
}

// lookup is /ext's answer to v under filter: a choice's value ("id:" and a row's id) answers
// with that row while its repository is configured and the filter passes it; anything else is
// free text, answered by the packages with a key equal to it: one listed is answered whole,
// several are listed, none listed but a removed one answers with that removal. A row the filter
// hides counts as none; so does every row without repositories.
func lookup(ctx context.Context, q db.DBTX, idx index, filter extindex.Filter, v string) (answer, error) {
	if v == "" {
		return answer{}, nil
	}
	if id, ok := parseID(v); ok {
		a, err := getPackage(ctx, q, idx, filter, id)
		if err != nil || a.shows() {
			return a, err
		}
	}
	rows, err := idx.Exact(ctx, q, extindex.ExactQuery{Text: v, Filter: filter, Limit: maxListed})
	if err != nil {
		return answer{}, err //nolint:wrapcheck // the index names the read
	}
	if len(rows) == 0 {
		return answer{}, nil
	}
	listed := slices.DeleteFunc(slices.Clone(rows), func(r extindex.Found) bool { return r.RemovedAt != nil })
	switch {
	case len(listed) == 0: // tombstones only, the newest removed first
		return answer{removed: &rows[0]}, nil
	case listed[0].Matches == 1:
		return getPackage(ctx, q, idx, filter, listed[0].ID)
	default:
		return answer{list: listed, total: listed[0].Matches}, nil
	}
}

// getPackage is the answer for the row id: the package, or its removal; none when no such row
// exists or the filter hides it.
func getPackage(ctx context.Context, q db.DBTX, idx index, filter extindex.Filter, id int64) (answer, error) {
	f, ok, err := idx.Row(ctx, q, id, filter)
	if err != nil || !ok {
		return answer{}, err //nolint:wrapcheck // the index names the read
	}
	if f.RemovedAt != nil {
		return answer{removed: &f}, nil
	}
	return answer{found: &f}, nil
}

// choicePrefix starts a choice's value, so a value never reads as free text: a name of digits
// stays a name.
const choicePrefix = "id:"

// parseID is a choice's value: "id:" and a row's id, digits only, no leading zero, 1 to 2⁶³−1.
func parseID(v string) (int64, bool) {
	v, ok := strings.CutPrefix(v, choicePrefix)
	if !ok || v == "" || v[0] == '0' || len(v) > 19 || strings.TrimLeft(v, "0123456789") != "" {
		return 0, false
	}
	id, err := strconv.ParseInt(v, 10, 64)
	return id, err == nil
}

// slashExt answers /ext: with an extension, private or public as answers says
// (posthere.Poster.Answer); without one, private. The stored packages only: one bounded read before
// the answer, so it doesn't defer.
func (m *Module) slashExt(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	var a answer
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	err := db.Read(ctx, m.pool, func(q db.DBTX) error {
		var err error
		a, err = lookup(ctx, q, m.idx, m.idx.Filter(), typed(data.String(optName)))
		return err
	})
	if err != nil {
		return fmt.Errorf("/ext: %w", err)
	}
	m.addIssues(&a)
	mc := answerMessage(core.Msg.English, &a) // English until the module's i18n slice
	mc.Components = m.changesButton(core.Msg.English, &a)
	if a.shows() {
		err = m.postHere.Answer(e, m.settings.Current().Answers, mc)
	} else {
		mc.Flags |= discord.MessageFlagEphemeral
		err = e.CreateMessage(mc)
	}
	if err != nil {
		return fmt.Errorf("answer /ext: %w", err)
	}
	return nil
}

// addIssues gives a found package its open issues (ADR 0011 §10): none when there is nothing to
// count. A removed one gets the site problems it was removed with.
func (m *Module) addIssues(a *answer) {
	if a.removed != nil {
		a.removedWith = m.issues.RemovedWith(a.removed.Package.Pkg)
	}
	if a.found == nil {
		return
	}
	if is, ok := m.issues.OpenIssues(a.found.Package.Pkg); ok {
		a.issues = &is
	}
}
