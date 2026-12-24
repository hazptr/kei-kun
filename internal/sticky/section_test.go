package sticky

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

// request is one request of the section: channel in the path, body as JSON, by staffID with
// sticky.manage unless it says otherwise.
type request struct {
	method, pattern string
	channel         any
	body            any
	viewer          snowflake.ID
	noManage        bool
	// session is the viewer as their session has them; nil takes them from the caches.
	session *core.Member
}

// member is id as the caches have them.
func (e *env) member(id snowflake.ID) *core.Member {
	e.t.Helper()
	cached, _ := e.client.Caches.Member(discordtest.GuildID, id)
	mem, err := core.MemberFromCache(e.client.Caches, discordtest.GuildID, id, &cached)
	if err != nil {
		e.t.Fatal(err)
	}
	return &mem
}

// serve answers q as the dashboard does past its gate, and returns the answer and the audit
// summary.
func (e *env) serve(q request) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	s, err := webapi.Collect(e.m)
	if err != nil {
		e.t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == q.pattern && ep.Method == q.method })
	if i < 0 {
		e.t.Fatalf("no endpoint %s %s", q.method, q.pattern)
	}
	var body []byte
	if q.body != nil {
		if body, err = json.Marshal(q.body); err != nil {
			e.t.Fatal(err)
		}
	}
	if q.viewer == 0 {
		q.viewer = staffID
	}
	if q.session == nil {
		q.session = e.member(q.viewer)
	}
	v := webapi.Viewer{UserID: q.viewer, Name: "viewer", Member: *q.session, Caps: []core.CapID{webapi.CapUse, CapManage}}
	if q.noManage {
		v.Caps = v.Caps[:1]
	}
	r := httptest.NewRequestWithContext(e.t.Context(), q.method, "/x", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), v))
	r = r.WithContext(ctx)
	r.SetPathValue("channel", fmt.Sprint(q.channel))
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			e.t.Fatalf("%s %s: %v", q.method, q.pattern, err)
		}
		webapi.WriteError(rec, englishText{}, ae, "")
	}
	return rec, summary()
}

// get is q's answer read into a T, failing unless it is 200, and its audit summary.
func get[T any](e *env, q request) (T, string) {
	e.t.Helper()
	rec, summary := e.serve(q)
	return decode[T](e.t, rec, http.StatusOK), summary
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, want int) T {
	t.Helper()
	var v T
	if rec.Code != want {
		t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return v
}

// wantError fails the test unless q is refused with status, naming fields.
func (e *env) wantError(what string, q request, status int, fields ...string) {
	e.t.Helper()
	rec, summary := e.serve(q)
	refused := decode[webapi.Envelope](e.t, rec, status).Error.Fields
	got := make([]string, 0, len(refused))
	for _, f := range refused {
		got = append(got, f.Field)
	}
	if !slices.Equal(got, fields) || summary != "" {
		e.t.Errorf("%s: fields %q, want %q; summary %q", what, got, fields, summary)
	}
}

// TestSectionRoutes: every staff member reads the section, each change needs sticky.manage.
func TestSectionRoutes(t *testing.T) {
	t.Parallel()
	s, err := webapi.Collect(&Module{}) // collecting reads no dependency
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(s.Endpoints))
	for _, ep := range s.Endpoints {
		got = append(got, fmt.Sprintf("%s %s %s %v", ep.Method, ep.Path, ep.Cap, ep.Kind == webapi.KindChange))
	}
	want := []string{
		"GET /stickies dashboard.use false", "POST /stickies sticky.manage true",
		"GET /stickies/{channel} dashboard.use false", "PATCH /stickies/{channel} sticky.manage true",
		"DELETE /stickies/{channel} sticky.manage true", "PATCH /stickies/{channel}/enabled sticky.manage true",
		"GET /channels dashboard.use false",
	}
	if s.Cap != webapi.CapUse || !slices.Equal(got, want) {
		t.Errorf("section %s, routes %q", s.Cap, got)
	}
}

// TestDeclarations pins what the module declares: grants are stored by ID, and the invite and the
// permission check read the permissions.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	c := Capabilities()
	if len(c) != 1 || c[0].ID != "sticky.manage" || fmt.Sprint(c[0].Default) != "{[staff] [] true}" ||
		c[0].Permission != discord.PermissionManageMessages || c[0].Required || c[0].Dangerous || c[0].Sensitive {
		t.Errorf("capabilities %+v", c)
	}
	want := discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionEmbedLinks |
		discord.PermissionReadMessageHistory
	if m := (&Module{}); m.Permissions() != want || m.Name() != "sticky" {
		t.Errorf("Permissions = %v, want %v", m.Permissions(), want)
	}
}

