package cases

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cases/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// Filter selects the cases Search returns. Every filter given must match; within a set (Targets,
// Moderators, Actions, Sources) any value does. The sets aren't capped here: a dashboard request
// carries them in its URL, which the server's 16 KiB header limit bounds (several hundred IDs).
type Filter struct {
	Targets    []snowflake.ID // the members the cases are about
	Moderators []snowflake.ID
	Actions    []string // values of Actions
	Sources    []string // values of Sources
	// Active is only timeouts whose expiry is still ahead (the database's now()). The walk starts
	// at the first case opened within ActiveWindow, since Discord ends a timeout within 28 days:
	// the bound assumes Active covers timeouts only, and must go if it ever covers temporary bans.
	Active   bool
	From, To *time.Time // opened at or after From, before To
	// Text is what the reason contains, case-insensitively: 1 to MaxText characters, "" for any
	// reason. A Text without a run of MinText letters or digits (short: "ab", "---", "a b") needs
	// Targets or a range (From and To) of at most MaxShortTextRange, else ErrTextShort.
	Text   string
	Before int // the cursor: cases numbered below it; 0 for the newest
	Limit  int // 1 to MaxSearchLimit
}

// Bounds of a Filter.
const (
	// MinText is the run of letters or digits a Text needs for the trigram index: pg_trgm makes
	// trigrams from words of them only.
	MinText = 3
	// MaxText is the longest Text, in characters.
	MaxText = 100
	// MaxShortTextRange is the longest date range a short Text may scan without a member: about
	// 27,000 cases at the most a day the ADR expects.
	MaxShortTextRange = 90 * 24 * time.Hour
	// MaxSearchLimit is the most cases a Search returns: a page of 100 and the case that tells
	// whether another page follows.
	MaxSearchLimit = maxPageSize + 1
	// ActiveWindow is how far back Active looks for running timeouts: Discord's 28 days and one
	// for the skew between the bot's clock (expiry) and the database's (opening).
	ActiveWindow = 29 * 24 * time.Hour
)

// ErrTextShort is returned for a short Text (see Filter.Text) without Targets or a range of at
// most MaxShortTextRange: the trigram index can't answer it, and the scan has no bound.
var ErrTextShort = errors.New("search text without three letters or digits in a row, and no member or short range")

// ErrUnknownAction is returned for an action that isn't one of Actions.
var ErrUnknownAction = errors.New("unknown case action")

// Actions are the actions a case may record: the cases.action column's values.
func Actions() []string {
	return []string{"warn", "note", "timeout", "untimeout", "kick", "ban", "tempban", "unban", "softban"}
}

// Sources are where a case may come from: the cases.source column's values.
func Sources() []string {
	return []string{SourceBot, SourceAntispam, SourceAudit, SourceDashboard, SourceExpiry}
}

// actionTimeout is the action Filter.Active selects.
const actionTimeout = "timeout"

