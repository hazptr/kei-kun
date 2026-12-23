package antispam

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// getPage serves path of p's section.
func getPage(t *testing.T, p *Page, path string) (*httptest.ResponseRecorder, error) {
	t.Helper()
	s, err := webapi.Collect(p)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(e webapi.Endpoint) bool { return e.Path == path })
	if i < 0 || s.Cap != webapi.CapUse || s.Endpoints[i].Cap != webapi.CapUse || s.Endpoints[i].Kind != webapi.KindRead {
		t.Fatalf("%s: endpoints %+v, want it a read under dashboard.use", path, s.Endpoints)
	}
	w := httptest.NewRecorder()
	return w, s.Endpoints[i].Serve(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody))
}

// TestPageNotice: the default texts in the server's language, the counter's label with its mark,
// and this server's bans from the database.
func TestPageNotice(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	for _, g := range []honeypotHit{{GuildID: guildID, Action: "ban"}, {GuildID: guildID, Action: "ban", Shadow: true}} {
		g.UserID, g.ChannelID, g.MessageID = 5, honeypotCh, 1
		if err := recordHoneypotHit(t.Context(), pool, g); err != nil {
			t.Fatal(err)
		}
	}
	read := func(ctx context.Context, fn func(q db.DBTX) error) error { return db.Read(ctx, pool, fn) }
	cat := i18ntest.Translated(t, "de", map[string]string{"antispam.honeypot_heading": "NICHT SCHREIBEN"})
	w, err := getPage(t, NewPage(PageDeps{
		GuildID: guildID, Read: read, Locales: i18n.NewLocales(cat, core.Fixed(core.Shared{Locale: "de"})),
	}), PathNotice)
	if err != nil {
		t.Fatal(err)
	}
	var got Notice
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := Notice{
		Heading: "NICHT SCHREIBEN", TextBan: noticeBan, Counter: "Bans: {n}", Alt: "Honeypot", Bans: 1,
		TextSoftban: "This channel is a trap for spam bots. Anyone who posts here is **removed from the server** and their recent messages are deleted.",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("notice %+v\nwant %+v", got, want)
	}
}

// TestPageNoticeFails: a failed count is an error, not a count of 0.
func TestPageNoticeFails(t *testing.T) {
	t.Parallel()
	down := errors.New("database down")
	p := NewPage(PageDeps{
		GuildID: guildID, Read: func(context.Context, func(db.DBTX) error) error { return down },
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()},
	})
	if _, err := getPage(t, p, PathNotice); !errors.Is(err, down) {
		t.Errorf("err = %v, want the read's", err)
	}
}

// TestPagePicture: the picture served is the one the bot uploads.
func TestPagePicture(t *testing.T) {
	t.Parallel()
	w, err := getPage(t, NewPage(PageDeps{}), PathNoticePicture)
	if err != nil {
		t.Fatal(err)
	}
	if w.Header().Get("Content-Type") != "image/png" || !slices.Equal(w.Body.Bytes(), honeypotPNG) {
		t.Errorf("type %q, %d bytes; want the PNG", w.Header().Get("Content-Type"), w.Body.Len())
	}
}
