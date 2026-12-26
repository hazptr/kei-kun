package settingsapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people/peopletest"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/webapi"
	"github.com/hazptr/kei-kun/locales"
)

const guild snowflake.ID = 100

// sample is a settings group with one field of most kinds.
type sample struct {
	Shadow bool
	Count  int
	Wait   time.Duration
	Mode   string
	Room   snowflake.ID
	Boss   snowflake.ID
	Steps  []step
	Feeds  []feed
}

// feed is an item of sample's second records field: a string natural key and a channel.
type feed struct {
	URL  string
	Room snowflake.ID
	Note string
}

// step is an item of sample's records field.
type step struct {
	Action string
	Span   time.Duration
}

func (s sample) Validate() error {
	var errs []error
	if s.Count <= 0 {
		errs = append(errs, core.ErrAboveZero("count"))
	}
	return errors.Join(errs...)
}

func sampleSpec() settings.Spec[sample] {
	return settings.Spec[sample]{
		Name: "sample", Module: "sample",
		Default: func() sample { return sample{Shadow: true, Count: 3, Wait: time.Minute, Mode: "a"} },
		Fields: []settings.Field[sample]{
			settings.Bool("shadow", func(s *sample) *bool { return &s.Shadow }, settings.Opts{Section: "limits"}),
			settings.Int("count", func(s *sample) *int { return &s.Count }, settings.Opts{
				Section: "limits",
			}),
			settings.Duration("wait", func(s *sample) *time.Duration { return &s.Wait }, settings.Opts{
				Section: "limits",
			}),
			settings.Enum("mode", func(s *sample) *string { return &s.Mode },
				[]settings.Choice{{Value: "a"}, {Value: "b"}},
				settings.Opts{Section: "behaviour"}),
			settings.Role("boss", func(s *sample) *snowflake.ID { return &s.Boss }, settings.Opts{
				Section: "behaviour", Protected: true,
			}),
			settings.Channel("room", func(s *sample) *snowflake.ID { return &s.Room }, settings.Opts{
				Section:      "behaviour",
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText},
			}),
			settings.Records("steps", func(s *sample) *[]step { return &s.Steps }, []settings.Field[step]{
				settings.Enum("action", func(s *step) *string { return &s.Action },
					[]settings.Choice{{Value: "warn"}, {Value: "ban"}},
					settings.Opts{}),
				settings.Duration("span", func(s *step) *time.Duration { return &s.Span }, settings.Opts{}),
			}, settings.Opts{Section: "behaviour", MaxItems: 3}),
			settings.Records("feeds", func(s *sample) *[]feed { return &s.Feeds }, []settings.Field[feed]{
				settings.String("url", func(f *feed) *string { return &f.URL }, settings.Opts{
					MaxLen: 200, NaturalKey: true,
				}),
				settings.Channel("room", func(f *feed) *snowflake.ID { return &f.Room }, settings.Opts{
					ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews},
				}),
				settings.String("note", func(f *feed) *string { return &f.Note }, settings.Opts{
					Optional: true,
				}),
			}, settings.Opts{Section: "behaviour", MaxItems: 5}),
		},
	}
}

// testEnglish is the English of sampleSpec (settingstest.English), with the text its keys don't
// spell.
func testEnglish(t *testing.T) settings.English {
	t.Helper()
	return settingstest.English(t, map[core.MsgID]string{
		"sample.settings.shadow.label":      "Shadow mode",
		"sample.settings.count.help":        "How many.",
		"sample.settings.wait.help":         "How long.",
		"sample.settings.mode.a":            "Alpha",
		"sample.settings.mode.b":            "Beta",
		"sample.settings.steps.action.warn": "Warning",
		"sample.settings.steps.span.label":  "Duration",
		"sample.settings.feeds.url.label":   "URL",
		"sample.settings.feeds.room.label":  "Channel",
		"sample.settings.feeds.note.help":   "Shown with each post.",
	})
}

// fakeGroup is a described group whose snapshot and Set the test decides.
type fakeGroup struct {
	*settings.Group
	snap  settings.Doc
	set   func(p settings.Patch) (settings.Doc, error)
	calls []setCall
}

type setCall struct {
	actor settings.Actor
	patch settings.Patch
}

func (f *fakeGroup) Snapshot() settings.Doc { return f.snap }

func (f *fakeGroup) Set(_ context.Context, a settings.Actor, p settings.Patch) (settings.Doc, error) {
	f.calls = append(f.calls, setCall{a, p})
	return f.set(p)
}

func describe[T core.Settings](t *testing.T, s settings.Spec[T]) *settings.Group {
	t.Helper()
	g, err := settings.Describe(settings.NewRegistry(nil, guild, testEnglish(t), slog.New(slog.DiscardHandler)), s)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func raw(kv ...string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i]] = json.RawMessage(kv[i+1])
	}
	return out
}

// channel is a guild channel from its Discord JSON.
func channel(t *testing.T, js string) discord.GuildChannel {
	t.Helper()
	var u discord.UnmarshalChannel
	if err := json.Unmarshal([]byte(js), &u); err != nil {
		t.Fatal(err)
	}
	c, ok := u.Channel.(discord.GuildChannel)
	if !ok {
		t.Fatalf("%s: not a guild channel", js)
	}
	return c
}

// Discord's permission bits as the JSON of an overwrite writes them.
const (
	viewBit   = "1024"        // View Channel
	threadBit = "17179869184" // Manage Threads
)