// Search returns the guild's cases matching f, newest first (by number), at most f.Limit of them,
// numbered below f.Before. A date range, and Active's window, become number bounds first, the
// numbers of their earliest and latest cases through the (guild_id, created_at) index, so the scan
// stays in number order; the range's times are checked on each case too, so none outside it is
// returned (numbers follow opening times, but two cases committed out of order can swap neighbours
// by milliseconds, and a bound may then leave out the one past it). Then one index is walked in
// number order with the other filters checked on each case: the members' (Targets), the trigram
// index on the reason (a Text that isn't short), the moderators', the actions' (Actions, Active),
// else the number itself. A filter f.Check refuses is an error before any read. Run it inside
// db.Read: an unselective filter (a source, a Text that matches little) walks its index until a
// page is found or the bounds are reached.
func (s *Service) Search(ctx context.Context, q db.DBTX, guildID snowflake.ID, f Filter) ([]Case, error) {
	if err := f.Check(); err != nil {
		return nil, fmt.Errorf("search cases: %w", err)
	}
	p, ok := searchParams(guildID, f)
	if !ok {
		return []Case{}, nil
	}
	ok, err := numberBounds(ctx, q, f, &p)
	if err != nil {
		return nil, fmt.Errorf("search cases: %w", err)
	}
	if !ok || p.After >= p.Before {
		return []Case{}, nil
	}
	rows, err := runSearch(ctx, q, f, p)
	if err != nil {
		return nil, fmt.Errorf("search cases: %w", err)
	}
	out := make([]Case, 0, len(rows))
	for i := range rows {
		c, err := fromRow(rows[i])
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// numberBounds narrows p's number bounds to f's date range and Active's window; false when no
// case can be in them.
func numberBounds(ctx context.Context, q db.DBTX, f Filter, p *queries.SearchCasesParams) (bool, error) {
	qs := queries.New()
	after := func(n int32, err error, what string) (bool, error) {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil // nothing opened in it
		}
		if err != nil {
			return false, fmt.Errorf("%s: %w", what, err)
		}
		p.After = max(p.After, n)
		return true, nil
	}
	if f.From != nil {
		n, err := qs.CaseFirstNumberFrom(ctx, q, queries.CaseFirstNumberFromParams{GuildID: p.GuildID, FromAt: *f.From})
		if ok, afterErr := after(n, err, "range start"); !ok {
			return false, afterErr
		}
	}
	if f.Active {
		n, err := qs.CaseFirstNumberSince(ctx, q, queries.CaseFirstNumberSinceParams{
			GuildID: p.GuildID, WindowMicros: ActiveWindow.Microseconds(),
		})
		if ok, afterErr := after(n, err, "running timeouts' start"); !ok {
			return false, afterErr
		}
	}
	if f.To != nil {
		n, err := qs.CaseLastNumberBefore(ctx, q, queries.CaseLastNumberBeforeParams{GuildID: p.GuildID, ToAt: *f.To})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil // nothing opened before To
		}
		if err != nil {
			return false, fmt.Errorf("range end: %w", err)
		}
		if n < p.Before { // n+1 can't overflow: n is below Before's maximum
			p.Before = n + 1
		}
	}
	return true, nil
}

// runSearch runs the query whose index answers f: see Search.
func runSearch(ctx context.Context, q db.DBTX, f Filter, p queries.SearchCasesParams) ([]queries.Case, error) {
	qs := queries.New()
	switch {
	case len(f.Targets) > 0:
		return qs.SearchCasesByTarget(ctx, q, queries.SearchCasesByTargetParams{ //nolint:wrapcheck // wrapped by Search
			Targets: ids64(f.Targets), GuildID: p.GuildID, Before: p.Before, After: p.After, Moderators: p.Moderators,
			Actions: p.Actions, Sources: p.Sources, Active: p.Active, FromAt: p.FromAt, ToAt: p.ToAt, Pattern: p.Pattern,
			MaxRows: p.MaxRows,
		})
	case f.Text != "" && !shortText(f.Text):
		return qs.SearchCasesByText(ctx, q, queries.SearchCasesByTextParams{ //nolint:wrapcheck // wrapped by Search
			GuildID: p.GuildID, Pattern: *p.Pattern, Before: p.Before, After: p.After, Moderators: p.Moderators,
			Actions: p.Actions, Sources: p.Sources, Active: p.Active, FromAt: p.FromAt, ToAt: p.ToAt, MaxRows: p.MaxRows,
		})
	case len(p.Moderators) > 0:
		return qs.SearchCasesByModerator(ctx, q, queries.SearchCasesByModeratorParams{ //nolint:wrapcheck // wrapped by Search
			Moderators: p.Moderators, GuildID: p.GuildID, Before: p.Before, After: p.After, Actions: p.Actions,
			Sources: p.Sources, Active: p.Active, FromAt: p.FromAt, ToAt: p.ToAt, Pattern: p.Pattern, MaxRows: p.MaxRows,
		})
	case len(p.Actions) > 0:
		return qs.SearchCasesByAction(ctx, q, queries.SearchCasesByActionParams{ //nolint:wrapcheck // wrapped by Search
			Actions: p.Actions, GuildID: p.GuildID, Before: p.Before, After: p.After, Sources: p.Sources,
			Active: p.Active, FromAt: p.FromAt, ToAt: p.ToAt, Pattern: p.Pattern, MaxRows: p.MaxRows,
		})
	default:
		return qs.SearchCases(ctx, q, p) //nolint:wrapcheck // wrapped by Search
	}
}

