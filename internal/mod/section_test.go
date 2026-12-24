package mod

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/cases/casestest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// fakePeople names every ID "user <id>" and records each call's IDs.
type fakePeople struct {
	mu    sync.Mutex
	calls [][]snowflake.ID
}

func (f *fakePeople) Resolve(_ context.Context, ids []snowflake.ID, _ map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	f.mu.Lock()
	f.calls = append(f.calls, slices.Clone(ids))
	f.mu.Unlock()
	out := make(map[snowflake.ID]people.Person, len(ids))
	for _, id := range ids {
		out[id] = people.Person{ID: id, Name: "user " + id.String()}
	}
	return out
}

// searchHook is a caseStore whose Search runs a hook first.
type searchHook struct {
	caseStore
	search func(ctx context.Context, q db.DBTX) error
}

func (h searchHook) Search(ctx context.Context, q db.DBTX, guildID snowflake.ID, f cases.Filter) ([]cases.Case, error) {
	if err := h.search(ctx, q); err != nil {
		return nil, err
	}
	return h.caseStore.Search(ctx, q, guildID, f)
}

// IDs the section tests' cases name.
const (
	otherMember = snowflake.ID(1215000000000000022)
	editorID    = snowflake.ID(1215000000000000023)
)

// serveSection serves GET path?query through the section's endpoint for pattern, as a staff
// viewer, with value as {n}. A *webapi.Error is written as the dashboard writes it; any other
// error is returned.
func serveSection(t *testing.T, m *Module, pattern, value, query string) (*httptest.ResponseRecorder, error) {
	t.Helper()
	s, err := webapi.Collect(m)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(e webapi.Endpoint) bool { return e.Path == pattern })
	if i < 0 {
		t.Fatalf("no endpoint %s", pattern)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x?"+query, nil)
	r = r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: staffID, Name: "staff"}))
	if value != "" {
		r.SetPathValue("n", value)
	}
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			return rec, err
		}
		writeEnvelope(rec, ae)
	}
	return rec, nil
}

// writeEnvelope writes e as the dashboard writes it, in English.
func writeEnvelope(w http.ResponseWriter, e *webapi.Error) {
	webapi.WriteError(w, englishText{}, e, "")
}

// englishText renders a message in English, as the shipped catalog does (core.Msg.English).
type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

// list serves GET /cases?query and decodes the page; it fails the test on anything but 200.
func list(t *testing.T, m *Module, query string) Cases {
	t.Helper()
	rec, err := serveSection(t, m, PathCases, "", query)
	if err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET /cases?%s: %d %s %v", query, rec.Code, rec.Body, err)
	}
	var page Cases
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func numbers(rows []CaseRow) []int {
	out := make([]int, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].Number)
	}
	return out
}

// seedSection opens six cases and returns them: 1 warn, 2 timeout from anti-spam (running), 3 note
// by the owner, 4 timeout (over), 5 ban of another member from the dashboard, 6 kick of them with
// a long two-line reason.
func seedSection(t *testing.T, e testEnv) []cases.Case {
	t.Helper()
	specs := []cases.New{
		{Action: "warn", TargetID: memberID, ModeratorID: staffID, Reason: "spam links"},
		{Action: "timeout", TargetID: memberID, ModeratorID: staffID, Reason: "flood", Source: cases.SourceAntispam},
		{Action: "note", TargetID: memberID, ModeratorID: ownerID, Reason: "50% off_sale"},
		{Action: "timeout", TargetID: memberID, ModeratorID: staffID, Reason: "flood again"},
		{Action: "ban", TargetID: otherMember, ModeratorID: staffID, Reason: "raid", Source: cases.SourceDashboard},
		{Action: "kick", TargetID: otherMember, ModeratorID: ownerID, Reason: strings.Repeat("a", 150) + "\r\n" + strings.Repeat("b", 100)},
	}
	out := make([]cases.Case, 0, len(specs))
	for _, c := range specs {
		c.GuildID = discordtest.GuildID
		got, err := e.svc.Create(t.Context(), e.pool, c)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got)
	}
	// Opened an hour apart, in number order, with expiries on the database's clock, which active
	// compares with.
	ahead, past := time.Hour, -time.Hour
	for i := range out {
		var expires *time.Duration
		switch i {
		case 1:
			expires = &ahead
		case 3:
			expires = &past
		}
		casestest.Age(t, e.pool, out[i].ID, time.Duration(len(out)-i)*time.Hour, expires)
	}
	return out
}

