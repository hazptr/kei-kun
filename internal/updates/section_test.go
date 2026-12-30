package updates

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/webapi"
)

type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

// serve answers a request of the section by staffID as the dashboard does past its gate, id in the path and body as
// JSON, and returns the audit summary with it.
func (e *env) serve(method, pattern, id, query string, body any) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	s, err := webapi.Collect(e.m)
	must(e, s, err)
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == pattern && ep.Method == method })
	if i < 0 {
		e.t.Fatalf("no endpoint %s %s", method, pattern)
	}
	var raw []byte
	if body != nil {
		raw, err = json.Marshal(body)
		must(e, raw, err)
	}
	cached, _ := e.client.Caches.Member(discordtest.GuildID, staffID)
	mem, err := core.MemberFromCache(e.client.Caches, discordtest.GuildID, staffID, &cached)
	must(e, mem, err)
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(e.t.Context(), webapi.Viewer{UserID: staffID, Member: mem, Caps: []core.CapID{CapManage}}))
	r := httptest.NewRequestWithContext(ctx, method, "/x?"+query, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		ae, ok := errors.AsType[*webapi.Error](err)
		if !ok {
			e.t.Fatalf("%s %s: %v", method, pattern, err)
		}
		webapi.WriteError(rec, englishText{}, ae, "")
	}
	return rec, summary()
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

// ask is the answer read into a T, failing unless it is 200 with the audit summary.
func ask[T any](e *env, summary, method, pattern, id, query string, body any) T {
	e.t.Helper()
	rec, got := e.serve(method, pattern, id, query, body)
	v := decode[T](e.t, rec, http.StatusOK)
	if got != summary {
		e.t.Errorf("%s %s: summary %q, want %q", method, pattern, got, summary)
	}
	return v
}

// wantCode fails the test unless the request is refused with status and code, and leaves no audit summary.
func (e *env) wantCode(status int, code, method, pattern, id, query string, body any) {
	e.t.Helper()
	rec, summary := e.serve(method, pattern, id, query, body)
	if got := decode[webapi.Envelope](e.t, rec, status).Error.Code; got != code || summary != "" {
		e.t.Errorf("%s %s: %q, want %q; summary %q", method, pattern, got, code, summary)
	}
}

