package modlog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

// The tests below pin the recording rule of ADR 0013 §6: which message_log rows each message
// event leaves, beside the posts the characterisation tests pin.

// editRow is the row of a cached edit of test message n by the author.
func editRow(n int, channel snowflake.ID, before, after string) logRow {
	return logRow{
		Kind: "edited", MessageID: int64(messageID(n)), ChannelID: int64(channel), AuthorID: int64Ptr(authorID),
		AuthorName: authorName, Cached: true, Content: before, After: strPtr(after), Attachments: "[]",
		AfterAttachments: strPtr("[]"), SentAt: sentAt(n),
	}
}

// TestRecordFileTakenOff: an edit that takes a file off is recorded and posted with the text as it
// was; the same files with new signed URLs, and a forwarded message's files going, are not.
func TestRecordFileTakenOff(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	file := func(id snowflake.ID, sig string) discord.Attachment {
		return discord.Attachment{ID: id, Filename: "f.png", URL: "https://cdn.example/f.png?hm=" + sig, Size: 1}
	}
	stored := func(id snowflake.ID, sig string) string {
		return fmt.Sprintf(`{"id": "%d", "url": "https://cdn.example/f.png?hm=%s", "size": 1, "filename": "f.png"}`, id, sig)
	}
	update := func(n int, atts ...discord.Attachment) {
		m := message(n, chanA, "same")
		m.Attachments = atts
		h.svc.OnEvent(discordtest.GuildMessageUpdate(h.client, m, discord.Message{}))
	}
	m := message(1, chanA, "same")
	m.Attachments = []discord.Attachment{file(1, "a"), file(2, "a")}
	h.create(m)
	update(1, file(2, "b"), file(1, "b"))
	checkRecorded(t, h, nil)
	fwd := message(2, chanA, "")
	fwd.MessageSnapshots = []discord.MessageSnapshot{{Message: discord.PartialMessage{
		Content: "same", Attachments: []discord.Attachment{file(3, "a")},
	}}}
	h.create(fwd)
	update(2)
	checkRecorded(t, h, nil)

	update(1, file(2, "c"))
	row := editRow(1, chanA, "same", "same")
	row.Attachments = "[" + stored(2, "b") + ", " + stored(1, "b") + "]"
	row.AfterAttachments = strPtr("[" + stored(2, "c") + "]")
	checkRecorded(t, h, []logRow{row})
	posts := h.rest.Created()
	if len(posts) != 1 {
		t.Fatalf("%d posts, want 1", len(posts))
	}
	if f, ok := field(posts[0].Message.Embeds[0], "Files removed"); !ok || !strings.Contains(f.Value, "f.png?hm=b") {
		t.Errorf("files removed %+v", f)
	}
}

// uncachedEditRow is the row of an edit of test message n that wasn't cached.
func uncachedEditRow(n int, channel snowflake.ID, after string) logRow {
	r := editRow(n, channel, "", after)
	r.Cached = false
	return r
}

// deleteRow is the row of a delete of cached test message n by the author.
func deleteRow(n int, channel snowflake.ID, content string) logRow {
	return logRow{
		Kind: "deleted", MessageID: int64(messageID(n)), ChannelID: int64(channel), AuthorID: int64Ptr(authorID),
		AuthorName: authorName, Cached: true, Content: content, Attachments: "[]", SentAt: sentAt(n),
	}
}

// uncachedDeleteRow is the row of a delete of test message n that wasn't cached.
func uncachedDeleteRow(n int, channel snowflake.ID, bulk bool) logRow {
	return logRow{
		Kind: "deleted", MessageID: int64(messageID(n)), ChannelID: int64(channel), Bulk: bulk,
		Attachments: "[]", SentAt: sentAt(n),
	}
}

// edit delivers test message n's update to text, edited at the clock.
func (h *harness) edit(n int, channel snowflake.ID, text string) {
	m := message(n, channel, text)
	edited := clock()
	m.EditedTimestamp = &edited
	h.svc.OnEvent(discordtest.GuildMessageUpdate(h.client, m, discord.Message{}))
}

