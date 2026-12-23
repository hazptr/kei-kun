package modlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// fakeNamer names people from the hints it is given, recording each call.
type fakeNamer struct {
	mu    sync.Mutex
	calls [][]snowflake.ID
	hints []map[snowflake.ID]people.Person
}

func (f *fakeNamer) Resolve(_ context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(ids))
	f.hints = append(f.hints, maps.Clone(hints))
	out := map[snowflake.ID]people.Person{}
	for _, id := range ids {
		p, ok := hints[id]
		if !ok {
			p = people.Person{ID: id}
		}
		p.Left = true
		out[id] = p
	}
	return out
}

// pagesModule is the module with its section on pool (nil: a database the section never reads),
// with set and the test channels, and names from n.
func pagesModule(tb testing.TB, pool *pgxpool.Pool, set Settings, n namer) *Module {
	tb.Helper()
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	addChannels(tb, c)
	log := slog.New(slog.DiscardHandler)
	var read reader = func(context.Context, func(db.DBTX) error) error {
		tb.Error("read without a database")
		return errors.New("no database")
	}
	var q db.DBTX = discardDB{}
	if pool != nil {
		q = pool
		read = func(ctx context.Context, fn func(db.DBTX) error) error { return db.Read(ctx, pool, fn) }
	}
	return New(core.Fixed(set), core.Fixed(core.Shared{Logs: baseConfig().Channels}), q, logpost.New(r, clock, log),
		c.Caches, c, nativeCases(false), clock, Pages{GuildID: guildID, Read: read, People: n}, log)
}

// serve sends GET path?query to m's section and returns the recorder, and the error a typed
// endpoint returned (the dashboard would write its envelope).
func serve(tb testing.TB, m *Module, path, query string) (*httptest.ResponseRecorder, error) {
	tb.Helper()
	sec, err := webapi.Collect(m)
	if err != nil {
		tb.Fatal(err)
	}
	for _, e := range sec.Endpoints {
		if e.Method != http.MethodGet || e.Path != path {
			continue
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(webapi.WithViewer(tb.Context(), webapi.Viewer{UserID: moderatorID}),
			http.MethodGet, "/api/m/modlog"+path+"?"+query, nil)
		return w, e.Serve(w, req)
	}
	tb.Fatalf("no GET %s", path)
	return nil, errors.New("unreachable")
}

// writeEnvelope writes e as the dashboard writes it, in English.
func writeEnvelope(w http.ResponseWriter, e *webapi.Error) {
	webapi.WriteError(w, englishText{}, e, "")
}

// englishText renders a message in English, as the shipped catalog does (core.Msg.English).
type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

// listPage sends GET /messages?query and decodes the page, failing on an error.
func listPage(tb testing.TB, m *Module, query string) Messages {
	tb.Helper()
	w, err := serve(tb, m, PathMessages, query)
	if err != nil {
		tb.Fatalf("GET /messages?%s: %v", query, err)
	}
	var page Messages
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		tb.Fatalf("decode %s: %v", w.Body, err)
	}
	return page
}

// TestMessagesSection pins the section: its name, title and capability, and its reads, each
// under modlog.messages (ADR 0018 §11; no route narrowed by channel).
func TestMessagesSection(t *testing.T) {
	t.Parallel()
	sec, err := webapi.Collect(pagesModule(t, nil, DefaultSettings(), &fakeNamer{}))
	if err != nil {
		t.Fatal(err)
	}
	if sec.Name != "modlog" || sec.Title.English() != "Messages" || sec.Cap != "modlog.messages" {
		t.Errorf("section %q %q", sec.Name, sec.Title.English())
	}
	got := make([]string, 0, len(sec.Endpoints))
	for _, e := range sec.Endpoints {
		if e.Cap != "modlog.messages" || e.Kind != webapi.KindRead {
			t.Errorf("%s %s: cap %v, kind %v", e.Method, e.Path, e.Cap, e.Kind)
		}
		got = append(got, e.Method+" "+e.Path)
	}
	if want := []string{"GET /messages", "GET /channels", "GET /people/{id}"}; !reflect.DeepEqual(got, want) {
		t.Errorf("endpoints %v, want %v", got, want)
	}
}

