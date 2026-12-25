package modlog

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The characterisation tests below pin what the module caches, which embeds it posts to
// which channel, and what it logs as an error, for every event it handles. They drive it the
// way the bot does, through a host's OnEvent (Inline, so each event runs to completion) with
// events built on discordtest.Client, then flush the log posts; only newHarness knows how the
// module is built.

const (
	guildID      = discordtest.GuildID
	otherGuildID = snowflake.ID(1215000000000000070)
	authorID     = snowflake.ID(1215000000000000020)
	author2ID    = snowflake.ID(1215000000000000021)
	moderatorID  = snowflake.ID(1215000000000000022)
	chanA        = snowflake.ID(1215000000000000041)
	ignoredCh    = snowflake.ID(1215000000000000049)
	messagesLog  = snowflake.ID(1215000000000000051)
	membersLog   = snowflake.ID(1215000000000000052)
	updatesLog   = snowflake.ID(1215000000000000053)
	modLog       = snowflake.ID(1215000000000000054)
	threadA      = snowflake.ID(1215000000000000042) // a thread under chanA
	threadIgn    = snowflake.ID(1215000000000000043) // a thread under ignoredCh
	threadLog    = snowflake.ID(1215000000000000044) // a thread under messagesLog
	uncachedCh   = snowflake.ID(1215000000000000045) // not in the channel cache
	roleA        = snowflake.ID(1215000000000000061)
	roleB        = snowflake.ID(1215000000000000062)
	roleC        = snowflake.ID(1215000000000000063)

	authorName    = "user_one"
	authorEscaped = `user\_one`
)

// sentAt is when test message n was sent: n seconds after a fixed time. Message IDs carry it.
func sentAt(n int) time.Time {
	return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second)
}

// messageID returns the ID of test message n.
func messageID(n int) snowflake.ID { return snowflake.New(sentAt(n)) }

// clock is the module's clock in tests: a fixed time after every test message, within the
// cache TTL of baseConfig.
func clock() time.Time { return time.Date(2026, 12, 1, 12, 30, 0, 0, time.UTC) }

// Config is the tests' view of what configures the module: newHarness splits it into the
// module's Settings, the shared log channels and the host's guild.
type Config struct {
	GuildID         snowflake.ID
	Channels        logChannels
	IgnoredChannels []snowflake.ID
	CacheTTL        time.Duration
	LogTTL          time.Duration
}

// logChannels are the channel of each log: the module's own three and shared's mod log.
type logChannels struct{ Messages, Members, MemberUpdates, Mod snowflake.ID }

// in is s with the module's own.
func (l logChannels) in(s Settings) Settings {
	s.LogMessages, s.LogMembers, s.LogMemberUpdates = l.Messages, l.Members, l.MemberUpdates
	return s
}

// shared is the shared group with the mod log.
func (l logChannels) shared() core.Source[core.Shared] {
	return core.Fixed(core.Shared{Logs: core.LogChannels{Mod: l.Mod}})
}

func baseConfig() Config {
	return Config{
		GuildID:         guildID,
		Channels:        logChannels{Messages: messagesLog, Members: membersLog, MemberUpdates: updatesLog, Mod: modLog},
		IgnoredChannels: []snowflake.ID{ignoredCh},
		CacheTTL:        time.Hour,
		LogTTL:          24 * time.Hour,
	}
}

// addChannels caches the test channels as GUILD_CREATE and THREAD_CREATE would: the text and
// log channels, and a thread under chanA, ignoredCh and messagesLog. uncachedCh is left out.
func addChannels(tb testing.TB, c *bot.Client) {
	tb.Helper()
	for _, id := range []snowflake.ID{chanA, ignoredCh, messagesLog, membersLog, updatesLog, modLog} {
		addChannel(tb, c, fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":"c"}`,
			id, discord.ChannelTypeGuildText, guildID))
	}
	for id, parent := range map[snowflake.ID]snowflake.ID{threadA: chanA, threadIgn: ignoredCh, threadLog: messagesLog} {
		addChannel(tb, c, fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":"t"}`,
			id, discord.ChannelTypeGuildPublicThread, guildID, parent))
	}
}

