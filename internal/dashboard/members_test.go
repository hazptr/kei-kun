package dashboard_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// memberCache is a fake member cache of the test guild.
type memberCache []discord.Member

func (c memberCache) Member(guildID, userID snowflake.ID) (discord.Member, bool) {
	for i := range c {
		if guildID == testGuild && c[i].User.ID == userID {
			return c[i], true
		}
	}
	return discord.Member{}, false
}

func (c memberCache) Members(guildID snowflake.ID) iter.Seq[discord.Member] {
	return func(yield func(discord.Member) bool) {
		for i := range c {
			if guildID != testGuild || !yield(c[i]) {
				return
			}
		}
	}
}

// fakeUsers is GET /users/{id}: the users it holds, else Unknown User.
type fakeUsers map[snowflake.ID]discord.User

func (f fakeUsers) GetUser(id snowflake.ID, _ ...rest.RequestOpt) (*discord.User, error) {
	if u, ok := f[id]; ok {
		return &u, nil
	}
	return nil, discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownUser)
}

// newPeople is a resolver over c and us; it can't fail with every dependency given.
func newPeople(log *slog.Logger, c memberCache, us fakeUsers) *people.Resolver {
	r, _ := people.New(people.Deps{Log: log, GuildID: testGuild, Members: c, REST: us}) // every dependency given
	return r
}

// fakeDeparted is the record of people who left: Search returns found (or err) and records
// each q; Last returns last's entry.
type fakeDeparted struct {
	mu       sync.Mutex
	found    []people.Person
	last     map[snowflake.ID]people.Person
	err      error
	searched []string
}

func (f *fakeDeparted) Search(_ context.Context, q string, limit int) ([]people.Person, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searched = append(f.searched, q)
	if f.err != nil {
		return nil, f.err
	}
	return f.found[:min(limit, len(f.found))], nil
}

func (f *fakeDeparted) Last(_ context.Context, id snowflake.ID) (people.Person, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return people.Person{}, false, f.err
	}
	p, ok := f.last[id]
	return p, ok, nil
}

func (f *fakeDeparted) searches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.searched)
}

// IDs of the member search tests: snowflake-sized, as a pasted ID is.
const (
	idAnn     snowflake.ID = 1_000_000_000_000_000_001
	idAnnabel snowflake.ID = 1_000_000_000_000_000_002
	idJoanna  snowflake.ID = 1_000_000_000_000_000_003
	idBob     snowflake.ID = 1_000_000_000_000_000_004
	idLeft    snowflake.ID = 1_000_000_000_000_000_050
	idHannah  snowflake.ID = 1_000_000_000_000_000_051
	idOld     snowflake.ID = 1_000_000_000_000_000_060
	idUser    snowflake.ID = 1_000_000_000_000_000_070
	idNobody  snowflake.ID = 1_000_000_000_000_000_071
)

func strPtr(s string) *string { return &s }

// membersDashboard is a dashboard whose member search reads c, us and dep (nil: none), with a
// staff viewer.
func membersDashboard(t *testing.T, c memberCache, us fakeUsers, dep *fakeDeparted) *dashboard.Dashboard {
	t.Helper()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	deps := testDeps(t, log, noDB{}, &fakeAccess{})
	deps.People = newPeople(log, c, us)
	if dep != nil {
		deps.Departed = dep
	}
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 9, Name: "mod"}))
	return d
}

func searchCache() memberCache {
	return memberCache{
		{User: discord.User{ID: idAnn, Username: "ann", Avatar: strPtr("a1")}},
		{User: discord.User{ID: idAnnabel, Username: "annabel", GlobalName: strPtr("Annabel")}},
		{User: discord.User{ID: idJoanna, Username: "jo"}, Nick: strPtr("Joanna")},
		{User: discord.User{ID: idBob, Username: "bob"}},
	}
}

func searchDeparted() *fakeDeparted {
	return &fakeDeparted{
		found: []people.Person{
			{ID: idAnnabel, Name: "annabel (rejoined)"}, // in the cache: dropped
			{ID: idLeft, Name: "anna-left", Avatar: "avatars/50/x"},
			{ID: idHannah, Name: "hannah"},
		},
		last: map[snowflake.ID]people.Person{idOld: {Name: "old name"}},
	}
}

func person(id snowflake.ID, name, avatar string, left bool) string {
	return fmt.Sprintf(`{"id":"%d","name":%q,"avatar":%q,"left":%v}`, id, name, avatar, left)
}

func items(ps ...string) string { return `{"items":[` + strings.Join(ps, ",") + `]}` }

