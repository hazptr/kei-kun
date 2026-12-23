package levels

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// Role rewards (ADR 0015 §7). A member due a role sync has a row in level_role_syncs, written in
// the transaction that made them due: a flush's level-up (from_level set), a rejoin, reconcile
// clearing left_at or `levels resync` (a full sync). Job rolesync hands due rows to the role queue,
// one item per member, and the item computes the change from the member's current XP and the
// rewards, makes it on Discord and deletes the row, or backs it off on a transient failure. Every
// write an item makes to its row is conditional on the generation it read, so a merge while it
// ran leaves the merged row due. With reward_roles off (and the module On) rolesync drops the rows
// instead, so turning it on changes roles from then on only; `levels resync` catches up the rest.

const (
	// rolesyncEvery is rolesync's interval; a flush, a join or reconcile that queued a sync, the
	// queue emptying and GuildReady wake it sooner.
	rolesyncEvery = 30 * time.Second
	// rolesyncTimeout bounds one rolesync run's statements.
	rolesyncTimeout = 15 * time.Second
	// syncBatch is how many due rows one rolesync run reads at most.
	syncBatch = 100

	// The role queue (§7): 2 workers, 1,000 items of ~200 B, 30 s each, never expiring (the row
	// outlives any drop).
	roleWorkers     = 2
	roleQueueSize   = 1000
	roleQueueBytes  = 1 << 20
	roleTimeout     = 30 * time.Second
	roleBookkeeping = 5 * time.Second
	roleBacklog     = 500
	roleBacklogAge  = 10 * time.Minute
	// roleItemSize is what a queued sync holds: the item, its closure and the row.
	roleItemSize = 256
	// memberFetchTimeout bounds the fetch of a member the cache lacks, cut from roleTimeout.
	memberFetchTimeout = 5 * time.Second

	// backOffFirst is a failed sync's first wait, doubling per attempt up to backOffMax.
	backOffFirst = time.Minute
	backOffMax   = time.Hour

	// wouldSyncKept is how many members Shadow's health lists.
	wouldSyncKept = 5

	// routeRoles is the role calls' route: AddMemberRole, RemoveMemberRole. routeMember is the
	// fetch of a member the cache lacks: observed, not listed, so a failing fetch holds no sync of
	// a cached member.
	routeRoles  actionq.Route = "roles"
	routeMember actionq.Route = "member"
)

// roleRoutes is every sync's Item.Routes.
var roleRoutes = []actionq.Route{routeRoles} //nolint:gochecknoglobals // shared by every item, never written

// roleConfig is the role queue's configuration: paused by global and, with anti-spam's numbers,
// after 5 transient failures within a minute, for 5 s doubling to a minute (ADR 0014 G3). No
// Report and no MaxAge: a dropped item's row stays and is read again.
func roleConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: roleWorkers, MaxItems: roleQueueSize, MaxBytes: roleQueueBytes, Timeout: roleTimeout,
		Bookkeeping: roleBookkeeping, BacklogDepth: roleBacklog, BacklogAge: roleBacklogAge, Global: global,
		Pause: actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute},
	}
}

// roleREST is what a sync does on Discord.
type roleREST interface {
	GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error)
	AddMemberRole(guildID, userID, roleID snowflake.ID, opts ...rest.RequestOpt) error
	RemoveMemberRole(guildID, userID, roleID snowflake.ID, opts ...rest.RequestOpt) error
}

// identity is the bot's own user (the client).
type identity interface {
	ID() snowflake.ID
}

// rolesDB is where the syncs and the rewards are kept.
type rolesDB interface {
	// dueSyncs returns up to limit rows due now, the longest due first, leaving out queued.
	dueSyncs(ctx context.Context, queued []snowflake.ID, limit int) ([]syncRow, error)
	// syncState returns user's stored XP (0 without a row) and the rewards by level.
	syncState(ctx context.Context, user snowflake.ID) (int64, []reward, error)
	// rewards returns the rewards by level.
	rewards(ctx context.Context) ([]reward, error)
	// deleteSync deletes user's row if its gen is still gen; false if it isn't (or is gone).
	deleteSync(ctx context.Context, user snowflake.ID, gen int64) (bool, error)
	// clearSyncs deletes every row but queued's, those backed off too, and returns how many.
	clearSyncs(ctx context.Context, queued []snowflake.ID) (int64, error)
	// backOff counts an attempt on user's row and makes it due after delay, if its gen is still
	// gen; false if it isn't (or is gone).
	backOff(ctx context.Context, user snowflake.ID, gen int64, delay time.Duration) (bool, error)
	// addReward gives role at level, unless role is a reward already or the guild has limit
	// rewards; additions run one at a time, so the limit holds.
	addReward(ctx context.Context, role snowflake.ID, level, limit int) (addOutcome, error)
	// removeReward removes role's reward; false if it had none.
	removeReward(ctx context.Context, role snowflake.ID) (bool, error)
	// resync queues a full sync for every member in the server whose stored XP reaches the lowest
	// reward, or for member alone when set, as `levels resync [--member]` does (Resync), and
	// returns how many it queued.
	resync(ctx context.Context, member snowflake.ID) (int64, error)
	// resyncCount is how many members resync would queue now, through the same code
	// (ResyncCount).
	resyncCount(ctx context.Context, member snowflake.ID) (int64, error)
	// outbox counts the syncs waiting: due now, and backed off after a failure.
	outbox(ctx context.Context) (due, retrying int64, err error)
}

