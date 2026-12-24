package settingsapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// revisions is a history answering its rows, whatever is asked, up to the limit.
type revisions struct {
	rows  []settings.GroupChange
	asked []settings.HistoryFilter
}

func (r *revisions) History(_ context.Context, f settings.HistoryFilter) ([]settings.GroupChange, error) {
	r.asked = append(r.asked, f)
	return r.rows[:min(len(r.rows), f.Limit)], nil
}

// named names everyone "name-<id>".
type named struct{}

func (named) Resolve(_ context.Context, ids []snowflake.ID, _ map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	out := map[snowflake.ID]people.Person{}
	for _, id := range ids {
		out[id] = people.Person{ID: id, Name: "name-" + id.String()}
	}
	return out
}

func at(day int) time.Time { return time.Date(2026, 12, day, 12, 0, 0, 123456000, time.UTC) }

// historyOf serves GET /history?query to v over rows.
func historyOf(t *testing.T, v webapi.Viewer, query string, rev *revisions) (*httptest.ResponseRecorder, settingsapi.History) {
	t.Helper()
	return historyOn(t, testCache(t), v, query, rev, sampleGroup(t), sharedGroup(t))
}

// historyOn is historyOf over these groups and cache.
func historyOn(t *testing.T, c settingsapi.Cache, v webapi.Viewer, query string, rev *revisions, groups ...settingsapi.Editor,
) (*httptest.ResponseRecorder, settingsapi.History) {
	t.Helper()
	a, err := settingsapi.New(settingsapi.Deps{
		Groups: groups, Cache: c, GuildID: guild,
		Locales: i18ntest.Fixed{Printer: english(t)}, Scopes: scopeNames{}, Revisions: rev, People: named{},
		Description: noDescription,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), v), http.MethodGet, "/x?"+query, nil)
	rec := httptest.NewRecorder()
	if err := endpoint(t, a, http.MethodGet, settingsapi.PathHistory).Serve(rec, r); err != nil {
		ae, ok := err.(*webapi.Error) //nolint:errorlint // handlers return it bare for the viewer
		if !ok {
			t.Fatal(err)
		}
		writeEnvelope(rec, ae)
		return rec, settingsapi.History{}
	}
	return rec, decode[settingsapi.History](t, rec)
}

func text(s ...string) settingsapi.SettingValue {
	return settingsapi.SettingValue{Text: append([]string{}, s...)}
}