// TestMembersSearch: the pasted ID's person first (cache, recorded names, Discord, bare), then
// members by prefix and substring, then people who left from three characters, minus anyone in
// the cache; each once.
func TestMembersSearch(t *testing.T) {
	t.Parallel()
	ann := person(idAnn, "ann", "avatars/1000000000000000001/a1", false)
	annabel := person(idAnnabel, "Annabel", "", false)
	joanna := person(idJoanna, "Joanna", "", false)
	left := person(idLeft, "anna-left", "avatars/50/x", true)
	hannah := person(idHannah, "hannah", "", true)
	tests := []struct {
		name     string
		q        string
		departed bool
		want     string
		searched []string
	}{
		{"names", "ann", true, items(ann, annabel, joanna, left, hannah), []string{"ann"}},
		{"case and space", "  ANN ", true, items(ann, annabel, joanna, left, hannah), []string{"ANN"}},
		{"two characters skip people who left", "an", true, items(ann, annabel, joanna), nil},
		{"two CJK characters skip people who left", "安奈", true, items(), nil},
		{"three CJK characters search them", "安奈子", true, items(left, hannah), []string{"安奈子"}},
		{"without the record", "ann", false, items(ann, annabel, joanna), nil},
		{"member ID", idBob.String(), true, items(person(idBob, "bob", "", false)), []string{idBob.String()}},
		{"recorded ID", idOld.String(), true, items(person(idOld, "old name", "", true)), []string{idOld.String()}},
		{"Discord ID", idUser.String(), true, items(person(idUser, "someone", "", true)), []string{idUser.String()}},
		{"unknown ID", idNobody.String(), true, items(person(idNobody, "", "", true)), []string{idNobody.String()}},
		{"short number is no ID", "1234", true, items(), []string{"1234"}},
		{"mention", "<@" + idBob.String() + ">", true, items(person(idBob, "bob", "", false)), []string{"<@" + idBob.String() + ">"}},
		{"nickname mention", "<@!" + idUser.String() + ">", true, items(person(idUser, "someone", "", true)), []string{"<@!" + idUser.String() + ">"}},
		{"unclosed mention", "<@" + idBob.String(), true, items(), []string{"<@" + idBob.String()}},
		{"leading zero", "0" + idBob.String()[1:], true, items(), []string{"0" + idBob.String()[1:]}},
		{"above MaxInt64", "9223372036854775808", true, items(), []string{"9223372036854775808"}},
		{"MaxInt64", "9223372036854775807", true, items(person(9223372036854775807, "", "", true)), []string{"9223372036854775807"}},
		{"20 digits", "10000000000000000000", true, items(), []string{"10000000000000000000"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var dep *fakeDeparted
			if tt.departed {
				dep = searchDeparted()
				if strings.ContainsFunc(tt.q, func(r rune) bool { return r > 0x7f }) {
					dep.found = dep.found[1:]
				}
				if strings.Trim(tt.q, "<@!>0123456789") == "" {
					dep.found = nil
				}
			}
			d := membersDashboard(t, searchCache(), fakeUsers{idUser: {ID: idUser, Username: "someone"}}, dep)
			rec := do(t, d, http.MethodGet, dashboard.PathMembers+"?q="+url.QueryEscape(tt.q), nil)
			if rec.Code != http.StatusOK || rec.Body.String() != tt.want {
				t.Errorf("%d %s\nwant %s", rec.Code, rec.Body, tt.want)
			}
			if dep != nil && !slices.Equal(dep.searches(), tt.searched) {
				t.Errorf("searched %q, want %q", dep.searches(), tt.searched)
			}
		})
	}
}

// TestMembersSearchCap: at most 25, members first; people who left fill only what members
// leave, and aren't searched once members fill it.
func TestMembersSearchCap(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		members, left int
		searched      bool
	}{
		{30, 10, false},
		{25, 10, false},
		{22, 10, true},
	} {
		t.Run(fmt.Sprintf("%d members", tt.members), func(t *testing.T) {
			t.Parallel()
			c := make(memberCache, 0, tt.members)
			for i := range tt.members {
				c = append(c, discord.Member{User: discord.User{ID: snowflake.ID(1000 + i), Username: fmt.Sprintf("user%02d", i)}})
			}
			dep := &fakeDeparted{}
			for i := range tt.left {
				dep.found = append(dep.found, people.Person{ID: snowflake.ID(5000 + i), Name: fmt.Sprintf("user-left-%d", i)})
			}
			d := membersDashboard(t, c, fakeUsers{}, dep)
			rec := do(t, d, http.MethodGet, dashboard.PathMembers+"?q=user", nil)
			var got dashboard.Members
			if err := webapi.Decode(rec.Body, &got); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("%d %v", rec.Code, err)
			}
			if len(got.Items) != 25 {
				t.Fatalf("%d results, want 25", len(got.Items))
			}
			for i, p := range got.Items {
				want, left := snowflake.ID(1000+i), false
				if i >= tt.members {
					want, left = snowflake.ID(5000+i-tt.members), true
				}
				if p.ID != want || p.Left != left {
					t.Errorf("result %d: %+v, want %d (left %v)", i, p, want, left)
				}
			}
			if searched := len(dep.searches()) > 0; searched != tt.searched {
				t.Errorf("searched people who left: %v, want %v", searched, tt.searched)
			}
		})
	}
}