// testCache is disgo's real cache (the flags the bot runs with) holding guild 100 (owner 900):
// @everyone may view channels, role 21 (Mods) is the staff viewer 501's; channel 11 denies
// @everyone View Channel, so 501 can't see it; 13 is a public thread under 12; a channel and a
// role of another guild (7) are there too.
func testCache(t *testing.T) cache.Caches {
	t.Helper()
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guild, OwnerID: 900}})
	for _, ch := range []string{
		`{"id":"12","type":0,"guild_id":"100","name":"general","position":2,"parent_id":"10"}`,
		`{"id":"10","type":4,"guild_id":"100","name":"Text","position":0}`,
		`{"id":"11","type":0,"guild_id":"100","name":"rules","position":1,"parent_id":"10",
			"permission_overwrites":[{"id":"100","type":0,"allow":"0","deny":"` + viewBit + `"}]}`,
		`{"id":"13","type":11,"guild_id":"100","name":"a thread","parent_id":"12"}`,
		`{"id":"99","type":0,"guild_id":"7","name":"elsewhere"}`,
	} {
		c.AddChannel(channel(t, ch))
	}
	roles := []discord.Role{
		{ID: guild, GuildID: guild, Name: "@everyone", Position: 0, Permissions: discord.PermissionViewChannel},
		{ID: 21, GuildID: guild, Name: "Mods", Color: 0x3498DB, Position: 2},
		{ID: 22, GuildID: guild, Name: "Bot", Position: 1, Managed: true},
		{ID: 23, GuildID: 7, Name: "Elsewhere", Position: 5},
	}
	for i := range roles {
		c.AddRole(roles[i])
	}
	c.AddMember(discord.Member{User: discord.User{ID: 501}, GuildID: guild, RoleIDs: []snowflake.ID{21}})
	return c
}

// english is the English printer over the shipped catalogs.
func english(t *testing.T) *i18n.Printer {
	t.Helper()
	c, err := i18n.Load(locales.FS)
	if err != nil {
		t.Fatal(err)
	}
	return c.Printer(language.English)
}

func newAPI(t *testing.T, p *i18n.Printer, groups ...settingsapi.Editor) *settingsapi.API {
	t.Helper()
	return newAPIOn(t, testCache(t), p, groups...)
}

func newAPIOn(t *testing.T, c settingsapi.Cache, p *i18n.Printer, groups ...settingsapi.Editor) *settingsapi.API {
	t.Helper()
	return newAPIWith(t, c, i18ntest.Fixed{Printer: p}, groups...)
}

// newAPIWith is the section over groups, cache c and the locale picker l.
func newAPIWith(t *testing.T, c settingsapi.Cache, l localePicker, groups ...settingsapi.Editor) *settingsapi.API {
	t.Helper()
	a, err := settingsapi.New(settingsapi.Deps{
		Groups: groups, Cache: c, GuildID: guild, Locales: l, Scopes: scopeNames{}, Revisions: &revisions{}, People: &peopletest.Names{},
		Description: noDescription,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func noDescription(context.Context) (string, error) { return "", nil }

// titled is a group's name and title, for the capabilities' labels.
type titled string

func (n titled) Name() string { return string(n) }
func (n titled) Title() core.Msg {
	return core.Msg{ID: core.MsgID(string(n) + ".settings.title"), Pattern: "Sample"}
}

// scopeNames names the scopes "sample.exempt" and
// "sample.quiet" (none, default); others are undeclared.
type scopeNames struct{}

// Label is the label the section declares for c, or the module's of "sample.act" and
// "sample.warn".
func (scopeNames) Label(c core.CapID) (core.Msg, bool) {
	if c == "sample.act" {
		return core.Msg{ID: "sample.cap_act", Pattern: "Act on members"}, true
	}
	if c == "sample.warn" {
		return core.Msg{ID: "sample.cap_warn", Pattern: "Warn members"}, true
	}
	caps := settingsapi.Capabilities([]titled{"sample"})
	for i := range caps {
		if caps[i].ID == c {
			return caps[i].Label, true
		}
	}
	return core.Msg{}, false
}

func (scopeNames) ScopeLabel(scope core.ScopeID) (core.Msg, bool) {
	switch scope {
	case "sample.exempt":
		return core.Msg{ID: "sample.scope_exempt", Pattern: "Exempt"}, true
	case "sample.quiet":
		return core.Msg{ID: "sample.scope_quiet", Pattern: "Quiet"}, true
	default:
		return core.Msg{}, false
	}
}

// localePicker is what the section uses of i18n.Locales.
type localePicker interface {
	ForRequest(r *http.Request) *i18n.Printer
	ForServer() *i18n.Printer
}

// endpoint finds the section's endpoint method path.
func endpoint(t *testing.T, a *settingsapi.API, method, path string) webapi.Endpoint {
	t.Helper()
	s, err := webapi.Collect(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range s.Endpoints {
		if e.Method == method && e.Path == path {
			return e
		}
	}
	t.Fatalf("no endpoint %s %s", method, path)
	return webapi.Endpoint{}
}

// call serves one request as viewer v; group fills {group}. It returns the response and the
// audit summary the handler set.
func call(t *testing.T, a *settingsapi.API, v webapi.Viewer, method, path, group, body string,
) (*httptest.ResponseRecorder, string) {
	t.Helper()
	return callWith(t, a, v, method, path, group, body, nil)
}

// callWith is call with header's fields set on the request.
func callWith(t *testing.T, a *settingsapi.API, v webapi.Viewer, method, path, group, body string, header http.Header,
) (*httptest.ResponseRecorder, string) {
	t.Helper()
	e := endpoint(t, a, method, path)
	r := httptest.NewRequestWithContext(t.Context(), method, "/x", strings.NewReader(body))
	for k, vs := range header {
		r.Header[k] = vs
	}
	if group != "" {
		r.SetPathValue("group", group)
	}
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), v))
	r = r.WithContext(ctx)
	rec := httptest.NewRecorder()
	if err := e.Serve(rec, r); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		writeEnvelope(rec, ae)
	}
	return rec, summary()
}

// writeEnvelope writes e as the dashboard writes it, in English.
func writeEnvelope(w http.ResponseWriter, e *webapi.Error) {
	webapi.WriteError(w, englishText{}, e, "")
}

// englishText renders a message in English, as the shipped catalog does (core.Msg.English).
type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return v
}

// errorBody is the envelope with the group as its data.
type errorBody struct {
	Error struct {
		Code    string              `json:"code"`
		Message string              `json:"message"`
		Fields  []webapi.FieldError `json:"fields"`
		Data    *settingsapi.Group  `json:"data"`
	} `json:"error"`
}

// The viewers: staff (role 21, every settings capability but settings.protected), and an Admin
// (Administrator, every settings capability).
func viewers() (staff, admin webapi.Viewer) {
	editor := []core.CapID{settingsapi.CapView, settingsapi.CapGroup("sample"), settingsapi.CapGroup("shared")}
	staff = viewer(501, []snowflake.ID{21}, 0, editor...)
	admin = viewer(502, nil, discord.PermissionAdministrator, slices.Concat(editor, []core.CapID{settingsapi.CapProtected})...)
	admin.Name, admin.Admin = "admin", true
	return staff, admin
}

