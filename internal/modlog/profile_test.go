package modlog

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/cases/casestest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Users of the profile tests (the harness's authorID is the person most tests look at).
const (
	otherUser = snowflake.ID(1215000000000000030)
	thirdUser = snowflake.ID(1215000000000000031)
	ghostUser = snowflake.ID(1215000000000000032)
)

// readOn is db.Read on pool.
func readOn(pool *pgxpool.Pool) func(context.Context, func(db.DBTX) error) error {
	return func(ctx context.Context, fn func(db.DBTX) error) error { return db.Read(ctx, pool, fn) }
}

// addEvent writes a member_events row for user in the test guild (guild 0: that guild).
func addEvent(tb testing.TB, pool *pgxpool.Pool, e memberEvent) {
	tb.Helper()
	if e.GuildID == 0 {
		e.GuildID = guildID
	}
	if err := insertMemberEvent(tb.Context(), pool, e); err != nil {
		tb.Fatal(err)
	}
}

func TestDepartedSearch(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return base.Add(time.Duration(h) * time.Hour) }
	// authorID: an accented display name. otherUser: renamed from bobby_old to robert, so their
	// newest names are robert's. thirdUser: a nickname over their username. ghostUser: only a ban
	// whose target nobody knew (no username). A user of another server matches every search.
	addEvent(t, pool, memberEvent{UserID: authorID, Kind: EventLeft, Names: memberNames{Username: "owner", GlobalName: strPtr("Café Owner")}, Avatar: strPtr("hash1"), EventAt: at(1)})
	addEvent(t, pool, memberEvent{UserID: otherUser, Kind: EventJoined, Names: memberNames{Username: "bobby_old"}, EventAt: at(2)})
	addEvent(t, pool, memberEvent{
		UserID: otherUser, Kind: EventRenamed, Names: memberNames{Username: "robert"}, Before: &memberNames{Username: "bobby_old"},
		EventAt: at(3),
	})
	addEvent(t, pool, memberEvent{UserID: thirdUser, Kind: EventLeft, Names: memberNames{Username: "thirduser", Nick: strPtr("Cafeteria")}, EventAt: at(4)})
	addEvent(t, pool, memberEvent{UserID: ghostUser, Kind: EventBanned, ModeratorID: moderatorID, AuditEntryID: 99, EventAt: at(5)})
	addEvent(t, pool, memberEvent{GuildID: guildID + 1, UserID: 77, Kind: EventLeft, Names: memberNames{Username: "cafe bobby"}, EventAt: at(6)})

	d := NewDeparted(guildID, readOn(pool))
	owner := people.Person{ID: authorID, Name: "Café Owner", Avatar: "avatars/1215000000000000020/hash1", Left: true}
	robert := people.Person{ID: otherUser, Name: "robert", Left: true}
	cafeteria := people.Person{ID: thirdUser, Name: "Cafeteria", Left: true}
	tests := []struct {
		q     string
		limit int
		want  []people.Person
	}{
		{"cafe", 25, []people.Person{cafeteria, owner}},             // accents folded; newest match first
		{"CAFÉ", 25, []people.Person{cafeteria, owner}},             // case and accents on q too
		{"caf", 25, []people.Person{cafeteria, owner}},              // three characters
		{"ca", 25, []people.Person{}},                               // under three: no one
		{"é_a", 25, []people.Person{}},                              // "e a" once folded: no run of three
		{"a b", 25, []people.Person{}},                              // three characters, no run of three: no index scan
		{"ca fe", 25, []people.Person{}},                            // no run of three letters
		{"100", 25, []people.Person{}},                              // three digits search, matching nothing
		{"cafe", 1, []people.Person{cafeteria}},                     // the limit
		{"bobby", 25, []people.Person{robert}},                      // an old name finds them, named by their newest
		{"bobby old", 25, []people.Person{robert}},                  // punctuation folds to a space, as Normalize does
		{"robert", 25, []people.Person{robert}},                     // one person once
		{"100%", 25, []people.Person{}},                             // no letters past three: nothing
		{"owner caf", 25, []people.Person{owner}},                   // across the names, as the search tier joins them
		{"thirduser", 25, []people.Person{cafeteria}},               // a username under a nickname
		{"nobody here", 25, []people.Person{}},                      // no match
		{"moderator ban", 25, []people.Person{}},                    // the nameless row names no one
		{"cafe bobby", 25, []people.Person{}},                       // the other server's row stays unread
		{"\u200bcafe\u200b", 25, []people.Person{cafeteria, owner}}, // format characters dropped
	}
	for _, tt := range tests {
		got, err := d.Search(t.Context(), tt.q, tt.limit)
		if err != nil {
			t.Fatalf("Search(%q): %v", tt.q, err)
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Search(%q, %d) = %+v, want %+v", tt.q, tt.limit, got, tt.want)
		}
	}

	for _, tt := range []struct {
		id   snowflake.ID
		want people.Person
		ok   bool
	}{
		{authorID, owner, true},
		{otherUser, robert, true},
		{ghostUser, people.Person{}, false}, // only a row without names
		{snowflake.ID(1215000000000000099), people.Person{}, false},
	} {
		got, ok, err := d.Last(t.Context(), tt.id)
		if err != nil || ok != tt.ok || got != tt.want {
			t.Errorf("Last(%d) = %+v, %v, %v; want %+v, %v", tt.id, got, ok, err, tt.want, tt.ok)
		}
	}
}