func TestHistoryWording(t *testing.T) {
	t.Parallel()
	staff, admin := viewers()
	def := func(s ...string) settingsapi.SettingValue {
		v := text(s...)
		v.Default = true
		return v
	}
	for _, tt := range []struct {
		name          string
		admin         bool
		before, after map[string]json.RawMessage
		want          []settingsapi.SettingChange
	}{
		{
			"scalars in form order, the default's text for what a document lacks", false,
			raw("mode", `"a"`, "wait", `"1m"`), raw("mode", `"b"`, "wait", `"1h30m"`, "count", "5", "shadow", "false"),
			[]settingsapi.SettingChange{
				{Key: "shadow", Label: "Shadow mode", Before: def("On"), After: text("Off")},
				{Key: "count", Label: "Count", Before: def("3"), After: text("5")},
				{Key: "wait", Label: "Wait", Before: text("1m"), After: text("1h30m")},
				{Key: "mode", Label: "Mode", Before: text("Alpha"), After: text("Beta")},
			},
		},
		{
			"names; a channel the viewer can't see and one that is gone by ID", false,
			raw("room", `"12"`, "boss", "null"), raw("room", `"11"`, "boss", `"21"`),
			[]settingsapi.SettingChange{
				{Key: "boss", Label: "Boss", Before: text(), After: text("@Mods")},
				{Key: "room", Label: "Room", Before: text("#general"), After: text("11")},
			},
		},
		{
			"an Admin sees every channel", true,
			raw("room", `"404"`), raw("room", `"11"`),
			[]settingsapi.SettingChange{{Key: "room", Label: "Room", Before: text("404"), After: text("#rules")}},
		},
		{
			"@everyone once", false, raw("boss", "null"), raw("boss", `"100"`),
			[]settingsapi.SettingChange{{Key: "boss", Label: "Boss", Before: text(), After: text("@everyone")}},
		},
		{
			"records by what went and came", false,
			raw("steps", `[{"action":"warn","span":"0"},{"action":"warn","span":"10m"}]`),
			raw("steps", `[{"action":"warn","span":"0"},{"action":"ban","span":"1d"}]`),
			[]settingsapi.SettingChange{{
				Key: "steps", Label: "Steps", Entries: true,
				Before: text("Action: Warning, Duration: 10m"), After: text("Action: Ban, Duration: 1d"),
			}},
		},
		{
			"records only reordered: both lists", false,
			raw("steps", `[{"action":"warn","span":"0"},{"action":"ban","span":"0"}]`),
			raw("steps", `[{"action":"ban","span":"0"},{"action":"warn","span":"0"}]`),
			[]settingsapi.SettingChange{{
				Key: "steps", Label: "Steps",
				Before: text("Action: Warning, Duration: 0", "Action: Ban, Duration: 0"),
				After:  text("Action: Ban, Duration: 0", "Action: Warning, Duration: 0"),
			}},
		},
		{
			"what no longer reads: a removed key, choice, record field, another kind", false,
			raw("mode", `"z"`, "count", `"many"`, "old", `{"a":[1,2],"b":true}`, "steps", `[{"action":"mute","level":3}]`),
			raw("mode", `"a"`, "count", "4", "older", "1234567", "steps", `[]`),
			[]settingsapi.SettingChange{
				{Key: "count", Label: "Count", Before: text("many"), After: text("4")},
				{Key: "mode", Label: "Mode", Before: text("z"), After: text("Alpha")},
				{Key: "steps", Label: "Steps", Entries: true, Before: text("Action: mute, level: 3"), After: text()},
				{Key: "old", Label: "old", Before: text("a: 1, 2, b: On"), After: text()},
				{Key: "older", Label: "older", Before: text(), After: text("1234567")},
			},
		},
		{
			"only written otherwise: no change", false, raw("wait", `"60s"`, "old", "1"), raw("wait", `"1m"`, "old", "1"),
			[]settingsapi.SettingChange{},
		},
		{"the first start", false, nil, raw("count", "5"), []settingsapi.SettingChange{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := staff
			if tt.admin {
				v = admin
			}
			rec, got := historyOf(t, v, "", &revisions{rows: []settings.GroupChange{{
				Group:  "sample",
				Change: settings.Change{Version: 7, Before: tt.before, After: tt.after, ActorID: 777, Via: "cli", At: at(1)},
			}}})
			if len(got.Items) != 1 {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			want := settingsapi.HistoryEntry{Group: "sample", Title: "Sample", Revision: 7, At: at(1), By: "777", Via: "cli", Changes: tt.want}
			if !reflect.DeepEqual(got.Items[0], want) {
				t.Errorf("entry =\n%+v, want\n%+v", got.Items[0], want)
			}
			if got.People[777].Name != "name-777" {
				t.Errorf("people = %v", got.People)
			}
		})
	}
}

// lists is a group with a role list and a channel.
type lists struct {
	Crew []snowflake.ID
	Room snowflake.ID
}

func (lists) Validate() error { return nil }

// TestHistorySameNames: roles and channels are told apart by ID, which shows where names are the same.
func TestHistorySameNames(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	c := testCache(t)
	c.AddChannel(channel(t, `{"id":"15","type":0,"guild_id":"100","name":"general","position":3}`))
	c.AddRole(discord.Role{ID: 24, GuildID: guild, Name: "Mods", Position: 3})
	g := &fakeGroup{Group: describe(t, settings.Spec[lists]{
		Name: "sample", Module: "sample", Default: func() lists { return lists{} },
		Fields: []settings.Field[lists]{
			settings.Roles("crew", func(l *lists) *[]snowflake.ID { return &l.Crew }, settings.Opts{Section: "limits"}),
			settings.Channel("room", func(l *lists) *snowflake.ID { return &l.Room }, settings.Opts{Section: "limits"}),
		},
	})}
	for _, tt := range []struct {
		name          string
		before, after map[string]json.RawMessage
		want          settingsapi.SettingChange
	}{
		{
			"a channel", raw("room", `"12"`), raw("room", `"15"`),
			settingsapi.SettingChange{Key: "room", Label: "Room", Before: text("#general (12)"), After: text("#general (15)")},
		},
		{
			"one role for another", raw("crew", `["21","22"]`), raw("crew", `["24","22"]`),
			settingsapi.SettingChange{Key: "crew", Label: "Crew", Entries: true, Before: text("@Mods (21)"), After: text("@Mods (24)")},
		},
		{
			"beside one that stays", raw("crew", `["21"]`), raw("crew", `["21","24"]`),
			settingsapi.SettingChange{Key: "crew", Label: "Crew", Entries: true, Before: text(), After: text("@Mods (24)")},
		},
		{
			"alone: no ID", raw("crew", `["22"]`), raw("crew", `["24","22"]`),
			settingsapi.SettingChange{Key: "crew", Label: "Crew", Entries: true, Before: text(), After: text("@Mods")},
		},
	} {
		_, got := historyOn(t, c, staff, "", &revisions{rows: []settings.GroupChange{{
			Group: "sample", Change: settings.Change{Version: 7, Before: tt.before, After: tt.after, Via: "cli", At: at(1)},
		}}}, g)
		if len(got.Items) != 1 || !reflect.DeepEqual(got.Items[0].Changes, []settingsapi.SettingChange{tt.want}) {
			t.Errorf("%s = %+v, want %+v", tt.name, got.Items, tt.want)
		}
	}
}

// TestHistoryUnreadable: a row that isn't a document shows without changes, and says so.
func TestHistoryUnreadable(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	_, got := historyOf(t, staff, "", &revisions{rows: []settings.GroupChange{
		{Group: "sample", Change: settings.Change{Version: 3, Before: raw("count", "4"), After: raw("count", "5"), Via: "cli", At: at(2)}},
		{Group: "sample", Change: settings.Change{Version: 2, ActorID: 777, Via: "cli", At: at(1)}, Unreadable: true},
	}})
	want := settingsapi.HistoryEntry{
		Group: "sample", Title: "Sample", Revision: 2, At: at(1), By: "777", Via: "cli",
		Changes: []settingsapi.SettingChange{}, Unreadable: true,
	}
	if len(got.Items) != 2 || got.Items[0].Unreadable || len(got.Items[0].Changes) != 1 || !reflect.DeepEqual(got.Items[1], want) {
		t.Errorf("items = %+v", got.Items)
	}
}

// TestHistoryGoneGroup: the revisions of a group the bot no longer has show by their keys.
func TestHistoryGoneGroup(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	_, got := historyOf(t, staff, "", &revisions{rows: []settings.GroupChange{{
		Group: "gone", Change: settings.Change{Version: 2, Before: raw("a", "null"), After: raw("a", `["x","y"]`), Via: "cli", At: at(1)},
	}}})
	want := settingsapi.HistoryEntry{
		Group: "gone", Title: "gone", Revision: 2, At: at(1), Via: "cli",
		Changes: []settingsapi.SettingChange{{Key: "a", Label: "a", Entries: true, Before: text(), After: text("x", "y")}},
	}
	if len(got.Items) != 1 || !reflect.DeepEqual(got.Items[0], want) {
		t.Errorf("items = %+v, want %+v", got.Items, want)
	}
}

func TestHistoryFilter(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	rev := &revisions{rows: []settings.GroupChange{
		{Group: "sample", Change: settings.Change{Version: 3, At: at(3)}},
		{Group: "shared", Change: settings.Change{Version: 2, At: at(2)}},
		{Group: "sample", Change: settings.Change{Version: 2, At: at(1)}},
	}}
	from, to := at(1), at(9)
	_, page := historyOf(t, staff, "group=sample&user=777&from=2026-12-01T12:00:00.123456Z&to=2026-12-09T12:00:00.123456Z&limit=2", rev)
	want := settings.HistoryFilter{Group: "sample", Except: []string{"access"}, Actor: 777, From: &from, To: &to, Limit: 3}
	if !reflect.DeepEqual(rev.asked[0], want) {
		t.Errorf("asked %+v, want %+v", rev.asked[0], want)
	}
	if len(page.Items) != 2 || page.Next == "" {
		t.Fatalf("page = %+v", page)
	}
	historyOf(t, staff, "before="+page.Next, rev)
	if got := rev.asked[1].Before; got == nil || *got != (settings.Position{At: at(2), Group: "shared", Version: 2}) {
		t.Errorf("continued below %+v", got)
	}
	if _, last := historyOf(t, staff, "limit=3", rev); last.Next != "" || len(last.Items) != 3 {
		t.Errorf("last page = %+v", last)
	}
	for _, bad := range []string{
		"group=", "group=No", "group=a&group=b", "user=x", "user=0", "from=yesterday", "limit=0", "nope=1", "before=x",
		"from=2026-12-09T00:00:00Z&to=2026-12-01T00:00:00Z",
		"before=" + webapi.Cursor(struct {
			At       time.Time `json:"at"`
			Group    string    `json:"group"`
			Revision int64     `json:"revision"`
		}{at(1), "a\x00", 1}),
	} {
		if rec, _ := historyOf(t, staff, bad, &revisions{}); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
}

// pastGroup is a group with one past revision.
type pastGroup struct {
	*fakeGroup
	past settings.Change
}

func (g pastGroup) History(_ context.Context, before int64, _ int) ([]settings.Change, error) {
	if before <= g.past.Version {
		return nil, nil
	}
	return []settings.Change{g.past}, nil
}

// TestRevision: what restoring a revision fills in: valid values in their canonical form, a gone
// choice as it was, and by name only what the form can't hold.
func TestRevision(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	g := pastGroup{sampleGroup(t), settings.Change{Version: 2, After: raw(
		"count", `"many"`, "wait", `"60s"`, "mode", `"z"`, "room", `"404"`, "boss", "null", "old", "1",
		"steps", `[{"action":"warn","level":3},{"action":"warn","level":4}]`, "feeds", `[{"url":5}]`,
	)}}
	get := func(group, revision string) *httptest.ResponseRecorder {
		a := newAPI(t, english(t), g)
		r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), staff), http.MethodGet, "/x", nil)
		r.SetPathValue("group", group)
		r.SetPathValue("revision", revision)
		rec := httptest.NewRecorder()
		if err := endpoint(t, a, http.MethodGet, settingsapi.PathRevision).Serve(rec, r); err != nil {
			ae, ok := err.(*webapi.Error) //nolint:errorlint // handlers return it bare for the viewer
			if !ok {
				t.Fatal(err)
			}
			writeEnvelope(rec, ae)
		}
		return rec
	}
	rec := get("sample", "2")
	var got settingsapi.Revision
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	values := map[string]string{}
	for k, v := range got.Values {
		values[k] = string(v)
	}
	want := map[string]string{
		"wait": `"1m"`, "mode": `"z"`, "room": `"404"`, "boss": "null", "steps": `[{"action":"warn","span":"0"},{"action":"warn","span":"0"}]`,
	}
	if !reflect.DeepEqual(values, want) {
		t.Errorf("values = %v, want %v", values, want)
	}
	if strings.Join(got.Lost, " ") != "count feeds old steps.level" || got.Revision != 2 {
		t.Errorf("revision = %+v", got)
	}
	for _, p := range [][2]string{{"sample", "1"}, {"sample", "3"}, {"sample", "x"}, {"access", "2"}, {"nope", "2"}} {
		if rec := get(p[0], p[1]); rec.Code != http.StatusNotFound {
			t.Errorf("%v: %d %s", p, rec.Code, rec.Body)
		}
	}
}

