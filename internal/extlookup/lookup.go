// Package extlookup answers /ext (ADR 0010's lookup amendment, ADR 0017 §1): autocomplete and
// answers over the extension index, read through extindex's calls, with the open issues field
// from the GitHub module's map.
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
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// /ext (ADR 0010, the lookup amendment). Command and option names are also the interaction
// paths and data keys; descriptions are localised with the module's i18n slice.
const (
	cmdExt      = "ext"
	cmdExtDesc  = "Look up an extension"
	optName     = "name"
	optNameDesc = "Extension name or package"
	optShow     = "show"
	optShowDesc = "Post the answer in the channel"
)

// Bounds of /ext.
const (
	maxQuery   = 100 // characters of name: a choice's value is at most 100 too
	maxChoices = 25  // Discord's limit on autocomplete choices
	maxListed  = 10  // packages a free-text answer lists
	// showEvery is a channel's limit on public answers: one per channel per 10 s.
	showEvery = 10 * time.Second
	// maxShown bounds the limit's map: past it, entries older than showEvery are dropped.
	maxShown = 1000
)

// Name is the module's name; it has no settings group (ADR 0017 §2).
const Name = "extlookup"

// index is what /ext reads of the extension index (extindex.Service).
type index interface {
	Search(ctx context.Context, q db.DBTX, in extindex.SearchQuery) ([]extindex.Found, error)
	Exact(ctx context.Context, q db.DBTX, in extindex.ExactQuery) ([]extindex.Found, error)
	Row(ctx context.Context, q db.DBTX, id int64, f extindex.Filter) (extindex.Found, bool, error)
	Filter() extindex.Filter
}

// IssueFinder finds the open issues that name an extension (ADR 0011 §8, §10): the GitHub
// module, which main passes when it is built (a known exception to the dependency rule, ADR
// 0017 §1, audit row 2). /ext passes the extension's pkg alone: the module's map is keyed by
// pkg. ok is false when it has nothing to search.
type IssueFinder interface {
	OpenIssues(ctx context.Context, e extmatch.Extension) (extmatch.Issues, bool, error)
}

// Module answers /ext from the extension index.
type Module struct {
	idx    index
	pool   *pgxpool.Pool
	issues IssueFinder // nil without the GitHub module
	now    func() time.Time
	log    *slog.Logger
	// shows is /ext's channel limit on public answers.
	shows showLimit
}

var _ core.Commander = (*Module)(nil)

// New returns the module. idx is the extension index; pool runs its reads in a read-only
// transaction; issues finds /ext's open issues, nil without the GitHub module (an untyped nil:
// a nil pointer in the interface would be called); now is the clock.
func New(idx index, pool *pgxpool.Pool, issues IssueFinder, now func() time.Time, log *slog.Logger) *Module {
	return &Module{idx: idx, pool: pool, issues: issues, now: now, log: log.With(slog.String("module", Name))}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// IssueFinder is the finder /ext asks for open issues, as New was given it: nil without one.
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
				discord.ApplicationCommandOptionBool{Name: optShow, Description: optShowDesc},
			},
		},
		Caps: map[string]core.CapID{"/" + cmdExt: core.Public},
		Mount: func(r handler.Router) {
			r.SlashCommand("/"+cmdExt, m.slashExt)
			r.Autocomplete("/"+cmdExt, m.autocomplete)
		},
	}}
}

// typed is the name option as matched: NULs removed (Postgres refuses them in text), trimmed.
func typed(opt string) string { return strings.TrimSpace(strings.ReplaceAll(opt, "\x00", "")) }