// viewer is a viewer whose session member is user with roles and perms, holding caps.
func viewer(user snowflake.ID, roles []snowflake.ID, perms discord.Permissions, caps ...core.CapID) webapi.Viewer {
	caps = slices.Clone(caps)
	slices.Sort(caps)
	return webapi.Viewer{
		UserID: user, Name: "staff", Caps: caps,
		Member: core.Member{UserID: user, RoleIDs: roles, Permissions: perms},
	}
}

func sampleGroup(t *testing.T) *fakeGroup {
	t.Helper()
	return &fakeGroup{
		Group: describe(t, sampleSpec()),
		snap: settings.Doc{
			Exists: true, Version: 4, Values: raw("count", "5", "wait", `"1m"`, "room", `"11"`),
			UpdatedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), UpdatedBy: 777, Via: "cli",
		},
	}
}

func sharedGroup(t *testing.T) *fakeGroup {
	t.Helper()
	return &fakeGroup{
		Group: describe(t, settings.SharedSpec(i18ntest.ShippedLocales[settings.LiteralChoice](t))),
		snap:  settings.Doc{Exists: true, Version: 1, Values: raw("log_mod", `"12"`)},
	}
}

func TestIndex(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	a := newAPI(t, english(t), sampleGroup(t), sharedGroup(t))
	rec, _ := call(t, a, staff, http.MethodGet, settingsapi.PathGroups, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	idx := decode[settingsapi.Index](t, rec)
	if len(idx.Groups) != 2 || idx.Groups[0].Name != "sample" || idx.Groups[1].Name != "shared" {
		t.Fatalf("groups = %+v", idx.Groups)
	}
	g := idx.Groups[0]
	if g.Version != 4 || g.UpdatedBy != "777" || g.Module != "sample" || g.Title != "Sample" || g.Restart || g.Via != "cli" {
		t.Errorf("group = %+v", g)
	}
	if g.UpdatedAt == nil || !g.UpdatedAt.Equal(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("updatedAt = %v", g.UpdatedAt)
	}
	// A group never saved has no time, not Go's zero time.
	if idx.Groups[1].UpdatedAt != nil {
		t.Errorf("shared updatedAt = %v, want null", idx.Groups[1].UpdatedAt)
	}
	sections := make([]string, 0, len(g.Sections))
	var keys []string
	for _, s := range g.Sections {
		sections = append(sections, s.Title)
		for _, f := range s.Fields {
			keys = append(keys, f.Key)
		}
	}
	if want := []string{"Limits", "Behaviour"}; !slices.Equal(sections, want) {
		t.Errorf("sections = %v, want %v", sections, want)
	}
	if want := []string{"shadow", "count", "wait", "mode", "boss", "room", "steps", "feeds"}; !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
	field := func(key string) settingsapi.Field {
		for _, s := range g.Sections {
			for _, f := range s.Fields {
				if f.Key == key {
					return f
				}
			}
		}
		t.Fatalf("no field %s", key)
		return settingsapi.Field{}
	}
	tests := []struct {
		key, value, def   string
		stored, isDefault bool
	}{
		{"shadow", "true", "true", false, true},
		{"count", "5", "3", true, false},
		{"wait", `"1m"`, `"1m"`, true, true},
		{"mode", `"a"`, `"a"`, false, true},
		{"room", `"11"`, "null", true, false},
	}
	for _, tt := range tests {
		f := field(tt.key)
		if string(f.Value) != tt.value || string(f.Default) != tt.def || f.Stored != tt.stored || f.IsDefault != tt.isDefault {
			t.Errorf("%s: value %s default %s stored %v isDefault %v, want %s %s %v %v", tt.key,
				f.Value, f.Default, f.Stored, f.IsDefault, tt.value, tt.def, tt.stored, tt.isDefault)
		}
	}
	if f := field("mode"); f.Kind != settingsapi.KindEnum || !reflect.DeepEqual(f.Choices,
		[]settingsapi.Choice{{Value: "a", Label: "Alpha"}, {Value: "b", Label: "Beta"}}) {
		t.Errorf("mode = %+v", f)
	}
	if f := field("room"); f.Kind != settingsapi.KindChannel || !f.Optional ||
		!slices.Equal(f.ChannelTypes, []int{int(discord.ChannelTypeGuildText)}) {
		t.Errorf("room = %+v", f)
	}
	if f := field("shadow"); f.Kind != settingsapi.KindBool || f.Label != "Shadow mode" || f.Help == "" {
		t.Errorf("shadow = %+v", f)
	}
	if f := field("count"); f.Choices == nil || f.ChannelTypes == nil || f.Label != "Count" || f.Help != "How many." {
		t.Errorf("count = %+v (lists must encode as [])", f)
	}
	wantItems := []settingsapi.Item{
		{
			Key: "action", Kind: settingsapi.KindEnum, Label: "Action", Help: "Action help.",
			Choices: []settingsapi.Choice{{Value: "warn", Label: "Warning"}, {Value: "ban", Label: "Ban"}},
		},
		{Key: "span", Kind: settingsapi.KindDuration, Label: "Duration", Help: "Span help.", Choices: []settingsapi.Choice{}},
	}
	for i := range wantItems {
		wantItems[i].ChannelTypes = []int{}
	}
	if f := field("steps"); f.Kind != settingsapi.KindRecords || f.MaxItems != 3 || !reflect.DeepEqual(f.Items, wantItems) ||
		string(f.Value) != "[]" {
		t.Errorf("steps = %+v", f)
	}
	// A record field's options reach the form: Optional, MaxLen, ChannelTypes, NaturalKey.
	wantFeeds := []settingsapi.Item{
		{
			Key: "url", Kind: settingsapi.KindString, Label: "URL", Help: "Url help.", Choices: []settingsapi.Choice{}, MaxLen: 200,
			ChannelTypes: []int{}, NaturalKey: true,
		},
		{
			Key: "room", Kind: settingsapi.KindChannel, Label: "Channel", Help: "Room help.", Choices: []settingsapi.Choice{}, Optional: true,
			ChannelTypes: []int{int(discord.ChannelTypeGuildText), int(discord.ChannelTypeGuildNews)},
		},
		{
			Key: "note", Kind: settingsapi.KindString, Label: "Note", Help: "Shown with each post.",
			Choices: []settingsapi.Choice{}, Optional: true, ChannelTypes: []int{},
		},
	}
	if f := field("feeds"); f.Kind != settingsapi.KindRecords || f.MaxItems != 5 || !reflect.DeepEqual(f.Items, wantFeeds) {
		t.Errorf("feeds items = %+v, want %+v", f.Items, wantFeeds)
	}
	if !strings.Contains(rec.Body.String(), `"naturalKey":true`) || !strings.Contains(rec.Body.String(), `"maxLen":200`) {
		t.Errorf("record field options missing on the wire: %s", rec.Body)
	}
	if f := field("count"); f.Items == nil || f.MaxItems != 0 {
		t.Errorf("count = %+v (items must encode as [])", f)
	}
	if !strings.Contains(rec.Body.String(), `"problems":[]`) || !strings.Contains(rec.Body.String(), `"choices":[]`) {
		t.Errorf("empty lists not encoded as []: %s", rec.Body)
	}
}

// TestIndexProtected: every shared field is protected; a viewer without settings.protected sees
// them read-only, values shown, one with it can change them, and one without the group's
// capability sees every field read-only.
func TestIndexProtected(t *testing.T) {
	t.Parallel()
	staff, admin := viewers()
	reader := viewer(503, nil, 0, settingsapi.CapView)
	a := newAPI(t, english(t), sharedGroup(t), sampleGroup(t))
	for _, tt := range []struct {
		name                string
		v                   webapi.Viewer
		protectedReadOnly   bool
		unprotectedReadOnly bool
	}{{"staff", staff, true, false}, {"admin", admin, false, false}, {"reader", reader, true, true}} {
		rec, _ := call(t, a, tt.v, http.MethodGet, settingsapi.PathGroups, "", "")
		for _, g := range decode[settingsapi.Index](t, rec).Groups {
			for _, s := range g.Sections {
				for _, f := range s.Fields {
					protected := g.Name == "shared" || f.Key == "boss"
					want := tt.unprotectedReadOnly || protected && tt.protectedReadOnly
					if f.Protected != protected || f.ReadOnly != want {
						t.Errorf("%s: %s.%s protected %v readOnly %v", tt.name, g.Name, f.Key, f.Protected, f.ReadOnly)
					}
					if f.Key == "log_mod" && string(f.Value) != `"12"` {
						t.Errorf("%s: log_mod value %s, want it shown", tt.name, f.Value)
					}
				}
			}
		}
	}
}

// renamed is a group under another name.
type renamed struct {
	*fakeGroup
	name string
}

func (r renamed) Name() string { return r.name }

// TestAccessGroupExcluded: the access group is never served (ADR 0018 §8): not in the index,
// 404 to a PATCH, and no settings.access capability.
func TestAccessGroupExcluded(t *testing.T) {
	t.Parallel()
	inner := sampleGroup(t)
	inner.set = func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{}, errors.New("Set must not be called")
	}
	acc := renamed{fakeGroup: inner, name: "access"}
	a := newAPI(t, english(t), sampleGroup(t), acc)
	_, admin := viewers()
	admin.Caps = append(admin.Caps, "settings.access")
	slices.Sort(admin.Caps)
	rec, _ := call(t, a, admin, http.MethodGet, settingsapi.PathGroups, "", "")
	for _, g := range decode[settingsapi.Index](t, rec).Groups {
		if g.Name == "access" {
			t.Error("index lists the access group")
		}
	}
	rec, _ = call(t, a, admin, http.MethodPatch, settingsapi.PathGroup, "access", `{"baseVersion":4,"values":{"count":4}}`)
	if body := decode[errorBody](t, rec); rec.Code != http.StatusNotFound || body.Error.Code != webapi.CodeNotFound {
		t.Errorf("PATCH access = %d %s", rec.Code, rec.Body)
	}
	for _, caps := range [][]core.Capability{a.Capabilities(), settingsapi.Capabilities([]settingsapi.Editor{acc})} {
		for _, c := range caps {
			if c.ID == "settings.access" {
				t.Errorf("capabilities declare %s", c.ID)
			}
		}
	}
}