func TestURLExpiry(t *testing.T) {
	t.Parallel()
	ex := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	hex := fmt.Sprintf("%x", ex.Unix())
	tests := []struct {
		name, url string
		want      *time.Time
	}{
		{"signed", "https://cdn.discordapp.com/attachments/1/2/a.png?ex=" + hex + "&is=1&hm=ab", &ex},
		{"upper case hex", "https://cdn.discordapp.com/attachments/1/2/a.png?ex=" + strings.ToUpper(hex), &ex},
		{"unsigned", "https://cdn.discordapp.com/attachments/1/2/a.png", nil},
		{"empty ex", "https://cdn.discordapp.com/a.png?ex=", nil},
		{"not hex", "https://cdn.discordapp.com/a.png?ex=zz", nil},
		{"zero", "https://cdn.discordapp.com/a.png?ex=0", nil},
		{"a year ahead", fmt.Sprintf("https://cdn.discordapp.com/a.png?ex=%x", ex.Add(365*24*time.Hour-time.Hour).Unix()), timePtr(ex.Add(365*24*time.Hour - time.Hour))},
		{"past a year ahead", fmt.Sprintf("https://cdn.discordapp.com/a.png?ex=%x", ex.Add(365*24*time.Hour).Unix()), nil},
		{"year 36812", "https://cdn.discordapp.com/a.png?ex=ffffffffff", nil},
		{"negative", "https://cdn.discordapp.com/a.png?ex=-1", nil},
		{"too long", "https://cdn.discordapp.com/a.png?ex=11111111111111111", nil},
		{"bad URL", "://x?ex=" + hex, nil},
		{"empty", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := urlExpiry(tt.url, ex.Add(-time.Hour))
			if (got == nil) != (tt.want == nil) || (got != nil && !got.Equal(*tt.want)) {
				t.Errorf("urlExpiry(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}

func TestLikePattern(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"hello":     `%hello%`,
		"50%":       `%50\%%`,
		"a_b":       `%a\_b%`,
		`back\path`: `%back\\path%`,
		"日本":        `%日本%`,
	} {
		if got := likePattern(in); got == nil || *got != want {
			t.Errorf("likePattern(%q) = %v, want %q", in, got, want)
		}
	}
	if got := likePattern(""); got != nil {
		t.Errorf("likePattern(\"\") = %q, want nil", *got)
	}
}

// TestMessagesParams checks the filter each query gives, defaults and limits included, and every
// refusal. now is clock(); the retention is 30 days unless a case says otherwise.
func TestMessagesParams(t *testing.T) {
	t.Parallel()
	now := clock()
	at := func(d time.Duration) *time.Time { t := now.Add(d); return &t }
	day := 24 * time.Hour
	ids := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "&author=%d", 1000+i)
		}
		return b.String()[1:]
	}
	tests := []struct {
		name, query string
		retention   time.Duration
		want        logFilter // guildID and limit (50 unless set) filled in
		code        string    // the refusal's code; "" none
	}{
		{name: "defaults: the last 7 days", want: logFilter{from: at(-7 * day)}},
		{name: "retention shorter than the default", retention: day, want: logFilter{from: at(-day)}},
		{name: "to only", query: "to=2026-11-20T00:00:00Z", want: logFilter{
			from: timePtr(time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC)), to: timePtr(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)),
		}},
		{name: "from only", query: "from=2026-11-20T00:00:00Z", want: logFilter{from: timePtr(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))}},
		{name: "one message: any date in the retention", query: "message=1215000000000000099", want: logFilter{
			message: 1215000000000000099, from: at(-30 * day),
		}},
		{name: "one message, retention shorter", query: "message=1215000000000000099", retention: day, want: logFilter{
			message: 1215000000000000099, from: at(-day),
		}},
		{name: "range start clamped to the retention", query: "from=2026-10-31T00:00:00Z&to=2026-11-02T00:00:00Z", want: logFilter{
			from: at(-30 * day), to: timePtr(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)),
		}},
		{name: "hidden channel dropped", query: "channel=" + ignoredCh.String() + "&channel=21", retention: 0, want: logFilter{
			channels: []snowflake.ID{21}, from: at(-7 * day),
		}},
		{name: "only hidden channels", query: "channel=" + modLog.String(), want: logFilter{
			channels: []snowflake.ID{}, from: at(-7 * day),
		}},
		{name: "one message with a range", query: "message=1215000000000000099&from=2026-11-20T00:00:00Z", want: logFilter{
			message: 1215000000000000099, from: timePtr(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)),
		}},
		{
			name: "authors and channels, repeats dropped", query: "author=11&author=12&author=11&channel=21",
			want: logFilter{authors: []snowflake.ID{11, 12}, channels: []snowflake.ID{21}, from: at(-7 * day)},
		},
		{name: "25 authors", query: ids(25), want: logFilter{authors: func() []snowflake.ID {
			out := make([]snowflake.ID, 0, 25)
			for i := range 25 {
				out = append(out, snowflake.ID(1000+i))
			}
			return out
		}(), from: at(-7 * day)}},
		{name: "kind", query: "kind=edited", want: logFilter{kind: KindEdited, from: at(-7 * day)}},
		{name: "text trimmed", query: "q=+hello+", want: logFilter{text: "hello", from: at(-7 * day)}},
		{
			name: "text over 31 days", query: "q=x&from=2026-10-31T12:30:00Z", retention: 90 * day,
			want: logFilter{text: "x", from: timePtr(time.Date(2026, 10, 31, 12, 30, 0, 0, time.UTC))},
		},
		{
			name: "the whole retention", query: "from=2026-11-01T12:30:00Z",
			want: logFilter{from: timePtr(time.Date(2026, 11, 1, 12, 30, 0, 0, time.UTC))},
		},
		{name: "cursor and limit", query: "before=" + webapi.Cursor(msgCursor{ID: 42}) + "&limit=10", want: logFilter{
			before: 42, limit: 10, from: at(-7 * day),
		}},
		{name: "unknown parameter", query: "user=1", code: webapi.CodeBadRequest},
		{name: "kind twice", query: "kind=edited&kind=deleted", code: webapi.CodeBadRequest},
		{name: "kind unknown", query: "kind=pinned", code: webapi.CodeBadRequest},
		{name: "author zero", query: "author=0", code: webapi.CodeBadRequest},
		{name: "author not a number", query: "author=me", code: webapi.CodeBadRequest},
		{name: "author past BIGINT", query: "author=9223372036854775808", code: webapi.CodeBadRequest},
		{name: "26 authors", query: ids(26), code: webapi.CodeBadRequest},
		{name: "101 values with repeats", query: strings.Repeat("author=1&", 100) + "author=1", code: webapi.CodeBadRequest},
		{name: "cursor at 0", query: "before=" + webapi.Cursor(msgCursor{ID: 0}), code: webapi.CodeBadCursor},
		{name: "negative cursor", query: "before=" + webapi.Cursor(msgCursor{ID: -5}), code: webapi.CodeBadCursor},
		{name: "message twice", query: "message=1&message=2", code: webapi.CodeBadRequest},
		{name: "bad from", query: "from=yesterday", code: webapi.CodeBadRequest},
		{name: "from after to", query: "from=2026-11-20T00:00:00Z&to=2026-11-19T00:00:00Z", code: webapi.CodeBadRequest},
		{name: "longer than the retention", query: "from=2026-11-01T12:29:59Z", code: CodeRangeTooLong},
		{name: "text over 32 days", query: "q=x&from=2026-10-30T12:30:00Z", retention: 90 * day, code: CodeRangeTooLong},
		{name: "text over the retention", query: "q=x&from=2026-11-01T00:00:00Z", code: CodeRangeTooLong},
		{name: "empty text", query: "q=+", code: webapi.CodeBadRequest},
		{name: "text too long", query: "q=" + strings.Repeat("a", 101), code: webapi.CodeBadRequest},
		{name: "bad cursor", query: "before=abc", code: webapi.CodeBadCursor},
		{name: "bad limit", query: "limit=0", code: webapi.CodeBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			set := DefaultSettings()
			set.IgnoredChannels = []snowflake.ID{ignoredCh}
			if tt.retention != 0 {
				set.LogTTL = tt.retention
			}
			m := pagesModule(t, nil, set, &fakeNamer{})
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/m/modlog/messages?"+tt.query, nil)
			got, err := m.parseMessages(r)
			if tt.code != "" {
				var we *webapi.Error
				if !errors.As(err, &we) || we.Code != tt.code || we.Status != http.StatusBadRequest {
					t.Errorf("err %v, want 400 %s", err, tt.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := tt.want
			want.guildID = guildID
			want.hidden = []snowflake.ID{ignoredCh, messagesLog, membersLog, updatesLog, modLog}
			if want.limit == 0 {
				want.limit = webapi.DefaultLimit
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("filter\n%s\nwant\n%s", describeFilter(got), describeFilter(want))
			}
		})
	}
}