func TestSectionLifecycle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	made, summary := get[Sticky](e, request{method: "POST", pattern: PathStickies, body: CreateSticky{ChannelID: chanA, Sticky: embedInput("Rules")}})
	if summary != "sticky #c50: create" || made.Post.State != StatePending || made.Post.PostedAt != nil || made.Post.URL != "" ||
		made.Input.Embed == nil || made.Input.Quiet != "30s" || *made.CreatedBy != staffID || made.UpdatedBy != nil ||
		made.People[staffID].Name == "" {
		t.Fatalf("created %+v, %q", made, summary)
	}
	e.tick()
	at := request{pattern: PathSticky, channel: chanA}
	at.method = "GET"
	got, _ := get[Sticky](e, at)
	copyID := e.wantOne("posted", chanA, "Rules")
	if got.Post.State != StatePosted || got.Post.PostedAt == nil || got.Post.URL != discord.MessageURL(discordtest.GuildID, chanA, copyID) ||
		!got.UpdatedAt.Equal(made.UpdatedAt) {
		t.Errorf("posted %+v", got)
	}

	edit := EditSticky{Sticky: textInput("plain"), BaseUpdatedAt: got.UpdatedAt}
	at.method, at.body = "PATCH", edit
	got, summary = get[Sticky](e, at)
	if summary != "sticky #c50: edit" || got.Input.Kind != KindText || got.Input.Embed != nil || *got.UpdatedBy != staffID {
		t.Errorf("edited %+v, %q", got, summary)
	}
	e.wantError("stale edit", at, http.StatusConflict)
	at.body = EditSticky{Sticky: textInput("plain")}
	e.wantError("edit without a base", at, http.StatusConflict)
	at.body = EditSticky{Sticky: textInput(" "), BaseUpdatedAt: got.UpdatedAt}
	e.wantError("refused edit", at, http.StatusUnprocessableEntity, fieldContent)

	sw := request{method: "PATCH", pattern: PathEnabled, channel: chanA, body: SetEnabled{BaseUpdatedAt: got.UpdatedAt}}
	got, summary = get[Sticky](e, sw)
	if summary != "sticky #c50: disable" || got.Post.State != StateRemoving || got.Input.Enabled || got.Input.Content != "plain" {
		t.Errorf("switched off %+v, %q", got, summary)
	}
	e.wantError("stale switch", sw, http.StatusConflict)
	sw.body = SetEnabled{Enabled: true, BaseUpdatedAt: got.UpdatedAt}
	if _, summary = get[Sticky](e, sw); summary != "sticky #c50: enable" {
		t.Errorf("summary %q", summary)
	}

	at.method, at.body = "DELETE", nil
	if _, summary = get[Deleted](e, at); summary != "sticky #c50: delete" {
		t.Errorf("summary %q", summary)
	}
	e.wantError("deleted twice", at, http.StatusNotFound)
	at.method = "GET"
	e.wantError("read after its delete", at, http.StatusNotFound)
	if l, _ := get[Stickies](e, request{method: "GET", pattern: PathStickies}); l.Items == nil || len(l.Items) != 0 {
		t.Errorf("list %+v", l)
	}
	e.tick()
	if len(e.rows()) != 0 || len(e.copies(chanA)) != 0 {
		t.Error("the copy or the row stays")
	}
}

func TestSectionCreateRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	bad := embedInput("")
	bad.Every = 0
	for _, tt := range []struct {
		name    string
		channel snowflake.ID
		in      Input
		viewer  snowflake.ID
		fields  []string
	}{
		{"a channel with one", chanA, embedInput("x"), 0, []string{fieldChannel}},
		{"a voice channel", voice, embedInput("x"), ownerID, []string{fieldChannel}},
		{"a hidden channel", hidden, embedInput("x"), 0, []string{fieldChannel}},
		{"no channel of the server", unknown, bad, 0, []string{fieldChannel, fieldEmbed, fieldEvery}},
	} {
		e.wantError(tt.name, request{method: "POST", pattern: PathStickies, viewer: tt.viewer, body: CreateSticky{tt.channel, tt.in}},
			http.StatusUnprocessableEntity, tt.fields...)
	}
	for i := range MaxStickies - 1 {
		e.add(unknown+1+snowflake.ID(i), embedInput("x"))
	}
	e.wantError("over the limit", request{method: "POST", pattern: PathStickies, body: CreateSticky{chanB, embedInput("x")}},
		http.StatusUnprocessableEntity, "")
}

