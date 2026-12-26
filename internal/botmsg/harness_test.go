package botmsg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/people/peopletest"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// IDs of the tests' server.
const (
	ownerID  = snowflake.ID(1215000000000000010)
	staffID  = snowflake.ID(1215000000000000020)
	otherID  = snowflake.ID(1215000000000000021)
	adminID  = snowflake.ID(1215000000000000022)
	botRole  = snowflake.ID(1215000000000000030) // the bot's: every permission it needs
	admins   = snowflake.ID(1215000000000000031)
	chanA    = snowflake.ID(1215000000000000050)
	chanB    = snowflake.ID(1215000000000000051) // an announcement channel, above chanA
	voice    = snowflake.ID(1215000000000000052)
	hidden   = snowflake.ID(1215000000000000053) // only the bot and Administrators see it
	readOnly = snowflake.ID(1215000000000000054) // staff see it but can't write there
	mute     = snowflake.ID(1215000000000000055) // the bot may not send there
	plain    = snowflake.ID(1215000000000000056) // the bot may not send embeds there
	thread   = snowflake.ID(1215000000000000057) // under chanA
	unknown  = snowflake.ID(1215000000000000059) // not in the cache
)

// errLost is a call whose answer never came.
var errLost = fmt.Errorf("connection reset: %w", context.DeadlineExceeded)

// lossyREST is Discord with calls whose answer can be lost, or that fail once. It knows which messages
// exist.
type lossyREST struct {
	*discordtest.Rest
	mu       sync.Mutex
	loseNext string           // the next call of the method is done and its answer lost
	fail     map[string]error // the next call of the method fails with it, once
	// held, when set, holds each post: it tells here that it waits, and goes on when told.
	held chan struct{}
}

func (l *lossyREST) take(method string) (lose bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	err = l.fail[method]
	delete(l.fail, method)
	if l.loseNext == method {
		lose, l.loseNext = true, ""
	}
	return lose, err
}

// failNext makes the next call of method fail with err, not done.
func (l *lossyREST) failNext(method string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail == nil {
		l.fail = map[string]error{}
	}
	l.fail[method] = err
}

// lose has the next call of method done and its answer lost.
func (l *lossyREST) lose(method string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.loseNext = method
}

func (l *lossyREST) CreateMessage(ch snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	lose, err := l.take(discordtest.MethodCreateMessage)
	if err != nil {
		return nil, err
	}
	if l.held != nil {
		l.held <- struct{}{}
		<-l.held
	}
	m, err := l.Rest.CreateMessage(ch, mc, opts...)
	if err == nil && lose {
		return nil, errLost
	}
	return m, err
}

func (l *lossyREST) UpdateMessage(ch, id snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error) {
	lose, err := l.take(discordtest.MethodUpdateMessage)
	if err != nil {
		return nil, err
	}
	if _, ok := l.Message(id); !ok {
		return nil, discordtest.ErrUnknownMessage
	}
	m, err := l.Rest.UpdateMessage(ch, id, mu, opts...)
	if err == nil && lose {
		return nil, errLost
	}
	return m, err
}

func (l *lossyREST) DeleteMessage(ch, id snowflake.ID, opts ...rest.RequestOpt) error {
	if _, err := l.take(discordtest.MethodDeleteMessage); err != nil {
		return err
	}
	if _, ok := l.Message(id); !ok {
		return discordtest.ErrUnknownMessage
	}
	return l.Rest.DeleteMessage(ch, id, opts...)
}

func (l *lossyREST) GetMessages(ch, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error) {
	if _, err := l.take(discordtest.MethodGetMessages); err != nil {
		return nil, err
	}
	return l.Rest.GetMessages(ch, around, before, after, limit, opts...)
}

