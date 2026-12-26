package emoji

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/emoji/internal/queries"
	"github.com/hazptr/kei-kun/internal/reply"
)

// The uses of the server's emoji (ADR 0022 §15): one in a member's message or reaction counts once per member,
// emoji and day. Who used what is only in memory, until the day ends; a job saves the sums.

const (
	// maxUsers bounds the pairs of a member and an emoji they used today. More aren't counted until tomorrow.
	maxUsers = 200_000
	// saveUsesEvery is how often the sums are saved: a crash loses that much.
	saveUsesEvery = time.Minute
	// saveUsesTimeout bounds one save.
	saveUsesTimeout = 15 * time.Second
	// The module's only event, a reaction, has a handler that waits for nothing: one shard, and room for 1000
	// of members with 60 roles.
	useShards     = 1
	useQueueBytes = 2 << 20
)

// day is a day in UTC, in days since 1970-01-01.
type day int32

const daySeconds = 24 * 60 * 60

func dayOf(t time.Time) day { return day(t.Unix() / daySeconds) } //nolint:gosec // days fit for millions of years

// date is d as stored.
func (d day) date() time.Time { return time.Unix(int64(d)*daySeconds, 0).UTC() }

// firstUseDay is the first of the UseDays days that end with now's.
func firstUseDay(now time.Time) day { return dayOf(now) - UseDays + 1 }

// useKey is what a sum is of: an emoji on a day, or emoji 0, which marks a day that was counted.
type useKey struct {
	day   day
	emoji snowflake.ID
}

// user is a member who used an emoji.
type user struct{ emoji, member snowflake.ID }

// uses counts today's uses. It is safe for concurrent use.
type uses struct {
	now func() time.Time
	max int

	mu      sync.Mutex
	today   day
	users   map[user]struct{} // of today
	unsaved map[useKey]int32
	full    bool // some use of today wasn't counted
	// failing is since when saving fails; zero while it doesn't.
	failing time.Time
}

func newUses(now func() time.Time, limit int) *uses {
	return &uses{now: now, max: limit, unsaved: map[useKey]int32{}}
}

// turn starts the day when it is a new one: the members of the last are forgotten. A clock set back over midnight
// starts none; one set back further was wrong before. The caller holds mu.
func (u *uses) turn() {
	d := dayOf(u.now())
	if d == u.today || d == u.today-1 {
		return
	}
	u.today, u.users, u.full = d, map[user]struct{}{}, false
	u.unsaved[useKey{day: d}] = 0
}

// add counts that member used emoji.
func (u *uses) add(member, emoji snowflake.ID) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.turn()
	by := user{emoji: emoji, member: member}
	if _, ok := u.users[by]; ok {
		return
	}
	if len(u.users) >= u.max {
		u.full = true
		return
	}
	u.users[by] = struct{}{}
	u.unsaved[useKey{day: u.today, emoji: emoji}]++
}

// take are the sums not saved yet, which are saved then, unless put back.
func (u *uses) take() map[useKey]int32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.turn()
	out := u.unsaved
	u.unsaved = map[useKey]int32{}
	return out
}

// saved is the end of a save of sums: they are kept for the next one when it failed.
func (u *uses) saved(sums map[useKey]int32, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err == nil {
		u.failing = time.Time{}
		return
	}
	for k, n := range sums {
		u.unsaved[k] += n
	}
	if u.failing.IsZero() {
		u.failing = u.now()
	}
}

// problems are for health: some of today's uses aren't counted, or saving has failed more than once.
func (u *uses) problems() []core.Problem {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []core.Problem
	if u.full && dayOf(u.now()) == u.today {
		out = append(out, core.Problem{State: core.StateDegraded, Text: msgHealthUsesFull()})
	}
	if !u.failing.IsZero() && u.now().Sub(u.failing) >= saveUsesEvery {
		out = append(out, core.Problem{State: core.StateDegraded, Text: msgHealthUsesNotSaved()})
	}
	return out
}

// OnMessage implements core.Trigger: it counts the server's emoji in a member's message, spam apart, which
// ended the chain before. It never claims one.
func (m *Module) OnMessage(_ context.Context, msg *core.Message) (core.Verdict, error) {
	dm := &msg.Event.Message
	if !strings.Contains(dm.Content, "<:") && !strings.Contains(dm.Content, "<a:") || !reply.MemberText(dm) {
		return core.Pass, nil
	}
	for _, ref := range m.emojiRef.FindAllStringSubmatch(dm.Content, -1) {
		if c, ok := refCandidate(ref); ok && ref[4] == "" { // a link to an image is no use of the emoji
			m.used(dm.Author.ID, c.ID)
		}
	}
	return core.Pass, nil
}