func TestPatch(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	g := sampleGroup(t)
	g.set = func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{Exists: true, Version: 5, Values: raw("count", "7", "room", `"11"`), UpdatedBy: 501}, nil
	}
	a := newAPI(t, english(t), g)
	rec, summary := call(t, a, staff, http.MethodPatch, settingsapi.PathGroup, "sample",
		`{"baseVersion":4,"values":{"count":7,"mode":"a"},"reset":["wait"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if len(g.calls) != 1 {
		t.Fatalf("Set called %d times, want once (the install for the running bot)", len(g.calls))
	}
	c := g.calls[0]
	if c.actor != (settings.Actor{UserID: 501, Via: settings.ViaDashboard}) {
		t.Errorf("actor = %+v", c.actor)
	}
	if c.patch.BaseVersion != 4 || !reflect.DeepEqual(c.patch.Values, raw("count", "7", "mode", `"a"`)) ||
		!slices.Equal(c.patch.Reset, []string{"wait"}) {
		t.Errorf("patch = %+v", c.patch)
	}
	got := decode[settingsapi.Group](t, rec)
	if got.Version != 5 || got.UpdatedBy != "501" {
		t.Errorf("group = %+v", got)
	}
	if want := "settings sample: revision 5: count, wait"; summary != want {
		t.Errorf("summary = %q, want %q", summary, want)
	}
}

func TestPatchNoChange(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	g := sampleGroup(t)
	g.set = func(settings.Patch) (settings.Doc, error) { return g.snap, nil }
	a := newAPI(t, english(t), g)
	rec, summary := call(t, a, staff, http.MethodPatch, settingsapi.PathGroup, "sample",
		`{"baseVersion":4,"values":{"count":5}}`)
	if rec.Code != http.StatusOK || decode[settingsapi.Group](t, rec).Version != 4 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if want := "settings sample: no change"; summary != want {
		t.Errorf("summary = %q, want %q", summary, want)
	}
}

// TestPatchSummaries: the audit summary of a save that only rewrote stored forms, and of a
// refused attempt that put a newer stored version (a CLI write) in use.
func TestPatchSummaries(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	g := sampleGroup(t)
	g.set = func(settings.Patch) (settings.Doc, error) {
		d := g.snap
		d.Version = 5
		return d, nil
	}
	a := newAPI(t, english(t), g)
	if _, summary := call(t, a, staff, http.MethodPatch, settingsapi.PathGroup, "sample",
		`{"baseVersion":4,"values":{"wait":"60s"}}`); summary != "settings sample: revision 5: normalised" {
		t.Errorf("normalised: summary %q", summary)
	}

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"conflict", settings.ErrConflict, "settings sample: count; installed revision 6 (cli)"},
		{
			"invalid",
			settings.ValidationError{Fields: []core.FieldError{core.ErrAboveZero("count")}},
			"settings sample: count; installed revision 6 (cli)",
		},
	} {
		g := sampleGroup(t)
		g.set = func(settings.Patch) (settings.Doc, error) {
			// Set installs the row: a CLI write since the group was read.
			g.snap = settings.Doc{Exists: true, Version: 6, Via: settings.ViaCLI, Values: raw("count", "9")}
			if errors.Is(tt.err, settings.ErrConflict) {
				return g.snap, tt.err
			}
			return settings.Doc{}, tt.err
		}
		a := newAPI(t, english(t), g)
		if _, summary := call(t, a, staff, http.MethodPatch, settingsapi.PathGroup, "sample",
			`{"baseVersion":4,"values":{"count":0}}`); summary != tt.want {
			t.Errorf("%s: summary %q, want %q", tt.name, summary, tt.want)
		}
	}
}

func TestPatchConflict(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	g := sampleGroup(t)
	g.set = func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{Exists: true, Version: 6, Values: raw("count", "9")}, settings.ErrConflict
	}
	a := newAPI(t, english(t), g)
	rec, _ := call(t, a, staff, http.MethodPatch, settingsapi.PathGroup, "sample", `{"baseVersion":4,"values":{"count":7}}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := decode[errorBody](t, rec)
	if body.Error.Code != webapi.CodeConflict || body.Error.Message != "Conflict." || body.Error.Data == nil {
		t.Fatalf("envelope = %s", rec.Body)
	}
	if d := body.Error.Data; d.Version != 6 || string(d.Sections[0].Fields[1].Value) != "9" {
		t.Errorf("data = %+v", d)
	}
}

