package modlog

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"
	"unicode"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// People's member history for the dashboard (ADR 0013 §7): the search over people who left, and
// a person's profile with their timeline.

// caseFinder finds the cases behind kicks, bans and unbans (cases.Service).
type caseFinder interface {
	Search(ctx context.Context, q db.DBTX, guildID snowflake.ID, f cases.Filter) ([]cases.Case, error)
}

// departedMin is the shortest run of letters or digits the folded search text must hold: the
// trigram index's minimum (cases.MinText, as the case search's shortText).
const departedMin = 3

// Departed finds people by the names member_events recorded: the member search's tier for people
// who left (the dashboard's Departed). Names are matched as the member search matches members'
// (extmatch.Normalize on both sides), through the trigram index on names_folded.
type Departed struct {
	guildID snowflake.ID
	read    reader
}

// NewDeparted returns the search over guildID's recorded names, each read run through read
// (db.Read on the pool).
func NewDeparted(guildID snowflake.ID, read func(ctx context.Context, fn func(q db.DBTX) error) error) *Departed {
	return &Departed{guildID: guildID, read: read}
}

// Search returns up to limit people whose recorded names contain q, folded, one per person,
// those matched most recently first, each named by their newest names and marked Left (the
// caller drops anyone in the member cache). A q without a run of three letters or digits once
// folded finds no one: pg_trgm makes no trigram of it, and the index would be read whole.
func (d *Departed) Search(ctx context.Context, q string, limit int) ([]people.Person, error) {
	folded := extmatch.Normalize(q)
	if !hasRun(folded, departedMin) || limit <= 0 {
		return []people.Person{}, nil
	}
	var rows []departedRow
	if err := d.read(ctx, func(tx db.DBTX) error {
		var err error
		rows, err = searchDeparted(ctx, tx, d.guildID, folded, int32(min(limit, webapi.MaxLimit))) //nolint:gosec // at most MaxLimit
		return err
	}); err != nil {
		return nil, fmt.Errorf("search people who left: %w", err)
	}
	out := make([]people.Person, 0, len(rows))
	for _, r := range rows {
		out = append(out, recorded(r.userID, person{Names: r.names, Avatar: r.avatar}))
	}
	return out, nil
}

// hasRun reports whether s holds n letters or digits in a row.
func hasRun(s string, n int) bool {
	run := 0
	for _, c := range s {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			run = 0
			continue
		}
		run++
		if run >= n {
			return true
		}
	}
	return false
}

// Last returns a person's newest recorded names, marked Left; false when no row names them.
func (d *Departed) Last(ctx context.Context, userID snowflake.ID) (people.Person, bool, error) {
	var (
		who   person
		found bool
	)
	if err := d.read(ctx, func(tx db.DBTX) error {
		var err error
		who, found, err = lastNames(ctx, tx, d.guildID, userID)
		return err
	}); err != nil {
		return people.Person{}, false, fmt.Errorf("names of %d: %w", userID, err)
	}
	if !found {
		return people.Person{}, false, nil
	}
	return recorded(userID, who), true, nil
}

// recorded is a person as member_events named them: the name the server showed (nickname,
// display name, username) and their user avatar.
func recorded(userID snowflake.ID, who person) people.Person {
	p := people.Person{ID: userID, Name: who.Names.Username, Left: true}
	for _, n := range []*string{who.Names.GlobalName, who.Names.Nick} {
		if n != nil && *n != "" {
			p.Name = *n
		}
	}
	if who.Avatar != nil && *who.Avatar != "" {
		p.Avatar = fmt.Sprintf("avatars/%d/%s", userID, *who.Avatar)
	}
	return p
}

// caseWindow is how far apart a kick, ban or unban and the bot's case for it may be (the same
// 60 s as MemberTimeline's between a leave and the kick or ban that caused it).
const caseWindow = 60 * time.Second

// caseActions are the case actions that may stand behind an event of kind: a softban is a ban
// and an unban; nil for kinds no case stands behind.
func caseActions(kind string) []string {
	switch kind {
	case EventKicked:
		return []string{"kick"}
	case EventBanned:
		return []string{"ban", "tempban", "softban"}
	case EventUnbanned:
		return []string{"unban", "softban"}
	default:
		return nil
	}
}

// profileQuery is what GET /people/{id} asks for: whose profile, below which event, how many.
type profileQuery struct {
	userID snowflake.ID
	after  *timelineCursor // nil: from the newest
	limit  int
}