// TestSection: an update's life over the API.
func TestSection(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := uuid.New().String()
	create := CreateUpdate{ID: id, Update: input("Title", alpha)}
	create.Update.Names = []string{"Some Reader"}
	u := ask[Update](e, "status update Title: write", http.MethodPost, PathUpdates, "", "", create)
	if u.Status != StatusDraft || u.CreatedBy != staffID || u.PostedAt != nil || len(u.People) != 1 || u.URL != "" {
		t.Errorf("draft %+v", u)
	}
	if want := (Extension{Pkg: alpha, Name: "Alpha", Lang: "en", Version: "1.4.1", Listed: true, Shown: "Alpha 1.4.1", Room: 3 + 5 + 1 + 20}); len(u.Extensions) != 1 || u.Extensions[0] != want {
		t.Errorf("extensions %+v, want %+v", u.Extensions, want)
	}
	// The same press twice, then with another text.
	ask[Update](e, "", http.MethodPost, PathUpdates, "", "", create)
	create.Update.Text = "Other"
	rec, _ := e.serve(http.MethodPost, PathUpdates, "", "", create)
	refused := decode[struct {
		Error struct {
			Code string         `json:"code"`
			Data AlreadyWritten `json:"data"`
		} `json:"error"`
	}](t, rec, http.StatusConflict).Error
	if refused.Code != CodeAlreadyWritten || refused.Data.ID != id {
		t.Errorf("written before: %+v", refused)
	}
	e.wantCode(http.StatusBadRequest, webapi.CodeBadRequest, http.MethodPost, PathUpdates, "", "", CreateUpdate{ID: "x"})

	e.advance(time.Second)
	base := PostUpdate{BaseUpdatedAt: u.UpdatedAt}
	u = ask[Update](e, "status update Title: post", http.MethodPost, PathPost, id, "", base)
	if u.Status != StatusUp || u.PostedAt == nil || !strings.HasPrefix(u.URL, "https://discord.com/channels/") {
		t.Errorf("posted %+v", u)
	}
	ask[Update](e, "", http.MethodPost, PathPost, id, "", base)
	ask[Update](e, "", http.MethodPost, PathSend, id, "", struct{}{})
	e.wantCode(http.StatusConflict, webapi.CodeConflict, http.MethodDelete, PathUpdate, id, "", nil)

	// A stale edit, one that says the same, and one that changes something.
	in := u.Input
	e.wantCode(http.StatusConflict, webapi.CodeConflict, http.MethodPatch, PathUpdate, id, "", EditUpdate{Update: in, BaseUpdatedAt: base.BaseUpdatedAt})
	same := ask[Update](e, "", http.MethodPatch, PathUpdate, id, "", EditUpdate{Update: in, BaseUpdatedAt: u.UpdatedAt})
	if same.EditedAt != nil || !same.UpdatedAt.Equal(u.UpdatedAt) {
		t.Errorf("the same text is an edit: %+v", same)
	}
	e.advance(time.Second)
	in.Title = "New"
	u = ask[Update](e, "status update New: edit", http.MethodPatch, PathUpdate, id, "", EditUpdate{Update: in, BaseUpdatedAt: u.UpdatedAt})
	if u.EditedAt == nil || u.EditedBy == nil || *u.EditedBy != staffID || u.Outdated {
		t.Errorf("edited %+v", u)
	}

	// Two others link to it, one of them ended.
	link := input("Links")
	link.Text = "See " + u.URL
	linking := e.up(link)
	e.end(e.up(link))
	short := input("Answers with it", beta)
	short.Short = link.Text
	e.advance(time.Second)
	answering := e.draft(short)
	u = ask[Update](e, "", http.MethodGet, PathUpdate, id, "", nil)
	if want := []Linked{{ID: answering.id.String(), Title: "Answers with it"}, {ID: linking.id.String(), Title: "Links"}}; !slices.Equal(u.Linked, want) {
		t.Errorf("linked %+v, want %+v", u.Linked, want)
	}

	u = ask[Update](e, "status update New: end", http.MethodPost, PathEnd, id, "", struct{}{})
	if u.Status != StatusEnded || u.EndedBy == nil || u.EndedAt == nil || len(u.Linked) != 0 || u.Input.Text == "" {
		t.Errorf("ended %+v", u)
	}
	e.wantCode(http.StatusNotFound, webapi.CodeNotFound, http.MethodGet, PathUpdate, uuid.New().String(), "", nil)
	e.wantCode(http.StatusNotFound, webapi.CodeNotFound, http.MethodPost, PathEnd, "x", "", struct{}{})
	d := e.draft(input("Draft"))
	e.wantCode(http.StatusConflict, webapi.CodeConflict, http.MethodPost, PathEnd, d.id.String(), "", struct{}{})
	ask[Discarded](e, "status update Draft: discard", http.MethodDelete, PathUpdate, d.id.String(), "", nil)
	e.wantCode(http.StatusNotFound, webapi.CodeNotFound, http.MethodDelete, PathUpdate, d.id.String(), "", nil)

	e.rest.next(discordtest.MethodDeleteMessage, fate{err: down()})
	removing := e.end(e.up(input("Removing")))
	e.wantCode(http.StatusConflict, CodeRemoving, http.MethodPost, PathPost, removing.id.String(), "", PostUpdate{BaseUpdatedAt: removing.updatedAt})
	e.wantCode(http.StatusUnprocessableEntity, webapi.CodeValidation, http.MethodPost, PathUpdates, "", "", CreateUpdate{ID: uuid.New().String()})

	e.client.Caches.SetGuildUnavailable(discordtest.GuildID, true)
	d = e.draft(input("Draft"))
	e.wantCode(http.StatusServiceUnavailable, webapi.CodeDiscordUnavailable, http.MethodPost, PathPost, d.id.String(), "", PostUpdate{BaseUpdatedAt: d.updatedAt})
	e.m.EnterOff(t.Context())
	e.wantCode(http.StatusConflict, CodeOff, http.MethodPost, PathPost, d.id.String(), "", PostUpdate{BaseUpdatedAt: d.updatedAt})
}