func TestPatchInvalid(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	g := sampleGroup(t)
	g.set = func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{}, settings.ValidationError{Fields: []core.FieldError{
			core.ErrAboveZero("count"), core.ErrNotChoice("mode", "a", "b"), core.ErrNotBool("shadow"),
			core.TextError("broken"), core.ErrAboveZero(core.ItemField("steps", 2, "span")),
			core.ErrSetTwice(core.Item("steps", 3), "span"),
		}}
	}
	for _, tt := range []struct {
		name string
		p    *i18n.Printer
		want []string
	}{
		{"en", english(t), []string{
			"Count: must be above 0.", "Mode: must be one of Alpha, Beta.", "Shadow mode: must be true or false.", "broken.",
			"Steps 2: Duration: must be above 0.", `Steps 3: sets "span" twice.`,
		}},
		{"en-XA", i18ntest.Pseudo(t), nil},
	} {
		a := newAPI(t, tt.p, g)
		rec, _ := call(t, a, staff, http.MethodPatch, settingsapi.PathGroup, "sample",
			`{"baseVersion":4,"values":{"count":0,"mode":"z","shadow":"on"}}`)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status %d: %s", tt.name, rec.Code, rec.Body)
		}
		body := decode[errorBody](t, rec)
		if body.Error.Code != webapi.CodeValidation || len(body.Error.Fields) != 6 {
			t.Fatalf("%s: envelope = %s", tt.name, rec.Body)
		}
		n := len(body.Error.Fields)
		fields, codes, msgs := make([]string, 0, n), make([]string, 0, n), make([]string, 0, n)
		for _, f := range body.Error.Fields {
			fields, codes, msgs = append(fields, f.Field), append(codes, f.Code), append(msgs, f.Message)
		}
		if want := []string{"count", "mode", "shadow", "", "steps.2.span", "steps.3"}; !slices.Equal(fields, want) {
			t.Errorf("%s: fields %v, want %v", tt.name, fields, want)
		}
		if want := []string{"core.above_zero", "core.not_choice", "core.not_bool", "core.text", "core.above_zero", "core.set_twice"}; !slices.Equal(codes, want) {
			t.Errorf("%s: codes %v, want %v", tt.name, codes, want)
		}
		if tt.want != nil && !slices.Equal(msgs, tt.want) {
			t.Errorf("%s: messages %q, want %q", tt.name, msgs, tt.want)
		}
		if tt.want == nil {
			// The test spec's labels aren't in the shipped catalog, so they render unmarked: the
			// pseudo-locale check runs on the messages with them taken out.
			for i, m := range msgs[:3] {
				for _, label := range []string{"Shadow mode", "Count", "Mode", "Alpha", "Beta"} {
					m = strings.ReplaceAll(m, label, "")
				}
				msgs[i] = m
			}
			if !strings.ContainsRune(msgs[0], '⟦') {
				t.Errorf("en-XA: %q not rendered by the pseudo-locale", msgs[0])
			}
			i18ntest.NoEnglish(t, msgs[:3]...)
		}
	}
}