// TestSectionUnwired: a module built without its Section can't be listed as a section.
func TestSectionUnwired(t *testing.T) {
	t.Parallel()
	m := New(Deps{Now: testNow, Log: slog.New(slog.DiscardHandler)})
	if _, err := webapi.Collect(m); err == nil || !strings.Contains(err.Error(), "without its Section") {
		t.Errorf("collect: %v", err)
	}
}

func TestSectionProvider(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s, err := webapi.Collect(e.mod)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "mod" || s.Title.English() != "Moderation" || s.Cap != "mod.cases.view" {
		t.Errorf("section %q %q", s.Name, s.Title.English())
	}
	got := make([]string, 0, len(s.Endpoints))
	for _, ep := range s.Endpoints {
		got = append(got, ep.Method+" "+ep.Path+" "+ep.Kind.String()+" "+string(ep.Cap))
	}
	want := []string{
		"GET /cases read mod.cases.view", "GET /cases/{n} read mod.cases.view",
		"PATCH /cases/{n}/reason change mod.cases.edit", "POST /members/{user}/warn change mod.warn",
		"POST /members/{user}/note change mod.warn", "POST /members/{user}/timeout change mod.timeout",
		"POST /members/{user}/untimeout change mod.timeout", "POST /members/{user}/kick change mod.kick",
		"POST /members/{user}/ban change mod.ban", "POST /members/{user}/tempban change mod.ban",
		"POST /members/{user}/softban change mod.ban", "POST /members/{user}/unban change mod.ban",
		"GET /reasons read mod.cases.view", "GET /channels read mod.cases.view", "GET /channel-actions read mod.cases.view",
		"GET /channel-actions/{id} read mod.cases.view", "POST /channels/{channel}/purge/preview query mod.purge",
		"POST /channels/{channel}/purge change mod.purge", "POST /channels/{channel}/slowmode change mod.channels",
		"POST /channels/{channel}/lock change mod.channels", "POST /channels/{channel}/unlock change mod.channels",
		"GET /active/timeouts read mod.cases.view", "GET /active/bans read mod.cases.view",
		"GET /active/channels read mod.cases.view", "GET /lockdown read mod.cases.view",
		"POST /lockdown/preview query mod.lockdown", "POST /lockdown change mod.lockdown", "POST /lockdown/end change mod.lockdown",
	}
	if !slices.Equal(got, want) {
		t.Errorf("endpoints %q, want %q", got, want)
	}
}

func TestListCases(t *testing.T) {
	t.Parallel()
	ppl := &fakePeople{}
	e := newEnvWith(t, envOpts{people: ppl})
	seedSection(t, e)
	member, other := memberID.String(), otherMember.String()
	tests := []struct {
		name, query string
		want        []int
	}{
		{"all", "", []int{6, 5, 4, 3, 2, 1}},
		{"member", "member=" + member, []int{4, 3, 2, 1}},
		{"members", "member=" + member + "&member=" + other, []int{6, 5, 4, 3, 2, 1}},
		{"100 member values", strings.Repeat("member="+member+"&", 99) + "member=" + member, []int{4, 3, 2, 1}},
		{"moderator", "moderator=" + ownerID.String(), []int{6, 3}},
		{"action", "action=timeout", []int{4, 2}},
		{"actions", "action=timeout&action=ban", []int{5, 4, 2}},
		{"source", "source=dashboard&source=antispam", []int{5, 2}},
		{"active", "active=true", []int{2}},
		{"active false", "active=false", []int{6, 5, 4, 3, 2, 1}},
		{"active, other actions", "active=true&action=ban", []int{}},
		{"text", "q=FLOOD", []int{4, 2}},
		{"text wildcards", "q=" + url.QueryEscape("0% off_"), []int{3}},
		{"text underscore literal", "q=spam_links", []int{}},
		{"short text with a member", "q=ai&member=" + other, []int{5}},
		{"combined", "member=" + member + "&moderator=" + staffID.String() + "&action=timeout&q=again", []int{4}},
		{"range", "from=2000-01-01T00:00:00Z&to=2999-01-01T00:00:00Z", []int{6, 5, 4, 3, 2, 1}},
		{"range in the past", "from=2000-01-01T00:00:00Z&to=2000-02-01T00:00:00Z", []int{}},
		{"limit", "limit=2", []int{6, 5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			page := list(t, e.mod, tt.query)
			if got := numbers(page.Items); !slices.Equal(got, tt.want) {
				t.Errorf("numbers %v, want %v", got, tt.want)
			}
			for _, r := range page.Items {
				for _, id := range []snowflake.ID{r.TargetID, *r.ModeratorID} {
					if page.People[id].Name != "user "+id.String() {
						t.Errorf("case %d: %d not named: %v", r.Number, id, page.People)
					}
				}
			}
		})
	}
}