// TestList: each state's updates, the one changed last first, a page at a time.
func TestList(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for i := range 3 {
		e.advance(time.Second)
		e.up(input(fmt.Sprintf("Up %d", i), alpha, beta))
	}
	e.draft(input("Draft"))
	e.end(e.up(input("Ended")))
	titles := func(query string) (got []string, next string) {
		page := ask[Updates](e, "", http.MethodGet, PathUpdates, "", query, nil)
		for _, r := range page.Items {
			got = append(got, r.Title)
		}
		return got, page.Next
	}
	first, next := titles("limit=2")
	rest, last := titles("limit=2&before=" + url.QueryEscape(next))
	if got := slices.Concat(first, rest); !slices.Equal(got, []string{"Up 2", "Up 1", "Up 0"}) || last != "" {
		t.Errorf("up %q, next %q", got, last)
	}
	if got, _ := titles("state=draft"); !slices.Equal(got, []string{"Draft"}) {
		t.Errorf("drafts %q", got)
	}
	if got, _ := titles("state=ended"); !slices.Equal(got, []string{"Ended"}) {
		t.Errorf("ended %q", got)
	}
	if r := ask[Updates](e, "", http.MethodGet, PathUpdates, "", "", nil).Items[0]; !slices.Equal(r.Names, []string{"Alpha", "Beta"}) || r.Status != StatusUp {
		t.Errorf("row %+v", r)
	}
	for _, q := range []string{"state=x", "state=", "limit=x", "nosuch=1"} {
		e.wantCode(http.StatusBadRequest, webapi.CodeBadRequest, http.MethodGet, PathUpdates, "", q, nil)
	}
	e.wantCode(http.StatusBadRequest, webapi.CodeBadCursor, http.MethodGet, PathUpdates, "", "before=x", nil)
}

// TestPickers: the extensions a search finds, each once, and the channel updates go to.
func TestPickers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.list(repoB, "1.4.1", alpha)
	e.list(repoB, "1.5", beta)
	got := ask[Extensions](e, "", http.MethodGet, PathExtensions, "", "q=scans", nil).Items
	versions := map[string]string{}
	for _, x := range got {
		versions[x.Name] = x.Version
	}
	if len(got) != 3 || versions["Alpha"] != "1.4.1" || versions["Beta"] != "" || versions["Gamma"] != "1.4.1" {
		t.Errorf("extensions %+v", got)
	}
	if got := ask[Extensions](e, "", http.MethodGet, PathExtensions, "", "", nil).Items; len(got) != 3 {
		t.Errorf("without a text %+v", got)
	}
	e.wantCode(http.StatusBadRequest, webapi.CodeBadRequest, http.MethodGet, PathExtensions, "", "q=", nil)

	target := func() *Target { return ask[Channels](e, "", http.MethodGet, PathChannels, "", "", nil).Target }
	if c := target(); c == nil || !c.News || len(c.Missing) != 0 || c.Name != "c50" {
		t.Errorf("target %+v", c)
	}
	e.set.Set(Settings{Channel: mute})
	if c := target(); c == nil || c.News || !slices.Equal(c.Missing, []string{"Send Messages"}) {
		t.Errorf("target %+v", c)
	}
	e.set.Set(Settings{})
	if c := target(); c != nil {
		t.Errorf("target %+v", c)
	}
}