func TestPatchRefused(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	never := func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{}, errors.New("Set must not be called")
	}
	tests := []struct {
		name, group, body string
		v                 webapi.Viewer
		status            int
		code              string
	}{
		{"unknown group", "nope", `{"baseVersion":1}`, staff, 404, webapi.CodeNotFound},
		{"bad type", "sample", `{"baseVersion":"4"}`, staff, 400, webapi.CodeBadRequest},
		{"unknown key", "sample", `{"baseVersion":4,"values":{"gone":1}}`, staff, 400, settingsapi.CodeUnknownSetting},
		{"unknown reset key", "sample", `{"baseVersion":4,"reset":["gone"]}`, staff, 400, settingsapi.CodeUnknownSetting},
		{"set and reset", "sample", `{"baseVersion":4,"values":{"count":1},"reset":["count"]}`, staff, 400, webapi.CodeBadRequest},
		{"protected value", "shared", `{"baseVersion":1,"values":{"locale":"en"}}`, staff, 403, webapi.CodeMissingCapability},
		{"protected reset", "shared", `{"baseVersion":1,"reset":["log_mod"]}`, staff, 403, webapi.CodeMissingCapability},
		{"no group capability", "sample", `{"baseVersion":4,"values":{"count":4}}`, viewer(503, nil, 0, settingsapi.CapView), 403, webapi.CodeMissingCapability},
		{"unknown member", "sample", `{"baseVersion":4,"value":{}}`, staff, 400, webapi.CodeBadRequest},
		{"protected riding along", "sample", `{"baseVersion":4,"values":{"count":4,"boss":"5"}}`, staff, 403, webapi.CodeMissingCapability},
		{"protected reset riding along", "sample", `{"baseVersion":4,"values":{"count":4},"reset":["boss"]}`, staff, 403, webapi.CodeMissingCapability},
		{"shared log channel", "shared", `{"baseVersion":1,"values":{"log_mod":"12"}}`, staff, 403, webapi.CodeMissingCapability},
		{"duplicate key", "sample", `{"baseVersion":4,"values":{"count":1,"count":2}}`, staff, 400, webapi.CodeBadRequest},
		{"duplicate member", "sample", `{"baseVersion":4,"baseVersion":5}`, staff, 400, webapi.CodeBadRequest},
		{"member in another case", "sample", `{"BaseVersion":4}`, staff, 400, webapi.CodeBadRequest},
		{"key in another case", "sample", `{"baseVersion":4,"values":{"Count":1}}`, staff, 400, settingsapi.CodeUnknownSetting},
	}
	for _, tt := range tests {
		s, sh := sampleGroup(t), sharedGroup(t)
		s.set, sh.set = never, never
		a := newAPI(t, english(t), s, sh)
		rec, summary := call(t, a, tt.v, http.MethodPatch, settingsapi.PathGroup, tt.group, tt.body)
		body := decode[errorBody](t, rec)
		if rec.Code != tt.status || body.Error.Code != tt.code {
			t.Errorf("%s: %d %s, want %d %s", tt.name, rec.Code, rec.Body, tt.status, tt.code)
		}
		// Every refusal is audited with its group, and with the keys once the body decoded; a body
		// that isn't one JSON value (a name given twice too) is refused before the handler.
		if !strings.HasPrefix(tt.name, "duplicate") && !strings.HasPrefix(summary, "settings "+tt.group+": ") &&
			summary != `settings "nope": no such group` {
			t.Errorf("%s: summary %q", tt.name, summary)
		}
		if len(s.calls)+len(sh.calls) != 0 {
			t.Errorf("%s: Set called", tt.name)
		}
	}
}

// TestPatchAdmin: a viewer with settings.protected may change protected fields (every shared one
// included), and staff a group's others.
func TestPatchAdmin(t *testing.T) {
	t.Parallel()
	staff, admin := viewers()
	for _, tt := range []struct {
		v           webapi.Viewer
		shared      bool
		body, group string
	}{
		{admin, true, `{"baseVersion":1,"values":{"log_mod":"12"}}`, "shared"},
		{admin, false, `{"baseVersion":1,"values":{"boss":"5"}}`, "sample"},
		{staff, false, `{"baseVersion":1,"values":{"count":4},"reset":["wait"]}`, "sample"},
	} {
		g := sampleGroup(t)
		if tt.shared {
			g = sharedGroup(t)
		}
		g.set = func(p settings.Patch) (settings.Doc, error) {
			return settings.Doc{Exists: true, Version: 2, Values: p.Values}, nil
		}
		a := newAPI(t, english(t), g)
		rec, summary := call(t, a, tt.v, http.MethodPatch, settingsapi.PathGroup, tt.group, tt.body)
		if rec.Code != http.StatusOK || len(g.calls) != 1 {
			t.Errorf("admin %v %s: %d %s", tt.v.Admin, tt.body, rec.Code, rec.Body)
		}
		if !strings.HasPrefix(summary, "settings "+tt.group+": revision 2: ") {
			t.Errorf("summary %q", summary)
		}
	}
}

// TestPatchNamesHidden: a channel in a problem is named only when the viewer may see it, else
// shown as its ID; an Admin sees every one, a member without roles what @everyone sees.
func TestPatchNamesHidden(t *testing.T) {
	t.Parallel()
	staff, admin := viewers()
	g := sampleGroup(t)
	g.set = func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{}, settings.ValidationError{Fields: []core.FieldError{
			core.ErrListedTwice("room", 12), core.ErrListedTwice("room", 11),
		}}
	}
	uncached := viewer(999, nil, 0, settingsapi.CapView, settingsapi.CapGroup("sample"))
	for _, tt := range []struct {
		v    webapi.Viewer
		want []string
	}{
		{admin, []string{"Room: lists #general twice.", "Room: lists #rules twice."}},
		{staff, []string{"Room: lists #general twice.", "Room: lists 11 twice."}},
		{uncached, []string{"Room: lists #general twice.", "Room: lists 11 twice."}}, // @everyone's view
	} {
		a := newAPI(t, english(t), g)
		rec, _ := call(t, a, tt.v, http.MethodPatch, settingsapi.PathGroup, "sample", `{"baseVersion":4,"values":{"room":"12"}}`)
		body := decode[errorBody](t, rec)
		msgs := make([]string, 0, len(body.Error.Fields))
		for _, f := range body.Error.Fields {
			msgs = append(msgs, f.Message)
		}
		if !slices.Equal(msgs, tt.want) {
			t.Errorf("viewer %d: messages %q, want %q", tt.v.UserID, msgs, tt.want)
		}
	}
}