// addOutcome is what addReward did: added, or refused because the role is a reward already
// (existing, its level) or the rewards are full.
type addOutcome struct {
	existing int
	full     bool
}

// syncRow is one level_role_syncs row as rolesync read it.
type syncRow struct {
	user     snowflake.ID
	full     bool // a full sync; else a level-up from from
	from     int
	attempts int
	gen      int64
}

// reward is one level_roles row: role is given at level.
type reward struct {
	role  snowflake.ID
	level int
}

// plan is what a sync changes for a member at level l holding held (ADR 0015 §7), in the rewards'
// order (by level), over the rewards whose role givable reports the bot can give: the others are
// neither added, removed nor counted. What the member should hold: in stack every reward role
// whose level is ≤ l; in replace those of the highest rewarded level ≤ l, so a tier the bot can't
// give leaves the member the highest tier it can, never a removal without its replacement. A full
// sync adds what they should hold and lacks, and removes the other reward roles they hold. A
// level-up adds only what they should hold from levels above r.from, so a reward role taken away
// by hand stays away, and in replace removes the held reward roles of levels below the highest
// reached.
func plan(rewards []reward, givable func(snowflake.ID) bool, mode RewardMode, r *syncRow, l int, held map[snowflake.ID]bool,
) (add, remove []snowflake.ID) {
	rewards = slices.DeleteFunc(slices.Clone(rewards), func(rw reward) bool { return !givable(rw.role) })
	top := 0
	for _, rw := range rewards {
		if rw.level <= l {
			top = max(top, rw.level)
		}
	}
	for _, rw := range rewards {
		want := rw.level <= l && (mode != RewardReplace || rw.level == top)
		switch {
		case want && !held[rw.role] && (r.full || rw.level > r.from):
			add = append(add, rw.role)
		case !want && held[rw.role] && (r.full || mode == RewardReplace && rw.level < top):
			remove = append(remove, rw.role)
		}
	}
	return add, remove
}

// roleState is why a reward role can't be given, or roleOK.
type roleState int

const (
	roleOK       roleState = iota
	roleAboveBot           // at or above the bot's highest role, or @everyone
	roleManaged            // an integration's or a bot's own role
	roleMissing            // not in the role cache: deleted
)

// roleStateOf is role's state against the bot's highest role.
func (m *Module) roleStateOf(role snowflake.ID, botTop core.RoleRank) roleState {
	r, ok := m.roleCache.Role(m.guild, role)
	switch {
	case !ok:
		return roleMissing
	case role == m.guild:
		return roleAboveBot
	case r.Managed:
		return roleManaged
	case !(core.RoleRank{Set: true, Position: r.Position, ID: role}).Below(botTop):
		return roleAboveBot
	}
	return roleOK
}

// botTop is the bot's highest role, from the cache; an error until the guild, its roles and the
// bot's member are cached (after a start, until the guild's GUILD_CREATE).
func (m *Module) botTop() (core.RoleRank, error) {
	if _, ok := m.roleCache.Guild(m.guild); !ok {
		return core.RoleRank{}, fmt.Errorf("guild %d not cached", m.guild)
	}
	bot, err := core.CachedMember(m.roleCache, m.guild, m.self.ID())
	if err != nil {
		return core.RoleRank{}, err //nolint:wrapcheck // names the bot
	}
	return core.HighestRole(m.roleCache, m.guild, bot.RoleIDs) //nolint:wrapcheck // names the role
}

// wakeRolesync makes rolesync run now; a wake already waiting covers it.
func (m *Module) wakeRolesync() {
	select {
	case m.syncWake <- struct{}{}:
	default:
	}
}

