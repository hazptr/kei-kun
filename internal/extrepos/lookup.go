package extrepos

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/extrepos/internal/queries"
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
	maxQuery      = 100 // characters of name: a choice's value is at most 100 too
	maxQueryWords = 20  // words of name matched; a name has at most 100 characters
	maxChoices    = 25  // Discord's limit on autocomplete choices
	maxListed     = 10  // packages a free-text answer lists
	// showEvery is a channel's limit on public answers: one per channel per 10 s.
	showEvery = 10 * time.Second
	// maxShown bounds the limit's map: past it, entries older than showEvery are dropped.
	maxShown = 1000
	// searchBatch and searchPerRun bound the poll job's filling of unwritten search columns.
	searchBatch  = 500
	searchPerRun = 2000
)

var _ core.Commander = (*Module)(nil)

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
		Mount: func(r handler.Router) {
			r.SlashCommand("/"+cmdExt, m.slashExt)
			r.Autocomplete("/"+cmdExt, m.autocomplete)
		},
	}}
}

// scope is what /ext reads: the configured repositories (normalised URLs) and the display
// filters, from the current settings.
type scope struct {
	urls   []string
	repos  map[string]Repository
	filter Filter
}

func newScope(s *Settings) scope {
	repos := repositories(s)
	sc := scope{urls: make([]string, len(repos)), repos: make(map[string]Repository, len(repos))}
	for i := range repos {
		sc.urls[i] = repos[i].url
		sc.repos[repos[i].url] = repos[i].conf
	}
	langs, _ := parseLanguages(s.Languages) // Validate keeps it valid; an invalid one is every language
	sc.filter = Filter{Content: s.Content, Languages: langs}
	return sc
}

// filterArgs are the filter as SearchPackages and ExactPackages take it, the same rule as
// Filter.pass: any content, or the contents passed; the languages with "all", or none for
// every language.
func (f Filter) filterArgs() (anyContent bool, contents, langs []string) {
	switch f.Content {
	case ContentAll, "":
		anyContent = true
	case ContentHideNSFW:
		contents = []string{string(ContentSafe), string(ContentMixed)}
	default: // safe_only, and an unknown filter fails closed
		contents = []string{string(ContentSafe)}
	}
	if contents == nil {
		contents = []string{}
	}
	langs = []string{}
	if len(f.Languages) > 0 {
		for _, l := range f.Languages {
			langs = append(langs, strings.ToLower(l))
		}
		langs = append(langs, "all")
	}
	return anyContent, contents, langs
}

// typed is the name option as matched: NULs removed (Postgres refuses them in text), trimmed.
func typed(opt string) string { return strings.TrimSpace(strings.ReplaceAll(opt, "\x00", "")) }