func timePtr(t time.Time) *time.Time { return &t }

// describeFilter prints f with its times, for a failure.
func describeFilter(f logFilter) string {
	tm := func(t *time.Time) string {
		if t == nil {
			return "nil"
		}
		return t.Format(time.RFC3339)
	}
	return fmt.Sprintf("%+v from %s to %s", f, tm(f.from), tm(f.to))
}

// logSeed is one message_log row to insert.
type logSeed struct {
	guild   snowflake.ID // 0: guildID
	kind    string       // "" deleted
	message int          // the test message's number
	channel snowflake.ID
	parent  snowflake.ID // 0 none
	author  snowflake.ID // 0 an uncached delete
	name    string
	content string
	after   string // edits; "" for "(after)"
	atts    string // JSON; "" none
	at      time.Time
}

// seedRows inserts rows in order, so ids follow the slice from 1.
func seedRows(tb testing.TB, pool *pgxpool.Pool, rows []logSeed) {
	tb.Helper()
	for i := range rows {
		r := &rows[i]
		g, kind, atts := r.guild, r.kind, r.atts
		if g == 0 {
			g = guildID
		}
		if kind == "" {
			kind = KindDeleted
		}
		if atts == "" {
			atts = "[]"
		}
		var after, afterAtts *string
		empty := "[]"
		if kind == KindEdited {
			a := cmpOr(r.after, "(after)")
			after, afterAtts = &a, &empty
		}
		if _, err := pool.Exec(tb.Context(), `
			INSERT INTO message_log (guild_id, kind, message_id, channel_id, parent_id, author_id, author_name, cached,
			                         content, after, attachments, after_attachments, sent_at, at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12::jsonb, $13, $14)`,
			int64(g), kind, int64(messageID(r.message)), int64(r.channel), optionalID(r.parent), optionalID(r.author),
			r.name, r.author != 0, r.content, after, atts, afterAtts, sentAt(r.message), r.at); err != nil {
			tb.Fatal(err)
		}
	}
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// itemIDs are the page's row ids.
func itemIDs(p Messages) []int64 {
	out := make([]int64, 0, len(p.Items))
	for i := range p.Items {
		out = append(out, p.Items[i].ID)
	}
	return out
}

// TestMessagesList checks each filter alone and together on a seeded log: rows in and out of the
// default week, another server's rows, threads found under their parent, text in either side of
// an edit with ILIKE's characters taken literally, one message's whole history at any date.
func TestMessagesList(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := clock()
	old := now.Add(-10 * 24 * time.Hour) // outside the default week
	seedRows(t, pool, []logSeed{
		/* 1 */ {message: 1, channel: chanA, author: authorID, name: "Old Name", content: "first edit", kind: KindEdited, after: "second", at: old},
		/* 2 */ {message: 2, channel: chanA, author: authorID, name: "One", content: "hello world", at: now.Add(-6 * time.Hour)},
		/* 3 */ {message: 3, channel: threadA, parent: chanA, author: author2ID, name: "Two", content: "in a thread", at: now.Add(-5 * time.Hour)},
		/* 4 */ {guild: otherGuildID, message: 4, channel: chanA, author: authorID, content: "hello other server", at: now.Add(-4 * time.Hour)},
		/* 5 */ {message: 1, channel: chanA, author: authorID, name: "Newer Name", kind: KindEdited, content: "second", after: "50% off_now", at: now.Add(-3 * time.Hour)},
		/* 6 */ {message: 6, channel: uncachedCh, content: "", at: now.Add(-2 * time.Hour)},
		/* 7 */ {message: 7, channel: threadA, parent: chanA, author: authorID, name: "One", kind: KindEdited, content: "Hello Again", after: "bye", at: now.Add(-time.Hour)},
		/* 8 */ {message: 8, channel: chanA, author: author2ID, name: "Two", content: "50 percent", at: now.Add(-time.Minute)},
	})
	n := &fakeNamer{}
	m := pagesModule(t, pool, DefaultSettings(), n)
	tests := []struct {
		name, query string
		want        []int64
	}{
		{"newest week", "", []int64{8, 7, 6, 5, 3, 2}},
		{"author", "author=" + authorID.String(), []int64{7, 5, 2}},
		{"two authors", "author=" + authorID.String() + "&author=" + author2ID.String(), []int64{8, 7, 5, 3, 2}},
		{"channel with its threads", "channel=" + chanA.String(), []int64{8, 7, 5, 3, 2}},
		{"a thread alone", "channel=" + threadA.String(), []int64{}},
		{"uncached channel", "channel=" + uncachedCh.String(), []int64{6}},
		{"author and channel", "author=" + author2ID.String() + "&channel=" + chanA.String(), []int64{8, 3}},
		{"kind edited", "kind=edited", []int64{7, 5}},
		{"kind deleted", "kind=deleted", []int64{8, 6, 3, 2}},
		{"text in content, any case", "q=hello", []int64{7, 2}},
		{"text in after", "q=bye", []int64{7}},
		{"percent taken literally", "q=50%25", []int64{5}},
		{"underscore taken literally", "q=f_n", []int64{5}},
		{"text with an author", "q=hello&author=" + authorID.String(), []int64{7, 2}},
		{"text with a channel", "q=thread&channel=" + chanA.String(), []int64{3}},
		{"one message, any date", "message=" + messageID(1).String(), []int64{5, 1}},
		{"one message, kind", "message=" + messageID(1).String() + "&kind=deleted", []int64{}},
		{"from and to", "from=" + now.Add(-5*time.Hour).Format(time.RFC3339) + "&to=" + now.Add(-time.Hour).Format(time.RFC3339), []int64{6, 5, 3}},
		{"older range", "from=" + old.Add(-time.Hour).Format(time.RFC3339) + "&to=" + old.Add(time.Hour).Format(time.RFC3339), []int64{1}},
		{"range after every row", "from=" + now.Format(time.RFC3339), []int64{}},
		{"range before every row", "from=" + old.Add(-2*time.Hour).Format(time.RFC3339) + "&to=" + old.Add(-time.Hour).Format(time.RFC3339), []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := itemIDs(listPage(t, m, tt.query)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ids %v, want %v", got, tt.want)
			}
		})
	}
}

