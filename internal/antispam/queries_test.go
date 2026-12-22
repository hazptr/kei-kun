package antispam

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

func TestQueryRecordHoneypotHit(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	svc := cases.NewService(pool, core.Fixed(core.Shared{}), nil, nil, time.Now, slog.New(slog.DiscardHandler))
	c, err := svc.Create(ctx, pool, cases.New{GuildID: 1, Action: "ban", TargetID: 5, ModeratorID: 6, Source: "antispam"})
	if err != nil {
		t.Fatal(err)
	}
	caseID := c.ID
	atts := []hitAttachment{{ID: 4, Filename: "x.png", URL: "https://cdn/x.png", Size: 3}}
	if err = recordHoneypotHit(ctx, pool, honeypotHit{
		GuildID: 1, UserID: 5, UserTag: "spammer", ChannelID: 2, MessageID: 3,
		Content: "buy now", Attachments: atts, Action: "ban", CaseID: caseID,
	}); err != nil {
		t.Fatal(err)
	}
	if err = recordHoneypotHit(ctx, pool, honeypotHit{
		GuildID: 1, UserID: 5, ChannelID: 2, MessageID: 4,
		Action: "softban", Shadow: true, Error: "403 Missing Permissions",
	}); err != nil {
		t.Fatal(err)
	}

	type hit struct {
		tag, content, action string
		atts                 []hitAttachment
		shadow               bool
		errText              *string
		caseID               *int64
	}
	rows, err := pool.Query(ctx, `SELECT user_tag, content, action, attachments, shadow, error, case_id
		FROM honeypot_hits WHERE guild_id = 1 AND user_id = 5 ORDER BY message_id`)
	if err != nil {
		t.Fatal(err)
	}
	// CollectRows closes rows on every path, including a failed scan.
	hits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (hit, error) {
		var h hit
		scanErr := row.Scan(&h.tag, &h.content, &h.action, &h.atts, &h.shadow, &h.errText, &h.caseID)
		return h, scanErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2", len(hits))
	}
	if h := hits[0]; h.tag != "spammer" || h.content != "buy now" || h.action != "ban" || h.shadow || h.errText != nil ||
		h.caseID == nil || *h.caseID != caseID || !slices.Equal(h.atts, atts) {
		t.Errorf("live hit: %+v", h)
	}
	if h := hits[1]; h.action != "softban" || !h.shadow || h.errText == nil || *h.errText != "403 Missing Permissions" ||
		h.caseID != nil || h.atts == nil || len(h.atts) != 0 {
		t.Errorf("shadow hit (no case, nil attachments -> []): %+v", h)
	}

	if err := recordHoneypotHit(ctx, pool, honeypotHit{
		GuildID: 1, UserID: 5, ChannelID: 2, MessageID: 5,
		Action: "timeout",
	}); err == nil {
		t.Error("action outside ban/softban: want a check constraint error")
	}
}

// TestQueryHoneypotNotice: one row per server, replaced by a save, one without a message included.
func TestQueryHoneypotNotice(t *testing.T) {
	t.Parallel()
	d := dbNotices{q: testdb.Pool(t)}
	ctx := t.Context()
	if _, ok, err := d.notice(ctx, 1); err != nil || ok {
		t.Fatalf("empty: %v %v", ok, err)
	}
	for _, r := range []noticeRow{{ChannelID: 2, MessageID: 3}, {ChannelID: 4, MessageID: 5, Card: "abc"}} {
		if err := d.saveNotice(ctx, 1, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.saveNotice(ctx, 9, noticeRow{ChannelID: 2, MessageID: 3}); err != nil {
		t.Fatal(err)
	}
	if r, ok, err := d.notice(ctx, 1); err != nil || !ok || r != (noticeRow{ChannelID: 4, MessageID: 5, Card: "abc"}) {
		t.Errorf("after two saves: %+v %v %v, want the second", r, ok, err)
	}
	if err := d.saveNotice(ctx, 1, noticeRow{ChannelID: 4}); err != nil {
		t.Fatal(err)
	}
	if r, ok, err := d.notice(ctx, 1); err != nil || !ok || r != (noticeRow{ChannelID: 4}) {
		t.Errorf("without a message: %+v %v %v", r, ok, err)
	}
	if r, ok, err := d.notice(ctx, 9); err != nil || !ok || r != (noticeRow{ChannelID: 2, MessageID: 3}) {
		t.Errorf("another server's row: %+v %v %v, want it unchanged", r, ok, err)
	}
}

// TestNoticeHarness: through the host with the database, the notice is posted and its row stored;
// its delete makes the job repost it and store the new row.
func TestNoticeHarness(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.HoneypotNotice = true
	h, m, posts := buildHarness(t, cfg)
	c := h.client.Caches
	c.AddRole(discord.Role{ID: guildID, GuildID: guildID, Permissions: discord.PermissionViewChannel |
		discord.PermissionSendMessages | discord.PermissionReadMessageHistory | discord.PermissionAttachFiles})
	c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID, Bot: true}, GuildID: guildID})
	c.AddChannel(guildChannel(t, honeypotCh, discord.ChannelTypeGuildText, ""))
	h.svc = newDispatcher(t, cfg.GuildID, m, slog.New(h.logs), posts)
	stored := func(not snowflake.ID) noticeRow {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			r, ok, err := m.notices.notice(t.Context(), guildID)
			if err != nil {
				t.Fatal(err)
			}
			if ok && r.MessageID != not && r.MessageID != 0 {
				return r
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("no notice row stored")
		return noticeRow{}
	}
	first := stored(0)
	if first.ChannelID != honeypotCh || len(h.rest.Created()) != 1 {
		t.Fatalf("row %+v, %d posts; want one post in the honeypot", first, len(h.rest.Created()))
	}
	h.rest.RemoveMessage(first.MessageID)
	h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, honeypotCh, first.MessageID))
	if second := stored(first.MessageID); second.ChannelID != honeypotCh || len(h.rest.Created()) != 2 {
		t.Errorf("row %+v, %d posts; want the reposted notice", second, len(h.rest.Created()))
	}
}

// TestQueryHoneypotBans: the counter's count is the server's hits whose ban went through: with or
// without a case, a softban, and a softban whose unban failed; not a failed ban, a Shadow hit or
// another server's.
func TestQueryHoneypotBans(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	svc := cases.NewService(pool, core.Fixed(core.Shared{}), nil, nil, time.Now, slog.New(slog.DiscardHandler))
	c, err := svc.Create(ctx, pool, cases.New{GuildID: 1, Action: "ban", TargetID: 5, ModeratorID: 6, Source: "antispam"})
	if err != nil {
		t.Fatal(err)
	}
	for i, h := range []honeypotHit{
		{GuildID: 1, Action: "ban", CaseID: c.ID},
		{GuildID: 1, Action: "softban"},
		{GuildID: 1, Action: "ban", CaseID: c.ID, Error: "lift ban: 500"},
		{GuildID: 1, Action: "ban", Error: "403 Missing Permissions"},
		{GuildID: 1, Action: "ban", Shadow: true},
		{GuildID: 9, Action: "ban"},
	} {
		h.UserID, h.ChannelID, h.MessageID = 5, 2, snowflake.ID(i+1)
		if err := recordHoneypotHit(ctx, pool, h); err != nil {
			t.Fatal(err)
		}
	}
	for guild, want := range map[snowflake.ID]int64{1: 3, 9: 1, 2: 0} {
		if n, err := (dbNotices{q: pool}).bans(ctx, guild); err != nil || n != want {
			t.Errorf("server %d: %d %v, want %d", guild, n, err, want)
		}
	}
}