// TestInput: what a field may hold.
func TestInput(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.list(repoA, "1", manyPkgs(MaxExtensions+1)...)
	for _, tt := range []struct {
		name   string
		change func(in *Input)
		want   []string
	}{
		{"plain", func(*Input) {}, nil},
		{"no extension, no short answer", func(in *Input) { in.Extensions, in.Short = nil, "" }, nil},
		{"nothing", func(in *Input) { *in = Input{Title: " ", Text: "\n"} }, []string{"title: Title missing.", "text: Text missing."}},
		{"no short answer", func(in *Input) { in.Short = " " }, []string{"short: Short answer missing."}},
		{"a name without a short answer", func(in *Input) { in.Extensions, in.Names, in.Short = nil, []string{"Reader"}, "" }, []string{"short: Short answer missing."}},
		{"long title", func(in *Input) { in.Title = strings.Repeat("é", MaxTitle) }, nil},
		{"too long title", func(in *Input) { in.Title = strings.Repeat("é", MaxTitle+1) }, []string{"title: Title over 100 characters."}},
		{"too long short answer", func(in *Input) { in.Short = strings.Repeat("é", MaxShort+1) }, []string{"short: Short answer over 300 characters."}},
		{"unknown extension", func(in *Input) { in.Extensions = []string{"app.none"} }, []string{"extensions: app.none isn't listed."}},
		{"NUL", func(in *Input) { in.Extensions = []string{alpha + "\x00"} }, []string{"extensions: " + alpha + " isn't listed."}},
		{"most extensions", func(in *Input) { in.Extensions = manyPkgs(MaxExtensions) }, nil},
		{"too many extensions", func(in *Input) { in.Extensions = manyPkgs(MaxExtensions + 1) }, []string{"extensions: Over 30 extensions."}},
		{"names", func(in *Input) { in.Names = []string{"Some Reader", " some reader", "", "Other"} }, nil},
		{"too many names", func(in *Input) { in.Names = manyNames(MaxNames + 1) }, []string{"names: Over 10 names."}},
		{"short name", func(in *Input) { in.Names = []string{"abc"} }, []string{"names: abc is too short."}},
		{"long name", func(in *Input) { in.Names = []string{strings.Repeat("a", MaxName+1)} }, []string{"names: Name over 100 characters."}},
		{"an extension's name", func(in *Input) { in.Names = []string{"ALPHA"} }, []string{"names: ALPHA is a listed extension."}},
		{"a source's name", func(in *Input) { in.Names = []string{"BetaScans"} }, []string{"names: BetaScans is a listed extension."}},
	} {
		in := input("Title", alpha)
		tt.change(&in)
		_, bad, err := e.m.clean(t.Context(), &in, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			wantRefused(t, bad.Err(), tt.want...)
		})
	}
}

func manyPkgs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("app.example.en.site%d", i)
	}
	return out
}

func manyNames(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("Reader number %d", i)
	}
	return out
}

// TestKept: what an update has stays when it is no longer listed, or is by now; the page marks it.
func TestKept(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("Title", alpha)
	in.Names = []string{"New Site"}
	u := e.up(in)
	extindextest.Remove(t, e.pool, discordtest.GuildID, repoA, e.clk.Now(), alpha)
	e.list(repoB, "1", "app.example.en.new_site")
	if _, err := e.pool.Exec(t.Context(), `UPDATE extindex_packages SET name = 'New Site' WHERE pkg = 'app.example.en.new_site'`); err != nil {
		t.Fatal(err)
	}
	e.advance(time.Second)
	in.Title = "Changed"
	u = e.edit(u, in)
	if !strings.HasSuffix(u.post.sent, "· Alpha 1.4.1") {
		t.Errorf("post %q", u.post.sent)
	}
	got := ask[Update](e, "", http.MethodGet, PathUpdate, u.id.String(), "", nil)
	if got.Extensions[0].Listed || !slices.Equal(got.ListedNames, []string{"New Site"}) {
		t.Errorf("extensions %+v, listed names %q", got.Extensions, got.ListedNames)
	}
	other := input("Other")
	other.Names, other.Short = []string{"New Site"}, "x"
	_, _, err := e.m.write(t.Context(), uuid.New(), staffID, &other)
	wantRefused(t, err, "names: New Site is a listed extension.")
}