// TestRecordEditChain: every logged edit is a row, so the first row holds the original text and
// the rows together the whole history, though the cache keeps only the last version.
func TestRecordEditChain(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.create(message(1, chanA, "one"))
	h.edit(1, chanA, "two")
	h.edit(1, chanA, "two") // an unfurl: no text change, no row
	h.edit(1, chanA, "three")
	h.edit(1, chanA, "four")
	h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, chanA, messageID(1)))
	checkRecorded(t, h, []logRow{
		editRow(1, chanA, "one", "two"),
		editRow(1, chanA, "two", "three"),
		editRow(1, chanA, "three", "four"),
		deleteRow(1, chanA, "four"),
	})
}

// TestRecordThreads: a thread or forum post is judged by its parent channel, for the post and
// the row alike; a channel missing from the channel cache is posted by its own ID, as before,
// but never recorded.
func TestRecordThreads(t *testing.T) {
	t.Parallel()
	inThread := func(r logRow) logRow { r.ChannelID, r.ParentID = int64(threadA), int64Ptr(chanA); return r }
	tests := []struct {
		name      string
		channel   snowflake.ID
		cfg       func(c *Config)
		wantPosts int // edit, delete, bulk delete
		wantRows  []logRow
	}{
		{
			name: "thread of a logged channel", channel: threadA, wantPosts: 3,
			wantRows: []logRow{
				inThread(editRow(1, threadA, "old", "new")), inThread(deleteRow(1, threadA, "new")),
				inThread(uncachedDeleteRow(2, threadA, true)),
			},
		},
		{name: "thread of an ignored channel", channel: threadIgn},
		{name: "thread of a log channel", channel: threadLog},
		{
			name: "thread ignored itself", channel: threadA,
			cfg: func(c *Config) { c.IgnoredChannels = append(c.IgnoredChannels, threadA) },
		},
		{name: "channel not cached", channel: uncachedCh, wantPosts: 3},
		{
			name: "channel not cached, ignored", channel: uncachedCh,
			cfg: func(c *Config) { c.IgnoredChannels = append(c.IgnoredChannels, uncachedCh) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			if tt.cfg != nil {
				tt.cfg(&cfg)
			}
			h := newHarness(t, cfg)
			h.create(message(1, tt.channel, "old"))
			h.edit(1, tt.channel, "new")
			h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, tt.channel, messageID(1)))
			h.svc.OnEvent(discordtest.BulkDelete(h.client, guildID, tt.channel, messageID(2)))
			if got := len(h.rest.Created()); got != tt.wantPosts {
				t.Errorf("posted %d messages, want %d: %s", got, tt.wantPosts, describe(h.rest.Created()))
			}
			checkRecorded(t, h, tt.wantRows)
		})
	}
}

// TestRecordBulkAuthorRule: a bulk delete records the cached messages of people and every
// uncached ID, not the cached messages of bots, webhooks or this bot, whose lines the transcript
// keeps.
func TestRecordBulkAuthorRule(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	webhook := snowflake.ID(1215000000000000099)
	person := message(1, chanA, "person")
	b := message(2, chanA, "bot")
	b.Author = discord.User{ID: author2ID, Username: "abot", Bot: true}
	w := message(3, chanA, "webhook")
	w.WebhookID = &webhook
	own := message(4, chanA, "own")
	own.Author = discord.User{ID: discordtest.SelfID, Username: "kei-kun", Bot: true}
	for _, m := range []discord.Message{person, b, w, own} {
		h.create(m)
	}
	h.svc.OnEvent(discordtest.BulkDelete(h.client, guildID, chanA, messageID(1), messageID(2), messageID(3), messageID(4), messageID(5)))

	r := deleteRow(1, chanA, "person")
	r.Bulk = true
	checkRecorded(t, h, []logRow{r, uncachedDeleteRow(5, chanA, true)})
	created := h.rest.Created()
	if len(created) != 1 || len(created[0].Files) != 1 {
		t.Fatalf("posts = %s, want one with the transcript", describe(created))
	}
	want := fmt.Sprintf("[2026-12-01 12:00:01] user_one (%d): person\n[2026-12-01 12:00:02] abot (%d): bot\n"+
		"[2026-12-01 12:00:03] user_one (%d): webhook\n[2026-12-01 12:00:04] kei-kun (%d): own\n",
		authorID, author2ID, authorID, discordtest.SelfID)
	if got := created[0].Files[0].Content; got != want {
		t.Errorf("transcript:\n got %q\nwant %q", got, want)
	}
}