// TestMessagesEntry checks an entry's fields on the wire and the page's people: one per author,
// named with the newest row's name.
func TestMessagesEntry(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := clock()
	ex := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	file := fmt.Sprintf(`[{"id":"9","filename":"a.png","url":"https://cdn.discordapp.com/attachments/1/9/a.png?ex=%x","proxy_url":"https://media.discordapp.net/x","size":12,"content_type":"image/png"}]`, ex.Unix())
	seedRows(t, pool, []logSeed{
		{message: 1, channel: threadA, parent: chanA, author: authorID, name: "Old", content: "gone", atts: file, at: now.Add(-2 * time.Hour)},
		{message: 2, channel: chanA, author: authorID, name: "New", kind: KindEdited, content: "a", after: "b", at: now.Add(-time.Hour)},
		{message: 3, channel: chanA, content: "", at: now.Add(-time.Minute)},
	})
	n := &fakeNamer{}
	page := listPage(t, pagesModule(t, pool, DefaultSettings(), n), "")
	if len(page.Items) != 3 || page.Next != "" {
		t.Fatalf("page %+v", page)
	}
	uncached, edit, del := page.Items[0], page.Items[1], page.Items[2]
	if uncached.AuthorID != nil || uncached.Cached || uncached.ParentID != nil || uncached.After != nil ||
		uncached.AfterAttachments != nil || uncached.Attachments == nil || len(uncached.Attachments) != 0 {
		t.Errorf("uncached delete %+v", uncached)
	}
	if want := fmt.Sprintf("https://discord.com/channels/%d/%d", guildID, chanA); uncached.Jump != want {
		t.Errorf("delete jump %q, want %q", uncached.Jump, want)
	}
	if edit.Kind != KindEdited || edit.Content != "a" || edit.After == nil || *edit.After != "b" ||
		edit.AfterAttachments == nil || len(*edit.AfterAttachments) != 0 || !edit.Cached {
		t.Errorf("edit %+v", edit)
	}
	if want := fmt.Sprintf("https://discord.com/channels/%d/%d/%d", guildID, chanA, messageID(2)); edit.Jump != want {
		t.Errorf("edit jump %q, want %q", edit.Jump, want)
	}
	wantFile := MessageFile{
		ID: 9, Filename: "a.png", URL: fmt.Sprintf("https://cdn.discordapp.com/attachments/1/9/a.png?ex=%x", ex.Unix()),
		Size: 12, ContentType: "image/png", ExpiresAt: &ex,
	}
	if del.ParentID == nil || *del.ParentID != chanA || del.ChannelID != threadA || del.MessageID != messageID(1) ||
		!del.SentAt.Equal(sentAt(1)) || len(del.Attachments) != 1 || !reflect.DeepEqual(normFile(del.Attachments[0]), wantFile) {
		t.Errorf("delete %+v, files %+v", del, del.Attachments)
	}
	if want := fmt.Sprintf("https://discord.com/channels/%d/%d", guildID, threadA); del.Jump != want {
		t.Errorf("thread delete jump %q, want %q", del.Jump, want)
	}
	if len(n.calls) != 1 || !reflect.DeepEqual(n.calls[0], []snowflake.ID{authorID}) {
		t.Fatalf("resolve calls %v", n.calls)
	}
	if h := n.hints[0][authorID]; h.Name != "New" {
		t.Errorf("hint %+v, want the newest row's name", h)
	}
	if p, ok := page.People[authorID]; !ok || p.Name != "New" || len(page.People) != 1 {
		t.Errorf("people %+v", page.People)
	}
}