// autocomplete offers the listed packages the typed name matches, at most 25 (ADR 0010's lookup
// amendment): none without repositories (extindex.Service.Search).
func (m *Module) autocomplete(e *handler.AutocompleteEvent) error {
	choices := []discord.AutocompleteChoice{}
	if e.Data.Focused().Name == optName {
		var rows []choiceRow
		ctx, cancel := db.Bound(e.Ctx)
		defer cancel()
		err := db.Read(ctx, m.pool, func(q db.DBTX) error {
			found, err := m.idx.Search(ctx, q, extindex.SearchQuery{
				Text: typed(e.Data.String(optName)), Filter: m.idx.Filter(), Limit: maxChoices,
			})
			rows = choiceRows(found)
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

// choiceRow is a package autocomplete offers.
type choiceRow struct {
	id       int64
	url      string
	rank     int
	pkg      extindex.Package // Pkg, Name, Version, Code, Langs
	repoName string           // the index's name, else the URL's host and path
}

// choiceRows are Search's rows as choices.
func choiceRows(found []extindex.Found) []choiceRow {
	out := make([]choiceRow, len(found))
	for i := range found {
		f := &found[i]
		out[i] = choiceRow{id: f.ID, url: f.Repo.URL, rank: f.Rank, pkg: f.Package, repoName: extindex.ShownRepo(f.Repo)}
	}
	return out
}

// choiceList sorts rows by rank, then name in the locale's collation, then repository name and
// pkg, as choices: `<name> · <lang> · <version> · <repository>` in at most 100 units, value the
// row's id.
func choiceList(text func(core.Msg) string, tag language.Tag, rows []choiceRow) []discord.AutocompleteChoice {
	coll := collate.New(tag)
	var buf collate.Buffer
	keys := make(map[int64][]byte, len(rows))
	for i := range rows {
		keys[rows[i].id] = bytes.Clone(coll.KeyFromString(&buf, extindex.ShownName(&rows[i].pkg)))
		buf.Reset()
	}
	slices.SortStableFunc(rows, func(a, b choiceRow) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), bytes.Compare(keys[a.id], keys[b.id]),
			cmp.Compare(a.repoName, b.repoName), cmp.Compare(a.pkg.Pkg, b.pkg.Pkg))
	})
	out := make([]discord.AutocompleteChoice, len(rows))
	for i := range rows {
		out[i] = discord.AutocompleteChoiceString{
			Name: choiceName(text, &rows[i]), Value: choicePrefix + strconv.FormatInt(rows[i].id, 10),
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
	var listed []listedRow
	var total int
	for i := range rows {
		r := &rows[i]
		if r.RemovedAt != nil {
			continue
		}
		total = r.Matches
		listed = append(listed, listedRow{
			pkg:      extindex.Package{Pkg: r.Package.Pkg, Name: r.Package.Name, Langs: r.Package.Langs},
			repoName: extindex.ShownRepo(r.Repo),
		})
	}
	switch {
	case total == 1:
		return getPackage(ctx, q, idx, filter, rows[0].ID)
	case total > 1:
		return answer{list: listed, total: total}, nil
	case len(rows) > 0: // tombstones only, the newest removed first
		r := &rows[0]
		return answer{removed: &removedRow{
			pkg:      extindex.Package{Pkg: r.Package.Pkg, Name: r.Package.Name, Version: r.Package.Version, Code: r.Package.Code},
			repoName: extindex.ShownRepo(r.Repo), at: *r.RemovedAt,
		}}, nil
	default:
		return answer{}, nil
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
		return answer{removed: &removedRow{pkg: f.Package, repoName: extindex.ShownRepo(f.Repo), at: *f.RemovedAt}}, nil
	}
	return answer{found: &foundRow{pkg: f.Package, repo: f.Repo, versionAt: f.VersionAt}}, nil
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

// slashExt answers /ext: ephemeral unless show is set and allowed here (canShow); an answer
// that shows no extension always is. The stored packages only: one bounded read before the
// answer, so it doesn't defer.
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
	m.addIssues(ctx, &a)
	mc := answerMessage(core.Msg.English, &a) // English until the module's i18n slice
	now, public := m.now(), false
	switch show := data.Bool(optShow); {
	case show && a.shows() && m.canShow(e.Channel(), memberPermissions(e.Member()), now):
		public = true
	case show && a.shows():
		mc.Content = msgPostedPrivately().English()
		mc.Flags |= discord.MessageFlagEphemeral
	default:
		mc.Flags |= discord.MessageFlagEphemeral
	}
	if err := e.CreateMessage(mc); err != nil {
		if public { // nothing was posted: the channel's slot is given back
			m.shows.release(e.Channel().ID(), now)
		}
		return fmt.Errorf("answer /ext: %w", err)
	}
	return nil
}

// addIssues gives a found package its open issues from the finder (ADR 0011 §10), read from
// the GitHub module's map in memory: none without a finder, when it has nothing to search, or
// when it fails (logged at warn; the answer goes out without them).
func (m *Module) addIssues(ctx context.Context, a *answer) {
	if m.issues == nil || a.found == nil {
		return
	}
	// The map is keyed by pkg (the catalog's names already built it), so the extension goes by
	// its pkg alone.
	is, ok, err := m.issues.OpenIssues(ctx, extmatch.Extension{Pkg: a.found.pkg.Pkg})
	if err != nil {
		m.log.WarnContext(ctx, "find open issues", slog.String("pkg", a.found.pkg.Pkg), slog.Any("err", err))
		return
	}
	if ok {
		a.found.issues = &is
	}
}

// memberPermissions are the member's permissions in the interaction's channel, as Discord sent
// them; none without a member.
func memberPermissions(mem *discord.ResolvedMember) discord.Permissions {
	if mem == nil {
		return 0
	}
	return mem.Permissions
}

// canShow reports whether a public answer may go out in ch: the member allowed to send messages
// there (perms, their permissions in ch: Send Messages, or Send Messages in Threads in a thread),
// and ch under its limit, which this answer then counts against until its post fails (release). Any channel: /ext answers
// about the server's own index on a member's request.
func (m *Module) canShow(ch discord.InteractionChannel, perms discord.Permissions, now time.Time) bool {
	if ch.MessageChannel == nil {
		return false
	}
	need := discord.PermissionSendMessages
	if gc, ok := ch.MessageChannel.(discord.GuildChannel); ok && isThread(gc.Type()) {
		need = discord.PermissionSendMessagesInThreads
	}
	if !perms.Has(need) && !perms.Has(discord.PermissionAdministrator) {
		return false
	}
	return m.shows.allow(ch.ID(), now)
}

// isThread reports whether t is a thread.
func isThread(t discord.ChannelType) bool {
	return t == discord.ChannelTypeGuildPublicThread || t == discord.ChannelTypeGuildPrivateThread ||
		t == discord.ChannelTypeGuildNewsThread
}

// showLimit is the channel limit of public answers: one per channel per showEvery. A thread is
// its own channel. In memory: a restart forgets it.
type showLimit struct {
	mu   sync.Mutex
	last map[snowflake.ID]time.Time
}

// allow reports whether ch may get a public answer at now, and if so counts it.
func (l *showLimit) allow(ch snowflake.ID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[ch]; ok && now.Sub(t) < showEvery {
		return false
	}
	if l.last == nil {
		l.last = map[snowflake.ID]time.Time{}
	}
	if len(l.last) >= maxShown {
		for id, t := range l.last {
			if now.Sub(t) >= showEvery {
				delete(l.last, id)
			}
		}
	}
	if len(l.last) >= maxShown {
		return false
	}
	l.last[ch] = now
	return true
}

// release gives back the answer counted for ch at at, unless a later one took its place: the
// answer it allowed wasn't posted.
func (l *showLimit) release(ch snowflake.ID, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[ch]; ok && t.Equal(at) {
		delete(l.last, ch)
	}
}