func addChannel(tb testing.TB, c *bot.Client, js string) {
	tb.Helper()
	var u discord.UnmarshalChannel
	if err := json.Unmarshal([]byte(js), &u); err != nil {
		tb.Fatal(err)
	}
	ch, ok := u.Channel.(discord.GuildChannel)
	if !ok {
		tb.Fatalf("%s: not a guild channel", js)
	}
	c.Caches.AddChannel(ch)
}

type harness struct {
	svc    *dispatcher
	rest   *discordtest.Rest
	client *bot.Client
	db     dbtx
	logs   *logRecorder
}

// dbtx is what the tests need from the database to inspect and break it.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// nativeCases says whether the mod module opens the cases for what is done outside the bot.
type nativeCases bool

func (n nativeCases) Active() bool { return bool(n) }

// newHarness builds the service on a fresh database. Rest failures are set on h.rest before
// sending.
func newHarness(tb testing.TB, cfg Config) *harness {
	tb.Helper()
	pool := testdb.Pool(tb)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	logs := &logRecorder{}
	log := slog.New(logs)
	posts := logpost.New(r, clock, log)
	addChannels(tb, c)
	m := New(core.Fixed(cfg.Channels.in(Settings{IgnoredChannels: cfg.IgnoredChannels, CacheTTL: cfg.CacheTTL, LogTTL: cfg.LogTTL})),
		cfg.Channels.shared(), pool, posts, c.Caches, c, nativeCases(false), clock, Pages{}, CopyConfig{DB: pool}, log)
	return &harness{
		svc:    newDispatcher(tb, cfg.GuildID, m, posts, log),
		rest:   r,
		client: c,
		db:     pool,
		logs:   logs,
	}
}

// dispatcher delivers events the way the bot does: a host running the module's subscriptions
// inline, then the log posts flushed. The purge job runs only when a test asks for it.
type dispatcher struct {
	tb    testing.TB
	m     *Module
	host  *host.Host
	posts *logpost.Poster
}

// listener registers the module's subscriptions without its job.
type listener struct{ m *Module }

func (l listener) Name() string                 { return l.m.Name() }
func (l listener) Listen(s *core.Subscriptions) { l.m.Listen(s) }

func newDispatcher(tb testing.TB, guildID snowflake.ID, m *Module, posts *logpost.Poster, log *slog.Logger) *dispatcher {
	tb.Helper()
	intents := gateway.IntentGuildMessages | gateway.IntentGuildMembers | gateway.IntentGuildModeration
	h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(tb).Printer()}, GuildID: guildID, Intents: intents, Inline: true}, log)
	if err := h.Register(listener{m: m}); err != nil {
		tb.Fatal(err)
	}
	if err := h.Start(tb.Context()); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := h.Shutdown(context.WithoutCancel(tb.Context())); err != nil {
			tb.Error(err)
		}
	})
	return &dispatcher{tb: tb, m: m, host: h, posts: posts}
}

// OnEvent runs ev through the host and sends what it posted.
func (d *dispatcher) OnEvent(ev bot.Event) {
	d.host.OnEvent(ev)
	d.posts.Flush(d.tb.Context())
}

// RunPurge runs the module's purge job (hourly) until ctx ends.
func (d *dispatcher) RunPurge(ctx context.Context, _ time.Duration) {
	jobs := d.m.Jobs()
	if len(jobs) != 4+copyWorkers || jobs[0].Name != "purge" || jobs[1].Name != "settle" {
		d.tb.Errorf("jobs = %+v, want purge, settle and the copies'", jobs)
		return
	}
	if err := jobs[0].Run(ctx); err != nil {
		d.tb.Errorf("purge job = %v", err)
	}
}

// breakCache makes every read and write of the message cache fail.
func (h *harness) breakCache(tb testing.TB) {
	tb.Helper()
	if _, err := h.db.Exec(tb.Context(), `ALTER TABLE message_cache RENAME TO message_cache_gone`); err != nil {
		tb.Fatalf("break message cache: %v", err)
	}
}