func normFile(f MessageFile) MessageFile {
	if f.ExpiresAt != nil {
		u := f.ExpiresAt.UTC()
		f.ExpiresAt = &u
	}
	return f
}

// TestMessagesKeyset walks a filtered list two rows a page: every row once, in order, each
// cursor a position only.
func TestMessagesKeyset(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := clock()
	rows := make([]logSeed, 0, 7)
	for i := range 7 {
		rows = append(rows, logSeed{
			message: i + 1, channel: chanA, author: []snowflake.ID{authorID, author2ID}[i%2], name: "x",
			content: "row", at: now.Add(time.Duration(i-10) * time.Minute),
		})
	}
	seedRows(t, pool, rows)
	m := pagesModule(t, pool, DefaultSettings(), &fakeNamer{})
	for _, tt := range []struct {
		name, query string
		want        []int64
	}{
		{"newest", "", []int64{7, 6, 5, 4, 3, 2, 1}},
		{"author", "author=" + authorID.String(), []int64{7, 5, 3, 1}},
		{"channel", "channel=" + chanA.String(), []int64{7, 6, 5, 4, 3, 2, 1}},
		{"text", "q=row", []int64{7, 6, 5, 4, 3, 2, 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got []int64
			q := tt.query
			for range 10 {
				page := listPage(t, m, strings.TrimPrefix(q+"&limit=2", "&"))
				if len(page.Items) > 2 {
					t.Fatalf("page of %d", len(page.Items))
				}
				got = append(got, itemIDs(page)...)
				if page.Next == "" {
					break
				}
				q = tt.query + "&before=" + url.QueryEscape(page.Next)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ids %v, want %v", got, tt.want)
			}
		})
	}
}