// TestSectionVisibility: a viewer sees the stickies of the channels they see, and those of
// deleted channels when they can delete them.
func TestSectionVisibility(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, ch := range []snowflake.ID{chanA, chanB, hidden, unknown} {
		e.add(ch, embedInput("Rules"))
	}
	for _, tt := range []struct {
		name string
		q    request
		want []snowflake.ID
	}{
		{"manager", request{}, []snowflake.ID{chanB, chanA, unknown}},
		{"staff", request{noManage: true}, []snowflake.ID{chanB, chanA}},
		{"owner", request{viewer: ownerID}, []snowflake.ID{chanB, chanA, hidden, unknown}},
	} {
		q := tt.q
		q.method, q.pattern = "GET", PathStickies
		l, _ := get[Stickies](e, q)
		var got []snowflake.ID
		for _, r := range l.Items {
			got = append(got, r.Post.ChannelID)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
	e.wantError("hidden", request{method: "GET", pattern: PathSticky, channel: hidden}, http.StatusNotFound)
	e.wantError("hidden delete", request{method: "DELETE", pattern: PathSticky, channel: hidden}, http.StatusNotFound)
	for _, ch := range []string{"x", "0", "+5", "-1", "99999999999999999999"} {
		e.wantError(ch, request{method: "GET", pattern: PathSticky, channel: ch}, http.StatusNotFound)
	}
	if got, _ := get[Sticky](e, request{method: "GET", pattern: PathSticky, channel: unknown}); got.Post.State != StateNoChannel || got.Post.Channel != "" {
		t.Errorf("deleted channel's %+v", got.Post)
	}
	if _, summary := get[Deleted](e, request{method: "DELETE", pattern: PathSticky, channel: unknown}); summary != "sticky "+unknown.String()+": delete" {
		t.Errorf("summary %q", summary)
	}
	if ch, _ := get[pickers.Channels](e, request{method: "GET", pattern: PathChannels}); len(ch.Channels) != 4 {
		t.Errorf("channels %+v", ch)
	}
}

// TestSectionOutage: while the server isn't cached whole a missing channel may be a hidden one: its
// sticky is neither shown, changed nor called one of a deleted channel.
func TestSectionOutage(t *testing.T) {
	t.Parallel()
	for name, out := range map[string]func(c cache.Caches){
		"not cached": func(c cache.Caches) { c.RemoveGuild(discordtest.GuildID) },
		// disgo caches a server before its channels and clears these marks after them.
		"arriving":         func(c cache.Caches) { c.SetGuildUnready(discordtest.GuildID, true) },
		"back from outage": func(c cache.Caches) { c.SetGuildUnavailable(discordtest.GuildID, true) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.add(hidden, embedInput("Secret"))
			base, staff := e.row(hidden).updatedAt, e.member(staffID)
			out(e.client.Caches)
			e.client.Caches.RemoveChannelsByGuildID(discordtest.GuildID)
			for _, q := range []request{
				{method: "GET", pattern: PathStickies},
				{method: "GET", pattern: PathSticky, channel: hidden},
				{method: "PATCH", pattern: PathSticky, channel: hidden, body: EditSticky{Sticky: embedInput("x"), BaseUpdatedAt: base}},
				{method: "PATCH", pattern: PathEnabled, channel: hidden, body: SetEnabled{BaseUpdatedAt: base}},
				{method: "DELETE", pattern: PathSticky, channel: hidden},
				{method: "POST", pattern: PathStickies, body: CreateSticky{ChannelID: chanA, Sticky: embedInput("x")}},
			} {
				q.session = staff
				rec, _ := e.serve(q)
				if got := decode[webapi.Envelope](t, rec, http.StatusServiceUnavailable).Error.Code; got != webapi.CodeDiscordUnavailable {
					t.Errorf("%s %s: code %q", q.method, q.pattern, got)
				}
			}
			if s := e.row(hidden); s.deleted || !s.enabled || !s.updatedAt.Equal(base) {
				t.Errorf("changed: %+v", s)
			}
		})
	}
}

// TestSectionProblem: a sticky the bot can't post says why.
func TestSectionProblem(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(forbidden, embedInput("Rules"))
	e.tick()
	l, _ := get[Stickies](e, request{method: "GET", pattern: PathStickies})
	if p := l.Items[0].Post; p.State != StateFailed || p.Problem != "Missing: Send Messages." {
		t.Errorf("post %+v", p)
	}
}

// TestLostCommit: a change whose commit's answer is lost is read again before the next tick acts.
func TestLostCommit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	if _, err := e.pool.Exec(t.Context(), `UPDATE stickies SET embed = '{"title":"Changed"}'`); err != nil {
		t.Fatal(err)
	}
	e.m.stale.Store(true)
	e.tick()
	e.wantOne("read again", chanA, "Changed")
}