// message is test message n by the author in channelID.
func message(n int, channelID snowflake.ID, content string) discord.Message {
	return discord.Message{
		ID:        messageID(n),
		ChannelID: channelID,
		Content:   content,
		Author:    discord.User{ID: authorID, Username: authorName},
		CreatedAt: sentAt(n),
	}
}

// create delivers m as a MESSAGE_CREATE, which caches it.
func (h *harness) create(m discord.Message) { h.svc.OnEvent(discordtest.GuildMessage(h.client, m)) }

type cachedRow struct {
	MessageID    int64
	GuildID      int64
	ChannelID    int64
	ParentID     *int64
	AuthorID     int64
	AuthorTag    string
	AuthorName   string
	AuthorAvatar *string
	AuthorBot    bool
	Content      string
	Attachments  string
	CreatedAt    time.Time
	EditedAt     *time.Time
}

func (h *harness) cached(tb testing.TB) []cachedRow {
	tb.Helper()
	rows, err := h.db.Query(tb.Context(), `
		SELECT message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name, author_avatar,
		       author_bot, content, attachments::text, created_at, edited_at
		FROM message_cache ORDER BY message_id`)
	if err != nil {
		tb.Fatalf("read message cache: %v", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[cachedRow])
	if err != nil {
		tb.Fatalf("read message cache: %v", err)
	}
	for i := range out {
		out[i].CreatedAt = out[i].CreatedAt.UTC()
		if out[i].EditedAt != nil {
			u := out[i].EditedAt.UTC()
			out[i].EditedAt = &u
		}
	}
	return out
}

// logRow is a message_log row as the tests compare it: id, guild and the recording time left out.
type logRow struct {
	Kind             string
	MessageID        int64
	ChannelID        int64
	ParentID         *int64
	AuthorID         *int64
	AuthorName       string
	AuthorAvatar     *string
	Cached           bool
	Bulk             bool
	Content          string
	After            *string
	Attachments      string
	AfterAttachments *string
	SentAt           time.Time
}

// recorded returns message_log by message, each message's rows in insertion order, checking every
// row is the guild's.
func (h *harness) recorded(tb testing.TB) []logRow {
	tb.Helper()
	rows, err := h.db.Query(tb.Context(), `
		SELECT guild_id, kind, message_id, channel_id, parent_id, author_id, author_name, author_avatar, cached,
		       bulk, content, after, attachments::text, after_attachments::text, sent_at
		FROM message_log ORDER BY message_id, id`)
	if err != nil {
		tb.Fatalf("read message log: %v", err)
	}
	var out []logRow
	for rows.Next() {
		var g int64
		var r logRow
		if err := rows.Scan(&g, &r.Kind, &r.MessageID, &r.ChannelID, &r.ParentID, &r.AuthorID, &r.AuthorName,
			&r.AuthorAvatar, &r.Cached, &r.Bulk, &r.Content, &r.After, &r.Attachments, &r.AfterAttachments,
			&r.SentAt); err != nil {
			tb.Fatalf("read message log: %v", err)
		}
		if g != int64(guildID) {
			tb.Errorf("message log row for guild %d, want %d", g, guildID)
		}
		r.SentAt = r.SentAt.UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		tb.Fatalf("read message log: %v", err)
	}
	return out
}

// checkRecorded compares message_log with want, in recorded's order.
func checkRecorded(tb testing.TB, h *harness, want []logRow) {
	tb.Helper()
	got := h.recorded(tb)
	if len(got) != len(want) {
		tb.Fatalf("message log has %d rows, want %d:\n got %+v\nwant %+v", len(got), len(want), got, want)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			tb.Errorf("message log row %d:\n got %s\nwant %s", i, got[i], want[i])
		}
	}
}

func (r logRow) String() string {
	s := fmt.Sprintf("{%s message %d channel %d parent %s author %s name %q avatar %s cached %v bulk %v content %q "+
		"after %s attachments %s after_attachments %s sent %s}",
		r.Kind, r.MessageID, r.ChannelID, show(r.ParentID), show(r.AuthorID), r.AuthorName, show(r.AuthorAvatar),
		r.Cached, r.Bulk, r.Content, show(r.After), r.Attachments, show(r.AfterAttachments), r.SentAt)
	return s
}

