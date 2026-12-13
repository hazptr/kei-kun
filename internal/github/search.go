package github

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/github/internal/queries"
)

// /issue search (ADR 0011 §7). Command and option names are also the interaction paths and data
// keys; descriptions and choice names are localised with the module's i18n slice.
const (
	cmdIssue       = "issue"
	cmdIssueDesc   = "GitHub issues and pull requests"
	subSearch      = "search"
	subSearchDesc  = "Search issues and pull requests"
	optQuery       = "query"
	optQueryDesc   = "Words of the title, or #number"
	optRepo        = "repo"
	optRepoDesc    = "Repository (default: the first)"
	optState       = "state"
	optStateDesc   = "State (default: open)"
	optShow        = "show"
	optShowDesc    = "Post the answer in the channel"
	choiceOpen     = "Open"
	choiceClosed   = "Closed"
	choiceAll      = "All"
	searchStateAll = "all"
)

// Bounds of /issue search.
const (
	maxQuery       = 100 // characters of query: a choice's value is at most 100 too
	maxChoices     = 25  // Discord's limit on autocomplete choices
	maxChoiceName  = 100 // UTF-16 units of a choice's name: Discord's limit
	maxChoiceValue = 100 // characters of a choice's value: Discord's limit
)

// Commands implements core.Commander: /issue search, open to everyone, guild only.
func (m *Module) Commands() []core.Command {
	queryLen, repoLen := maxQuery, maxRepo
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name:        cmdIssue,
			Description: cmdIssueDesc,
			Contexts:    []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{discord.ApplicationCommandOptionSubCommand{
				Name:        subSearch,
				Description: subSearchDesc,
				Options: []discord.ApplicationCommandOption{
					discord.ApplicationCommandOptionString{
						Name: optQuery, Description: optQueryDesc, Required: true, Autocomplete: true, MaxLength: &queryLen,
					},
					discord.ApplicationCommandOptionString{
						Name: optRepo, Description: optRepoDesc, Autocomplete: true, MaxLength: &repoLen,
					},
					discord.ApplicationCommandOptionString{
						Name: optState, Description: optStateDesc, Choices: []discord.ApplicationCommandOptionChoiceString{
							{Name: choiceOpen, Value: stateOpen},
							{Name: choiceClosed, Value: stateClosed},
							{Name: choiceAll, Value: searchStateAll},
						},
					},
					discord.ApplicationCommandOptionBool{Name: optShow, Description: optShowDesc},
				},
			}},
		},
		Caps: map[string]core.CapID{"/issue/search": core.Public},
		Mount: func(r handler.Router) {
			r.SlashCommand("/issue/search", m.slashSearch)
			r.Autocomplete("/issue/search", m.autocomplete)
		},
	}}
}

// searching reports whether /issue search answers: search on, a token, and a repository.
func (m *Module) searching(s *Settings) bool {
	return s.Search && m.token != "" && len(s.Repositories) > 0
}

// slashSearch answers /issue search: a chosen choice's item as its embed, free text as the list
// of matches; Off. while search is off or there is no token. The answer is ephemeral unless show
// is set and allowed here (canShow); refusals always are. The index only, never GitHub: a bounded
// read before the answer, so it doesn't defer.
func (m *Module) slashSearch(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	s := m.settings.Current()
	if !m.searching(&s) {
		return respond(e, ephemeralText(msgOff()), "answer /issue search off")
	}
	conf, ok := pickRepo(configured(&s), data.String(optRepo))
	if !ok {
		return respond(e, ephemeralText(msgUnknownRepo()), "refuse /issue search")
	}
	query := searchQuery(data.String(optQuery))
	states := searchStates(data.String(optState))
	var mc discord.MessageCreate
	var found bool
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	err := db.Read(ctx, m.pool, func(q db.DBTX) error {
		var err error
		mc, found, err = m.answer(ctx, q, &s, conf, query, states)
		return err
	})
	if err != nil {
		return fmt.Errorf("/issue search: %w", err)
	}
	switch show := data.Bool(optShow); {
	case show && found && m.canShow(&s, e.Channel(), memberPermissions(e.Member()), m.now()):
	case show:
		mc.Content = msgPostedPrivately().English()
		mc.Flags |= discord.MessageFlagEphemeral
	default:
		mc.Flags |= discord.MessageFlagEphemeral
	}
	return respond(e, mc, "answer /issue search")
}

