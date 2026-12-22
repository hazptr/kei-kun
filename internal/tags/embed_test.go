package tags

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// sample is an embed using every part, with placeholders in its texts and links.
func sample() *Embed {
	return &Embed{
		Title: "Hi {user}", Description: "see {args}", URL: "https://example.com/{args}", Color: 0x5865F2,
		Fields:    []reply.EmbedField{{Name: "Where", Value: "{channel}", Inline: true}},
		Author:    &reply.EmbedAuthor{Name: "{user}", IconURL: "{avatar}"},
		Footer:    &reply.EmbedFooter{Text: "asked by {user}", IconURL: "{avatar}"},
		Image:     &reply.EmbedImage{URL: "https://example.com/a.png"},
		Thumbnail: &reply.EmbedImage{URL: "{avatar}"},
	}
}

func TestCleanEmbed(t *testing.T) {
	t.Parallel()
	got, r := cleanEmbed(&Embed{
		Title: "t \x00 ", URL: " https://example.com ",
		Fields: []reply.EmbedField{{}, {Name: "n", Value: "v  "}},
		Author: &reply.EmbedAuthor{}, Footer: &reply.EmbedFooter{IconURL: "https://example.com"},
		Image: &reply.EmbedImage{URL: " "},
	})
	want := &Embed{Title: "t", URL: "https://example.com", Fields: []reply.EmbedField{{Name: "n", Value: "v"}}}
	if refused(r) || !reflect.DeepEqual(got, want) {
		t.Errorf("cleanEmbed = %+v, %q; want %+v", got, r.English(), want)
	}
	if got, r := cleanEmbed(&Embed{Author: &reply.EmbedAuthor{}, Fields: []reply.EmbedField{{}}}); got != nil || refused(r) {
		t.Errorf("empty embed = %+v, %q", got, r.English())
	}
	if got, r := cleanEmbed(sample()); refused(r) || !reflect.DeepEqual(got, sample()) {
		t.Errorf("sample = %+v, %q", got, r.English())
	}
	many := make([]reply.EmbedField, reply.MaxEmbedFields+1)
	for i := range many {
		many[i] = reply.EmbedField{Name: "n", Value: "v"}
	}
	for _, c := range []struct {
		name string
		e    Embed
		want core.Msg
	}{
		{"color", Embed{Title: "t", Color: 0x1000000}, msgEmbedColor()},
		{"negative color", Embed{Title: "t", Color: -1}, msgEmbedColor()},
		{"fields", Embed{Fields: many}, msgEmbedFieldsFull(reply.MaxEmbedFields)},
		{"field value", Embed{Fields: []reply.EmbedField{{Name: "a", Value: "b"}, {Name: "n"}}}, msgEmbedFieldEmpty(2)},
		{"title", Embed{Title: strings.Repeat("t", reply.MaxEmbedTitle+1)}, msgEmbedLong(reply.PartTitle, reply.MaxEmbedTitle)},
		{"link", Embed{Title: "t", URL: "javascript:alert(1)"}, msgEmbedLink("javascript:alert(1)")},
		{"image link", Embed{Image: &reply.EmbedImage{URL: "{user}.png"}}, msgEmbedLink("{user}.png")},
	} {
		if got, r := cleanEmbed(&c.e); got != nil || r.English() != c.want.English() {
			t.Errorf("%s: %+v, %q; want %q", c.name, got, r.English(), c.want.English())
		}
	}
}

func TestCleanBody(t *testing.T) {
	t.Parallel()
	if _, r := cleanBody(Body{Content: " "}); r.English() != msgContentEmpty().English() {
		t.Errorf("empty body %q", r.English())
	}
	if b, r := cleanBody(Body{Content: "  \n", Embed: &Embed{Title: "t"}}); refused(r) || b.Content != "" || b.Embed.Title != "t" {
		t.Errorf("embed only %+v, %q", b, r.English())
	}
	// An embed that shows nothing is none: the body is needed again.
	if _, r := cleanBody(Body{Embed: &Embed{Fields: []reply.EmbedField{{}}}}); r.English() != msgContentEmpty().English() {
		t.Errorf("empty embed, no body %q", r.English())
	}
	if _, r := cleanBody(Body{Content: "x", Embed: &Embed{Color: -1}}); r.English() != msgEmbedColor().English() {
		t.Errorf("bad embed %q", r.English())
	}
}