// TestEdge: a post with exactly 2,000 units is posted whole, its last line too, and has room for longer versions.
func TestEdge(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("Títle 😀", alpha, beta, gamma)
	f, _, err := e.m.clean(t.Context(), &in, nil)
	must(e, f, err)
	in.Text = strings.Repeat("😀", (MaxPost-f.room()+discordfmt.Units(in.Text))/2-1)
	f, _, err = e.m.clean(t.Context(), &in, nil)
	must(e, f, err)
	in.Text += strings.Repeat("x", MaxPost-f.room())
	over := in
	over.Text += "x"
	_, bad, err := e.m.clean(t.Context(), &over, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantRefused(t, bad.Err(), "text: 1 character too long.")

	u := e.up(in)
	version := strings.Repeat("9", versionRoom+5)
	e.list(repoA, version, alpha, beta, gamma)
	e.advance(time.Minute)
	e.check()
	u = e.again(u)
	if n := discordfmt.Units(u.post.sent); n > MaxPost || n < MaxPost-wordRoom || strings.Count(u.post.sent, "999…") != 3 {
		t.Errorf("%d units: %q", n, u.post.sent[len(u.post.sent)-200:])
	}
	e.wantPosts(news, u)
}

// TestCaps: at most 50 updates are up, one whose post is gone included, and at most 50 drafts there.
func TestCaps(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.draft(input("Last"))
	for i := range MaxUp {
		e.up(input(fmt.Sprintf("Title %d", i)))
	}
	_, _, err := e.m.put(t.Context(), d.id, d.updatedAt)
	wantRefused(t, err, "50 updates up already.")
	for i := range MaxDrafts - 1 {
		e.draft(input(fmt.Sprintf("Draft %d", i)))
	}
	in := input("One more")
	_, _, err = e.m.write(t.Context(), uuid.New(), staffID, &in)
	wantRefused(t, err, "50 drafts already.")
	all, err := posts(t.Context(), e.pool, discordtest.GuildID)
	u := must(e, all, err)[0]
	e.gone(u)
	e.post(e.again(u))
	if len(e.posted(news)) != MaxUp {
		t.Error("one whose post is gone isn't posted again")
	}
}

func TestHealthGolden(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ok := e.m.Health(t.Context())
	set := func(ch snowflake.ID) core.Health {
		e.set.Set(Settings{Channel: ch})
		return e.m.Health(t.Context())
	}
	none, gone, lacks := set(0), set(unknown), set(mute)
	set(news)
	e.draft(input("Draft"))
	u := e.up(input("Refused"))
	e.advance(time.Second)
	e.rest.next(discordtest.MethodUpdateMessage, fate{err: forbidden()})
	e.edit(u, input("Refused edit"))
	e.advance(time.Second) // health has them in the order of their changes
	e.rest.next(discordtest.MethodCreateMessage, fate{err: errLost})
	e.post(e.draft(input("Lost")))
	e.advance(time.Second)
	e.gone(e.up(input("Deleted")))
	wrong := e.m.Health(t.Context())
	e.client.Caches.RemoveGuild(discordtest.GuildID)
	away := e.m.Health(t.Context())
	e.pool.Close()
	healthtest.Golden(t, []healthtest.Case{
		{Name: "nothing up", Health: ok},
		{Name: "no channel", Health: none},
		{Name: "channel deleted", Health: gone},
		{Name: "permissions", Health: lacks},
		{Name: "posts", Health: wrong},
		{Name: "server not cached", Health: away},
		{Name: "database down", Health: e.m.Health(t.Context())},
	})
}

func TestSettings(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Error(err)
	}
}