// answer is the search's answer for query in conf's repository: a choice's value (repo_id#n) of
// a configured repository whose rows are in use answers with that item's embed when the index
// holds it; anything else is free text, answered with the list of matches (none in a repository
// whose rows aren't in use). found is false when the answer shows no item.
func (m *Module) answer(ctx context.Context, q db.DBTX, s *Settings, conf Repository, query string, states []string,
) (mc discord.MessageCreate, found bool, err error) {
	rows, err := listRepos(ctx, q, m.guild)
	if err != nil {
		return discord.MessageCreate{}, false, err
	}
	ref, held, err := chosen(ctx, q, m.guild, configured(s), rows, query)
	if err != nil {
		return discord.MessageCreate{}, false, err
	}
	if held {
		return ItemReply(ref), true, nil
	}
	row := findRow(rows, conf.Repo)
	if row == nil || !inUse(row) {
		return SearchReply(displayName(conf.Repo, ""), nil, 0), false, nil
	}
	items, total, err := find(ctx, q, m.guild, row, query, states, maxListItems, true)
	if err != nil {
		return discord.MessageCreate{}, false, err
	}
	return SearchReply(displayName(row.Repo, row.FullName), items, total), len(items) > 0, nil
}

// chosen is the item a choice's value (repo_id#n) names, when its repository is configured, its
// rows are in use and the index holds it. A removed repository's row lives until the next sync
// run, so the configured keys decide.
func chosen(ctx context.Context, q db.DBTX, guild snowflake.ID, confs []Repository, rows []repoRow, query string,
) (Ref, bool, error) {
	id, n, ok := parseChoice(query)
	if !ok {
		return Ref{}, false, nil
	}
	for i := range rows {
		if r := &rows[i]; r.RepoID == id && inUse(r) && isConfigured(confs, r.Repo) {
			return getRef(ctx, q, guild, r.Repo, n)
		}
	}
	return Ref{}, false, nil
}

// isConfigured reports whether repo is one of confs' keys.
func isConfigured(confs []Repository, repo string) bool {
	for _, c := range confs {
		if c.Repo == repo {
			return true
		}
	}
	return false
}

// memberPermissions are the member's permissions in the interaction's channel, as Discord sent
// them; none without a member.
func memberPermissions(mem *discord.ResolvedMember) discord.Permissions {
	if mem == nil {
		return 0
	}
	return mem.Permissions
}

// canShow reports whether a public answer may go out in ch: references on, ch one of
// reference_channels or a thread under one (its parent from the interaction), the member allowed
// to send messages there (perms, their permissions in ch: Send Messages, or Send Messages in
// Threads in a thread), and ch under its reply limit, which this answer then counts against.
func (m *Module) canShow(s *Settings, ch discord.InteractionChannel, perms discord.Permissions, now time.Time) bool {
	if !s.References || ch.MessageChannel == nil {
		return false
	}
	listed, need := ch.ID(), discord.PermissionSendMessages
	if gc, ok := ch.MessageChannel.(discord.GuildChannel); ok && isThread(gc.Type()) && gc.ParentID() != nil {
		listed, need = *gc.ParentID(), discord.PermissionSendMessagesInThreads
	}
	if !perms.Has(need) && !perms.Has(discord.PermissionAdministrator) {
		return false
	}
	for _, id := range s.ReferenceChannels {
		if id == listed {
			return m.replies.allow(ch.ID(), now)
		}
	}
	return false
}