// historyGroup is a group with a history, newest first.
type historyGroup struct {
	*fakeGroup
	changes []settings.Change
}

func (g historyGroup) History(_ context.Context, before int64, limit int) ([]settings.Change, error) {
	var out []settings.Change
	for _, c := range g.changes {
		if (before == 0 || c.Version < before) && len(out) < limit {
			out = append(out, c)
		}
	}
	return out, nil
}

// TestRevisionBeforeUpgrade: a revision older than the upgrade that brought a setting in names it as
// one restoring leaves alone, however far back; one that merely lacks a setting doesn't, nor does the
// upgrade's own.
func TestRevisionBeforeUpgrade(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	changes := []settings.Change{
		{Version: 1, After: raw("count", "1"), Via: settings.ViaSeed},
		{Version: 2, Before: raw("count", "1"), After: raw("count", "1", "room", `"11"`, "boss", "null"), Via: settings.ViaUpgrade},
	}
	for v := int64(3); v <= 250; v++ {
		changes = append(changes, settings.Change{Version: v, Before: changes[v-2].After, After: raw("count", "2", "wait", `"1m"`), Via: settings.ViaDashboard})
	}
	slices.Reverse(changes)
	g := historyGroup{sampleGroup(t), changes}
	for revision, want := range map[string]string{"1": "boss room", "2": "", "3": "", "250": ""} {
		a := newAPI(t, english(t), g)
		r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), staff), http.MethodGet, "/x", nil)
		r.SetPathValue("group", "sample")
		r.SetPathValue("revision", revision)
		rec := httptest.NewRecorder()
		if err := endpoint(t, a, http.MethodGet, settingsapi.PathRevision).Serve(rec, r); err != nil {
			t.Fatal(err)
		}
		var got settingsapi.Revision
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if strings.Join(got.Lost, " ") != want {
			t.Errorf("revision %s: lost %v, want %q", revision, got.Lost, want)
		}
	}
}