// TestMessagesThreads records events in a thread through the handlers and finds them by the
// thread's channel (ADR 0013 §6).
func TestMessagesThreads(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.create(message(1, threadA, "before"))
	h.edit(1, threadA, "after")
	h.create(message(2, chanA, "top level"))
	h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, chanA, messageID(2)))
	m := h.svc.m
	pool, ok := h.db.(*pgxpool.Pool)
	if !ok {
		t.Fatal("harness database is not a pool")
	}
	m.pages = Pages{
		GuildID: guildID, People: &fakeNamer{},
		Read: func(ctx context.Context, fn func(db.DBTX) error) error { return db.Read(ctx, pool, fn) },
	}
	page := listPage(t, m, "channel="+chanA.String())
	if len(page.Items) != 2 {
		t.Fatalf("items %+v", page.Items)
	}
	th := page.Items[1]
	if th.ChannelID != threadA || th.ParentID == nil || *th.ParentID != chanA || th.Kind != KindEdited ||
		th.Content != "before" || th.After == nil || *th.After != "after" {
		t.Errorf("thread edit %+v", th)
	}
	if got := page.Items[0]; got.ChannelID != chanA || got.Kind != KindDeleted || got.Content != "top level" {
		t.Errorf("delete %+v", got)
	}
}

// TestMessagesTooBroad: a list query Postgres cancels is db.ErrReadTimeout, which the dashboard
// answers 422 too_broad. The table is locked by another transaction, so the list's statement
// waits past its timeout.
func TestMessagesTooBroad(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	lock, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(ctx) }() // only held to block the read
	if _, err := lock.Exec(ctx, "LOCK TABLE message_log IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	m := pagesModule(t, nil, DefaultSettings(), &fakeNamer{})
	m.pages.Read = func(ctx context.Context, fn func(db.DBTX) error) error {
		return db.Read(ctx, pool, func(q db.DBTX) error {
			// Shorter than db.ReadTimeout, so the test doesn't wait for it.
			if _, err := q.Exec(ctx, "SET LOCAL statement_timeout = 100"); err != nil {
				return err
			}
			return fn(q)
		})
	}
	if _, err := serve(t, m, PathMessages, ""); !errors.Is(err, db.ErrReadTimeout) {
		t.Errorf("err %v, want db.ErrReadTimeout", err)
	}
}