// Check refuses a filter Search can't run: a bad limit or cursor, an unknown action or source, a
// Text that is too long, or short without a member or a short range (ErrTextShort). It reads
// nothing, so a caller can check before opening a transaction.
func (f Filter) Check() error {
	if f.Limit < 1 || f.Limit > MaxSearchLimit {
		return fmt.Errorf("limit %d out of range", f.Limit)
	}
	if f.Before < 0 {
		return fmt.Errorf("cursor %d below zero", f.Before)
	}
	for _, a := range f.Actions {
		if !slices.Contains(Actions(), a) {
			return fmt.Errorf("action %q: %w", a, ErrUnknownAction)
		}
	}
	for _, src := range f.Sources {
		if err := checkSource(src); err != nil {
			return err
		}
	}
	if n := utf8.RuneCountInString(f.Text); n > MaxText {
		return fmt.Errorf("text of %d characters, over %d", n, MaxText)
	}
	if f.Text != "" && shortText(f.Text) && len(f.Targets) == 0 &&
		(f.From == nil || f.To == nil || f.To.Sub(*f.From) > MaxShortTextRange) {
		return ErrTextShort
	}
	return nil
}

// shortText reports whether s has no run of MinText letters or digits, of which pg_trgm makes the
// trigrams the index can look up.
func shortText(s string) bool {
	run := 0
	for _, c := range s {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			run = 0
			continue
		}
		run++
		if run >= MinText {
			return false
		}
	}
	return true
}

// searchParams are f's query parameters, without the number bounds of the date range and Active;
// false when nothing can match (Active with Actions that leave out timeouts, a cursor at the first
// case).
func searchParams(guildID snowflake.ID, f Filter) (queries.SearchCasesParams, bool) {
	actions := unique(f.Actions)
	if f.Active {
		if len(actions) > 0 && !slices.Contains(actions, actionTimeout) {
			return queries.SearchCasesParams{}, false
		}
		actions = []string{actionTimeout}
	}
	// A case number fits an INTEGER, so math.MaxInt32 bounds every one but that last number, which
	// two billion cases would take.
	before := int32(math.MaxInt32)
	if f.Before > 0 {
		if f.Before == 1 {
			return queries.SearchCasesParams{}, false
		}
		before = int32(min(f.Before, math.MaxInt32))
	}
	p := queries.SearchCasesParams{
		GuildID: db.ID64(guildID), Before: before, After: 1, Moderators: ids64(f.Moderators), Actions: actions,
		Sources: unique(f.Sources), Active: f.Active, FromAt: f.From, ToAt: f.To,
		MaxRows: int32(f.Limit), //nolint:gosec // at most MaxSearchLimit
	}
	if f.Text != "" {
		pattern := "%" + escapeLike(f.Text) + "%"
		p.Pattern = &pattern
	}
	return p, true
}

// escapeLike escapes ILIKE's wildcards (% and _) and its escape character (\) in s.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// ids64 converts ids for the database, each once; nil for none, which the queries read as no
// filter.
func ids64(ids []snowflake.ID) []int64 {
	if len(ids) == 0 {
		return nil
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		out = append(out, db.ID64(id))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// unique is vs, each once; nil for none, which the queries read as no filter.
func unique(vs []string) []string {
	if len(vs) == 0 {
		return nil
	}
	out := slices.Clone(vs)
	slices.Sort(out)
	return slices.Compact(out)
}