// TestChannelView: which channels a viewer who isn't an Admin sees named, from the session
// member's roles on disgo's real cache: overwrites (an @everyone deny lifted by a role allow),
// the owner (through the session's owner flag), and threads, which go by their parent; a private
// thread needs Manage Threads there too. The session carries no timeout, so a timed-out member
// sees what their roles allow.
func TestChannelView(t *testing.T) {
	t.Parallel()
	c := testCache(t)
	for _, ch := range []string{
		`{"id":"30","type":0,"guild_id":"100","name":"staff-room","permission_overwrites":[
			{"id":"100","type":0,"allow":"0","deny":"` + viewBit + `"},
			{"id":"21","type":0,"allow":"` + viewBit + `","deny":"0"}]}`,
		`{"id":"31","type":0,"guild_id":"100","name":"forum-ish","permission_overwrites":[
			{"id":"24","type":0,"allow":"` + threadBit + `","deny":"0"}]}`,
		`{"id":"14","type":11,"guild_id":"100","name":"public-in-hidden","parent_id":"11"}`,
		`{"id":"15","type":12,"guild_id":"100","name":"private-in-hidden","parent_id":"11"}`,
		`{"id":"16","type":12,"guild_id":"100","name":"private","parent_id":"31"}`,
	} {
		c.AddChannel(channel(t, ch))
	}
	c.AddRole(discord.Role{ID: 24, GuildID: guild, Name: "Thread mods", Position: 3})
	later := time.Now().Add(time.Hour)
	for _, m := range []discord.Member{
		{User: discord.User{ID: 503}, GuildID: guild},
		{User: discord.User{ID: 504}, GuildID: guild, RoleIDs: []snowflake.ID{21, 24}, CommunicationDisabledUntil: &later},
		{User: discord.User{ID: 505}, GuildID: guild, RoleIDs: []snowflake.ID{24}},
		{User: discord.User{ID: 900}, GuildID: guild},
	} {
		c.AddMember(m)
	}
	ids := []snowflake.ID{11, 12, 13, 14, 15, 16, 30, 31}
	g := sampleGroup(t)
	g.set = func(settings.Patch) (settings.Doc, error) {
		errs := make([]core.FieldError, len(ids))
		for i, id := range ids {
			errs[i] = core.ErrListedTwice("room", id)
		}
		return settings.Doc{}, settings.ValidationError{Fields: errs}
	}
	a := newAPIOn(t, c, english(t), g)
	for _, tt := range []struct {
		name string
		user snowflake.ID
		sees []snowflake.ID
	}{
		{"staff (Mods)", 501, []snowflake.ID{12, 13, 30, 31}},
		{"no role", 503, []snowflake.ID{12, 13, 31}},
		{"timed out", 504, []snowflake.ID{12, 13, 16, 30, 31}},
		{"thread mods", 505, []snowflake.ID{12, 13, 16, 31}},
		{"owner", 900, ids},
	} {
		roles := map[snowflake.ID][]snowflake.ID{501: {21}, 504: {21, 24}, 505: {24}}[tt.user]
		v := viewer(tt.user, roles, 0, settingsapi.CapView, settingsapi.CapGroup("sample"))
		if tt.user == 900 {
			v.Member.GuildOwnerID = 900
		}
		rec, _ := call(t, a, v, http.MethodPatch, settingsapi.PathGroup, "sample",
			`{"baseVersion":4,"values":{"count":1}}`)
		body := decode[errorBody](t, rec)
		var named []snowflake.ID
		for i, f := range body.Error.Fields {
			if !strings.Contains(f.Message, " "+ids[i].String()+" ") {
				named = append(named, ids[i])
			}
		}
		if !slices.Equal(named, tt.sees) {
			t.Errorf("%s: named %v, want %v (%s)", tt.name, named, tt.sees, rec.Body)
		}
	}
}

// TestPatchNames: a role in a problem is named from the cache.
func TestPatchNames(t *testing.T) {
	t.Parallel()
	_, admin := viewers()
	g := sampleGroup(t)
	g.set = func(settings.Patch) (settings.Doc, error) {
		return settings.Doc{}, settings.ValidationError{Fields: []core.FieldError{
			core.ErrListedTwice("boss", 21), core.ErrListedTwice("boss", 404),
		}}
	}
	a := newAPI(t, english(t), g)
	rec, _ := call(t, a, admin, http.MethodPatch, settingsapi.PathGroup, "sample",
		`{"baseVersion":4,"values":{"boss":"21"}}`)
	body := decode[errorBody](t, rec)
	msgs := make([]string, 0, len(body.Error.Fields))
	for _, f := range body.Error.Fields {
		msgs = append(msgs, f.Message)
	}
	if want := []string{"Boss: lists @Mods twice.", "Boss: lists 404 twice."}; !slices.Equal(msgs, want) {
		t.Errorf("messages %q, want %q", msgs, want)
	}
}

func TestChannelsRoles(t *testing.T) {
	t.Parallel()
	staff, admin := viewers()
	a := newAPI(t, english(t))
	parent := snowflake.ID(10)
	category := pickers.Channel{ID: 10, Name: "Text", Type: int(discord.ChannelTypeGuildCategory), Position: 0}
	rules := pickers.Channel{ID: 11, Name: "rules", Type: int(discord.ChannelTypeGuildText), Position: 1, ParentID: &parent}
	general := pickers.Channel{ID: 12, Name: "general", Type: int(discord.ChannelTypeGuildText), Position: 2, ParentID: &parent}
	for _, tt := range []struct {
		v    webapi.Viewer
		want []pickers.Channel
	}{
		{admin, []pickers.Channel{category, rules, general}},
		{staff, []pickers.Channel{category, general}},                                    // no View Channel on rules
		{viewer(999, nil, 0, settingsapi.CapView), []pickers.Channel{category, general}}, // no roles: @everyone's view
	} {
		rec, _ := call(t, a, tt.v, http.MethodGet, settingsapi.PathChannels, "", "")
		if chs := decode[pickers.Channels](t, rec).Channels; !reflect.DeepEqual(chs, tt.want) {
			t.Errorf("viewer %d: channels = %+v, want %+v", tt.v.UserID, chs, tt.want)
		}
		if tt.v.Admin && !strings.Contains(rec.Body.String(), `"parentId":null`) {
			t.Errorf("a category's parentId isn't null: %s", rec.Body)
		}
	}
	rec, _ := call(t, a, staff, http.MethodGet, settingsapi.PathRoles, "", "")
	roles := decode[settingsapi.Roles](t, rec).Roles
	wantRoles := []settingsapi.Role{
		{ID: 21, Name: "Mods", Color: 0x3498DB, Position: 2},
		{ID: 22, Name: "Bot", Position: 1, Managed: true},
		{ID: guild, Name: "@everyone", Position: 0},
	}
	if !reflect.DeepEqual(roles, wantRoles) {
		t.Errorf("roles = %+v, want %+v", roles, wantRoles)
	}
}