// Listen implements core.Listener.
func (m *Module) Listen(s *core.Subscriptions) {
	core.On(s, nil, m.onReaction)
}

// onReaction counts a member's reaction with one of the server's emoji. Without the member, which Discord
// sends along on a server, a bot can't be told from one.
func (m *Module) onReaction(_ context.Context, e *events.GuildMessageReactionAdd) error {
	if e.Emoji.ID != nil && e.Member.User.ID != 0 && !e.Member.User.Bot {
		m.used(e.UserID, *e.Emoji.ID)
	}
	return nil
}

// used counts that member used emoji, if it is the server's.
func (m *Module) used(member, emoji snowflake.ID) {
	if _, ok := m.caches.Emoji(m.guild, emoji); ok {
		m.uses.add(member, emoji)
	}
}

// saveUses saves the sums since the last save. The ones of a failed save are in the next one: if it had landed
// after all, they count twice.
func (m *Module) saveUses(ctx context.Context) error {
	sums := m.uses.take()
	if len(sums) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, saveUsesTimeout)
	defer cancel()
	err := m.useStore.add(ctx, sums)
	m.uses.saved(sums, err)
	return err
}

// saveStep is one round of the job that saves.
func (m *Module) saveStep(ctx context.Context) (time.Duration, error) {
	if err := m.saveUses(ctx); err != nil && ctx.Err() == nil {
		m.log.WarnContext(ctx, "emoji uses not saved", slog.Any("err", err))
	}
	return saveUsesEvery, nil
}

// Drain implements core.Drainer: the last save.
func (m *Module) Drain(ctx context.Context) error { return m.saveUses(ctx) }

// useSums are the uses of the last UseDays days.
type useSums struct {
	byEmoji map[snowflake.ID]int64
	since   day // the first day that was counted, today when none was saved yet
}

// useStorer keeps the sums (useStore).
type useStorer interface {
	add(ctx context.Context, sums map[useKey]int32) error
	since(ctx context.Context, now time.Time) (useSums, error)
	deleteOld(ctx context.Context, now time.Time) (int64, error)
}

// useStore is the guild's uses in the database.
type useStore struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (s useStore) add(ctx context.Context, sums map[useKey]int32) error {
	p := queries.AddUsesParams{GuildID: db.ID64(s.guild)}
	for k, n := range sums {
		p.Days, p.Emoji, p.Uses = append(p.Days, k.day.date()), append(p.Emoji, db.ID64(k.emoji)), append(p.Uses, n)
	}
	if err := queries.New().AddUses(ctx, s.pool, p); err != nil {
		return fmt.Errorf("save emoji uses: %w", err)
	}
	return nil
}

func (s useStore) since(ctx context.Context, now time.Time) (useSums, error) {
	out := useSums{byEmoji: map[snowflake.ID]int64{}, since: dayOf(now)}
	err := db.Read(ctx, s.pool, func(q db.DBTX) error {
		rows, err := queries.New().UsesBetween(ctx, q, queries.UsesBetweenParams{
			GuildID: db.ID64(s.guild), Since: firstUseDay(now).date(), Until: dayOf(now).date(),
		})
		for _, r := range rows {
			if r.EmojiID == 0 {
				out.since = dayOf(r.Since)
				continue
			}
			out.byEmoji[db.FromDB(r.EmojiID)] = r.Uses
		}
		return err //nolint:wrapcheck // wrapped below
	})
	if err != nil {
		return useSums{}, fmt.Errorf("read emoji uses: %w", err)
	}
	return out, nil
}

// deleteOld deletes the days before the last UseDays.
func (s useStore) deleteOld(ctx context.Context, now time.Time) (int64, error) {
	n, err := queries.New().DeleteOldUses(ctx, s.pool, queries.DeleteOldUsesParams{GuildID: db.ID64(s.guild), Before: firstUseDay(now).date()})
	if err != nil {
		return 0, fmt.Errorf("delete old emoji uses: %w", err)
	}
	return n, nil
}