func TestRenderEmbed(t *testing.T) {
	t.Parallel()
	who := caller{userID: memberID, name: "*Kei*", channelID: chanA, args: "x https://example.org/y", avatar: "https://cdn.example/a.png"}
	r := render(Body{Content: "{mention} {args}", Embed: sample()}, who)
	// With an embed of its own, the arguments' links are wrapped instead of suppressing embeds.
	if r.noEmbeds || r.text != "<@"+memberID.String()+"> x <https://example.org/y>" {
		t.Errorf("text %q noEmbeds %v", r.text, r.noEmbeds)
	}
	e := r.embed
	if e == nil {
		t.Fatal("no embed")
	}
	if e.Title != `Hi \*Kei\*` || e.Description != "see x https://example.org/y" || e.Color != 0x5865F2 {
		t.Errorf("texts %+v", e)
	}
	// {args} in a link is the arguments as typed: here not a link, so the link is dropped.
	if e.URL != "" || e.Author == nil || e.Author.IconURL != who.avatar || e.Thumbnail == nil || e.Thumbnail.URL != who.avatar {
		t.Errorf("links %+v author %+v thumbnail %+v", e.URL, e.Author, e.Thumbnail)
	}
	if len(e.Fields) != 1 || e.Fields[0].Value != "<#"+chanA.String()+">" || e.Fields[0].Inline == nil || !*e.Fields[0].Inline {
		t.Errorf("fields %+v", e.Fields)
	}
	if got := r.embeds(); len(got) != 1 {
		t.Errorf("embeds %+v", got)
	}
	if got := render(Body{Content: "x"}, who); got.embed != nil || got.embeds() != nil {
		t.Errorf("no embed rendered %+v", got.embed)
	}
}

// createBody makes a tag with body b as staff and returns its ID.
func (e *env) createBody(name string, b Body) int64 {
	e.t.Helper()
	ctx := e.t.Context()
	p, refusal, err := e.m.PrepareCreate(ctx, e.actor(staffID), name, b, Options{})
	if err != nil || refused(refusal) {
		e.t.Fatalf("PrepareCreate(%q) = %v, %q", name, err, refusal.English())
	}
	out, refusal, err := p.Run(ctx)
	if err != nil || refused(refusal) {
		e.t.Fatalf("create %q: %v, %q", name, err, refusal.English())
	}
	e.m.Reload(ctx)
	return out.ID
}

func TestStepSendsTheEmbed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.createBody("card", Body{Embed: &Embed{Title: "Hi {user}", Description: "{args}"}})
	e.start()
	if v := e.step(chanA, "!card why", msgOpts{nick: "Nick"}); v != core.Claim {
		t.Fatalf("verdict %v", v)
	}
	e.settle()
	got := e.sent()
	if len(got) != 1 || got[0].Content != "" || len(got[0].Embeds) != 1 {
		t.Fatalf("sent %+v", got)
	}
	if em := got[0].Embeds[0]; em.Title != "Hi Nick" || em.Description != "why" {
		t.Errorf("embed %+v", em)
	}
}

func TestSlashTagSendsTheEmbed(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.createBody("card", Body{Content: "body", Embed: &Embed{Title: "card"}})
	mc, _ := message(t, only(t, e.tagCmd("card", memberID, permsSend, chanA)))
	if mc.Content != "body" || len(mc.Embeds) != 1 || mc.Embeds[0].Title != "card" {
		t.Errorf("answer %+v", mc)
	}
}

func TestEditByModalKeepsTheEmbed(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	id := e.createBody("card", Body{Content: "old", Embed: &Embed{Title: "card"}})
	mc, ok := only(t, e.sub("edit", staffID, opt(optName, "card", false))).Data.(discord.ModalCreate)
	if !ok {
		t.Fatal("no modal")
	}
	// With an embed, the body may be emptied.
	if got := private(t, e.modal(mc.CustomID, staffID, [2]string{inputBody, ""})); got != english(msgUpdated(core.Quoted("card"))) {
		t.Errorf("edit answer %q", got)
	}
	if tag, _ := e.tag(id); tag.Content != "" || tag.Embed == nil || tag.Embed.Title != "card" {
		t.Errorf("stored %+v", tag)
	}
}