// TestHealth: how many stickies are active and the channels that fail.
func TestHealth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	one := e.m.Health(t.Context())
	e.add(forbidden, embedInput("Rules"))
	e.tick()
	e.client.Caches.RemoveChannel(chanA)
	e.m.stale.Store(true)
	failing := e.m.Health(t.Context())
	e.m.loaded = false
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	healthtest.Golden(t, []healthtest.Case{
		{Name: "one sticky", Health: one},
		{Name: "every channel failing", Health: failing},
		{Name: "not loaded", Health: e.m.Health(ctx)},
	})
}

// TestNotLoaded: without a database the section and health say so, and a load is tried again
// every reloadEvery. Health before the first tick loads them itself.
func TestNotLoaded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.loaded = false
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.m.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if h := e.m.Health(ctx); h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "Stickies not loaded: none posted yet" {
		t.Errorf("health %+v", h)
	}
	if _, err := e.m.listStickies(httptest.NewRequestWithContext(ctx, http.MethodGet, "/", http.NoBody)); !errors.Is(err, context.Canceled) {
		t.Errorf("list error %v", err)
	}
	e.after(reloadEvery - time.Second)
	if h := e.m.Health(ctx); h.Worst() == core.StateOK {
		t.Error("loaded early")
	}
	e.after(time.Second)
	if h := e.m.Health(ctx); h.Worst() != core.StateOK {
		t.Errorf("health %+v", h)
	}
	e.m.loaded = false
	if h := e.m.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("health before the first tick %+v", h)
	}
}

// TestSectionOff: with sticky messages Off (ADR 0032 §7) the section reads and changes the stickies with no
// job started, and touches Discord for nothing; the next run posts them, and removes what was
// posted of those deleted meanwhile.
func TestSectionOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanB, embedInput("Old"))
	e.tick()
	e.wantOne("before", chanB, "Old")
	calls := e.calls(func() {
		e.build()
		e.m.EnterOff(t.Context())
		// The first request loads them.
		old, _ := get[Sticky](e, request{method: "GET", pattern: PathSticky, channel: chanB})
		if old.Post.State != StateFeatureOff {
			t.Errorf("state %q", old.Post.State)
		}
		made, _ := get[Sticky](e, request{method: "POST", pattern: PathStickies, body: CreateSticky{ChannelID: chanA, Sticky: embedInput("Rulse")}})
		edited, _ := get[Sticky](e, request{method: "PATCH", pattern: PathSticky, channel: chanA, body: EditSticky{Sticky: embedInput("Rules"), BaseUpdatedAt: made.UpdatedAt}})
		off, _ := get[Sticky](e, request{method: "PATCH", pattern: PathEnabled, channel: chanA, body: SetEnabled{BaseUpdatedAt: edited.UpdatedAt}})
		if made.Post.State != StateFeatureOff || off.Post.State != StateOff {
			t.Errorf("states %q, %q", made.Post.State, off.Post.State)
		}
		get[Sticky](e, request{method: "PATCH", pattern: PathEnabled, channel: chanA, body: SetEnabled{Enabled: true, BaseUpdatedAt: off.UpdatedAt}})
		get[Deleted](e, request{method: "DELETE", pattern: PathSticky, channel: chanB})
		get[pickers.Channels](e, request{method: "GET", pattern: PathChannels})

		e.build()
		e.m.EnterOff(t.Context())
		if l, _ := get[Stickies](e, request{method: "GET", pattern: PathStickies}); len(l.Items) != 1 || l.Items[0].Post.ChannelID != chanA {
			t.Errorf("list %+v", l)
		}
	})
	if len(calls) != 0 {
		t.Errorf("Discord calls %q", calls)
	}

	e.start(false)
	e.tick()
	e.wantOne("the next run", chanA, "Rules")
	if len(e.copies(chanB)) != 0 {
		t.Error("the deleted sticky's copy stays")
	}
}