func show[T any](p *T) string {
	if p == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%v", *p)
}

func int64Ptr(v snowflake.ID) *int64 {
	n := int64(v)
	return &n
}

// post is what one log message is expected to carry.
type post struct {
	channel snowflake.ID
	embeds  []discord.Embed
	file    *discordtest.File
}

// checkPosts compares the posted messages with want, in order. Timestamps must be the clock's;
// log posts never ping.
func checkPosts(tb testing.TB, h *harness, want []post) {
	tb.Helper()
	created := h.rest.Created()
	if len(created) != len(want) {
		tb.Fatalf("posted %d messages, want %d: %s", len(created), len(want), describe(created))
	}
	for i, c := range created {
		w := want[i]
		if c.ChannelID != w.channel {
			tb.Errorf("post %d in channel %d, want %d", i, c.ChannelID, w.channel)
		}
		if !c.HasDeadline {
			tb.Errorf("post %d without a deadline", i)
		}
		if c.Message.Content != "" || !reflect.DeepEqual(c.Message.AllowedMentions, &discord.AllowedMentions{}) {
			tb.Errorf("post %d: content %q, allowed mentions %+v; want none", i, c.Message.Content, c.Message.AllowedMentions)
		}
		if len(c.Message.Embeds) != len(w.embeds) {
			tb.Errorf("post %d has %d embeds, want %d", i, len(c.Message.Embeds), len(w.embeds))
			continue
		}
		for j := range w.embeds {
			checkEmbed(tb, c.Message.Embeds[j], w.embeds[j])
		}
		var wantFiles []discordtest.File
		if w.file != nil {
			wantFiles = []discordtest.File{*w.file}
		}
		if !slices.Equal(c.Files, wantFiles) {
			tb.Errorf("post %d files:\n got %+v\nwant %+v", i, c.Files, wantFiles)
		}
	}
	for _, c := range h.rest.Calls() {
		if c.Method != discordtest.MethodCreateMessage {
			tb.Errorf("unexpected %s call", c.Method)
		}
	}
}

func describe(calls []discordtest.Call) string {
	s := ""
	for _, c := range calls {
		s += fmt.Sprintf("[channel %d:", c.ChannelID)
		for i := range c.Message.Embeds {
			s += " " + c.Message.Embeds[i].Title
		}
		s += "] "
	}
	return s
}

// checkEmbed compares got with want; the timestamp must be the clock's.
func checkEmbed(tb testing.TB, got, want discord.Embed) {
	tb.Helper()
	if got.Timestamp == nil || !got.Timestamp.Equal(clock()) {
		tb.Errorf("embed timestamp = %v, want the clock's %v", got.Timestamp, clock())
	}
	got.Timestamp, want.Timestamp = nil, nil
	if !reflect.DeepEqual(got, want) {
		tb.Errorf("embed:\n got %+v\nwant %+v", fields(got), fields(want))
	}
}

func fields(e discord.Embed) map[string]any {
	m := map[string]any{"title": e.Title, "color": fmt.Sprintf("%#x", e.Color), "description": e.Description}
	if e.Footer != nil {
		m["footer"] = e.Footer.Text
	}
	if e.Thumbnail != nil {
		m["thumbnail"] = e.Thumbnail.URL
	}
	for _, f := range e.Fields {
		m["field "+f.Name] = fmt.Sprintf("%q inline=%v", f.Value, f.Inline != nil && *f.Inline)
	}
	return m
}

// logRecorder is a slog handler that keeps every record and, if set, sends each on notify.
type logRecorder struct {
	mu      sync.Mutex
	records []slog.Record
	notify  chan slog.Record
}

func (l *logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (l *logRecorder) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	l.records = append(l.records, r)
	notify := l.notify
	l.mu.Unlock()
	if notify != nil {
		notify <- r
	}
	return nil
}

func (l *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logRecorder) WithGroup(string) slog.Handler      { return l }

// errors counts the error-level records.
func (l *logRecorder) errors() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for i := range l.records {
		if l.records[i].Level >= slog.LevelError {
			n++
		}
	}
	return n
}

func strPtr(s string) *string { return &s }
