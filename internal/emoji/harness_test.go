package emoji

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
)

// IDs of the tests.
const (
	modLog   = snowflake.ID(1215000000000000060)
	actorID  = snowflake.ID(1215000000000000020)
	otherBot = snowflake.ID(1215000000000000099)
	emojiA   = snowflake.ID(1215000000000000101)
	emojiB   = snowflake.ID(1215000000000000102)
)

// Image fixtures: the magic bytes and enough structure for Sniff, padded to n bytes.

func pad(b []byte, n int) []byte {
	if len(b) < n {
		b = append(b, make([]byte, n-len(b))...)
	}
	return b
}

func pngImage(n int) []byte  { return pngSized(128, 96, n) }
func jpegImage(n int) []byte { return pad([]byte{0xFF, 0xD8, 0xFF, 0xE0}, n) }
func gifImage(n int) []byte  { return pad([]byte("GIF89a\x70\x00\x60\x00\x00\x00\x00;"), n) }

// pngSized is a PNG of w by h pixels.
func pngSized(w, h uint32, n int) []byte {
	b := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	return pad(binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(b, w), h), n)
}

// webpImage is a WebP whose chunks are VP8X, ANIM when animated, and one VP8 chunk filling it
// to n bytes.
func webpImage(animated bool, n int) []byte {
	chunk := func(fourcc string, size int) []byte {
		b := append([]byte(fourcc), 0, 0, 0, 0)
		binary.LittleEndian.PutUint32(b[4:], uint32(size))
		return append(b, make([]byte, size+size&1)...)
	}
	body := []byte("WEBP")
	body = append(body, chunk("VP8X", 10)...)
	if animated {
		body = append(body, chunk("ANIM", 6)...)
	}
	fill := max(n-8-len(body)-8, 0)
	body = append(body, chunk("VP8 ", fill)...)
	out := append([]byte("RIFF"), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(body)))
	return append(out, body...)
}

// avifImage is an ISO BMFF file whose ftyp box has the major brand and the compatible brands.
func avifImage(major string, compatible ...string) []byte {
	box := []byte{0, 0, 0, 0}
	box = append(box, "ftyp"+major...)
	box = append(box, 0, 0, 0, 0)
	for _, c := range compatible {
		box = append(box, c...)
	}
	binary.BigEndian.PutUint32(box, uint32(len(box)))
	return append(box, "\x00\x00\x00\x08mdat"...)
}

// served is one URL's answer on fakeHTTP.
type served struct {
	status int
	body   []byte
	ctype  string
	// delay holds the answer that long, or until the request's context ends.
	delay time.Duration
	// hold holds the answer until it is closed or the request's context ends.
	hold chan struct{}
	// header are the answer's headers besides Content-Type.
	header http.Header
	// err fails the request instead of answering (a connection failure).
	err error
}

// fakeHTTP is the fetcher's client: the answers by URL, 404 for any other, and the URLs asked.
type fakeHTTP struct {
	mu      sync.Mutex
	answers map[string]served
	gets    []string
	started chan string
	// gql answers POSTs to the 7TV API by their GraphQL body; nil: 404.
	gql func(body []byte) served
	// posts counts the API's POSTs.
	posts int
}

func newFakeHTTP() *fakeHTTP {
	return &fakeHTTP{answers: map[string]served{}, started: make(chan string, 64)}
}

func (f *fakeHTTP) serve(url string, s served) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.status == 0 {
		s.status = http.StatusOK
	}
	f.answers[url] = s
}

func (f *fakeHTTP) urls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.gets...)
}

func (f *fakeHTTP) Do(req *http.Request) (*http.Response, error) {
	u := req.URL.String()
	if req.Method == http.MethodPost {
		return f.post(req)
	}
	f.mu.Lock()
	f.gets = append(f.gets, u)
	s, ok := f.answers[u]
	f.mu.Unlock()
	f.started <- u
	if !ok {
		s = served{status: http.StatusNotFound}
	}
	return answerWith(req, s)
}

// post answers a POST to the 7TV API through gql.
func (f *fakeHTTP) post(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.posts++
	gql := f.gql
	f.mu.Unlock()
	select {
	case f.started <- req.URL.String():
	default: // a test that doesn't wait on starts
	}
	s := served{status: http.StatusNotFound}
	if gql != nil && req.URL.String() == sevenTVAPI {
		s = gql(body)
	}
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return answerWith(req, s)
}

// apiPosts is how many POSTs the 7TV API got.
func (f *fakeHTTP) apiPosts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.posts
}

// answerWith answers req with s, after its delay or hold.
func answerWith(req *http.Request, s served) (*http.Response, error) {
	ctx := req.Context()
	if s.delay > 0 {
		t := time.NewTimer(s.delay)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s.err != nil {
		return nil, s.err
	}
	h := http.Header{}
	for k, v := range s.header {
		h[k] = v
	}
	if s.ctype != "" {
		h.Set("Content-Type", s.ctype)
	}
	return &http.Response{
		StatusCode: s.status, Header: h, Body: io.NopCloser(bytes.NewReader(s.body)),
		ContentLength: int64(len(s.body)), Request: req,
	}, nil
}

// fakePoster records the mod-log posts. Like logpost's queue it drops a post whose ctx is
// cancelled.
type fakePoster struct {
	mu    sync.Mutex
	posts []post
}

type post struct {
	channel snowflake.ID
	post    logpost.Post
}

func (p *fakePoster) Enqueue(ctx context.Context, ch snowflake.ID, lp logpost.Post) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts = append(p.posts, post{ch, lp})
}