// TestMembersSearchIDOnce: a pasted ID whose member also matches by name shows once, first.
func TestMembersSearchIDOnce(t *testing.T) {
	t.Parallel()
	c := memberCache{
		{User: discord.User{ID: 7, Username: "fan-" + idAnn.String()}},
		{User: discord.User{ID: idAnn, Username: idAnn.String() + "-ann"}},
	}
	d := membersDashboard(t, c, fakeUsers{}, nil)
	rec := do(t, d, http.MethodGet, dashboard.PathMembers+"?q="+idAnn.String(), nil)
	want := items(person(idAnn, idAnn.String()+"-ann", "", false), person(7, "fan-"+idAnn.String(), "", false))
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s\nwant %s", rec.Code, rec.Body, want)
	}
}

// TestMembersSearchRefused: q is required, 1 to 100 characters, once; no other parameter.
func TestMembersSearchRefused(t *testing.T) {
	t.Parallel()
	d := membersDashboard(t, searchCache(), fakeUsers{}, searchDeparted())
	for _, tt := range []struct{ query, msg string }{
		{"", "Search required."},
		{"?limit=5", "Unknown parameter: limit."},
		{"?q=ann&member=1", "Unknown parameter: member."},
		{"?q=", "Search must be 1 to 100 characters."},
		{"?q=%20", "Search must be 1 to 100 characters."},
		{"?q=a&q=b", "Search must be 1 to 100 characters."},
		{"?q=" + strings.Repeat("a", 101), "Search must be 1 to 100 characters."},
	} {
		rec := do(t, d, http.MethodGet, dashboard.PathMembers+tt.query, nil)
		want := `{"error":{"code":"bad_request","message":"` + tt.msg + `","fields":[]}}`
		if rec.Code != http.StatusBadRequest || rec.Body.String() != want {
			t.Errorf("%q: %d %s", tt.query, rec.Code, rec.Body)
		}
	}
}

// TestMembersSearchDepartedTimeout: a search of people who left past the read timeout leaves
// them out, and the members found are the answer.
func TestMembersSearchDepartedTimeout(t *testing.T) {
	t.Parallel()
	dep := searchDeparted()
	dep.err = fmt.Errorf("search people who left: %w", db.ErrReadTimeout)
	d := membersDashboard(t, searchCache(), fakeUsers{}, dep)
	rec := do(t, d, http.MethodGet, dashboard.PathMembers+"?q=ann", nil)
	want := items(person(idAnn, "ann", "avatars/1000000000000000001/a1", false), person(idAnnabel, "Annabel", "", false),
		person(idJoanna, "Joanna", "", false))
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s\nwant %s", rec.Code, rec.Body, want)
	}
	if !slices.Equal(dep.searches(), []string{"ann"}) {
		t.Errorf("searched %q", dep.searches())
	}
}

// TestMembersSearchFailures: the record failing is 500.
func TestMembersSearchFailures(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		err    error
		q      string
		status int
		code   string
	}{
		{"search fails", errors.New("connection reset"), "ann", http.StatusInternalServerError, webapi.CodeInternal},
		{"last names fail", errors.New("connection reset"), idOld.String(), http.StatusInternalServerError, webapi.CodeInternal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dep := searchDeparted()
			dep.err = tt.err
			d := membersDashboard(t, searchCache(), fakeUsers{}, dep)
			rec := do(t, d, http.MethodGet, dashboard.PathMembers+"?q="+tt.q, nil)
			if rec.Code != tt.status || !strings.Contains(rec.Body.String(), `"code":"`+tt.code+`"`) {
				t.Errorf("%d %s", rec.Code, rec.Body)
			}
		})
	}
}

// TestMembersSearchNeedsStaff: the route is behind the gate.
func TestMembersSearchNeedsStaff(t *testing.T) {
	t.Parallel()
	d, _ := newDashboard(t, options{})
	rec := do(t, d, http.MethodGet, dashboard.PathMembers+"?q=ann", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// TestNewNeedsPeople: the resolver is required.
func TestNewNeedsPeople(t *testing.T) {
	t.Parallel()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	deps := testDeps(t, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
	deps.People = nil
	if _, err := dashboard.New(cfg, deps); err == nil || err.Error() != "no people resolver" {
		t.Errorf("New = %v, want no people resolver", err)
	}
}

// TestMembersSearchRateLimited: the member search counts as a read for the per-user limit.
func TestMembersSearchRateLimited(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "")
	ck := h.signIn(44, false)
	search := req{method: "GET", path: dashboard.PathMembers + "?q=ann", ck: ck}
	for i := range 240 {
		if rec := h.do(search); rec.Code != http.StatusOK || rec.Body.String() != `{"items":[]}` {
			t.Fatalf("search %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	expect(t, "241st search", h.do(search), http.StatusTooManyRequests, webapi.CodeRateLimited)
}