// env is the module over a fresh database and faked Discord.
type env struct {
	t      *testing.T
	m      *Module
	pool   *pgxpool.Pool
	rest   *lossyREST
	client *bot.Client
	clk    *clocktest.Clock
	logs   *logtest.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		t: t, pool: testdb.Pool(t), rest: &lossyREST{Rest: &discordtest.Rest{}},
		clk: clocktest.New(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)), logs: &logtest.Buffer{},
	}
	e.client = discordtest.Client(e.rest.Rest)
	seedCaches(t, e.client)
	e.m = New(Deps{
		Pool: e.pool, GuildID: discordtest.GuildID, REST: e.rest, Caches: e.client.Caches, Self: e.client,
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, People: &peopletest.Names{}, Now: e.clk.Now,
		Log: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	e.advance(0)
	return e
}

func seedCaches(tb testing.TB, c *bot.Client) {
	tb.Helper()
	g := discordtest.GuildID
	everyone := discord.PermissionViewChannel | discord.PermissionSendMessages
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: ownerID, Name: "server"}})
	c.Caches.AddRole(discord.Role{ID: g, GuildID: g, Permissions: everyone})
	c.Caches.AddRole(discord.Role{ID: botRole, GuildID: g, Position: 5, Permissions: Permissions})
	c.Caches.AddRole(discord.Role{ID: admins, GuildID: g, Position: 4, Permissions: discord.PermissionAdministrator})
	for id, roles := range map[snowflake.ID][]snowflake.ID{
		ownerID: nil, staffID: nil, otherID: nil, adminID: {admins}, discordtest.SelfID: {botRole},
	} {
		c.Caches.AddMember(discord.Member{User: discord.User{ID: id, Username: "u"}, GuildID: g, RoleIDs: roles})
	}
	addChannel[discord.GuildTextChannel](tb, c, chanA, discord.ChannelTypeGuildText, `"position":2`)
	addChannel[discord.GuildNewsChannel](tb, c, chanB, discord.ChannelTypeGuildNews, `"position":1`)
	addChannel[discord.GuildVoiceChannel](tb, c, voice, discord.ChannelTypeGuildVoice, `"position":3`)
	addChannel[discord.GuildThread](tb, c, thread, discord.ChannelTypeGuildPublicThread, fmt.Sprintf(`"parent_id":"%d"`, chanA))
	for i, ch := range []struct {
		id                        snowflake.ID
		everyone, allowed, denied discord.Permissions // denied to @everyone, allowed and denied to the bot
	}{
		{hidden, discord.PermissionViewChannel, discord.PermissionViewChannel, 0},
		{readOnly, discord.PermissionSendMessages, discord.PermissionSendMessages, 0},
		{mute, 0, 0, discord.PermissionSendMessages},
		{plain, 0, 0, discord.PermissionEmbedLinks},
	} {
		addChannel[discord.GuildTextChannel](tb, c, ch.id, discord.ChannelTypeGuildText, fmt.Sprintf(
			`"position":%d,"permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"%d"},{"id":"%d","type":0,"allow":"%d","deny":"%d"}]`,
			4+i, g, ch.everyone, botRole, ch.allowed, ch.denied))
	}
}

// addChannel caches a channel named "c<last digits of id>" with the further JSON members extra.
func addChannel[C discord.GuildChannel](tb testing.TB, c *bot.Client, id snowflake.ID, typ discord.ChannelType, extra string) {
	tb.Helper()
	var ch C
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","name":"c%s",%s}`,
		id, typ, discordtest.GuildID, id.String()[17:], extra), &ch); err != nil {
		tb.Fatal(err)
	}
	c.Caches.AddChannel(ch)
}

// advance moves the clock by d; the messages from then on get IDs of that time.
func (e *env) advance(d time.Duration) {
	e.clk.Advance(d)
	e.rest.SetNextMessageID(snowflake.New(e.clk.Now()) + 1000)
}

type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

// request is one request of the section: id in the path, body as JSON, by staffID unless it says
// otherwise.
type request struct {
	method, pattern string
	id              string
	query           string
	body            any
	viewer          snowflake.ID
	// session is the viewer as their session has them; nil takes them from the caches.
	session *core.Member
}

// member is id as the caches have them.
func (e *env) member(id snowflake.ID) core.Member {
	e.t.Helper()
	cached, _ := e.client.Caches.Member(discordtest.GuildID, id)
	mem, err := core.MemberFromCache(e.client.Caches, discordtest.GuildID, id, &cached)
	if err != nil {
		e.t.Fatal(err)
	}
	return mem
}

// serve answers q as the dashboard does past its gate, and returns the answer and the audit summary.
func (e *env) serve(q request) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	return e.serveCtx(e.t.Context(), q)
}

func (e *env) serveCtx(ctx context.Context, q request) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	s, err := webapi.Collect(e.m)
	if err != nil {
		e.t.Error(err)
		return nil, ""
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == q.pattern && ep.Method == q.method })
	if i < 0 {
		e.t.Errorf("no endpoint %s %s", q.method, q.pattern)
		return nil, ""
	}
	var body []byte
	if q.body != nil {
		if body, err = json.Marshal(q.body); err != nil {
			e.t.Error(err)
		}
	}
	if q.viewer == 0 {
		q.viewer = staffID
	}
	if q.session == nil {
		mem := e.member(q.viewer)
		q.session = &mem
	}
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(ctx, webapi.Viewer{
		UserID: q.viewer, Member: *q.session, Caps: []core.CapID{CapSend},
	}))
	r := httptest.NewRequestWithContext(ctx, q.method, "/x?"+q.query, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.SetPathValue("id", q.id)
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			e.t.Errorf("%s %s: %v", q.method, q.pattern, err)
			return rec, ""
		}
		webapi.WriteError(rec, englishText{}, ae, "")
	}
	return rec, summary()
}

