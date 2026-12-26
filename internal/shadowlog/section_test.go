package shadowlog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// sqlSpy keeps the last statement.
type sqlSpy struct {
	db.DBTX
	sql  string
	args []any
}

func (q *sqlSpy) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	return q.DBTX.Query(ctx, sql, args...)
}

func (q *sqlSpy) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	q.sql, q.args = sql, args
	return q.DBTX.Exec(ctx, sql, args...)
}

func admin() core.Member { return core.Member{Permissions: discord.PermissionAdministrator} }

// getEntries serves GET /entries?query for a viewer with mem.
func getEntries(t *testing.T, s *Service, mem core.Member, query string) (Entries, error) {
	t.Helper()
	sec, err := webapi.Collect(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(sec.Endpoints) != 1 || sec.Endpoints[0].Path != PathEntries || sec.Endpoints[0].Cap != CapView || sec.Endpoints[0].Kind != webapi.KindRead {
		t.Fatalf("endpoints %+v, want %s a read under %s", sec.Endpoints, PathEntries, CapView)
	}
	w := httptest.NewRecorder()
	ctx := webapi.WithViewer(t.Context(), webapi.Viewer{UserID: 9, Member: mem})
	if err := sec.Endpoints[0].Serve(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/x?"+query, http.NoBody)); err != nil {
		return Entries{}, err
	}
	var out Entries
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func contents(e *Entries) string {
	out := make([]string, len(e.Items))
	for i := range e.Items {
		out[i] = e.Items[i].Content
	}
	return strings.Join(out, " ")
}

// TestEntries: an entry with everything and one with nothing, and the names they need.
func TestEntries(t *testing.T) {
	t.Parallel()
	s := newService(t, testdb.Pool(t), at(t0))
	s.For("tags").Record(t.Context(), Entry{Kind: KindTag, Channel: openCh, Message: 8, Content: "<b>?cf</b>", Users: []snowflake.ID{7}, Detail: Detail{Name: "cf", Text: "Do this", Deletes: true}})
	s.For("tags").Record(t.Context(), Entry{Kind: KindSticky, Channel: uncached})
	s.For("levels").Record(t.Context(), Entry{Kind: KindRoles, Users: []snowflake.ID{7}, Detail: Detail{Add: []snowflake.ID{staffRole}, Remove: []snowflake.ID{99}, Levels: []int{5}}})
	s.For("plain").Record(t.Context(), Entry{Kind: "newer"})
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := getEntries(t, s, admin(), "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range got.Items {
		if got.Items[i].ID == 0 || !got.Items[i].At.Equal(t0) {
			t.Errorf("entry %d at %v", got.Items[i].ID, got.Items[i].At)
		}
		got.Items[i].ID, got.Items[i].At = 0, time.Time{}
	}
	base := "https://discord.com/channels/" + guildID.String()
	want := []Row{
		{Module: "plain", Kind: "newer", Label: "newer", Users: []snowflake.ID{}},
		{Module: "levels", Kind: "roles", Label: "Role change", Users: []snowflake.ID{7}, Detail: Detail{Add: []snowflake.ID{staffRole}, Remove: []snowflake.ID{99}, Levels: []int{5}}},
		{Module: "tags", Kind: "sticky", Label: "Sticky message", ChannelID: new(uncached), URL: base + "/9", Users: []snowflake.ID{}},
		{Module: "tags", Kind: "tag", Label: "Tag", ChannelID: new(openCh), URL: base + "/1/8", Users: []snowflake.ID{7}, Content: "<b>?cf</b>", Detail: Detail{Name: "cf", Text: "Do this", Deletes: true}},
	}
	if !reflect.DeepEqual(got.Items, want) {
		t.Errorf("entries %+v\nwant %+v", got.Items, want)
	}
	if !reflect.DeepEqual(got.Channels, map[snowflake.ID]string{openCh: "c1"}) || !reflect.DeepEqual(got.Roles, map[snowflake.ID]string{staffRole: "Staff"}) ||
		len(got.People) != 1 || got.People[7].Name != "user 7" {
		t.Errorf("channels %v, roles %v, people %v", got.Channels, got.Roles, got.People)
	}
	if f := got.Features; len(f) != 3 || f[0] != (Feature{Name: "tags", Label: "Tag", Group: "tags"}) || f[2].Group != "" {
		t.Errorf("features %+v", f)
	}
}

// TestEntriesVisible: a viewer reads the entries of the channels they see in Discord, and those of no
// channel; paging skips the others.
func TestEntriesVisible(t *testing.T) {
	t.Parallel()
	s := newService(t, testdb.Pool(t), at(t0))
	for _, e := range []struct {
		ch   snowflake.ID
		name string
	}{
		{openCh, "open"}, {staffCh, "staff"}, {thread, "thread"}, {private, "private"}, {orphan, "orphan"}, {inStaff, "staffthread"}, {uncached, "gone"}, {0, "none"}, {voice, "voice"}, {noHistory, "nohistory"},
	} {
		s.For("tags").Record(t.Context(), Entry{Kind: KindSticky, Channel: e.ch, Content: e.name})
	}
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		mem  core.Member
		want string
	}{
		{"member", core.Member{}, "none thread open"},
		{"staff", core.Member{RoleIDs: []snowflake.ID{staffRole}}, "nohistory voice none staffthread thread staff open"},
		{"thread manager", core.Member{RoleIDs: []snowflake.ID{keeper}}, "none private thread open"},
		{"administrator", admin(), "nohistory voice none gone staffthread orphan private thread staff open"},
	} {
		got, err := getEntries(t, s, tt.mem, "")
		if err != nil || contents(&got) != tt.want {
			t.Errorf("%s: %q %v, want %q", tt.name, contents(&got), err, tt.want)
		}
	}
	page, err := getEntries(t, s, core.Member{}, "limit=2")
	if err != nil || contents(&page) != "none thread" || page.Next == "" {
		t.Fatalf("first page %q, next %q, %v", contents(&page), page.Next, err)
	}
	if page, err = getEntries(t, s, core.Member{}, "limit=2&before="+page.Next); err != nil || contents(&page) != "open" || page.Next != "" {
		t.Errorf("second page %q, next %q, %v", contents(&page), page.Next, err)
	}
}

// TestEntriesFilters: each filter and all together, and nothing past the retention.
func TestEntriesFilters(t *testing.T) {
	t.Parallel()
	now := t0
	s := newService(t, testdb.Pool(t), func() time.Time { return now })
	add := func(ago time.Duration, module, content string, users ...snowflake.ID) {
		now = t0.Add(-ago)
		s.For(module).Record(t.Context(), Entry{Kind: KindTag, Content: content, Users: users})
	}
	const day = 24 * time.Hour
	add(15*day, "tags", "old", 5)
	add(3*day, "tags", "a", 5)
	add(2*day, "levels", "b", 5, 7)
	add(day, "tags", "c", 7)
	add(0, "levels", "d")
	if err := s.write(t.Context()); err != nil {
		t.Fatal(err)
	}
	ago := func(d time.Duration) string { return url.QueryEscape(t0.Add(-d).Format(time.RFC3339)) }
	for query, want := range map[string]string{
		"":                     "d c b a",
		"module=tags":          "c a",
		"module=plain":         "",
		"member=5":             "b a",
		"member=7":             "c b",
		"member=8":             "",
		"module=tags&member=7": "c",
		"from=" + ago(2*day):   "d c b",
		"to=" + ago(2*day):     "a",
		"from=" + ago(100*day): "d c b a",
		"module=levels&member=7&from=" + ago(3*day) + "&to=" + ago(day): "b",
	} {
		got, err := getEntries(t, s, admin(), query)
		if err != nil || contents(&got) != want || got.Items == nil || got.People == nil {
			t.Errorf("%q: %q %v, want %q", query, contents(&got), err, want)
		}
	}
}

// TestEntriesRefusals: a parameter that doesn't parse is refused before any read, and a failed read is
// an error.
func TestEntriesRefusals(t *testing.T) {
	t.Parallel()
	s := newService(t, downPool(t), at(t0))
	for query, code := range map[string]string{
		"kind=tag":                   webapi.CodeBadRequest,
		"module=":                    webapi.CodeBadRequest,
		"module=modlog":              webapi.CodeBadRequest,
		"module=tags&module=levels":  webapi.CodeBadRequest,
		"member=0":                   webapi.CodeBadRequest,
		"member=x":                   webapi.CodeBadRequest,
		"member=9223372036854775808": webapi.CodeBadRequest,
		"from=2026-12-01":            webapi.CodeBadRequest,
		"from=2026-12-02T00:00:00Z&to=2026-12-02T00:00:00Z": webapi.CodeBadRequest,
		"limit=101": webapi.CodeBadRequest,
		"before=x":  webapi.CodeBadCursor,
	} {
		_, err := getEntries(t, s, admin(), query)
		if we, ok := errors.AsType[*webapi.Error](err); !ok || we.Code != code {
			t.Errorf("%q: %v, want %s", query, err, code)
		}
	}
	if _, err := getEntries(t, s, admin(), ""); err == nil {
		t.Error("a failed read is no error")
	}
}

// TestCapability: staff read it by default, and it is marked as showing members' messages.
func TestCapability(t *testing.T) {
	t.Parallel()
	c := Capabilities()
	if len(c) != 1 || c[0].ID != CapView || !c[0].Sensitive || !slices.Equal(c[0].Default.Groups, []core.GroupID{core.GroupStaff}) {
		t.Errorf("capabilities %+v", c)
	}
}
