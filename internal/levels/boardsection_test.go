package levels

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// boardIDBase is above every ID a search refuses as too short.
const boardIDBase = 1215000000000001000

func boardUser(i int) snowflake.ID { return snowflake.ID(boardIDBase + i) }

// seedNamed gives boardUser(i) xp[i], 10 messages each, and names them "member <i>".
func seedNamed(t *testing.T, h *harness, pool *pgxpool.Pool, xp ...int64) {
	t.Helper()
	for i, x := range xp {
		exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp, messages) VALUES ($1, $2, $3, 10)`,
			db.ID64(discordtest.GuildID), db.ID64(boardUser(i)), x)
		h.people.set(people.Person{ID: boardUser(i), Name: fmt.Sprint("member ", i)})
	}
}

// leaderboard gets /leaderboard?query as v.
func (h *harness) leaderboard(t *testing.T, query url.Values) Leaderboard {
	t.Helper()
	rec, _ := h.serve(t, sectionCall{method: http.MethodGet, pattern: PathLeaderboard, viewer: staffViewer(), query: query.Encode()})
	return decodeAs[Leaderboard](t, rec, http.StatusOK)
}

// pages reads every page of query, limit rows each.
func (h *harness) pages(t *testing.T, limit int, query url.Values) [][]BoardRow {
	t.Helper()
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	for k, v := range query {
		q[k] = v
	}
	var out [][]BoardRow
	for {
		p := h.leaderboard(t, q)
		out = append(out, p.Items)
		if p.Next == "" || len(out) > 50 {
			return out
		}
		q.Set("before", p.Next)
	}
}

// places is rows as "rank:member".
func places(pages [][]BoardRow) [][]string {
	out := make([][]string, len(pages))
	for i, p := range pages {
		for _, r := range p {
			out[i] = append(out[i], fmt.Sprintf("%d:%d", r.Rank, r.User-boardIDBase))
		}
	}
	return out
}

// TestLeaderboardRoute: members in the server with XP, most first, ties by ID and sharing a rank
// that goes on across pages; messages null after an import; everyone named.
func TestLeaderboardRoute(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	if got := h.leaderboard(t, nil); got.Items == nil || len(got.Items) != 0 || got.Next != "" || got.People == nil {
		t.Errorf("empty server %+v", got)
	}
	// 3 leads; 1, 2, 4 and 6 tie, over the first page's end; 0 has none; 5 left.
	seedNamed(t, h, pool, 0, 500, 500, 9000, 500, 700, 500, 20)
	exec(t, pool, `UPDATE xp SET left_at = now() WHERE user_id = $1`, db.ID64(boardUser(5)))
	exec(t, pool, `INSERT INTO xp_changes (guild_id, user_id, via, old_xp, new_xp) VALUES ($1, $2, 'import', 0, 9000), ($1, $3, 'command', 0, 500)`,
		db.ID64(discordtest.GuildID), db.ID64(boardUser(3)), db.ID64(boardUser(1)))

	want := [][]string{{"1:3", "2:1", "2:2"}, {"2:4", "2:6", "6:7"}}
	if got := places(h.pages(t, 3, nil)); !reflect.DeepEqual(got, want) {
		t.Errorf("pages %v, want %v", got, want)
	}
	all := h.leaderboard(t, nil)
	first, second := all.Items[0], all.Items[1]
	if first.XP != 9000 || first.Level != Level(9000) || first.Messages != nil {
		t.Errorf("first %+v", first)
	}
	if second.Messages == nil || *second.Messages != 10 {
		t.Errorf("second %+v", second)
	}
	if len(all.People) != 6 || all.People[boardUser(3)].Name != "member 3" {
		t.Errorf("people %+v", all.People)
	}
}

// TestLeaderboardSearch: q finds members by name or ID, at their places among all, page by page.
func TestLeaderboardSearch(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	seedNamed(t, h, pool, 0, 500, 500, 9000, 500, 700, 500, 20)
	exec(t, pool, `UPDATE xp SET left_at = now() WHERE user_id = $1`, db.ID64(boardUser(5)))
	for _, i := range []int{0, 2, 4, 5, 6, 7} {
		h.people.set(people.Person{ID: boardUser(i), Name: fmt.Sprint("Ana ", i)})
	}
	for _, tt := range []struct {
		q    string
		want [][]string
	}{
		{"ana", [][]string{{"2:2", "2:4"}, {"2:6", "6:7"}}},
		{boardUser(4).String(), [][]string{{"2:4"}}},
		{"<@" + boardUser(3).String() + ">", [][]string{{"1:3"}}},
		{boardUser(5).String(), [][]string{nil}}, // left
		{boardUser(0).String(), [][]string{nil}}, // no XP
		{"nobody", [][]string{nil}},
	} {
		if got := places(h.pages(t, 2, url.Values{"q": {tt.q}})); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%q: %v, want %v", tt.q, got, tt.want)
		}
	}
}

// TestLeaderboardRouteRefusals: a bad parameter or cursor is 400; someone without dashboard.use is 403,
// and staff need nothing more.
func TestLeaderboardRouteRefusals(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	h.db.xp = map[snowflake.ID]int64{member1: 100}
	for _, q := range []url.Values{
		{"limit": {"0"}},
		{"limit": {"101"}},
		{"page": {"2"}},
		{"q": {""}},
		{"before": {"x"}},
		{"before": {webapi.Cursor(boardCursor{XP: 0, User: 1, Rank: 1, Ordinal: 1})}},
		{"before": {webapi.Cursor(boardCursor{XP: MaxXP + 1, User: 1, Rank: 1, Ordinal: 1})}},
		{"before": {webapi.Cursor(boardCursor{XP: 5, User: 0, Rank: 1, Ordinal: 1})}},
		{"before": {webapi.Cursor(boardCursor{XP: 5, User: 1 << 63, Rank: 1, Ordinal: 1})}},
		{"before": {webapi.Cursor(boardCursor{XP: 5, User: 1, Rank: 0, Ordinal: 1})}},
		{"before": {webapi.Cursor(boardCursor{XP: 5, User: 1, Rank: 2, Ordinal: 1})}},
	} {
		rec, _ := h.serve(t, sectionCall{method: http.MethodGet, pattern: PathLeaderboard, viewer: staffViewer(), query: q.Encode()})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%v: %d %s", q, rec.Code, rec.Body)
		}
	}
	acc := accesstest.New(t, accesstest.Roles([]snowflake.ID{rStaff}, nil), accesstest.Declaring("levels", Capabilities(), nil))
	call := sectionCall{method: http.MethodGet, pattern: PathLeaderboard, viewer: staffViewer()}
	if rec := gated(t, h, acc, call); rec.Code != http.StatusOK {
		t.Errorf("staff: %d %s", rec.Code, rec.Body)
	}
	call.viewer = webapi.Viewer{UserID: memberUser, Member: core.Member{UserID: memberUser, GuildOwnerID: owner}}
	if rec := gated(t, h, acc, call); rec.Code != http.StatusForbidden {
		t.Errorf("someone who isn't staff: %d %s", rec.Code, rec.Body)
	}
}

// TestScaleLeaderboard: the leaderboard of 50,000 members answers any page, and a search that names
// every one of them, well inside a request, reading xp at most once.
func TestScaleLeaderboard(t *testing.T) { //nolint:paralleltest // times the routes
	testdb.Scale(t)
	const members = 50_000
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	xpOf := func(i int) int64 { return int64(1 + (i*7919)%20_000) } // ties of two or three
	testdb.Seed(t, pool, "xp", []string{"guild_id", "user_id", "xp", "messages"}, members, func(i int) []any {
		return []any{db.ID64(discordtest.GuildID), db.ID64(boardUser(i)), xpOf(i), int64(10)}
	})
	all := make([]snowflake.ID, members)
	for i := range all {
		all[i] = boardUser(i)
		h.people.set(people.Person{ID: all[i], Name: fmt.Sprint("member ", i)})
	}
	slices.SortFunc(all, func(a, b snowflake.ID) int {
		return cmp.Or(cmp.Compare(xpOf(int(b-boardIDBase)), xpOf(int(a-boardIDBase))), cmp.Compare(a, b))
	})
	mid := lbEntry{lbRow: lbRow{user: all[members/2-1], xp: xpOf(int(all[members/2-1] - boardIDBase))}, ordinal: members / 2}
	mid.rank = 1
	for _, u := range all {
		if xpOf(int(u-boardIDBase)) > mid.xp {
			mid.rank++
		}
	}
	deep := webapi.Cursor(boardCursor{XP: mid.xp, User: mid.user, Rank: mid.rank, Ordinal: mid.ordinal})
	for _, tt := range []struct {
		name  string
		query url.Values
		first snowflake.ID
	}{
		{"first page", url.Values{}, all[0]},
		{"deep page", url.Values{"before": {deep}}, all[members/2]},
		{"search naming all", url.Values{"q": {"member"}}, all[0]},
		{"search naming all, deep", url.Values{"q": {"member"}, "before": {deep}}, all[members/2]},
		{"search by ID of the last", url.Values{"q": {all[members-1].String()}}, all[members-1]},
	} {
		tt.query.Set("limit", "100")
		start := time.Now()
		got := h.leaderboard(t, tt.query)
		took := time.Since(start)
		t.Logf("%s: %v", tt.name, took)
		if len(got.Items) == 0 || got.Items[0].User != tt.first || took > time.Second {
			t.Errorf("%s: %d rows in %v", tt.name, len(got.Items), took)
		}
	}
	ids := make([]int64, members)
	for i := range ids {
		ids[i] = db.ID64(boardUser(i))
	}
	err := db.Read(t.Context(), pool, func(tx db.DBTX) error {
		p := testdb.Explain(t, tx, testdb.GeneratedQuery(t, "leaderboardOf"), db.ID64(discordtest.GuildID), ids, mid.xp, db.ID64(mid.user), int32(101))
		if read := p.RowsRead("xp"); read > members {
			t.Errorf("a search reads %d rows of xp: %s", read, p.JSON)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