// ask is q's answer read into a T, failing unless it is 200, and its audit summary.
func ask[T any](e *env, q request) (T, string) {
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

// wantError fails the test unless q is refused with status and texts ("field: message", or the error's
// own message without fields), without an audit summary.
func (e *env) wantError(what string, q request, status int, texts ...string) {
	e.t.Helper()
	rec, summary := e.serve(q)
	refused := decode[webapi.Envelope](e.t, rec, status).Error
	got := make([]string, 0, len(refused.Fields)+1)
	for _, f := range refused.Fields {
		got = append(got, f.Field+": "+f.Message)
	}
	if len(got) == 0 && len(texts) > 0 {
		got = append(got, refused.Message)
	}
	if !slices.Equal(got, texts) || summary != "" {
		e.t.Errorf("%s: %q, want %q; summary %q", what, got, texts, summary)
	}
}

func textInput(s string) Input { return Input{Content: s} }

func bothInput(text, title string) Input {
	return Input{Content: text, Embed: &reply.Embed{Title: title, Description: "Be kind"}}
}

// sendReq is the request that sends in to ch as id.
func sendReq(id string, ch snowflake.ID, in Input) request {
	return request{method: http.MethodPost, pattern: PathMessages, body: SendMessage{ID: id, ChannelID: ch, Message: in}}
}

func getReq(id string) request {
	return request{method: http.MethodGet, pattern: PathMessage, id: id}
}

func editReq(msg *Message, in Input) request {
	return request{method: http.MethodPatch, pattern: PathMessage, id: msg.ID, body: EditMessage{Message: in, BaseUpdatedAt: msg.UpdatedAt}}
}

func deleteReq(id string) request {
	return request{method: http.MethodDelete, pattern: PathMessage, id: id}
}

func againReq(id string) request {
	return request{method: http.MethodPost, pattern: PathSend, id: id, body: SendIfMissing{}}
}

func listReq() request { return request{method: http.MethodGet, pattern: PathMessages} }

func newID() string { return uuid.New().String() }

// send sends in to ch and returns the message, confirmed.
func (e *env) send(ch snowflake.ID, in Input) Message {
	e.t.Helper()
	msg, _ := ask[Message](e, sendReq(newID(), ch, in))
	if !msg.Confirmed {
		e.t.Fatalf("not confirmed: %+v", msg)
	}
	return msg
}

// lost sends in to ch, whose answer never comes; landed: it was posted.
func (e *env) lost(ch snowflake.ID, in Input, landed bool) Message {
	e.t.Helper()
	if landed {
		e.rest.lose(discordtest.MethodCreateMessage)
	} else {
		e.rest.failNext(discordtest.MethodCreateMessage, errLost)
	}
	msg, _ := ask[Message](e, sendReq(newID(), ch, in))
	if msg.Confirmed || msg.URL != "" {
		e.t.Fatalf("confirmed without an answer: %+v", msg)
	}
	return msg
}

// posted are the bot's messages in ch, newest first.
func (e *env) posted(ch snowflake.ID) []discord.Message {
	e.t.Helper()
	msgs, err := e.rest.Rest.GetMessages(ch, 0, 0, 0, 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	return slices.DeleteFunc(msgs, func(m discord.Message) bool { return m.Author.ID != discordtest.SelfID })
}

// listed are the IDs of the messages the list shows viewer.
func (e *env) listed(viewer snowflake.ID) []string {
	e.t.Helper()
	q := listReq()
	q.viewer = viewer
	page, _ := ask[Messages](e, q)
	out := make([]string, 0, len(page.Items))
	for i := range page.Items {
		out = append(out, page.Items[i].ID)
	}
	return out
}

func (e *env) wantListed(what string, viewer snowflake.ID, want ...string) {
	e.t.Helper()
	if got := e.listed(viewer); !slices.Equal(got, append([]string{}, want...)) {
		e.t.Errorf("%s: %d sees %q, want %q", what, viewer, got, want)
	}
}

// calls runs fn and returns the Discord calls it made.
func (e *env) calls(fn func()) []string {
	from := len(e.rest.Methods())
	fn()
	return e.rest.Methods()[from:]
}
