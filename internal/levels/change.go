package levels

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// A member's XP changed by staff (ADR 0015 §10): /xp (xpcommand.go) and the
// member page's Adjust XP (xpsection.go) both run changeXP.
//
// XP waits in memory for up to flushEvery, so a change holds the flush state and writes everything
// unsaved first: it then works on all the member has earned, with no batch of theirs on its way.
// What they earn meanwhile stays in the buffer and is added on top by the next flush. The change is
// one transaction that takes the levels_flush row first, as every writer of many xp rows does, so
// changes, imports and other processes' flushes follow each other, for a member without a row too.
// It records the request that asked for it, so a change whose commit got no answer is applied again
// without counting twice.

// xpEdit is one change asked for.
type xpEdit struct {
	user, actor snowflake.ID
	// inServer is whether the member was in the server at looked (mono).
	inServer bool
	looked   time.Time
	op       XPOp
	amount   int64
	reason   string
	via      XPVia
	// request names what asked: the same one again changes nothing more.
	request string
	// base is the member's newest change the edit was made on; nil to take whichever there is.
	base *int64
	// week is the one it is made in, set by changeXP: what is taken is taken from its XP too.
	week week
}

// xpEdited is what a change did.
type xpEdited struct {
	old, new int64
	created  bool // the member had no row
	again    bool // the request had made it before
	present  bool // the row reads as in the server
}

// xpRequest is what asked for a change, unique per actor.
type xpRequest struct {
	actor   snowflake.ID
	request string
}

// maxUnclear bounds Module.unclear; full, it starts over: the changes it forgets lose their post.
const maxUnclear = 100

// The answers of a change that made none. Any other error leaves unknown whether it was made.
var (
	// errXPSame: the member has that XP already.
	errXPSame = errors.New("xp unchanged")
	// errXPStale: another change came after xpEdit.base.
	errXPStale = errors.New("xp changed since")
	// errXPReused: the request made another change.
	errXPReused = errors.New("request already used")
	// errXPUnsaved: the unsaved XP couldn't be written first.
	errXPUnsaved = errors.New("unsaved xp not written")
)

// changeWait bounds waiting for a flush and writing the unsaved XP before a change. With the
// target's lookup and two tries of the change it stays inside a dashboard request's 15 s.
const changeWait = 5 * time.Second

// changeDB is where changes are kept.
type changeDB interface {
	// applyXP makes e in one transaction, or answers one of the errors above; again for a request
	// that made it before.
	applyXP(ctx context.Context, e *xpEdit) (xpEdited, error)
	// memberChanges are user's newest n changes, newest first.
	memberChanges(ctx context.Context, user snowflake.ID, n int) ([]XPChangeRow, error)
}

// changed is old after e, within 0 and MaxXP.
func (e *xpEdit) changed(old int64) int64 {
	switch e.op {
	case XPAdd:
		return min(old+e.amount, MaxXP)
	case XPRemove:
		return max(old-e.amount, 0)
	case XPSet:
	}
	return e.amount
}

// xpRefusal is why an amount or a reason (trimmed) is refused, with the field at fault; the zero Msg
// for none. An op that isn't one is the caller's.
func xpRefusal(op XPOp, amount int64, reason string) (field string, msg core.Msg) {
	least := int64(1)
	if op == XPSet {
		least = 0
	}
	switch {
	case amount < least || amount > MaxXP:
		return "amount", msgXpAmount(int(least), int(MaxXP))
	case reason == "":
		return "reason", msgXpNoReason()
	case utf8.RuneCountInString(reason) > MaxXPReason:
		return "reason", msgXpLongReason(MaxXPReason)
	case strings.ContainsRune(reason, 0): // the database can't store it
		return "reason", msgXpBadReason()
	}
	return "", core.Msg{}
}

// changeXP makes e, posts it to the mod log and hands its role sync over. Nothing it does ends with
// ctx: a change begun is finished.
func (m *Module) changeXP(ctx context.Context, e *xpEdit) (xpEdited, error) {
	ctx = context.WithoutCancel(ctx)
	wait, cancel := context.WithTimeout(ctx, changeWait)
	defer cancel()
	if !m.acquire(wait) {
		return xpEdited{}, fmt.Errorf("%w: a save is running", errXPUnsaved)
	}
	defer m.release()
	if err := m.flushHeld(wait); err != nil {
		return xpEdited{}, fmt.Errorf("%w: %w", errXPUnsaved, err)
	}
	e.week = m.thisWeek()
	got, err := m.applyXP(ctx, e)
	asked := xpRequest{actor: e.actor, request: e.request}
	if err != nil {
		if !refused(err) {
			if len(m.unclear) >= maxUnclear {
				clear(m.unclear)
			}
			m.unclear[asked] = struct{}{}
		}
		return xpEdited{}, err
	}
	_, unposted := m.unclear[asked]
	delete(m.unclear, asked)
	if got.again && !unposted {
		return got, nil
	}
	m.forgetPromotion(e.user, Level(got.new))
	if got.created {
		m.checkPresence(ctx, e)
	}
	m.wakeRolesync()
	m.log.InfoContext(ctx, "xp changed", slog.Uint64("user", uint64(e.user)), slog.Uint64("actor", uint64(e.actor)),
		slog.String("via", string(e.via)), slog.Int64("old", got.old), slog.Int64("new", got.new))
	if channel := m.shared.Current().Logs.Mod; channel != 0 {
		m.posts.Enqueue(ctx, channel, xpPost(m.locales.ForServer().Text, e, got, m.now()))
	}
	return got, nil
}