// TestChannels lists the logged channels that hold messages by position (text, announcement,
// forum, media, voice and stage): threads, categories, log channels and ignored channels left out.
func TestChannels(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	category := snowflake.ID(1215000000000000080)
	for _, js := range []string{
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"general","position":3,"parent_id":"%d"}`, chanA, discord.ChannelTypeGuildText, guildID, category),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"ignored","position":0}`, ignoredCh, discord.ChannelTypeGuildText, guildID),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"mod-log","position":0}`, modLog, discord.ChannelTypeGuildText, guildID),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"news","position":1}`, 1215000000000000081, discord.ChannelTypeGuildNews, guildID),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"forum","position":1}`, 1215000000000000082, discord.ChannelTypeGuildForum, guildID),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"voice","position":0}`, 1215000000000000083, discord.ChannelTypeGuildVoice, guildID),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"cat","position":0}`, category, discord.ChannelTypeGuildCategory, guildID),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"stage","position":5}`, 1215000000000000084, discord.ChannelTypeGuildStageVoice, guildID),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"media","position":4}`, 1215000000000000085, discord.ChannelTypeGuildMedia, guildID),
		fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":"t"}`, threadA, discord.ChannelTypeGuildPublicThread, guildID, chanA),
	} {
		addChannel(t, c, js)
	}
	log := slog.New(slog.DiscardHandler)
	m := New(core.Fixed(Settings{IgnoredChannels: []snowflake.ID{ignoredCh}}), core.Fixed(core.Shared{Logs: baseConfig().Channels}),
		discardDB{}, logpost.New(r, clock, log), c.Caches, c, nativeCases(false), clock, Pages{GuildID: guildID}, log)
	w, err := serve(t, m, PathChannels, "")
	if err != nil {
		t.Fatal(err)
	}
	var got Channels
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := Channels{Channels: []Channel{
		{ID: 1215000000000000083, Name: "voice", Type: int(discord.ChannelTypeGuildVoice), Position: 0},
		{ID: 1215000000000000081, Name: "news", Type: int(discord.ChannelTypeGuildNews), Position: 1},
		{ID: 1215000000000000082, Name: "forum", Type: int(discord.ChannelTypeGuildForum), Position: 1},
		{ID: chanA, Name: "general", Type: int(discord.ChannelTypeGuildText), Position: 3, ParentID: &category},
		{ID: 1215000000000000085, Name: "media", Type: int(discord.ChannelTypeGuildMedia), Position: 4},
		{ID: 1215000000000000084, Name: "stage", Type: int(discord.ChannelTypeGuildStageVoice), Position: 5},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("channels %+v, want %+v", got, want)
	}
}

// settable is a settings source a test changes between requests.
type settable struct {
	mu sync.Mutex
	v  Settings
}

func (s *settable) Current() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.v
}

func (s *settable) ignore(ids ...snowflake.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.v.IgnoredChannels = ids
}

// TestMessagesHidden: rows of channels ignored or made log channels after they were recorded are
// left out of every list path (the newest, an author, a channel, one message), threads with their
// parent, and come back when the channel is un-ignored.
func TestMessagesHidden(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := clock()
	chanB := snowflake.ID(1215000000000000046)
	seedRows(t, pool, []logSeed{
		/* 1 */ {message: 1, channel: chanA, author: authorID, name: "One", content: "top", at: now.Add(-5 * time.Hour)},
		/* 2 */ {message: 2, channel: threadA, parent: chanA, author: authorID, name: "One", content: "thread", at: now.Add(-4 * time.Hour)},
		/* 3 */ {message: 3, channel: chanB, author: authorID, name: "One", content: "elsewhere", at: now.Add(-3 * time.Hour)},
		/* 4 */ {message: 1, channel: chanA, author: authorID, name: "One", kind: KindEdited, content: "top", after: "top2", at: now.Add(-2 * time.Hour)},
		/* 5 */ {message: 5, channel: modLog, author: author2ID, name: "Two", content: "now a log channel", at: now.Add(-time.Hour)},
	})
	set := &settable{v: DefaultSettings()}
	m := pagesModule(t, pool, DefaultSettings(), &fakeNamer{})
	m.settings = set
	author, msg := "author="+authorID.String(), "message="+messageID(1).String()
	steps := []struct {
		name    string
		ignored []snowflake.ID
		query   string
		want    []int64
	}{
		{"newest, nothing ignored: the log channel's row hidden", nil, "", []int64{4, 3, 2, 1}},
		{"author, nothing ignored", nil, author, []int64{4, 3, 2, 1}},
		{"newest, chanA ignored", []snowflake.ID{chanA}, "", []int64{3}},
		{"author, chanA ignored", []snowflake.ID{chanA}, author, []int64{3}},
		{"channel, chanA ignored", []snowflake.ID{chanA}, "channel=" + chanA.String(), []int64{}},
		{"channel, chanA ignored, with another", []snowflake.ID{chanA}, "channel=" + chanA.String() + "&channel=" + chanB.String(), []int64{3}},
		{"author and channel, chanA ignored", []snowflake.ID{chanA}, author + "&channel=" + chanA.String(), []int64{}},
		{"message, chanA ignored", []snowflake.ID{chanA}, msg, []int64{}},
		{"text, chanA ignored", []snowflake.ID{chanA}, "q=top", []int64{}},
		{"thread ignored by its own ID: newest", []snowflake.ID{threadA}, "", []int64{4, 3, 1}},
		{"thread ignored by its own ID: its channel", []snowflake.ID{threadA}, "channel=" + chanA.String(), []int64{4, 1}},
		{"thread ignored by its own ID: author", []snowflake.ID{threadA}, author, []int64{4, 3, 1}},
		{"un-ignored: newest", nil, "", []int64{4, 3, 2, 1}},
		{"un-ignored: channel", nil, "channel=" + chanA.String(), []int64{4, 2, 1}},
		{"un-ignored: message", nil, msg, []int64{4, 1}},
	}
	for _, st := range steps { // in order: each step sets the ignored channels
		set.ignore(st.ignored...)
		if got := itemIDs(listPage(t, m, st.query)); !reflect.DeepEqual(got, st.want) {
			t.Errorf("%s: ids %v, want %v", st.name, got, st.want)
		}
	}
}