// TestDepartedFoldedBackfill checks the backfill of rows recorded before migration 00023: their
// names_folded, NULL until written, is written in batches by the purge job with
// extmatch.Normalize, so accented and Cyrillic names are found by the same words as new rows,
// accented or not.
func TestDepartedFoldedBackfill(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	type row struct {
		user  snowflake.ID
		names memberNames
	}
	rows := []row{
		{authorID, memberNames{Username: "old.Row_Name", Nick: strPtr("ＷＩＤＥ")}},
		{otherUser, memberNames{Username: "cafe_owner", GlobalName: strPtr("Café")}},
		{thirdUser, memberNames{Username: "andrey", GlobalName: strPtr("Андрей Королёв")}},
		{ghostUser, memberNames{Username: "strasse", Nick: strPtr("Straße")}},
	}
	for i, r := range rows {
		addEvent(t, pool, memberEvent{UserID: r.user, Kind: EventLeft, Names: r.names, EventAt: clock().Add(time.Duration(i) * time.Second)})
	}
	// As migration 00023 leaves the rows recorded before it.
	if _, err := pool.Exec(t.Context(), `UPDATE member_events SET names_folded = NULL`); err != nil {
		t.Fatal(err)
	}
	d := NewDeparted(guildID, readOn(pool))
	if got, err := d.Search(t.Context(), "row name", 25); err != nil || len(got) != 0 {
		t.Fatalf("before the backfill: %v, %v", got, err)
	}
	m, _ := profileModule(t, pool, &fakeCases{}, &fakeNamer{})
	m.batch = 3 // two batches for four rows
	if err := m.purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM member_events WHERE names_folded IS NULL`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows left unfolded, %v", left, err)
	}
	for _, tt := range []struct {
		q    string
		want snowflake.ID
	}{
		{"row name", authorID},
		{"old row", authorID},
		{"wide", authorID},
		{"café", otherUser},
		{"cafe", otherUser},
		{"CAFÉ", otherUser},
		{"андрей", thirdUser},
		{"Андрей", thirdUser},
		{"королёв", thirdUser},
		{"королев", thirdUser},
		{"андре", thirdUser},
		{"ёв", 0},
		{"лёв", thirdUser},
		{"straße", ghostUser},
		{"STRASSE", ghostUser},
		{"stras", ghostUser},
	} {
		got, err := d.Search(t.Context(), tt.q, 25)
		if err != nil {
			t.Fatalf("Search(%q): %v", tt.q, err)
		}
		var ids []snowflake.ID
		for _, p := range got {
			ids = append(ids, p.ID)
		}
		if want := []snowflake.ID{tt.want}; tt.want == 0 && len(ids) != 0 || tt.want != 0 && !slices.Equal(ids, want) {
			t.Errorf("Search(%q) after the backfill = %v, want %v", tt.q, ids, tt.want)
		}
	}
	// A row written after the backfill keeps what insert wrote; a second run finds nothing to do.
	var folded string
	if err := pool.QueryRow(t.Context(), `SELECT names_folded FROM member_events WHERE user_id = $1`, db.ID64(thirdUser)).Scan(&folded); err != nil {
		t.Fatal(err)
	}
	if want := rows[2].names.folded(); folded != want {
		t.Errorf("backfilled %q, want %q as insert writes", folded, want)
	}
	if n, err := foldNamesBatch(t.Context(), pool, 10); err != nil || n != 0 {
		t.Errorf("second run: %d, %v", n, err)
	}
}

// fakeCases returns its cases from Search, recording the filters.
type fakeCases struct {
	found []cases.Case
	err   error

	mu      sync.Mutex
	filters []cases.Filter
}

func (f *fakeCases) Search(_ context.Context, _ db.DBTX, _ snowflake.ID, fl cases.Filter) ([]cases.Case, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters = append(f.filters, fl)
	return f.found, f.err
}

// searches are the filters Search was called with.
func (f *fakeCases) searches() []cases.Filter {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.filters)
}

// profileModule is the module with its section on pool, cases from cs, names from n, and the
// client whose caches it reads.
func profileModule(tb testing.TB, pool *pgxpool.Pool, cs caseFinder, n namer) (*Module, *bot.Client) {
	tb.Helper()
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	log := slog.New(slog.DiscardHandler)
	m := New(core.Fixed(baseConfig().Channels.in(DefaultSettings())), baseConfig().Channels.shared(), pool,
		logpost.New(r, clock, log), c.Caches, c, nativeCases(false), clock, Pages{GuildID: guildID, Read: readOn(pool), People: n, Cases: cs}, CopyConfig{DB: pool}, log)
	return m, c
}

// getProfile sends GET /people/{id}?query to m's section.
func getProfile(tb testing.TB, m *Module, id, query string) (Profile, error) {
	tb.Helper()
	sec, err := webapi.Collect(m)
	if err != nil {
		tb.Fatal(err)
	}
	for _, e := range sec.Endpoints {
		if e.Method != http.MethodGet || e.Path != PathPerson {
			continue
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(webapi.WithViewer(tb.Context(), webapi.Viewer{UserID: moderatorID}),
			http.MethodGet, "/api/m/modlog/people/"+id+"?"+query, nil)
		req.SetPathValue("id", id)
		if err := e.Serve(w, req); err != nil {
			return Profile{}, err
		}
		var p Profile
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			tb.Fatalf("decode %s: %v", w.Body, err)
		}
		return p, nil
	}
	tb.Fatal("no GET " + PathPerson)
	return Profile{}, errors.New("unreachable")
}

// brief is an event as the merge tests compare it.
type brief struct {
	Kind      string
	At        time.Time
	Moderator snowflake.ID
	Reason    string
	Case      int
}

func briefs(events []MemberEvent) []brief {
	out := make([]brief, 0, len(events))
	for _, e := range events {
		b := brief{Kind: e.Kind, At: e.At.UTC()}
		if e.ModeratorID != nil {
			b.Moderator = *e.ModeratorID
		}
		if e.Reason != nil {
			b.Reason = *e.Reason
		}
		if e.Case != nil {
			b.Case = *e.Case
		}
		out = append(out, b)
	}
	return out
}

// TestProfileMerge checks the timeline's merge of a leave with the kick or ban that caused it
// (ADR 0013 §7, the member-api amendment): kicks and bans come as themselves at their own time,
// and each hides at most one leave, the nearest within 60 s; in either order, past 60 s, a ban of
// someone who wasn't a member, a kick and a later ban near one leave, a second leave after a
// rejoin, a softban's ban, unban and leave within a second; the same on pages of every size, so
// a page boundary never splits a pair, shows one twice or reorders it.
func TestProfileMerge(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	m, _ := profileModule(t, pool, &fakeCases{}, &fakeNamer{})
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	at := func(mins int, secs float64) time.Time {
		return base.Add(time.Duration(mins)*time.Minute + time.Duration(secs*float64(time.Second)))
	}
	names := memberNames{Username: authorName}
	entry := snowflake.ID(500)
	audit := func(user snowflake.ID, kind string, when time.Time, reason string) memberEvent {
		entry++
		return memberEvent{UserID: user, Kind: kind, ModeratorID: moderatorID, AuditEntryID: entry, Reason: strPtr(reason), EventAt: when}
	}
	joined := func(user snowflake.ID, when time.Time) memberEvent {
		return memberEvent{UserID: user, Kind: EventJoined, Names: names, EventAt: when}
	}
	left := func(user snowflake.ID, when time.Time) memberEvent {
		return memberEvent{UserID: user, Kind: EventLeft, Names: names, EventAt: when}
	}
	mod := func(kind string, when time.Time, reason string) brief {
		return brief{Kind: kind, At: when, Moderator: moderatorID, Reason: reason}
	}
	// Each scenario is its own person, events oldest first (inserted in that order), want newest
	// first.
	scenarios := []struct {
		name   string
		user   snowflake.ID
		events func(u snowflake.ID) []memberEvent
		want   []brief
	}{
		{
			// A kick whose entry came before the leave (5 s); a ban after the leave (50 s); a leave
			// and a kick 61 s apart (not merged); a ban of someone not in the server; an unban.
			// Another person's leave beside the last ban: no pair across people.
			name: "mixed", user: authorID,
			events: func(u snowflake.ID) []memberEvent {
				return []memberEvent{
					joined(u, at(0, 0)),
					audit(u, EventKicked, at(10, 0), "kicked"), left(u, at(10, 5)),
					joined(u, at(20, 0)),
					left(u, at(30, 0)), audit(u, EventBanned, at(30, 50), "banned"),
					audit(u, EventUnbanned, at(40, 0), "unbanned"),
					joined(u, at(50, 0)),
					left(u, at(60, 0)), audit(u, EventKicked, at(61, 1), "late"),
					audit(u, EventBanned, at(70, 0), "never a member"),
					left(otherUser, at(70, 10)),
				}
			},
			want: []brief{
				mod(EventBanned, at(70, 0), "never a member"),
				mod(EventKicked, at(61, 1), "late"),
				{Kind: EventLeft, At: at(60, 0)},
				{Kind: EventJoined, At: at(50, 0)},
				mod(EventUnbanned, at(40, 0), "unbanned"),
				mod(EventBanned, at(30, 50), "banned"),
				{Kind: EventJoined, At: at(20, 0)},
				mod(EventKicked, at(10, 0), "kicked"),
				{Kind: EventJoined, At: at(0, 0)},
			},
		},
		{
			// Kick at T, leave at T+1 s, ban at T+30 s: both audit rows show, the one leave hidden.
			name: "kick then ban near one leave", user: thirdUser,
			events: func(u snowflake.ID) []memberEvent {
				return []memberEvent{
					joined(u, at(0, 0)),
					audit(u, EventKicked, at(5, 0), "kick"), left(u, at(5, 1)),
					audit(u, EventBanned, at(5, 30), "ban"),
				}
			},
			want: []brief{
				mod(EventBanned, at(5, 30), "ban"),
				mod(EventKicked, at(5, 0), "kick"),
				{Kind: EventJoined, At: at(0, 0)},
			},
		},
		{
			// Kick T, leave T+1, rejoin T+20, leave T+40: the kick shows once, the second leave as
			// itself.
			name: "rejoin and leave after a kick", user: ghostUser,
			events: func(u snowflake.ID) []memberEvent {
				return []memberEvent{
					joined(u, at(0, 0)),
					audit(u, EventKicked, at(5, 0), "kick"), left(u, at(5, 1)),
					joined(u, at(5, 20)), left(u, at(5, 40)),
				}
			},
			want: []brief{
				{Kind: EventLeft, At: at(5, 40)},
				{Kind: EventJoined, At: at(5, 20)},
				mod(EventKicked, at(5, 0), "kick"),
				{Kind: EventJoined, At: at(0, 0)},
			},
		},
		{
			// A softban: ban T, unban T+0.2 s, leave T+0.4 s: Banned before Unbanned.
			name: "softban", user: snowflake.ID(1215000000000000033),
			events: func(u snowflake.ID) []memberEvent {
				return []memberEvent{
					joined(u, at(0, 0)),
					audit(u, EventBanned, at(5, 0), "softban"),
					audit(u, EventUnbanned, at(5, 0.2), "softban"),
					left(u, at(5, 0.4)),
				}
			},
			want: []brief{
				mod(EventUnbanned, at(5, 0.2), "softban"),
				mod(EventBanned, at(5, 0), "softban"),
				{Kind: EventJoined, At: at(0, 0)},
			},
		},
		{
			// Two leaves within 60 s of one kick: only the nearest is hidden.
			name: "two leaves near one kick", user: snowflake.ID(1215000000000000034),
			events: func(u snowflake.ID) []memberEvent {
				return []memberEvent{
					joined(u, at(0, 0)),
					left(u, at(4, 30)), joined(u, at(4, 40)),
					audit(u, EventKicked, at(5, 0), "kick"), left(u, at(5, 2)),
				}
			},
			want: []brief{
				mod(EventKicked, at(5, 0), "kick"),
				{Kind: EventJoined, At: at(4, 40)},
				{Kind: EventLeft, At: at(4, 30)},
				{Kind: EventJoined, At: at(0, 0)},
			},
		},
	}
	for _, sc := range scenarios {
		for _, e := range sc.events(sc.user) {
			addEvent(t, pool, e)
		}
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			p, err := getProfile(t, m, sc.user.String(), "")
			if err != nil {
				t.Fatal(err)
			}
			if got := briefs(p.Events.Items); !reflect.DeepEqual(got, sc.want) {
				t.Errorf("timeline:\n got %+v\nwant %+v", got, sc.want)
			}
			if p.Events.Next != "" {
				t.Errorf("next %q on the only page", p.Events.Next)
			}
			// Pages of every size: the pages joined are the one-page timeline, each pair once.
			for limit := 1; limit <= len(sc.want); limit++ {
				var got []brief
				cursor := ""
				for pages := 0; ; pages++ {
					if pages > len(sc.want) {
						t.Fatalf("limit %d: no last page", limit)
					}
					q := "limit=" + strconv.Itoa(limit)
					if cursor != "" {
						q += "&before=" + cursor
					}
					p, err := getProfile(t, m, sc.user.String(), q)
					if err != nil {
						t.Fatalf("limit %d: %v", limit, err)
					}
					if len(p.Events.Items) > limit {
						t.Fatalf("limit %d: %d events", limit, len(p.Events.Items))
					}
					got = append(got, briefs(p.Events.Items)...)
					if cursor = p.Events.Next; cursor == "" {
						break
					}
				}
				if !reflect.DeepEqual(got, sc.want) {
					t.Errorf("limit %d, pages joined:\n got %+v\nwant %+v", limit, got, sc.want)
				}
			}
		})
	}
}

// TestProfileCases checks the case behind each kick, ban and unban, on the real cases search: the
// nearest case of the person with a matching action within 60 s (a softban for a ban and its
// unban), none past 60 s, none of another action or another person.
func TestProfileCases(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	cs := cases.NewService(pool, core.Fixed(core.Shared{}), nil, nil, clock, slog.New(slog.DiscardHandler))
	// Cases are opened and aged in one transaction, so now() is one instant: ago is how long
	// before now. Separate statements would each age from a later now() and blur the 1 s margins.
	tx, beginErr := pool.Begin(ctx)
	if beginErr != nil {
		t.Fatal(beginErr)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	open := func(action string, target snowflake.ID, ago time.Duration) int {
		c, err := cs.Create(ctx, tx, cases.New{GuildID: guildID, Action: action, TargetID: target, ModeratorID: moderatorID})
		if err != nil {
			t.Fatal(err)
		}
		casestest.Age(t, tx, c.ID, ago, nil)
		return c.Number
	}
	h := time.Hour
	kick := open("kick", authorID, 5*h+3*time.Second)       // 3 s before the kick at 5 h
	_ = open("warn", authorID, 4*h)                         // another action beside the ban
	_ = open("ban", otherUser, 4*h)                         // another person's ban
	far := open("ban", authorID, 4*h+90*time.Second)        // 90 s from the ban: too far
	softban := open("softban", authorID, 4*h-2*time.Second) // 2 s after the ban
	_ = open("ban", authorID, 3*h+30*time.Second)           // a ban case 30 s from the unban: wrong action
	_ = open("kick", authorID, 2*h+61*time.Second)          // 61 s from the last kick: too far
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// The kick's leave comes 2 s after the kick's entry; the softban's ban and unban 1 s apart.
	entry := snowflake.ID(700)
	audit := func(kind string, ago time.Duration) memberEvent {
		entry++
		return memberEvent{UserID: authorID, Kind: kind, ModeratorID: moderatorID, AuditEntryID: entry, EventAt: now.Add(-ago)}
	}
	for _, e := range []memberEvent{
		audit(EventKicked, 5*h),
		{UserID: authorID, Kind: EventLeft, Names: memberNames{Username: authorName}, EventAt: now.Add(-5*h + 2*time.Second)},
		audit(EventBanned, 4*h),
		audit(EventUnbanned, 4*h-time.Second),
		audit(EventUnbanned, 3*h), // a plain unban with no unban case
		audit(EventKicked, 2*h),   // a kick whose only case is 61 s off
	} {
		addEvent(t, pool, e)
	}
	m, _ := profileModule(t, pool, cs, &fakeNamer{})
	p, err := getProfile(t, m, authorID.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]int, 0, len(p.Events.Items))
	for _, e := range p.Events.Items {
		n := 0
		if e.Case != nil {
			n = *e.Case
		}
		got = append(got, n)
	}
	// Newest first: the late kick, the plain unban, the softban's unban and ban, the kick (its
	// leave merged).
	if want := []int{0, 0, softban, softban, kick}; !reflect.DeepEqual(got, want) {
		t.Errorf("cases %v, want %v (kick %d, softban %d, far ban %d)", got, want, kick, softban, far)
	}
}

// TestProfile checks the rest of the profile: the person and the people on the page, a member's
// join date, a joined event's flags, a rename's names before, an unknown ID, the cases search's
// filter and errors.
func TestProfile(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	flags := discord.MemberFlagDidRejoin | discord.MemberFlagBypassesVerification
	addEvent(t, pool, memberEvent{UserID: authorID, Kind: EventJoined, Names: memberNames{Username: authorName}, Flags: &flags, Pending: boolPtr(true), EventAt: base})
	addEvent(t, pool, memberEvent{
		UserID: authorID, Kind: EventRenamed, Names: memberNames{Username: authorName, Nick: strPtr("Nick")},
		Before: &memberNames{Username: authorName}, Avatar: strPtr("abc"), EventAt: base.Add(time.Hour),
	})
	addEvent(t, pool, memberEvent{UserID: otherUser, Kind: EventBanned, ModeratorID: moderatorID, AuditEntryID: 9, Reason: strPtr("spam"), EventAt: base})
	addEvent(t, pool, memberEvent{UserID: thirdUser, Kind: EventLeft, Names: memberNames{Username: "third"}, EventAt: base})
	joined := base.Add(-24 * time.Hour)
	// module is the section on pool with cases from fc, authorID in the member cache.
	module := func(t *testing.T, fc *fakeCases) *Module {
		t.Helper()
		m, c := profileModule(t, pool, fc, &fakeNamer{})
		c.Caches.AddMember(discord.Member{User: discord.User{ID: authorID, Username: authorName}, GuildID: guildID, JoinedAt: &joined})
		return m
	}

	t.Run("member", func(t *testing.T) {
		t.Parallel()
		fc := &fakeCases{}
		p, err := getProfile(t, module(t, fc), authorID.String(), "")
		if err != nil {
			t.Fatal(err)
		}
		// The fake namer names people from their hints: the newest recorded names.
		wantPerson := people.Person{ID: authorID, Name: "Nick", Avatar: "avatars/1215000000000000020/abc"}
		if len(p.Events.Items) != 2 {
			t.Fatalf("events %+v", p.Events.Items)
		}
		if p.Person != wantPerson || !p.InServer || p.Left || p.JoinedAt == nil || !p.JoinedAt.Equal(joined) {
			t.Errorf("person %+v, in server %v, left %v, joined %v", p.Person, p.InServer, p.Left, p.JoinedAt)
		}
		if !p.CreatedAt.Equal(authorID.Time()) {
			t.Errorf("created %v, want %v", p.CreatedAt, authorID.Time())
		}
		want := []MemberEvent{
			{
				ID: p.Events.Items[0].ID, Kind: EventRenamed, At: base.Add(time.Hour),
				Names:  MemberNames{Username: authorName, Nick: strPtr("Nick")},
				Before: &MemberNames{Username: authorName},
			},
			{ID: p.Events.Items[1].ID, Kind: EventJoined, At: base, Names: MemberNames{Username: authorName}, Rejoin: true, Bypass: true, Pending: true},
		}
		for i := range p.Events.Items {
			p.Events.Items[i].At = p.Events.Items[i].At.UTC()
		}
		if !reflect.DeepEqual(p.Events.Items, want) {
			t.Errorf("events\n got %+v\nwant %+v", p.Events.Items, want)
		}
		if len(p.People) != 0 || len(fc.searches()) != 0 {
			t.Errorf("people %v, case searches %v: nothing to look up", p.People, fc.searches())
		}
	})

	// A ban alone doesn't say they were ever in the server: not Left.
	t.Run("banned, never a member, with a moderator", func(t *testing.T) {
		t.Parallel()
		fc := &fakeCases{}
		p, err := getProfile(t, module(t, fc), otherUser.String(), "")
		if err != nil {
			t.Fatal(err)
		}
		if p.InServer || p.Left || p.JoinedAt != nil || !p.Person.Left || p.Person.ID != otherUser {
			t.Errorf("person %+v, in server %v, left %v, joined %v", p.Person, p.InServer, p.Left, p.JoinedAt)
		}
		if _, ok := p.People[moderatorID]; !ok || len(p.People) != 1 {
			t.Errorf("people %v, want the moderator", p.People)
		}
		searches := fc.searches()
		if len(searches) != 1 {
			t.Fatalf("case searches %v", searches)
		}
		f := searches[0]
		if !slices.Equal(f.Targets, []snowflake.ID{otherUser}) || f.From == nil || f.To == nil ||
			!f.From.Equal(base.Add(-time.Minute)) || !f.To.After(base.Add(time.Minute)) || f.To.After(base.Add(time.Minute+time.Millisecond)) {
			t.Errorf("filter %+v", f)
		}
	})

	t.Run("left", func(t *testing.T) {
		t.Parallel()
		p, err := getProfile(t, module(t, &fakeCases{}), thirdUser.String(), "")
		if err != nil {
			t.Fatal(err)
		}
		if p.InServer || !p.Left || !p.Person.Left || len(p.Events.Items) != 1 {
			t.Errorf("profile %+v", p)
		}
	})

	t.Run("nobody recorded", func(t *testing.T) {
		t.Parallel()
		p, err := getProfile(t, module(t, &fakeCases{}), ghostUser.String(), "")
		if err != nil {
			t.Fatal(err)
		}
		if p.Person.ID != ghostUser || p.InServer || p.Left || len(p.Events.Items) != 0 || p.Events.Next != "" {
			t.Errorf("profile %+v", p)
		}
	})

	for _, id := range []string{"abc", "0", "-1", "9223372036854775808"} {
		t.Run("bad id "+id, func(t *testing.T) {
			t.Parallel()
			_, err := getProfile(t, module(t, &fakeCases{}), id, "")
			var e *webapi.Error
			if !errors.As(err, &e) || e.Status != http.StatusNotFound {
				t.Errorf("err %v, want 404", err)
			}
		})
	}
	for _, q := range []string{"before=x", "limit=0", "kind=left", "before=a&before=b"} {
		t.Run("bad query "+q, func(t *testing.T) {
			t.Parallel()
			_, err := getProfile(t, module(t, &fakeCases{}), authorID.String(), q)
			var e *webapi.Error
			if !errors.As(err, &e) || e.Status != http.StatusBadRequest {
				t.Errorf("err %v, want 400", err)
			}
		})
	}

	t.Run("cases failing", func(t *testing.T) {
		t.Parallel()
		if _, err := getProfile(t, module(t, &fakeCases{err: errors.New("boom")}), otherUser.String(), ""); err == nil {
			t.Error("no error")
		}
	})
}