// rolesyncJob runs rolesync every rolesyncEvery and when woken.
func (m *Module) rolesyncJob(ctx context.Context) error {
	t := time.NewTimer(rolesyncEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-m.syncWake:
		case <-t.C:
		}
		m.rolesync(ctx)
		t.Reset(rolesyncEvery)
	}
}

// rolesDropped reports whether role syncs due are dropped: reward_roles off (s) in a module On. In
// Shadow they are computed and logged whatever it says.
func (m *Module) rolesDropped(s *Settings) bool { return !s.RewardRoles && !m.inShadow }

// rolesync refreshes the rewards health reads, then reads up to syncBatch due rows not queued
// already and queues one item per member; with the syncs dropped (rolesDropped) it deletes the rows
// not queued instead, and the queued items finish theirs (syncRoles). Nothing but the rewards before
// the guild is cached (the rows wait), and nothing while the queue holds roleQueueSize syncs. A
// failed read is logged at warn; the next run retries.
func (m *Module) rolesync(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, rolesyncTimeout)
	defer cancel()
	rewards, err := m.roles.rewards(ctx)
	if err != nil {
		m.log.WarnContext(ctx, "rolesync failed", slog.Any("err", err))
		return
	}
	m.rewardSnap.Store(&rewards)
	if s := m.settings.Current(); m.rolesDropped(&s) {
		n, cerr := m.roles.clearSyncs(ctx, m.queuedSyncs())
		if cerr != nil {
			m.log.WarnContext(ctx, "rolesync failed", slog.Any("err", cerr))
		} else if n > 0 {
			m.log.DebugContext(ctx, "role syncs dropped: reward_roles off", slog.Int64("count", n))
		}
		return
	}
	if _, terr := m.botTop(); terr != nil {
		m.log.DebugContext(ctx, "rolesync waits for the guild", slog.Any("err", terr))
		return
	}
	queued := m.queuedSyncs()
	limit := min(syncBatch, roleQueueSize-len(queued))
	if limit <= 0 {
		return
	}
	rows, err := m.roles.dueSyncs(ctx, queued, limit)
	if err != nil {
		m.log.WarnContext(ctx, "rolesync failed", slog.Any("err", err))
		return
	}
	for i := range rows {
		m.enqueueSync(ctx, rows[i])
	}
}

// queuedSyncs is the members whose sync is queued or running.
func (m *Module) queuedSyncs() []snowflake.ID {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	out := make([]snowflake.ID, 0, len(m.queued))
	for u := range m.queued {
		out = append(out, u)
	}
	return out
}

// enqueueSync queues r's item, marking its member queued until it finishes or is dropped.
func (m *Module) enqueueSync(ctx context.Context, r syncRow) {
	m.syncMu.Lock()
	m.queued[r.user] = struct{}{}
	m.syncMu.Unlock()
	m.roleQueue.Enqueue(ctx, actionq.Item{
		Key: r.user, Name: "rolesync", Subject: r.user, Routes: roleRoutes, Size: roleItemSize,
		Run: func(ctx context.Context) error {
			deleted := false
			defer func() { m.unqueue(r.user, deleted) }() // also when the run panics
			deleted = m.runSync(ctx, &r)
			return nil
		},
		Drop: func() int {
			m.unqueue(r.user, false)
			return 1
		},
	})
}

// unqueue forgets user's queued sync; wake, and none left queued, wakes rolesync for the next rows.
func (m *Module) unqueue(user snowflake.ID, wake bool) {
	m.syncMu.Lock()
	delete(m.queued, user)
	empty := len(m.queued) == 0
	m.syncMu.Unlock()
	if wake && empty {
		m.wakeRolesync()
	}
}

// syncOutcome is what a sync's run leaves for its row.
type syncOutcome int

const (
	syncDone  syncOutcome = iota // done, or every remaining call refused: the row is deleted
	syncRetry                    // a transient failure: the row is backed off
)

// runSync runs r and settles its row on the bookkeeping context: deleted when done, backed off
// after a transient failure, both only under the gen it was read with. It reports whether the
// row was deleted.
func (m *Module) runSync(ctx context.Context, r *syncRow) bool {
	s := m.settings.Current()
	out := m.syncRoles(ctx, &s, r)
	bctx, cancel := m.roleQueue.Bookkeeping(ctx)
	defer cancel()
	log := m.log.With(slog.Uint64("member", uint64(r.user)))
	if out == syncDone {
		ok, err := m.roles.deleteSync(bctx, r.user, r.gen)
		switch {
		case err != nil:
			log.WarnContext(bctx, "role sync not recorded", slog.Any("err", err))
		case !ok:
			log.DebugContext(bctx, "role sync merged while running")
		}
		return err == nil
	}
	delay := backOffDelay(r.attempts)
	ok, err := m.roles.backOff(bctx, r.user, r.gen, delay)
	switch {
	case err != nil:
		log.WarnContext(bctx, "role sync not recorded", slog.Any("err", err))
	case !ok:
		log.DebugContext(bctx, "role sync merged while running")
	default:
		log.InfoContext(bctx, "role sync retried later", slog.Int("attempts", r.attempts+1), slog.Duration("after", delay))
	}
	return false
}