// isThread reports whether t is a thread, whose parent is the listed channel; any other
// channel's parent is its category.
func isThread(t discord.ChannelType) bool {
	return t == discord.ChannelTypeGuildPublicThread || t == discord.ChannelTypeGuildPrivateThread ||
		t == discord.ChannelTypeGuildNewsThread
}

// autocomplete offers repositories for repo and items for query, up to 25 each; none while
// search is off, there is no token, or the repository is unknown or its rows aren't in use.
func (m *Module) autocomplete(e *handler.AutocompleteEvent) error {
	s := m.settings.Current()
	choices := []discord.AutocompleteChoice{}
	if m.searching(&s) {
		var err error
		switch e.Data.Focused().Name {
		case optRepo:
			choices = repoChoices(configured(&s), e.Data.String(optRepo))
		case optQuery:
			choices, err = m.itemChoices(e.Ctx, &s, e.Data)
		}
		if err != nil {
			return fmt.Errorf("/issue search autocomplete: %w", err)
		}
	}
	if err := e.AutocompleteResult(choices); err != nil {
		return fmt.Errorf("/issue search autocomplete: answer: %w", err)
	}
	return nil
}

// itemChoices are the items query matches in the chosen repository and state, at most 25:
// `#123 · Open · <title>`, value `<repo_id>#<number>`.
func (m *Module) itemChoices(ctx context.Context, s *Settings, data discord.AutocompleteInteractionData,
) ([]discord.AutocompleteChoice, error) {
	conf, ok := pickRepo(configured(s), data.String(optRepo))
	if !ok {
		return []discord.AutocompleteChoice{}, nil
	}
	var items []Item
	var repoID int64
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	err := db.Read(ctx, m.pool, func(q db.DBTX) error {
		rows, err := listRepos(ctx, q, m.guild)
		if err != nil {
			return err
		}
		row := findRow(rows, conf.Repo)
		if row == nil || !inUse(row) {
			return nil
		}
		repoID = row.RepoID
		items, _, err = find(ctx, q, m.guild, row, searchQuery(data.String(optQuery)),
			searchStates(data.String(optState)), maxChoices, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	choices := make([]discord.AutocompleteChoice, len(items))
	for i := range items {
		choices[i] = itemChoice(repoID, &items[i])
	}
	return choices, nil
}

// itemChoice is it as a choice: its number, state and title (the text rule, no markdown: Discord
// shows a choice's name as typed) in at most 100 units, value `<repo_id>#<number>` (at most 30
// characters: 19 digits, "#" and 10).
func itemChoice(repoID int64, it *Item) discord.AutocompleteChoice {
	head := msgChoice(msgNumber(it.Number).English(), msgState(state(it)).English(), "").English()
	title := discordfmt.Cut(discordfmt.Plain(it.Title), maxChoiceName-discordfmt.Units(head), func(s string) string { return s })
	name := msgChoice(msgNumber(it.Number).English(), msgState(state(it)).English(), title).English()
	return discord.AutocompleteChoiceString{
		Name:  discordfmt.Cut(name, maxChoiceName, func(s string) string { return s }),
		Value: strconv.FormatInt(repoID, 10) + "#" + strconv.Itoa(it.Number),
	}
}

// repoChoices are the configured repositories whose key or alias contains typed (ignoring case),
// in settings order: `owner/name · alias`, value the key. A key over 100 characters, the most a
// choice's value holds, isn't offered; its alias or the key typed out still picks it. At most 10
// repositories, so within Discord's 25 choices.
func repoChoices(confs []Repository, typed string) []discord.AutocompleteChoice {
	typed = strings.ToLower(strings.TrimSpace(typed))
	choices := []discord.AutocompleteChoice{}
	for _, c := range confs {
		if len(c.Repo) > maxChoiceValue || (!strings.Contains(c.Repo, typed) && !strings.Contains(c.Alias, typed)) {
			continue
		}
		name := c.Repo
		if c.Alias != "" {
			name = msgRepoChoice(c.Repo, c.Alias).English()
		}
		choices = append(choices, discord.AutocompleteChoiceString{
			Name: discordfmt.Cut(name, maxChoiceName, func(s string) string { return s }), Value: c.Repo,
		})
	}
	return choices
}

// pickRepo is the repository typed names, by key or alias ignoring case; the first configured
// one when typed is blank. false when typed names none.
func pickRepo(confs []Repository, typed string) (Repository, bool) {
	typed = strings.ToLower(strings.TrimSpace(typed))
	if len(confs) == 0 {
		return Repository{}, false
	}
	if typed == "" {
		return confs[0], true
	}
	for _, c := range confs {
		if c.Repo == typed || (c.Alias != "" && c.Alias == typed) {
			return c, true
		}
	}
	return Repository{}, false
}

// searchQuery is the query option as searched: NULs removed (Postgres refuses them in text),
// trimmed.
func searchQuery(opt string) string { return strings.TrimSpace(strings.ReplaceAll(opt, "\x00", "")) }

// searchStates are the item states the state option selects: open by default.
func searchStates(opt string) []string {
	switch opt {
	case stateClosed:
		return []string{stateClosed}
	case searchStateAll:
		return []string{stateOpen, stateClosed}
	default:
		return []string{stateOpen}
	}
}

// inUse reports whether r's rows are read: checked (an ID stored) and in ok or renamed (§5).
func inUse(r *repoRow) bool { return r.RepoID != 0 && !r.State.failing() }

// findRow is repo's row in rows, nil when it has none yet.
func findRow(rows []repoRow, repo string) *repoRow {
	for i := range rows {
		if rows[i].Repo == repo {
			return &rows[i]
		}
	}
	return nil
}

// find is the search of query in r's items (§7), newest updated first, at most limit: a query
// that is a number (`123` or `#123`) puts that item first whatever its state; then the items in
// states whose title has every word of query as a prefix of one of its words (to_tsvector
// 'simple', language-neutral), or every item in states when query has no word. With count, the
// second result is the total of matches, else 0.
func find(ctx context.Context, q db.DBTX, guild snowflake.ID, r *repoRow, query string, states []string, limit int,
	count bool,
) ([]Item, int, error) {
	name := displayName(r.Repo, r.FullName)
	var items []Item
	p := matchParams{guild: db.ID64(guild), repo: r.Repo, states: states, limit: clamp32(limit), count: count}
	if n, ok := parseNumber(query); ok {
		ref, held, err := getRef(ctx, q, guild, r.Repo, n)
		if err != nil {
			return nil, 0, err
		}
		if held {
			items, p.skip, p.limit = append(items, ref.Item), clamp32(n), p.limit-1
		}
	}
	tsq, err := queries.New().PrefixQuery(ctx, q, query)
	if err != nil {
		return nil, 0, fmt.Errorf("search %s: words: %w", r.Repo, err)
	}
	var rows []queries.SearchItemsRow
	var total int64
	if tsq == "" {
		rows, total, err = recentMatches(ctx, q, &p)
	} else {
		rows, total, err = wordMatches(ctx, q, &p, tsq)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("search %s: %w", r.Repo, err)
	}
	for i := range rows {
		items = append(items, searchItem(name, &rows[i]))
	}
	if p.skip != 0 && count {
		total++
	}
	return items, int(min(total, math.MaxInt32)), nil
}

// matchParams are a search's: the repository, the states, the item a number query already put
// first (0 none), how many more rows to return, and whether to count the matches.
type matchParams struct {
	guild  int64
	repo   string
	states []string
	skip   int32
	limit  int32
	count  bool
}

// wordMatches are p's items whose title has every word of tsq (PrefixQuery's), and with p.count
// their total.
func wordMatches(ctx context.Context, q db.DBTX, p *matchParams, tsq string) ([]queries.SearchItemsRow, int64, error) {
	qs := queries.New()
	rows, err := qs.SearchItems(ctx, q, queries.SearchItemsParams{
		GuildID: p.guild, Repo: p.repo, States: p.states, Skip: p.skip, Query: tsq, MaxRows: p.limit,
	})
	if err != nil || !p.count {
		return rows, 0, err //nolint:wrapcheck // wrapped by find
	}
	total, err := qs.CountSearchItems(ctx, q, queries.CountSearchItemsParams{
		GuildID: p.guild, Repo: p.repo, States: p.states, Skip: p.skip, Query: tsq,
	})
	return rows, total, err //nolint:wrapcheck // wrapped by find
}

// recentMatches are p's items, a search without words, and with p.count their total.
func recentMatches(ctx context.Context, q db.DBTX, p *matchParams) ([]queries.SearchItemsRow, int64, error) {
	qs := queries.New()
	recent, err := qs.RecentItems(ctx, q, queries.RecentItemsParams{
		GuildID: p.guild, Repo: p.repo, States: p.states, Skip: p.skip, MaxRows: p.limit,
	})
	if err != nil {
		return nil, 0, err //nolint:wrapcheck // wrapped by find
	}
	rows := make([]queries.SearchItemsRow, len(recent))
	for i := range recent {
		rows[i] = queries.SearchItemsRow(recent[i])
	}
	if !p.count {
		return rows, 0, nil
	}
	total, err := qs.CountRecentItems(ctx, q, queries.CountRecentItemsParams{
		GuildID: p.guild, Repo: p.repo, States: p.states, Skip: p.skip,
	})
	return rows, total, err //nolint:wrapcheck // wrapped by find
}

// searchItem is a search row as an Item of the repository named name.
func searchItem(name string, r *queries.SearchItemsRow) Item {
	it := Item{
		Number: int(r.Number), Title: r.Title, State: r.State, StateReason: r.StateReason, IsPR: r.IsPr,
		Merged: r.Merged, Draft: r.Draft, Author: r.Author, URL: itemURL(name, int(r.Number), r.IsPr),
		Labels: r.Labels, Comments: int(r.Comments), Created: r.CreatedAt, Updated: r.UpdatedAt,
	}
	if r.ClosedAt != nil {
		it.Closed = *r.ClosedAt
	}
	return it
}

// parseNumber is query as an item number: `123` or `#123`, 1 to 2³¹−1, digits only.
func parseNumber(query string) (int, bool) {
	return number(strings.TrimPrefix(query, "#"))
}

// parseChoice is a choice's value, `<repo_id>#<number>`.
func parseChoice(v string) (int64, int, bool) {
	id, n, ok := strings.Cut(v, "#")
	if !ok || id == "" || id[0] == '0' || strings.TrimLeft(id, "0123456789") != "" {
		return 0, 0, false
	}
	repoID, err := strconv.ParseInt(id, 10, 64)
	num, okNum := number(n)
	if err != nil || !okNum {
		return 0, 0, false
	}
	return repoID, num, true
}

// number is s as an item number: digits only, no leading zero, 1 to 2³¹−1.
func number(s string) (int, bool) {
	if s == "" || s[0] == '0' || len(s) > 10 || strings.TrimLeft(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n > math.MaxInt32 {
		return 0, false
	}
	return n, true
}

// respond answers the interaction with mc.
func respond(e *handler.CommandEvent, mc discord.MessageCreate, what string) error {
	if err := e.CreateMessage(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// ephemeralText is an ephemeral answer of one message's text, in English until the module's
// i18n slice.
func ephemeralText(msg core.Msg) discord.MessageCreate {
	return discord.MessageCreate{
		Content: msg.English(), Flags: discord.MessageFlagEphemeral, AllowedMentions: &discord.AllowedMentions{},
	}
}