func TestSectionEmbed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	created := decode[Tag](t, e.serve(http.MethodPost, PathTags, nil, "",
		CreateTag{Name: "card", Embed: &Embed{Title: "Title", Description: "Some\ntext"}}, staffID), http.StatusOK)
	if created.Content != "" || created.Embed == nil || created.Embed.Title != "Title" || created.Review || len(created.ReviewNotes) != 0 {
		t.Fatalf("created %+v", created)
	}
	e.create("plain", "text")
	list := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "", nil, staffID), http.StatusOK)
	if len(list.Items) != 2 || !list.Items[0].Embed || list.Items[0].Preview != "Title Some text" || list.Items[1].Embed {
		t.Errorf("list %+v", list.Items)
	}
	// The search reads the embed's texts.
	if got := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "q=some", nil, staffID), http.StatusOK); len(got.Items) != 1 || got.Items[0].Name != "card" {
		t.Errorf("search %+v", got.Items)
	}
	errorOf(t, e.serve(http.MethodPost, PathTags, nil, "", CreateTag{Name: "bad", Embed: &Embed{Title: "t", Color: -1}}, staffID),
		http.StatusConflict, CodeRefused)
	// Without content, a create needs an embed that shows something.
	errorOf(t, e.serve(http.MethodPost, PathTags, nil, "", CreateTag{Name: "empty", Embed: &Embed{}}, staffID),
		http.StatusConflict, CodeRefused)
	edited := decode[Tag](t, e.serve(http.MethodPatch, PathTag, idVar(created.ID), "", EditTag{Content: "now text"}, staffID), http.StatusOK)
	if edited.Content != "now text" || edited.Embed != nil {
		t.Errorf("edited %+v", edited)
	}
	got := decode[Tag](t, e.serve(http.MethodGet, PathTag, idVar(created.ID), "", nil, staffID), http.StatusOK)
	if got.Embed != nil || got.ReviewNotes == nil {
		t.Errorf("read back %+v", got)
	}
}

// keiFile is tags as a kei-format file.
func keiFile(t *testing.T, tags ...FileTag) []byte {
	t.Helper()
	b, err := json.Marshal(File{Tags: tags})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestImportEmbed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	run := func(o ImportOptions, tags ...FileTag) Report {
		t.Helper()
		f, _, err := ReadFile(keiFile(t, tags...), FormatKei)
		if err != nil {
			t.Fatal(err)
		}
		o.Owner = staffID
		rep, err := Import(t.Context(), e.pool, discordtest.GuildID, &f, o)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	card := FileTag{Name: "card", Embed: &Embed{Title: "card"}}
	script := FileTag{Name: "script", Content: "{random:a~b}", ReviewNotes: []string{"{random}: random choice"}}
	if got := lines(run(ImportOptions{}, card, script)); !slices.Equal(got, []string{"created card", "created script (review)"}) {
		t.Errorf("first run %q", got)
	}
	if got := lines(run(ImportOptions{}, card, script)); !slices.Equal(got, []string{"unchanged card", "unchanged script (review)"}) {
		t.Errorf("second run %q", got)
	}
	other := FileTag{Name: "card", Embed: &Embed{Title: "other"}}
	rep := run(ImportOptions{}, other)
	if len(rep.Lines) != 1 || rep.Lines[0].Action != ActConflict || rep.Lines[0].Detail != "embed differs" {
		t.Errorf("conflict %+v", rep.Lines)
	}
	if got := lines(run(ImportOptions{Replace: true}, other)); !slices.Equal(got, []string{"replaced card"}) {
		t.Errorf("replace %q", got)
	}
	if tag, _ := e.tag(tagIDByName(t, e, "card")); tag.Embed == nil || tag.Embed.Title != "other" {
		t.Errorf("replaced %+v", tag.Embed)
	}
	s, _ := e.tag(tagIDByName(t, e, "script"))
	if !s.Review || !slices.Equal(s.ReviewNotes, script.ReviewNotes) {
		t.Errorf("script review %v %q", s.Review, s.ReviewNotes)
	}
	// The export carries the embed and the notes, so it imports back unchanged.
	body, _, err := e.m.export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := ReadFile(body, FormatKei)
	if err != nil {
		t.Fatal(err)
	}
	rep, err = Import(t.Context(), e.pool, discordtest.GuildID, &f, ImportOptions{})
	if err != nil || !slices.Equal(lines(rep), []string{"unchanged card", "unchanged script (review)"}) {
		t.Errorf("export re-import %q, %v", lines(rep), err)
	}
}

// upload serves POST /tags/import with the multipart form parts (name, value), by staff.
func (e *env) upload(parts ...[2]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for _, p := range parts {
		var err error
		if p[0] == ImportFile {
			var w interface{ Write([]byte) (int, error) }
			w, err = mw.CreateFormFile(ImportFile, "tags.json")
			if err == nil {
				_, err = w.Write([]byte(p[1]))
			}
		} else {
			err = mw.WriteField(p[0], p[1])
		}
		if err != nil {
			e.t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		e.t.Fatal(err)
	}
	s, err := webapi.Collect(e.m)
	if err != nil {
		e.t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == PathImport })
	r := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, "/x", &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r = r.WithContext(webapi.WithViewer(r.Context(), e.viewer(staffID)))
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		e.t.Fatal(err)
	}
	return rec
}