// TestRecordAuthorNames: rows name the author as the server showed them: a delete with what
// the create cached, an edit with the event's member.
func TestRecordAuthorNames(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	m := message(1, chanA, "hi")
	m.Author.GlobalName, m.Author.Avatar = strPtr("User One"), strPtr("abc")
	m.Member = &discord.Member{Nick: strPtr("Nick"), Avatar: strPtr("def")}
	h.create(m)
	edited := clock()
	cur := m
	cur.Content, cur.EditedTimestamp = "hello", &edited
	cur.Member = &discord.Member{Nick: strPtr("Renamed")}
	h.svc.OnEvent(discordtest.GuildMessageUpdate(h.client, cur, discord.Message{}))
	h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, chanA, messageID(1)))

	e := editRow(1, chanA, "hi", "hello")
	e.AuthorName, e.AuthorAvatar = "Renamed", strPtr(fmt.Sprintf("avatars/%d/abc", authorID))
	d := deleteRow(1, chanA, "hello")
	d.AuthorName, d.AuthorAvatar = "Renamed", e.AuthorAvatar
	checkRecorded(t, h, []logRow{e, d})
}

// runPurgeOnce runs one pass of the purge job (the job itself repeats hourly until ctx ends).
func runPurgeOnce(ctx context.Context, tb testing.TB, h *harness) {
	tb.Helper()
	if err := h.svc.m.purge(ctx); err != nil {
		tb.Errorf("purge = %v", err)
	}
}

// seedLog inserts n message_log rows recorded at at.
func seedLog(tb testing.TB, h *harness, n int, at time.Time) {
	tb.Helper()
	if _, err := h.db.Exec(tb.Context(), `
		INSERT INTO message_log (guild_id, kind, message_id, channel_id, cached, sent_at, at)
		SELECT $1, 'deleted', g, $2, false, $3, $3 FROM generate_series(1, $4) AS g`,
		int64(guildID), int64(chanA), at, n); err != nil {
		tb.Fatalf("seed message log: %v", err)
	}
}

// seedCache inserts n cached messages sent at at.
func seedCache(tb testing.TB, h *harness, n int, at time.Time) {
	tb.Helper()
	if _, err := h.db.Exec(tb.Context(), `
		INSERT INTO message_cache (message_id, guild_id, channel_id, author_id, created_at)
		SELECT $1::bigint + g, $2, $3, $4, $5 FROM generate_series(1, $6) AS g`,
		int64(snowflake.New(at)), int64(guildID), int64(chanA), int64(authorID), at, n); err != nil {
		tb.Fatalf("seed message cache: %v", err)
	}
}

func (h *harness) count(tb testing.TB, table string) int {
	tb.Helper()
	var n int
	if err := h.db.QueryRow(tb.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		tb.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestPurgeBatches: a backlog goes in batches (a small size injected), a pause between two, for the
// message cache and the message log, each against its own TTL; what is newer stays.
func TestPurgeBatches(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig()) // cache TTL an hour, log TTL a day
	const batch = 3
	h.svc.m.batch = batch
	seedCache(t, h, 2*batch+1, clock().Add(-2*time.Hour))
	seedCache(t, h, 4, clock().Add(-30*time.Minute))
	seedLog(t, h, 2*batch, clock().Add(-48*time.Hour))
	seedLog(t, h, 1, clock().Add(-24*time.Hour)) // exactly at the cutoff: kept
	seedLog(t, h, 4, clock().Add(-time.Hour))
	pauses := 0
	h.svc.m.pause = func(context.Context) error { pauses++; return nil }

	runPurgeOnce(t.Context(), t, h)

	if got := h.count(t, "message_cache"); got != 4 {
		t.Errorf("cached messages left = %d, want the 4 newer", got)
	}
	if got := h.count(t, "message_log"); got != 5 {
		t.Errorf("message log rows left = %d, want the 5 from the cutoff on", got)
	}
	// The cache: two full batches and a short one. The log: two full batches and an empty one.
	if pauses != 4 {
		t.Errorf("paused %d times, want 4 (after each full batch)", pauses)
	}
	h.logs.mu.Lock()
	defer h.logs.mu.Unlock()
	got := map[string]int64{}
	for i := range h.logs.records {
		r := h.logs.records[i]
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "rows" {
				got[r.Message] = a.Value.Int64()
			}
			return true
		})
	}
	if got["purged message cache"] != 2*batch+1 || got["purged message log"] != 2*batch || len(got) != 2 {
		t.Errorf("logged = %v, want both totals", got)
	}
}