// parseProfile reads GET /people/{id}'s path and parameters: an {id} that isn't a user ID is 404.
func parseProfile(r *http.Request) (profileQuery, error) {
	userID, err := idParam(r.PathValue("id"), "id")
	if err != nil {
		return profileQuery{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	q, err := params(r, nil, "before", "limit")
	if err != nil {
		return profileQuery{}, err
	}
	p := profileQuery{userID: userID}
	if v, ok := q["before"]; ok {
		var c timelineCursor
		if decodeErr := webapi.DecodeCursor(v[0], &c); decodeErr != nil {
			return profileQuery{}, decodeErr //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		p.after = &c
	}
	if p.limit, err = webapi.Limit(r); err != nil {
		return profileQuery{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return p, nil
}

// profileRows is what one profile reads from the database.
type profileRows struct {
	rows   []timelineRow // at most the page
	more   bool          // another page follows
	last   person        // the newest recorded names
	named  bool          // last holds them
	linked map[int64]int // case numbers by row id
	member bool          // member_events records them in the server once
}

// readProfile reads p's page of history, the person's newest names, whether they were ever in the
// server and the cases behind the page's kicks, bans and unbans, in one bounded read.
func (s *Module) readProfile(ctx context.Context, p profileQuery) (profileRows, error) {
	var out profileRows
	err := s.pages.Read(ctx, func(tx db.DBTX) error {
		var err error
		if out.rows, err = memberTimeline(ctx, tx, s.pages.GuildID, p.userID, p.after, int32(p.limit+1)); err != nil { //nolint:gosec // at most MaxLimit+1
			return err
		}
		if out.more = len(out.rows) > p.limit; out.more {
			out.rows = out.rows[:p.limit]
		}
		if out.last, out.named, err = lastNames(ctx, tx, s.pages.GuildID, p.userID); err != nil {
			return err
		}
		if out.member, err = wasMember(ctx, tx, s.pages.GuildID, p.userID); err != nil {
			return err
		}
		out.linked, err = s.caseLinks(ctx, tx, p.userID, out.rows)
		return err
	})
	if err != nil {
		return profileRows{}, fmt.Errorf("profile of %d: %w", p.userID, err)
	}
	return out, nil
}

// profile answers GET /people/{id}: the person, whether they are in the server, and a page of
// their member history with the cases behind its kicks, bans and unbans.
func (s *Module) profile(r *http.Request) (Profile, error) {
	p, err := parseProfile(r)
	if err != nil {
		return Profile{}, err
	}
	ctx := r.Context()
	read, err := s.readProfile(ctx, p)
	if err != nil {
		return Profile{}, err
	}
	out := Profile{CreatedAt: p.userID.Time().UTC(), Events: EventPage{Items: make([]MemberEvent, 0, len(read.rows))}}
	if read.more {
		lastRow := read.rows[len(read.rows)-1]
		out.Events.Next = webapi.Cursor(timelineCursor{At: lastRow.eventAt, ID: lastRow.id})
	}
	ids := []snowflake.ID{p.userID}
	for i := range read.rows {
		e := timelineEvent(&read.rows[i])
		if n, ok := read.linked[read.rows[i].id]; ok {
			e.Case = &n
		}
		if e.ModeratorID != nil && !slices.Contains(ids, *e.ModeratorID) {
			ids = append(ids, *e.ModeratorID)
		}
		out.Events.Items = append(out.Events.Items, e)
	}
	var hints map[snowflake.ID]people.Person
	if read.named {
		hints = map[snowflake.ID]people.Person{p.userID: recorded(p.userID, read.last)}
	}
	names := s.pages.People.Resolve(ctx, ids, hints)
	out.Person = names[p.userID]
	out.Person.ID = p.userID
	if m, ok := s.caches.Member(s.pages.GuildID, p.userID); ok {
		out.InServer, out.JoinedAt = true, m.JoinedAt
	}
	out.Person.Left = !out.InServer
	// Not told apart from a member the cache hasn't loaded yet (while it chunks after a start):
	// the client exposes no signal for a finished member request.
	out.Left = !out.InServer && read.member
	delete(names, p.userID)
	out.People = names
	return out, nil
}

// timelineEvent is row on the wire.
func timelineEvent(row *timelineRow) MemberEvent {
	e := MemberEvent{ID: row.id, Kind: row.kind, At: row.eventAt, Names: wireNames(row.names), Reason: row.reason}
	if row.moderatorID != 0 {
		moderator := row.moderatorID
		e.ModeratorID = &moderator
	}
	if row.before != nil {
		b := wireNames(*row.before)
		e.Before = &b
	}
	if row.kind == EventJoined {
		e.Rejoin = row.flags&discord.MemberFlagDidRejoin != 0
		e.Bypass = row.flags&discord.MemberFlagBypassesVerification != 0
		e.Pending = row.pending
	}
	return e
}

// wireNames is n on the wire.
func wireNames(n memberNames) MemberNames {
	return MemberNames(n)
}

// caseLinks finds the bot's case behind each kick, ban and unban of rows: the nearest case of the person with a matching action opened within
// caseWindow, by row id. One search over the page's span, on the cases' target index.
func (s *Module) caseLinks(ctx context.Context, tx db.DBTX, userID snowflake.ID, rows []timelineRow) (map[int64]int, error) {
	var from, to time.Time
	for i := range rows {
		e := timelineEvent(&rows[i])
		if caseActions(e.Kind) == nil {
			continue
		}
		if from.IsZero() || e.At.Before(from) {
			from = e.At
		}
		if e.At.After(to) {
			to = e.At
		}
	}
	out := map[int64]int{}
	if from.IsZero() {
		return out, nil
	}
	from, to = from.Add(-caseWindow), to.Add(caseWindow+time.Microsecond) // To is exclusive
	found, err := s.pages.Cases.Search(ctx, tx, s.pages.GuildID, cases.Filter{
		Targets: []snowflake.ID{userID}, Actions: []string{"kick", "ban", "tempban", "softban", "unban"},
		From: &from, To: &to, Limit: cases.MaxSearchLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("cases of %d: %w", userID, err)
	}
	for i := range rows {
		e := timelineEvent(&rows[i])
		best, bestGap := 0, caseWindow+1
		for j := range found {
			c := &found[j]
			gap := c.CreatedAt.Sub(e.At).Abs()
			if gap <= caseWindow && gap < bestGap && slices.Contains(caseActions(e.Kind), c.Action) {
				best, bestGap = c.Number, gap
			}
		}
		if best != 0 {
			out[rows[i].id] = best
		}
	}
	return out, nil
}