// carlBody is a synthetic Carl tags body: one tag deleting its call, one with TagScript, one
// without a name.
const carlBody = `{"guild_roles":[],"tags":[{"name":"guide","content":"{delete}Read the guide","owner_id":"1215000000000000123","uses":3},` +
	`{"name":"pick","content":"{random:a~b}"},{"content":"x"}]}`

func TestImportRoute(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dry := decode[ImportReport](t, e.upload([2]string{ImportFile, carlBody}, [2]string{ImportDryRun, "true"}), http.StatusOK)
	if !dry.DryRun || dry.Created != 2 || len(dry.Lines) != 2 || len(dry.Warnings) != 1 {
		t.Fatalf("dry run %+v", dry)
	}
	cf, pick := dry.Lines[0], dry.Lines[1]
	if cf.Name != "guide" || len(cf.Translated) != 1 || len(cf.Review) != 0 || pick.Name != "pick" || len(pick.Review) != 1 {
		t.Errorf("lines %+v", dry.Lines)
	}
	if got := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "", nil, staffID), http.StatusOK); len(got.Items) != 0 {
		t.Errorf("dry run wrote %+v", got.Items)
	}
	done := decode[ImportReport](t, e.upload([2]string{ImportFormat, FormatCarl}, [2]string{ImportFile, carlBody}), http.StatusOK)
	if done.DryRun || done.Created != 2 {
		t.Fatalf("import %+v", done)
	}
	// The module reloaded: the tag answers at once. Its owner is the file's; the other's the viewer.
	c, ok := e.m.index.get().lookup("guide")
	if !ok || !c.deleteCall {
		t.Fatalf("cf after import %+v, %v", c, ok)
	}
	if tag, _ := e.tag(c.id); tag.Uses != 3 || tag.OwnerID.String() != "1215000000000000123" {
		t.Errorf("cf stored %+v", tag)
	}
	if tag, _ := e.tag(tagIDByName(t, e, "pick")); tag.OwnerID != staffID || !tag.Review {
		t.Errorf("pick stored %+v", tag)
	}
	again := decode[ImportReport](t, e.upload([2]string{ImportFile, carlBody}), http.StatusOK)
	if again.Unchanged != 2 || again.Created != 0 {
		t.Errorf("second import %+v", again)
	}
}

func TestImportRouteRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, c := range []struct {
		name   string
		parts  [][2]string
		status int
		code   string
	}{
		{"no file", [][2]string{{ImportDryRun, "true"}}, http.StatusBadRequest, webapi.CodeBadRequest},
		{"two files", [][2]string{{ImportFile, "[]"}, {ImportFile, "[]"}}, http.StatusBadRequest, webapi.CodeBadRequest},
		{"unknown part", [][2]string{{ImportFile, "[]"}, {"owner", "1"}}, http.StatusBadRequest, webapi.CodeBadRequest},
		{"bad flag", [][2]string{{ImportFile, "[]"}, {ImportReplace, "maybe"}}, http.StatusBadRequest, webapi.CodeBadRequest},
		{"format", [][2]string{{ImportFormat, "yaml"}, {ImportFile, "[]"}}, http.StatusConflict, CodeRefused},
		{"unreadable", [][2]string{{ImportFile, "{"}}, http.StatusConflict, CodeRefused},
		{"unknown kei member", [][2]string{{ImportFormat, FormatKei}, {ImportFile, `{"tags":[],"x":1}`}}, http.StatusConflict, CodeRefused},
		{"too big", [][2]string{{ImportFile, strings.Repeat(" ", MaxImportFile+1)}}, http.StatusConflict, CodeRefused},
	} {
		t.Log(c.name) // shown with a failure
		errorOf(t, e.upload(c.parts...), c.status, c.code)
	}
}

func TestExportRoute(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.createBody("card", Body{Content: "x", Embed: &Embed{Title: "card"}})
	rec := e.serve(http.MethodGet, PathExport, nil, "", nil, staffID)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "tags.json") {
		t.Fatalf("export %d %v", rec.Code, rec.Header())
	}
	f, _, err := ReadFile(rec.Body.Bytes(), FormatKei)
	if err != nil || len(f.Tags) != 1 || f.Tags[0].Embed == nil || f.Tags[0].Embed.Title != "card" {
		t.Errorf("export %s, %v", rec.Body, err)
	}
}