// backOffDelay is the wait after a sync's attempts+1-th failure: backOffFirst doubling, at most
// backOffMax.
func backOffDelay(attempts int) time.Duration {
	d := backOffFirst
	for range attempts {
		if d >= backOffMax {
			break
		}
		d *= 2
	}
	return min(d, backOffMax)
}

// syncRoles computes r's change from the member's current XP (stored plus unsaved) and the
// rewards the bot can give (the others, above it, managed or deleted, are left out before the
// member is read) and makes it, or logs it in Shadow. A sync queued before reward_roles went off
// is done without either.
func (m *Module) syncRoles(ctx context.Context, s *Settings, r *syncRow) syncOutcome {
	if m.rolesDropped(s) {
		return syncDone
	}
	log := m.log.With(slog.Uint64("member", uint64(r.user)))
	xp, rewards, err := m.roles.syncState(ctx, r.user)
	if err != nil {
		log.WarnContext(ctx, "role sync failed", slog.Any("err", err))
		return syncRetry
	}
	if len(rewards) == 0 {
		return syncDone
	}
	top, err := m.botTop()
	if err != nil {
		log.WarnContext(ctx, "role sync failed", slog.Any("err", err))
		return syncRetry
	}
	givable := m.givable(ctx, rewards, top)
	if len(givable) == 0 {
		return syncDone
	}
	member, out := m.syncMember(ctx, r.user)
	if member == nil {
		return out
	}
	l := Level(min(xp+int64(m.buf.unsavedXP(r.user)), MaxXP))
	held := make(map[snowflake.ID]bool, len(member.RoleIDs))
	for _, id := range member.RoleIDs {
		held[id] = true
	}
	add, remove := plan(rewards, func(id snowflake.ID) bool { return givable[id] }, s.RewardMode, r, l, held)
	if len(add) == 0 && len(remove) == 0 {
		return syncDone
	}
	if m.inShadow {
		log.InfoContext(ctx, "would sync roles", slog.Int("level", l), slog.Any("add", add), slog.Any("remove", remove))
		m.noteWouldSync(r.user)
		m.wouldLog.Record(ctx, shadowlog.Entry{
			Kind: shadowlog.KindRoles, Users: []snowflake.ID{r.user},
			Detail: shadowlog.Detail{Levels: []int{l}, Add: add, Remove: remove},
		})
		return syncDone
	}
	return m.changeRoles(ctx, r.user, l, add, remove)
}

// syncMember is user's member from the cache, else fetched (memberFetchTimeout). nil with the
// outcome when there is none: Unknown Member (they left) and any other refusal are done, the rest
// retried.
func (m *Module) syncMember(ctx context.Context, user snowflake.ID) (*discord.Member, syncOutcome) {
	if mem, ok := m.roleCache.Member(m.guild, user); ok {
		return &mem, syncDone
	}
	fctx, cancel := context.WithTimeout(ctx, memberFetchTimeout)
	defer cancel()
	mem, err := m.rest.GetMember(m.guild, user, rest.WithCtx(fctx))
	actionq.Observe(ctx, routeMember, err)
	log := m.log.With(slog.Uint64("member", uint64(user)))
	switch f := discorderr.Classify(err); {
	case err == nil:
		return mem, syncDone
	case discorderr.UnknownMember(err):
		log.DebugContext(ctx, "role sync: not a member")
		return nil, syncDone
	case f.Kind == discorderr.Refused:
		log.WarnContext(ctx, "role sync: member fetch refused", slog.Int("status", f.Status), slog.Int("code", int(f.Code)))
		return nil, syncDone
	default:
		log.WarnContext(ctx, "role sync failed", slog.Any("err", err))
		return nil, syncRetry
	}
}

// givable is the reward roles the bot can give and take; the others are logged at debug, and
// health shows them from the rewards.
func (m *Module) givable(ctx context.Context, rewards []reward, top core.RoleRank) map[snowflake.ID]bool {
	out := make(map[snowflake.ID]bool, len(rewards))
	for _, rw := range rewards {
		if st := m.roleStateOf(rw.role, top); st != roleOK {
			m.log.DebugContext(ctx, "reward role skipped", slog.Uint64("role", uint64(rw.role)), slog.Int("state", int(st)))
			continue
		}
		out[rw.role] = true
	}
	return out
}