// exactKeys are the keys a typed name matches exactly: its normalised words, those words joined
// (`manga dex` names MangaDex) and its lower-cased text (a pkg as typed), each once and not empty.
func exactKeys(v string) []string {
	keys := []string{}
	n := extmatch.Normalize(v)
	for _, k := range []string{n, strings.ReplaceAll(n, " ", ""), strings.ToLower(v)} {
		if k != "" && len(k) <= maxKey && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// autocomplete offers the listed packages the typed name matches, at most 25 (ADR 0010's lookup
// amendment): none without repositories.
func (m *Module) autocomplete(e *handler.AutocompleteEvent) error {
	s := m.settings.Current()
	sc := newScope(&s)
	choices := []discord.AutocompleteChoice{}
	if len(sc.urls) > 0 && e.Data.Focused().Name == optName {
		var rows []choiceRow
		ctx, cancel := db.Bound(e.Ctx)
		defer cancel()
		err := db.Read(ctx, m.pool, func(q db.DBTX) error {
			var err error
			rows, err = searchPackages(ctx, q, m.guild, &sc, typed(e.Data.String(optName)), maxChoices)
			return err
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
	pkg      Package // Pkg, Name, Version, Code, Langs
	repoName string  // the index's name, else the URL's host and path
}

// likeEscape escapes LIKE's wildcards and escape character in s (a pkg holds "_").
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s)
}

// searchPackages are the listed packages of sc's repositories that pass its filter and whose
// words start with each word of v (names, source names, the pkg's last segment), or have v's
// words joined, or whose pkg starts with v; best first (SearchPackages' rank, then name), at
// most limit.
func searchPackages(ctx context.Context, q db.DBTX, guild snowflake.ID, sc *scope, v string, limit int) ([]choiceRow, error) {
	words := searchWords(v)
	patterns := make([]string, len(words))
	for i, w := range words {
		patterns[i] = "% " + w + "%" // a normalised word holds no LIKE wildcard or escape
	}
	anyContent, contents, langs := sc.filter.filterArgs()
	prefix, joinedPrefix := strings.Join(words, " "), strings.Join(words, "")
	var joined, pkgPrefix *string
	if len(words) > 1 {
		j := "% " + joinedPrefix + "%"
		joined = &j
	}
	if v != "" {
		pp := likeEscape(strings.ToLower(v)) + "%"
		pkgPrefix = &pp
	}
	// The longest word of 3 letters or more also goes alone, where the trigram index can take
	// it; shorter words have no trigram to look up, and the scan is faster than the index.
	longest, most := "%", 2
	for _, w := range words {
		if n := utf8.RuneCountInString(w); n > most {
			longest, most = "% "+w+"%", n
		}
	}
	rows, err := queries.New().SearchPackages(ctx, q, queries.SearchPackagesParams{
		GuildID: db.ID64(guild), Urls: sc.urls, Exact: exactKeys(v), Prefix: prefix, KeyPrefixes: []string{"%|" + prefix + "%", "%|" + joinedPrefix + "%"},
		Joined: joined, PkgPrefix: pkgPrefix, Longest: longest, Patterns: patterns, AnyContent: anyContent, Contents: contents, Langs: langs, MaxRows: int32(limit), //nolint:gosec // at most 25
	})
	if err != nil {
		return nil, fmt.Errorf("search packages: %w", err)
	}
	out := make([]choiceRow, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = choiceRow{
			id: deref(r.ID), url: r.Url, rank: int(r.Rank),
			pkg:      Package{Pkg: r.Pkg, Name: r.Name, Version: r.Version, Code: r.Code, Langs: nilIfEmpty(r.Langs)},
			repoName: repoName(&feed{URL: r.Url, RepoName: r.RepoName}),
		}
	}
	return out, nil
}

// choiceList sorts rows by rank, then name in the locale's collation, then repository name and
// pkg, as choices: `<name> · <lang> · <version> · <repository>` in at most 100 units, value the
// row's id.
func choiceList(text func(core.Msg) string, tag language.Tag, rows []choiceRow) []discord.AutocompleteChoice {
	coll := collate.New(tag)
	var buf collate.Buffer
	keys := make(map[int64][]byte, len(rows))
	for i := range rows {
		keys[rows[i].id] = bytes.Clone(coll.KeyFromString(&buf, shownName(&rows[i].pkg)))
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

// lookup is /ext's answer to v over sc: a choice's value ("id:" and a row's id) answers with
// that row while its repository is configured and the filters pass it; anything else is free text, answered by the packages
// with a key equal to it: one listed is answered whole, several are listed, none listed but a
// removed one answers with that removal. A row the filters hide counts as none.
func lookup(ctx context.Context, q db.DBTX, guild snowflake.ID, sc *scope, v string) (answer, error) {
	if len(sc.urls) == 0 || v == "" {
		return answer{}, nil
	}
	if id, ok := parseID(v); ok {
		a, err := getPackage(ctx, q, guild, sc, id)
		if err != nil || a.shows() {
			return a, err
		}
	}
	keys := exactKeys(v)
	if len(keys) == 0 {
		return answer{}, nil
	}
	anyContent, contents, langs := sc.filter.filterArgs()
	rows, err := queries.New().ExactPackages(ctx, q, queries.ExactPackagesParams{
		GuildID: db.ID64(guild), Urls: sc.urls, Exact: keys, AnyContent: anyContent, Contents: contents,
		Langs: langs, MaxRows: maxListed,
	})
	if err != nil {
		return answer{}, fmt.Errorf("find packages: %w", err)
	}
	var listed []listedRow
	var total int
	for i := range rows {
		r := &rows[i]
		if r.RemovedAt != nil {
			continue
		}
		total = int(r.Matches)
		listed = append(listed, listedRow{
			pkg:      Package{Pkg: r.Pkg, Name: r.Name, Langs: nilIfEmpty(r.Langs)},
			repoName: repoName(&feed{URL: r.Url, RepoName: r.RepoName}),
		})
	}
	switch {
	case total == 1:
		return getPackage(ctx, q, guild, sc, deref(rows[0].ID))
	case total > 1:
		return answer{list: listed, total: total}, nil
	case len(rows) > 0: // tombstones only, the newest removed first
		r := &rows[0]
		return answer{removed: &removedRow{
			pkg:      Package{Pkg: r.Pkg, Name: r.Name, Version: r.Version, Code: r.Code},
			repoName: repoName(&feed{URL: r.Url, RepoName: r.RepoName}), at: *r.RemovedAt,
		}}, nil
	default:
		return answer{}, nil
	}
}

// getPackage is the answer for the row id of sc's repositories: the package, or its removal;
// none when no such row exists or the filters hide it.
func getPackage(ctx context.Context, q db.DBTX, guild snowflake.ID, sc *scope, id int64) (answer, error) {
	r, err := queries.New().GetPackage(ctx, q, queries.GetPackageParams{GuildID: db.ID64(guild), ID: &id, Urls: sc.urls})
	if errors.Is(err, pgx.ErrNoRows) {
		return answer{}, nil
	}
	if err != nil {
		return answer{}, fmt.Errorf("get package %d: %w", id, err)
	}
	var src []storedSource
	if err := json.Unmarshal(r.Sources, &src); err != nil {
		return answer{}, fmt.Errorf("package %d: decode sources: %w", id, err)
	}
	p := Package{
		Pkg: r.Pkg, Name: r.Name, Code: r.Code, Version: r.Version, Langs: nilIfEmpty(r.Langs), Content: Content(r.Content),
		APK: r.Apk, Icon: deref(r.Icon), Lib: deref(r.Lib), Sources: make([]Source, len(src)),
	}
	for i, s := range src {
		p.Sources[i] = Source(s)
	}
	if !sc.filter.pass(&p) {
		return answer{}, nil
	}
	conf := sc.repos[r.Url]
	repo := Repo{Name: r.RepoName, URL: r.Url, Link: conf.Link, PageURL: conf.PageURL}
	if r.RemovedAt != nil {
		return answer{removed: &removedRow{pkg: p, repoName: repoName(&feed{URL: r.Url, RepoName: r.RepoName}), at: *r.RemovedAt}}, nil
	}
	return answer{found: &foundRow{pkg: p, repo: repo, versionAt: r.VersionAt}}, nil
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

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// slashExt answers /ext: ephemeral unless show is set and allowed here (canShow); an answer
// that shows no extension always is. The stored packages only: one bounded read before the
// answer, so it doesn't defer.
func (m *Module) slashExt(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	s := m.settings.Current()
	sc := newScope(&s)
	var a answer
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	err := db.Read(ctx, m.pool, func(q db.DBTX) error {
		var err error
		a, err = lookup(ctx, q, m.guild, &sc, typed(data.String(optName)))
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

// fillSearch writes the search columns of packages stored without them (before migration
// 00022), at most searchPerRun a run in batches of searchBatch, so they become findable by /ext.
func (m *Module) fillSearch(ctx context.Context) error {
	for done := 0; done < searchPerRun; done += searchBatch {
		rows, err := queries.New().UnsearchedPackages(ctx, m.pool, queries.UnsearchedPackagesParams{
			GuildID: db.ID64(m.guild), MaxRows: searchBatch,
		})
		if err != nil {
			return fmt.Errorf("list packages without search: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		type set struct {
			URL string `json:"url"`
			Pkg string `json:"pkg"`
			searchCols
		}
		sets := make([]set, len(rows))
		for i := range rows {
			sets[i] = set{URL: rows[i].Url, Pkg: rows[i].Pkg, searchCols: newSearchCols(rows[i].Name, rows[i].Pkg, rows[i].SourceNames)}
		}
		raw, err := json.Marshal(sets)
		if err != nil {
			return fmt.Errorf("encode search columns: %w", err)
		}
		if err := queries.New().SetSearch(ctx, m.pool, queries.SetSearchParams{GuildID: db.ID64(m.guild), Packages: raw}); err != nil {
			return fmt.Errorf("write search columns: %w", err)
		}
		if len(rows) < searchBatch {
			return nil
		}
	}
	return nil
}