// TestRoutes: every route needs settings.view (the section's capability; the group and
// protected rules are per field), and the patch is a change (CSRF, recheck within 30 s, audited)
// with the default limits.
func TestRoutes(t *testing.T) {
	t.Parallel()
	s, err := webapi.Collect(newAPI(t, english(t)))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]webapi.Kind{}
	for _, e := range s.Endpoints {
		if e.Cap != settingsapi.CapView || e.BodyLimit != 0 || e.Timeout != 0 {
			t.Errorf("%s %s: %+v", e.Method, e.Path, e)
		}
		got[e.Method+" "+e.Path] = e.Kind
	}
	want := map[string]webapi.Kind{
		"GET /groups": webapi.KindRead, "PATCH /groups/{group}": webapi.KindChange,
		"GET /history": webapi.KindRead, "GET /groups/{group}/revisions/{revision}": webapi.KindRead,
		"GET /guild/channels": webapi.KindRead, "GET /guild/roles": webapi.KindRead,
		"GET /bot/description": webapi.KindRead,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("routes = %v, want %v", got, want)
	}
}

// TestDescription: the bot's description comes from Discord on each request, for a viewer of the
// settings; a failure is Discord's, with its cause for the log.
func TestDescription(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	down := errors.New("503 from Discord")
	asked, answer := 0, error(nil)
	a, err := settingsapi.New(settingsapi.Deps{
		Cache: testCache(t), GuildID: guild, Locales: i18ntest.Fixed{Printer: english(t)}, Scopes: scopeNames{},
		Revisions: &revisions{}, People: &peopletest.Names{},
		Description: func(context.Context) (string, error) { asked++; return "one\ntwo", answer },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rec, _ := call(t, a, staff, http.MethodGet, settingsapi.PathDescription, "", "")
		if got := decode[settingsapi.Description](t, rec); rec.Code != http.StatusOK || got.Description != "one\ntwo" {
			t.Errorf("%d %+v", rec.Code, got)
		}
	}
	if asked != 2 {
		t.Errorf("asked %d times", asked)
	}
	e := endpoint(t, a, http.MethodGet, settingsapi.PathDescription)
	if e.Cap != settingsapi.CapView {
		t.Errorf("cap %v", e.Cap)
	}
	answer = down
	rec, _ := call(t, a, staff, http.MethodGet, settingsapi.PathDescription, "", "")
	if got := decode[errorBody](t, rec); rec.Code != http.StatusServiceUnavailable || got.Error.Code != webapi.CodeDiscordUnavailable {
		t.Errorf("Discord down: %d %+v", rec.Code, got)
	}
	r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), staff), http.MethodGet, "/x", nil)
	if err := e.Serve(httptest.NewRecorder(), r); !errors.Is(err, down) {
		t.Errorf("err = %v, want the cause", err)
	}
}

func TestNew(t *testing.T) {
	t.Parallel()
	p := i18ntest.Fixed{Printer: english(t)}
	rev, desc := &revisions{}, noDescription
	for _, d := range []settingsapi.Deps{
		{GuildID: guild, Locales: p, Scopes: scopeNames{}, Revisions: rev, People: &peopletest.Names{}, Description: desc},
		{Cache: testCache(t), Locales: p, Scopes: scopeNames{}, Revisions: rev, People: &peopletest.Names{}, Description: desc},
		{Cache: testCache(t), GuildID: guild, Scopes: scopeNames{}, Revisions: rev, People: &peopletest.Names{}, Description: desc},
		{Cache: testCache(t), GuildID: guild, Locales: p, Revisions: rev, People: &peopletest.Names{}, Description: desc},
		{Cache: testCache(t), GuildID: guild, Locales: p, Scopes: scopeNames{}, People: &peopletest.Names{}, Description: desc},
		{Cache: testCache(t), GuildID: guild, Locales: p, Scopes: scopeNames{}, Revisions: rev, Description: desc},
		{Cache: testCache(t), GuildID: guild, Locales: p, Scopes: scopeNames{}, Revisions: rev, People: &peopletest.Names{}, Description: desc, Groups: []settingsapi.Editor{nil}},
		{Cache: testCache(t), GuildID: guild, Locales: p, Scopes: scopeNames{}, Revisions: rev, People: &peopletest.Names{}},
	} {
		if _, err := settingsapi.New(d); err == nil {
			t.Errorf("New(%+v) accepted", d)
		}
	}
}

// TestScopeLists: a group's member lists are listed in their sections with the field each follows and
// the choice it needs, one in no field's section after the others, and one no module declares not at all.
func TestScopeLists(t *testing.T) {
	t.Parallel()
	spec := sampleSpec()
	spec.Scopes = []settings.ScopeRef{
		{Scope: "sample.quiet", Section: "exemptions"},
		{Scope: "sample.exempt", Section: "behaviour", After: "mode", When: settings.When{Key: "mode", Values: []string{"b"}}},
		{Scope: "sample.gone", Section: "behaviour"},
	}
	staff, _ := viewers()
	rec, _ := call(t, newAPI(t, english(t), describe(t, spec)), staff, http.MethodGet, settingsapi.PathGroups, "", "")
	got := map[string][]settingsapi.ScopeList{}
	sections := decode[settingsapi.Index](t, rec).Groups[0].Sections
	for _, s := range sections {
		if s.Scopes == nil {
			t.Errorf("%s: null for no list", s.Title)
		}
		got[s.Title] = s.Scopes
	}
	want := map[string][]settingsapi.ScopeList{
		"Limits":     {},
		"Behaviour":  {{Scope: "sample.exempt", Label: "Exempt", After: "mode", When: &settingsapi.When{Key: "mode", Values: []string{"b"}}}},
		"Exemptions": {{Scope: "sample.quiet", Label: "Quiet"}},
	}
	if !reflect.DeepEqual(got, want) || sections[len(sections)-1].Title != "Exemptions" {
		t.Errorf("lists = %+v, want %+v", got, want)
	}
}