// applyXP makes e, a second time when the first got no clear answer: its commit may have landed, and
// the second try, waiting for the first to end, then finds it by its request.
func (m *Module) applyXP(ctx context.Context, e *xpEdit) (xpEdited, error) {
	try := func() (xpEdited, error) {
		qctx, cancel := db.Bound(ctx)
		defer cancel()
		return m.changes.applyXP(qctx, e)
	}
	got, err := try()
	if err == nil || refused(err) {
		return got, err
	}
	m.log.WarnContext(ctx, "xp change tried again", slog.Any("err", err))
	got, err = try()
	got.again = false // the first try's own
	return got, err
}

// refused reports whether err says that applyXP made no change.
func refused(err error) bool {
	return errors.Is(err, errXPSame) || errors.Is(err, errXPStale) || errors.Is(err, errXPReused)
}

// checkPresence corrects left_at of the row e created when the member joined or left since their
// lookup: that handler found no row to mark. The next reconcile would, within the hour.
func (m *Module) checkPresence(ctx context.Context, e *xpEdit) {
	m.evMu.Lock()
	defer m.evMu.Unlock()
	_, cached := m.memberCache.Member(m.guild, e.user)
	at, handled := m.events[e.user]
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	var err error
	switch users := []snowflake.ID{e.user}; {
	case cached && !e.inServer:
		_, _, err = m.members.markBack(qctx, users)
	case !cached && e.inServer && handled && !at.Before(e.looked):
		_, err = m.members.markLeft(qctx, users)
	}
	if err != nil {
		m.log.WarnContext(ctx, "mark member of a new xp row failed", slog.Uint64("user", uint64(e.user)), slog.Any("err", err))
	}
}

// xpPost is a change's mod-log post, rendered by text: the member, the moderator, the XP and level
// before and after, and the reason. It pings nobody.
func xpPost(text func(core.Msg) string, e *xpEdit, c xpEdited, now time.Time) logpost.Post {
	embed := discord.NewEmbed().
		WithTitle(text(msgXpLogTitle())).
		WithColor(discordfmt.ColorBlue).
		AddField(text(msgXpLogMember()), discordfmt.UserLine(e.user, ""), true).
		AddField(text(msgXpLogModerator()), discordfmt.UserLine(e.actor, ""), true).
		AddField(text(msgXpLogXp()), text(msgXpFromTo(int(c.old), int(c.new))), true).
		AddField(text(msgXpLogLevel()), text(msgXpFromTo(Level(c.old), Level(c.new))), true).
		AddField(text(msgXpLogReason()), discordfmt.Truncate(discordfmt.Escape(e.reason), maxEmbedField), false).
		WithTimestamp(now)
	if e.via == XPViaDashboard {
		embed = embed.WithFooter(text(msgXpLogDashboard()), "")
	}
	return logpost.Post{Embeds: []discord.Embed{embed}, AllowedMentions: &discord.AllowedMentions{}}
}

// maxEmbedField is Discord's limit on an embed field's value.
const maxEmbedField = 1024

// pgChanges is changeDB over the pool, for guild.
type pgChanges struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgChanges) applyXP(ctx context.Context, e *xpEdit) (xpEdited, error) {
	var out xpEdited
	err := db.InTx(ctx, p.pool, func(tx pgx.Tx) error {
		var err error
		out, err = p.applyIn(ctx, tx, e)
		return err
	})
	if err != nil {
		return xpEdited{}, fmt.Errorf("change xp of %d: %w", e.user, err)
	}
	return out, nil
}