// TestPurgeStopsWithContext: the job context ending during a pause stops the loop after the
// batch it finished, without an error log, and leaves the message log for the next run.
func TestPurgeStopsWithContext(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.svc.m.batch = 3
	seedCache(t, h, 6, clock().Add(-2*time.Hour))
	seedLog(t, h, 3, clock().Add(-48*time.Hour))
	ctx, cancel := context.WithCancel(t.Context())
	h.svc.m.pause = func(ctx context.Context) error { cancel(); return ctx.Err() }

	runPurgeOnce(ctx, t, h)

	if got := h.count(t, "message_cache"); got != 3 {
		t.Errorf("cached messages left = %d, want one batch's worth", got)
	}
	if got := h.count(t, "message_log"); got != 3 {
		t.Errorf("message log rows left = %d, want all 3 (the run ended first)", got)
	}
	if n := h.logs.errors(); n != 0 {
		t.Errorf("%d error logs at shutdown, want none", n)
	}
}

// TestPurgeLogFails: a failing message log purge is logged, and so is the attachment copies', which
// reads the log to know what to keep; the cache's purge still ran.
func TestPurgeLogFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	seedCache(t, h, 2, clock().Add(-2*time.Hour))
	if _, err := h.db.Exec(t.Context(), `ALTER TABLE message_log RENAME TO message_log_gone`); err != nil {
		t.Fatal(err)
	}
	runPurgeOnce(t.Context(), t, h)
	if got := h.count(t, "message_cache"); got != 0 {
		t.Errorf("cached messages left = %d, want none", got)
	}
	if n := h.logs.errors(); n != 2 {
		t.Errorf("%d error logs, want the message log's and the copies'", n)
	}
}

// TestPauseBetweenBatches: the real pause returns the context's error when it ends first.
func TestPauseBetweenBatches(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pauseBetweenBatches(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("pause = %v, want context.Canceled", err)
	}
}

// TestMessageLogged is the channel rule without a database: a thread is judged by its parent
// as well as its own ID.
func TestMessageLogged(t *testing.T) {
	t.Parallel()
	logs := []snowflake.ID{messagesLog, 0, modLog}
	ignored := []snowflake.ID{ignoredCh}
	tests := []struct {
		name            string
		channel, parent snowflake.ID
		want            bool
	}{
		{"channel", chanA, 0, true},
		{"ignored channel", ignoredCh, 0, false},
		{"log channel", modLog, 0, false},
		{"thread of a channel", threadA, chanA, true},
		{"thread of an ignored channel", threadIgn, ignoredCh, false},
		{"thread of a log channel", threadLog, messagesLog, false},
		{"ignored thread", ignoredCh, chanA, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := messageLogged(logs, ignored, tt.channel, tt.parent); got != tt.want {
				t.Errorf("messageLogged(%d, parent %d) = %v, want %v", tt.channel, tt.parent, got, tt.want)
			}
		})
	}
}

func TestAuthorNameAndAvatar(t *testing.T) {
	t.Parallel()
	user := discord.User{ID: authorID, Username: "u", GlobalName: strPtr("Global"), Avatar: strPtr("ua")}
	tests := []struct {
		name               string
		author             discord.User
		member             *discord.Member
		wantName, wantPath string
	}{
		{"username only", discord.User{ID: authorID, Username: "u"}, nil, "u", ""},
		{"empty global name", discord.User{ID: authorID, Username: "u", GlobalName: strPtr("")}, nil, "u", ""},
		{"global name and avatar", user, nil, "Global", fmt.Sprintf("avatars/%d/ua", authorID)},
		{"member without nick", user, &discord.Member{}, "Global", fmt.Sprintf("avatars/%d/ua", authorID)},
		{
			"nick and server avatar", user, &discord.Member{Nick: strPtr("N"), Avatar: strPtr("ma")},
			"N", fmt.Sprintf("guilds/%d/users/%d/avatars/ma", guildID, authorID),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := &discord.Message{Author: tt.author, Member: tt.member}
			if got := displayName(m); got != tt.wantName {
				t.Errorf("displayName = %q, want %q", got, tt.wantName)
			}
			if got := authorAvatar(m, guildID); got != tt.wantPath {
				t.Errorf("authorAvatar = %q, want %q", got, tt.wantPath)
			}
		})
	}
}