func TestListCasesRows(t *testing.T) {
	t.Parallel()
	ppl := &fakePeople{}
	e := newEnvWith(t, envOpts{people: ppl})
	seedSection(t, e)
	stored, _, err := e.svc.Get(t.Context(), e.pool, discordtest.GuildID, 6)
	if err != nil {
		t.Fatal(err)
	}
	page := list(t, e.mod, "member="+otherMember.String())
	if len(page.Items) != 2 || page.Next != "" {
		t.Fatalf("page %+v", page)
	}
	kick, ban := page.Items[0], page.Items[1]
	wantReason := strings.Repeat("a", 150) + " " + strings.Repeat("b", 49) + "…"
	if kick.Reason != wantReason || kick.Action != "kick" || kick.TargetID != otherMember || *kick.ModeratorID != ownerID ||
		kick.Source != cases.SourceBot || kick.ExpiresAt != nil || !kick.CreatedAt.Equal(stored.CreatedAt) {
		t.Errorf("kick row %+v", kick)
	}
	if ban.Reason != "raid" || ban.Source != cases.SourceDashboard {
		t.Errorf("ban row %+v", ban)
	}
	// One lookup for the page, each person once.
	last := ppl.calls[len(ppl.calls)-1]
	if want := []snowflake.ID{staffID, otherMember, ownerID}; !sameIDs(last, want) {
		t.Errorf("resolved %v, want %v", last, want)
	}
	active := list(t, e.mod, "active=true").Items
	if len(active) != 1 || active[0].ExpiresAt == nil {
		t.Errorf("active rows %+v", active)
	}
}

func sameIDs(a, b []snowflake.ID) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func TestListCasesPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	seedSection(t, e)
	var got []int
	query := "limit=2&member=" + memberID.String()
	for range 5 {
		page := list(t, e.mod, query)
		got = append(got, numbers(page.Items)...)
		if page.Next == "" {
			break
		}
		query = "limit=2&member=" + memberID.String() + "&before=" + page.Next
	}
	if want := []int{4, 3, 2, 1}; !slices.Equal(got, want) {
		t.Errorf("pages %v, want %v", got, want)
	}
	// A page that ends exactly at the last case has no next.
	if page := list(t, e.mod, "limit=6"); page.Next != "" || len(page.Items) != 6 {
		t.Errorf("full page: next %q, %d rows", page.Next, len(page.Items))
	}
}

func TestListCasesRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const queryShort = "Search needs 3 letters or digits in a row, a member, or a range of at most 90 days."
	member := "&member=" + memberID.String()
	ids := func(name string, n, first int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = name + "=" + strconv.Itoa(first+i)
		}
		return strings.Join(parts, "&")
	}
	tests := []struct {
		name, query, code, msg string
	}{
		{"unknown parameter", "voided=true", webapi.CodeBadRequest, "Unknown parameter: voided."},
		{"bad member", "member=abc", webapi.CodeBadRequest, "Invalid parameter: member."},
		{"zero member", "member=0", webapi.CodeBadRequest, "Invalid parameter: member."},
		{"member past BIGINT", "member=9223372036854775808", webapi.CodeBadRequest, "Invalid parameter: member."},
		{"bad moderator", "moderator=-1", webapi.CodeBadRequest, "Invalid parameter: moderator."},
		{"26 members", ids("member", 26, 1), webapi.CodeBadRequest, "At most 25 values of member."},
		{"26 moderators", ids("moderator", 26, 1), webapi.CodeBadRequest, "At most 25 values of moderator."},
		{"101 member values", strings.Repeat("member=1&", 100) + "member=1", webapi.CodeBadRequest, "At most 25 values of member."},
		{"101 moderator values", strings.Repeat("moderator=1&", 100) + "moderator=1", webapi.CodeBadRequest, "At most 25 values of moderator."},
		{"bad action", "action=mute", webapi.CodeBadRequest, "Invalid parameter: action."},
		{"bad source", "source=cli", webapi.CodeBadRequest, "Invalid parameter: source."},
		{"bad active", "active=yes", webapi.CodeBadRequest, "Invalid parameter: active."},
		{"active twice", "active=true&active=true", webapi.CodeBadRequest, "Invalid parameter: active."},
		{"bad from", "from=yesterday", webapi.CodeBadRequest, "Invalid parameter: from."},
		{"to twice", "to=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00Z", webapi.CodeBadRequest, "Invalid parameter: to."},
		{"from after to", "from=2026-02-01T00:00:00Z&to=2026-01-01T00:00:00Z", webapi.CodeBadRequest, "From must be before To."},
		{"empty text", "q=+", webapi.CodeBadRequest, "Search must be 1 to 100 characters."},
		{"long text", "q=" + strings.Repeat("x", 101), webapi.CodeBadRequest, "Search must be 1 to 100 characters."},
		{"bad cursor", "before=abc", webapi.CodeBadCursor, "Invalid cursor."},
		{"cursor at zero", "before=" + webapi.Cursor(caseCursor{Number: 0}), webapi.CodeBadCursor, "Invalid cursor."},
		{"other cursor shape", "before=" + webapi.Cursor(struct {
			ID int64 `json:"id"`
		}{5}), webapi.CodeBadCursor, "Invalid cursor."},
		{"bad limit", "limit=101", webapi.CodeBadRequest, "Limit must be 1 to 100."},
		{"short text", "q=ab", CodeQueryShort, queryShort},
		{"short text, open range", "q=ab&from=2026-01-01T00:00:00Z", CodeQueryShort, queryShort},
		{
			"short text, 91 days", "q=ab&from=2026-01-01T00:00:00Z&to=2026-04-02T00:00:00Z",
			CodeQueryShort, queryShort,
		},
		{"short text, moderator only", "q=ab&moderator=" + staffID.String(), CodeQueryShort, queryShort},
		{"punctuation only", "q=---", CodeQueryShort, queryShort},
		{"no run of three", "q=a+b", CodeQueryShort, queryShort},
		{"no run of three, long", "q=" + url.QueryEscape("ab-cd ef"), CodeQueryShort, queryShort},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec, err := serveSection(t, e.mod, PathCases, "", tt.query)
			if err != nil {
				t.Fatal(err)
			}
			var body webapi.Envelope
			if jsonErr := json.Unmarshal(rec.Body.Bytes(), &body); jsonErr != nil {
				t.Fatal(jsonErr)
			}
			if rec.Code != http.StatusBadRequest || body.Error.Code != tt.code || body.Error.Message != tt.msg {
				t.Errorf("%d %+v, want 400 %s %q", rec.Code, body.Error, tt.code, tt.msg)
			}
		})
	}
	// The short text's allowances.
	for _, query := range []string{
		"q=ab" + member,
		"q=---" + member,
		"q=a+b" + member,
		"q=ab&from=2026-01-01T00:00:00Z&to=2026-04-01T00:00:00Z", // 90 days
		ids("member", 25, 1) + "&" + ids("moderator", 25, 1),     // the cap
		ids("member", 25, 1) + "&" + ids("member", 25, 1),        // repeats count once
	} {
		if rec, err := serveSection(t, e.mod, PathCases, "", query); err != nil || rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s %v", query, rec.Code, rec.Body, err)
		}
	}
}

func TestListCasesTooBroad(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOpts{wrap: func(s caseStore) caseStore {
		return searchHook{caseStore: s, search: func(ctx context.Context, q db.DBTX) error {
			if _, err := q.Exec(ctx, "SET LOCAL statement_timeout = 1"); err != nil {
				return err
			}
			_, err := q.Exec(ctx, "SELECT pg_sleep(1)")
			return err
		}}
	}})
	_, err := serveSection(t, e.mod, PathCases, "", "")
	if !errors.Is(err, db.ErrReadTimeout) {
		t.Errorf("error %v, want db.ErrReadTimeout (the dashboard's too_broad)", err)
	}
}