// applyIn is applyXP's work on tx.
func (p pgChanges) applyIn(ctx context.Context, tx db.DBTX, e *xpEdit) (xpEdited, error) {
	if _, err := (pgFlushTx{q: tx, guild: p.guild}).lockSeq(ctx); err != nil {
		return xpEdited{}, err
	}
	if made, err := p.made(ctx, tx, e); err != nil || made.again {
		return made, err
	}
	q, g, user := queries.New(), db.ID64(p.guild), db.ID64(e.user)
	if e.base != nil {
		latest, lerr := q.LatestChange(ctx, tx, queries.LatestChangeParams{GuildID: g, UserID: user})
		if lerr != nil {
			return xpEdited{}, fmt.Errorf("read latest change: %w", lerr)
		}
		if latest != *e.base {
			return xpEdited{}, errXPStale
		}
	}
	rows, err := q.LockXP(ctx, tx, queries.LockXPParams{GuildID: g, UserIds: []int64{user}})
	if err != nil {
		return xpEdited{}, fmt.Errorf("read xp: %w", err)
	}
	out := xpEdited{created: len(rows) == 0}
	if !out.created {
		out.old, out.present = rows[0].Xp, rows[0].InServer
	}
	if out.new = e.changed(out.old); out.new == out.old {
		return xpEdited{}, errXPSame
	}
	return out, p.write(ctx, tx, e, out)
}

// made is what e's request did before; again is unset when it did nothing yet.
func (p pgChanges) made(ctx context.Context, tx db.DBTX, e *xpEdit) (xpEdited, error) {
	made, err := queries.New().ChangeByRequest(ctx, tx, queries.ChangeByRequestParams{
		GuildID: db.ID64(p.guild), ActorID: db.ID64(e.actor), Request: e.request,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return xpEdited{}, nil
	case err != nil:
		return xpEdited{}, fmt.Errorf("read earlier request: %w", err)
	case made.UserID != db.ID64(e.user) || e.changed(made.OldXp) != made.NewXp || made.Reason == nil || *made.Reason != e.reason:
		return xpEdited{}, errXPReused
	}
	return xpEdited{old: made.OldXp, new: made.NewXp, again: true}, nil
}

// write saves c, what e does, records it and, when the level changes, queues the role sync.
func (p pgChanges) write(ctx context.Context, tx db.DBTX, e *xpEdit, c xpEdited) error {
	q, g, user := queries.New(), db.ID64(p.guild), db.ID64(e.user)
	if err := q.SetXP(ctx, tx, queries.SetXPParams{GuildID: g, UserID: user, Xp: c.new, InServer: e.inServer, Week: e.week.date()}); err != nil {
		return fmt.Errorf("write xp: %w", err)
	}
	if err := q.InsertChange(ctx, tx, queries.InsertChangeParams{
		GuildID: g, UserID: user, ActorID: db.ID64(e.actor), Via: string(e.via), OldXp: c.old, NewXp: c.new,
		Reason: e.reason, Request: e.request,
	}); err != nil {
		return fmt.Errorf("record xp change: %w", err)
	}
	// The row tells of a join since the lookup, whose own sync went by the XP before.
	if (e.inServer || c.present) && Level(c.old) != Level(c.new) {
		if err := q.ResyncMember(ctx, tx, queries.ResyncMemberParams{GuildID: g, UserID: user}); err != nil {
			return fmt.Errorf("queue role sync: %w", err)
		}
	}
	return nil
}

func (p pgChanges) memberChanges(ctx context.Context, user snowflake.ID, n int) ([]XPChangeRow, error) {
	var rows []queries.MemberChangesRow
	err := db.Read(ctx, p.pool, func(q db.DBTX) error {
		var err error
		rows, err = queries.New().MemberChanges(ctx, q, queries.MemberChangesParams{
			GuildID: db.ID64(p.guild), UserID: db.ID64(user), N: int32(n), //nolint:gosec // MemberChanges
		})
		return err //nolint:wrapcheck // wrapped below
	})
	if err != nil {
		return nil, fmt.Errorf("read xp changes: %w", err)
	}
	out := make([]XPChangeRow, len(rows))
	for i, r := range rows {
		out[i] = XPChangeRow{ID: r.ID, Via: XPVia(r.Via), OldXP: r.OldXp, NewXP: r.NewXp, At: r.At}
		if r.ActorID != nil {
			actor := db.FromDB(*r.ActorID)
			out[i].Actor = &actor
		}
		if r.Reason != nil {
			out[i].Reason = *r.Reason
		}
	}
	return out, nil
}

// Settle writes the unsaved XP, so that a member's rows can be deleted with none of theirs left to be
// written after.
func (m *Module) Settle(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, changeWait)
	defer cancel()
	if !m.acquire(ctx) {
		return fmt.Errorf("%w: a save is running", errXPUnsaved)
	}
	defer m.release()
	if err := m.flushHeld(ctx); err != nil {
		return fmt.Errorf("%w: %w", errXPUnsaved, err)
	}
	return nil
}