func (p *fakePoster) all() []post {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]post(nil), p.posts...)
}

// testLocales is i18ntest.Fixed with no command localizations.
type testLocales struct{ i18ntest.Fixed }

func (testLocales) Descriptions(core.Msg) map[discord.Locale]string { return nil }

// self is the bot's identity.
type self struct{}

func (self) ID() snowflake.ID { return discordtest.SelfID }

// env is the module over fakes: Discord (REST and caches), the image hosts, the mod log.
type env struct {
	t      *testing.T
	rest   *discordtest.Rest
	caches cache.Caches
	http   *fakeHTTP
	posts  *fakePoster
	set    *liveSettings
	m      *Module
}

// envOpts change newEnv's module.
type envOpts struct {
	// rest replaces the REST client the module calls (a wrapper of env.rest).
	rest func(*discordtest.Rest) emojiREST
	// printer renders the module's text; English by default.
	printer *i18n.Printer
	// now is the module's clock; time.Now by default.
	now func() time.Time
	// pool is the database, for the tests of the suggestions.
	pool *pgxpool.Pool
	// self is the bot's identity; self{} by default.
	self identity
}

// fakePeople names every ID "user <id>", gone members too.
type fakePeople struct{}

func (fakePeople) Resolve(_ context.Context, ids []snowflake.ID, _ map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	out := map[snowflake.ID]people.Person{}
	for _, id := range ids {
		out[id] = people.Person{ID: id, Name: "user " + id.String()}
	}
	return out
}

// liveSettings is a settings source the test changes.
type liveSettings struct {
	mu sync.Mutex
	s  Settings
}

func (l *liveSettings) Current() Settings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s
}

func (l *liveSettings) set(f func(*Settings)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f(&l.s)
}

// clock is a test clock: it moves only when told.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// newEnv is the module with no emoji on the server, the bot the creator of what it creates and
// no guild in the cache (slots: 50 of each; the bot's permissions unknown, so they pass).
func newEnv(t *testing.T, opts ...envOpts) *env {
	t.Helper()
	var o envOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	r := &discordtest.Rest{}
	r.SetEmojiCreator(discordtest.SelfID)
	var api emojiREST = r
	if o.rest != nil {
		api = o.rest(r)
	}
	p := o.printer
	if p == nil {
		p = i18ntest.Catalog(t).Printer()
	}
	now := o.now
	if now == nil {
		now = time.Now
	}
	who := o.self
	if who == nil {
		who = self{}
	}
	e := &env{
		t: t, rest: r, caches: discordtest.Caches(), http: newFakeHTTP(), posts: &fakePoster{},
		set: &liveSettings{s: DefaultSettings()},
	}
	e.m = New(Deps{
		GuildID: discordtest.GuildID, REST: api, Caches: e.caches, Self: who, AppID: discordtest.SelfID, Posts: e.posts,
		Shared:   core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}}),
		Settings: e.set,
		Locales:  testLocales{i18ntest.Fixed{Printer: p}}, HTTP: e.http, Version: "test", Now: now, Pool: o.pool, People: fakePeople{},
		Log: slog.New(slog.DiscardHandler),
	})
	return e
}

// rendition is a Discord emoji's CDN URL at size px.
func rendition(id snowflake.ID, animated bool, size int) string {
	u := "https://cdn.discordapp.com/emojis/" + id.String() + ".webp?size=" + strconv.Itoa(size)
	if animated {
		u += "&animated=true"
	}
	return u
}

// emojis are n server emoji named prefix0.., animated or not, created by otherBot.
func emojis(prefix string, n int, animated bool, first snowflake.ID) []discord.Emoji {
	out := make([]discord.Emoji, n)
	for i := range out {
		out[i] = discord.Emoji{
			ID: first + snowflake.ID(i), Name: prefix + strconv.Itoa(i), Animated: animated, Available: true,
			Creator: &discord.User{ID: otherBot},
		}
	}
	return out
}

// actor is the tests' member, through a command.
func actor() Actor { return Actor{ID: actorID, Name: "someone", Via: ViaCommand} }

// discordInput is a custom emoji's input.
func discordInput(id snowflake.ID, animated bool, name string) Input {
	return Input{Candidate: Candidate{Kind: KindDiscord, ID: id, Animated: animated, Name: name}}
}

// add runs Prepare and Run for in, failing the test on an error.
func (e *env) add(ctx context.Context, in Input, name string) (Result, Refusal) {
	e.t.Helper()
	p, refusal, err := e.m.Prepare(ctx, actor(), in, name)
	if err != nil {
		e.t.Fatal(err)
	}
	if refusal.Kind != 0 {
		return Result{}, refusal
	}
	res, refusal, err := p.Run(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return res, refusal
}

// methods are the REST calls the module made.
func (e *env) methods() []string { return e.rest.Methods() }

// tooMany is a 429 as the no-retry client returns it: Retry-After in the header or the body.
func tooMany(header, body string) error {
	h := http.Header{}
	if header != "" {
		h.Set("Retry-After", header)
	}
	return &rest.Error{
		Response: &http.Response{StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests", Header: h},
		RsBody:   []byte(body),
	}
}

// discordError is a Discord JSON error with code.
func discordError(status int, code rest.JSONErrorCode) error {
	return &rest.Error{
		Response: &http.Response{StatusCode: status, Status: strconv.Itoa(status), Header: http.Header{}},
		Code:     code, Message: "refused",
	}
}