// TestMessagesRetention: rows recorded before now minus message_log_ttl, not yet purged, are
// never listed, by one message's ID or an explicit range either.
func TestMessagesRetention(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := clock()
	seedRows(t, pool, []logSeed{
		{message: 1, channel: chanA, author: authorID, name: "One", content: "expired", at: now.Add(-25 * time.Hour)},
		{message: 1, channel: chanA, author: authorID, name: "One", kind: KindEdited, content: "kept", at: now.Add(-23 * time.Hour)},
	})
	set := DefaultSettings()
	set.LogTTL = 24 * time.Hour
	m := pagesModule(t, pool, set, &fakeNamer{})
	for _, q := range []string{
		"", "message=" + messageID(1).String(),
		"from=" + now.Add(-26*time.Hour).Format(time.RFC3339) + "&to=" + now.Add(-22*time.Hour).Format(time.RFC3339),
	} {
		if got := itemIDs(listPage(t, m, q)); !reflect.DeepEqual(got, []int64{2}) {
			t.Errorf("%q: ids %v, want [2]", q, got)
		}
	}
}

// TestMessagesFromAndThreads checks the page's range start (the default week, the retention when
// shorter, an explicit from) and the names of the threads on it the cache holds.
func TestMessagesFromAndThreads(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	now := clock()
	seedRows(t, pool, []logSeed{
		{message: 1, channel: threadA, parent: chanA, author: authorID, name: "One", content: "in a thread", at: now.Add(-time.Hour)},
		{message: 2, channel: uncachedCh, parent: chanA, author: authorID, name: "One", content: "archived thread", at: now.Add(-time.Hour)},
		{message: 3, channel: chanA, author: authorID, name: "One", content: "top level", at: now.Add(-time.Hour)},
	})
	m := pagesModule(t, pool, DefaultSettings(), &fakeNamer{})
	page := listPage(t, m, "")
	if want := now.Add(-DefaultRangeDays * 24 * time.Hour); !page.From.Equal(want) {
		t.Errorf("from %v, want %v", page.From, want)
	}
	if want := map[snowflake.ID]string{threadA: "t"}; !reflect.DeepEqual(page.Threads, want) {
		t.Errorf("threads %v, want %v", page.Threads, want)
	}
	from := now.Add(-48 * time.Hour)
	if got := listPage(t, m, "from="+from.Format(time.RFC3339)).From; !got.Equal(from) {
		t.Errorf("explicit from %v, want %v", got, from)
	}
	set := DefaultSettings()
	set.LogTTL = 24 * time.Hour
	short := pagesModule(t, pool, set, &fakeNamer{})
	if got, want := listPage(t, short, "").From, now.Add(-24*time.Hour); !got.Equal(want) {
		t.Errorf("short retention from %v, want %v", got, want)
	}
	if got, want := listPage(t, short, "message="+messageID(1).String()).From, now.Add(-24*time.Hour); !got.Equal(want) {
		t.Errorf("one message from %v, want %v", got, want)
	}
	if empty := listPage(t, m, "q=nothing"); empty.Threads == nil || len(empty.Threads) != 0 {
		t.Errorf("empty page threads %v, want {}", empty.Threads)
	}
}

// TestDeclarations pins the module's capability: grants are stored by ID.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	c := Capabilities()
	if len(c) != 1 || c[0].ID != "modlog.messages" || fmt.Sprint(c[0].Default) != "{[staff] [] false}" || !c[0].Sensitive ||
		c[0].Dangerous || c[0].Permission != 0 {
		t.Errorf("capabilities %+v", c)
	}
}