func TestGetCase(t *testing.T) {
	t.Parallel()
	ppl := &fakePeople{}
	e := newEnvWith(t, envOpts{people: ppl})
	created := seedSection(t, e)
	// Case 1 posted to the mod log, then its reason edited.
	e.svc.Post(t.Context(), created[0].ID, logpost.Post{})
	e.posts.Flush(t.Context())
	edited := testNow().Truncate(time.Microsecond)
	if _, _, err := e.svc.UpdateReason(t.Context(), e.pool, discordtest.GuildID, 1,
		cases.ReasonEdit{Reason: "spam links, twice", By: editorID, At: edited}); err != nil {
		t.Fatal(err)
	}
	stored, _, err := e.svc.Get(t.Context(), e.pool, discordtest.GuildID, 1)
	if err != nil || stored.LogMessageID == 0 {
		t.Fatalf("case 1 not posted: %+v %v", stored, err)
	}
	rec, err := serveSection(t, e.mod, PathCase, "1", "")
	if err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, err)
	}
	var c Case
	if jsonErr := json.Unmarshal(rec.Body.Bytes(), &c); jsonErr != nil {
		t.Fatal(jsonErr)
	}
	wantJump := "https://discord.com/channels/" + discordtest.GuildID.String() + "/" + stored.LogChannelID.String() + "/" +
		stored.LogMessageID.String()
	if c.Number != 1 || c.Action != "warn" || c.Reason != "spam links, twice" || c.JumpURL != wantJump ||
		c.ReasonEditedBy == nil || *c.ReasonEditedBy != editorID || c.ReasonEditedAt == nil ||
		!c.ReasonEditedAt.Equal(edited) || c.AuditEntryID != nil || c.ExpiresAt != nil ||
		c.Actions == nil || len(c.Actions) != 0 || c.Extra == nil {
		t.Errorf("case %+v", c)
	}
	for _, id := range []snowflake.ID{memberID, staffID, editorID} {
		if c.People[id].Name != "user "+id.String() {
			t.Errorf("%d not named: %v", id, c.People)
		}
	}
	// Without a post or an edit.
	rec, err = serveSection(t, e.mod, PathCase, "2", "")
	if err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, err)
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["active"]; ok {
		t.Error("active sent: the column isn't kept yet")
	}
	for k, want := range map[string]any{"jumpUrl": "", "reasonEditedBy": nil, "reasonEditedAt": nil, "auditEntryId": nil, "source": "antispam"} {
		if v, ok := raw[k]; !ok || v != want {
			t.Errorf("%s = %v (present %v), want %v", k, v, ok, want)
		}
	}
	if raw["expiresAt"] == nil {
		t.Error("expiresAt null for a timeout")
	}
}

func TestGetCaseNotFound(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	seedSection(t, e)
	// Another server's cases go up to 8: its 7 and 8 aren't this server's.
	const otherGuild = snowflake.ID(1215000000000000998)
	for range 8 {
		if _, err := e.svc.Create(t.Context(), e.pool, cases.New{
			GuildID: otherGuild, Action: "warn", TargetID: memberID, ModeratorID: staffID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"7", "8", "0", "01", "-1", "abc", "2147483648", "99999999999999999999"} {
		rec, err := serveSection(t, e.mod, PathCase, n, "")
		if err != nil || rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_found"`) {
			t.Errorf("%s: %d %s %v", n, rec.Code, rec.Body, err)
		}
	}
}

func TestRowReason(t *testing.T) {
	t.Parallel()
	tests := []struct{ in, want string }{
		{"", ""},
		{"spam", "spam"},
		{"one\ntwo\r\nthree\u2028four\u2029five", "one two three four five"},
		{"tab\there\vvt\fff\u0085nel", "tab here vt ff nel"},
		{"\n\nlead and trail\n", "lead and trail"},
		{strings.Repeat("é", 200), strings.Repeat("é", 200)},
		{strings.Repeat("é", 201), strings.Repeat("é", 200) + "…"},
		{strings.Repeat("a", 199) + " b", strings.Repeat("a", 199) + "…"},
		// e and a combining acute accent: one character, never split.
		{strings.Repeat("e\u0301", 201), strings.Repeat("e\u0301", 200) + "…"},
		{strings.Repeat("e\u0301", 200), strings.Repeat("e\u0301", 200)},
	}
	for _, tt := range tests {
		if got := rowReason(tt.in); got != tt.want {
			t.Errorf("rowReason(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