// TestRecordLateThread: a thread that reached the channel cache after its message was cached
// still gives the delete its parent, from the event, and an edit stores it in the cache.
func TestRecordLateThread(t *testing.T) {
	t.Parallel()
	addLate := func(tb testing.TB, h *harness) {
		tb.Helper()
		addChannel(tb, h.client, fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":"t"}`,
			uncachedCh, discord.ChannelTypeGuildPublicThread, guildID, chanA))
	}
	inThread := func(r logRow) logRow { r.ParentID = int64Ptr(chanA); return r }

	t.Run("delete", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, baseConfig())
		h.create(message(1, uncachedCh, "hi"))
		h.create(message(2, uncachedCh, "there"))
		addLate(t, h)
		h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, uncachedCh, messageID(1)))
		h.svc.OnEvent(discordtest.BulkDelete(h.client, guildID, uncachedCh, messageID(2)))
		bulk := inThread(deleteRow(2, uncachedCh, "there"))
		bulk.Bulk = true
		checkRecorded(t, h, []logRow{inThread(deleteRow(1, uncachedCh, "hi")), bulk})
	})
	t.Run("edit", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, baseConfig())
		h.create(message(1, uncachedCh, "hi"))
		addLate(t, h)
		h.edit(1, uncachedCh, "hello")
		if got := h.cached(t); len(got) != 1 || got[0].ParentID == nil || *got[0].ParentID != int64(chanA) {
			t.Errorf("cache = %+v, want the parent stored by the edit", got)
		}
		checkRecorded(t, h, []logRow{inThread(editRow(1, uncachedCh, "hi", "hello"))})
	})
}

// TestRecordPreMigrationRow: a message cached before author_name existed (stored ”) is recorded
// with its username, by a delete and a bulk delete alike.
func TestRecordPreMigrationRow(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	for _, n := range []int{1, 2} {
		if _, err := h.db.Exec(t.Context(), `
			INSERT INTO message_cache (message_id, guild_id, channel_id, author_id, author_tag, content, created_at)
			VALUES ($1, $2, $3, $4, $5, 'old', $6)`,
			int64(messageID(n)), int64(guildID), int64(chanA), int64(authorID), authorName, sentAt(n)); err != nil {
			t.Fatal(err)
		}
	}
	h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, chanA, messageID(1)))
	h.svc.OnEvent(discordtest.BulkDelete(h.client, guildID, chanA, messageID(2)))
	bulk := deleteRow(2, chanA, "old")
	bulk.Bulk = true
	checkRecorded(t, h, []logRow{deleteRow(1, chanA, "old"), bulk}) // deleteRow names authorName
}

// TestRecordFailureKeepsCache: when the message_log insert fails, the statement fails whole: the
// cache keeps the message as it was, and the events are posted as uncached.
func TestRecordFailureKeepsCache(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.create(message(1, chanA, "old"))
	h.create(message(2, chanA, "bulk"))
	if _, err := h.db.Exec(t.Context(), `ALTER TABLE message_log RENAME TO message_log_gone`); err != nil {
		t.Fatal(err)
	}
	h.edit(1, chanA, "new")
	h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, chanA, messageID(1)))
	h.svc.OnEvent(discordtest.BulkDelete(h.client, guildID, chanA, messageID(2)))
	got := h.cached(t)
	if len(got) != 2 || got[0].Content != "old" || got[1].Content != "bulk" {
		t.Errorf("cache = %+v, want both messages unchanged", got)
	}
	if n := h.logs.errors(); n != 3 {
		t.Errorf("%d error logs, want one per failed event", n)
	}
	if n := len(h.rest.Created()); n != 3 {
		t.Errorf("posted %d messages, want the edit, the delete and the bulk delete", n)
	}
}