// changeRoles adds then removes the roles, each call observed under routeRoles with the audit-log
// reason in the server's language. A refused call is logged at warn and the rest go on; any other
// failure stops the sync for a retry.
func (m *Module) changeRoles(ctx context.Context, user snowflake.ID, l int, add, remove []snowflake.ID) syncOutcome {
	reason := m.locales.ForServer().Text(msgRoleReason(l))
	log := m.log.With(slog.Uint64("member", uint64(user)))
	type call struct {
		role snowflake.ID
		add  bool
	}
	calls := make([]call, 0, len(add)+len(remove))
	for _, id := range add {
		calls = append(calls, call{id, true})
	}
	for _, id := range remove {
		calls = append(calls, call{id, false})
	}
	for _, c := range calls {
		var err error
		if c.add {
			err = m.rest.AddMemberRole(m.guild, user, c.role, rest.WithReason(reason), rest.WithCtx(ctx))
		} else {
			err = m.rest.RemoveMemberRole(m.guild, user, c.role, rest.WithReason(reason), rest.WithCtx(ctx))
		}
		actionq.Observe(ctx, routeRoles, err)
		switch f := discorderr.Classify(err); {
		case err == nil:
			m.rolesChanged.Add(1)
		case f.Kind == discorderr.Refused:
			m.rolesRefused.Add(1)
			log.WarnContext(ctx, "role change refused", slog.Uint64("role", uint64(c.role)), slog.Bool("add", c.add),
				slog.Int("status", f.Status), slog.Int("code", int(f.Code)))
		default:
			log.WarnContext(ctx, "role sync failed", slog.Uint64("role", uint64(c.role)), slog.Any("err", err))
			return syncRetry
		}
	}
	return syncDone
}

// wouldSync is Shadow's count of syncs it logged and the last members.
type wouldSync struct {
	mu   sync.Mutex
	n    int64
	last []snowflake.ID // newest last, at most wouldSyncKept
}

// noteWouldSync counts a sync Shadow logged for user.
func (m *Module) noteWouldSync(user snowflake.ID) {
	w := &m.would
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n++
	if len(w.last) == wouldSyncKept {
		w.last = append(w.last[:0], w.last[1:]...)
	}
	w.last = append(w.last, user)
}

// rolesHealth adds the role rewards' part of health: the roles changed and refused, in Shadow
// the syncs logged with the last members, and a problem per reward role the bot can't give.
func (m *Module) rolesHealth(h *core.Health, since, shadow *core.Group) {
	since.Figures = append(since.Figures,
		core.Figure{Label: msgHealthRolesChanged(), Value: core.Count(m.rolesChanged.Load())})
	if n := m.rolesRefused.Load(); n > 0 {
		h.Headline(msgHealthRolesRefused(), core.Count(n))
	}
	if m.inShadow {
		m.would.mu.Lock()
		n := m.would.n
		last := make(core.List, len(m.would.last)) // newest first
		for i, u := range m.would.last {
			last[len(last)-1-i] = core.UserID(u)
		}
		m.would.mu.Unlock()
		shadow.Figures = append(shadow.Figures, core.Figure{Label: msgHealthWouldSync(), Value: core.Count(n)})
		if len(last) > 0 {
			shadow.Figures = append(shadow.Figures, core.Figure{Label: msgHealthLast(), Value: last})
		}
	}
	h.AddAll(m.rewardProblems())
}

// rewardProblems is a problem per reward the bot can't give, from the rewards rolesync last read;
// none until the guild, its roles and the bot's member are cached, so a start shows no role missing.
func (m *Module) rewardProblems() []core.Problem {
	rewards := m.rewardSnap.Load()
	if rewards == nil || len(*rewards) == 0 {
		return nil
	}
	top, err := m.botTop()
	if err != nil {
		return nil
	}
	var out []core.Problem
	for _, rw := range *rewards {
		p := core.Problem{State: core.StateDegraded, Subject: core.RoleID(rw.role)}
		switch m.roleStateOf(rw.role, top) {
		case roleAboveBot:
			p.Text = msgHealthRoleAbove()
		case roleManaged:
			p.Text = msgHealthRoleManaged()
		case roleMissing:
			p.Text = msgHealthRoleMissing()
		case roleOK:
			continue
		}
		out = append(out, p)
	}
	return out
}
