package emoji

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// The manage core (ADR 0022 §12, managing the server's emoji): one core for /emoji-manage and the
// dashboard. A management operation holds the module's one manage slot (BeginManage) from
// before its first Prepare to the end of its last Run, a batch's included; each change is one
// PrepareManage, with no lock, and one Run, which takes the add's lock for the list, the one
// write and the detached re-list, every call through the no-retry client with its own context.

// The hold's worst case without a bucket wait (the list, the write, the re-list) and the margin a
// batch keeps before its deadline: an item's lock wait is cut to what is left of the deadline
// minus both. bucketWait is the longest known bucket reset a write waits for in the limiter
// (Discord's emoji PATCH and DELETE buckets: 10 per 20 s each, measured 2026-12-22), so a batch
// of 25 deletes runs through two resets instead of failing past the tenth; the write's call is
// cut to the deadline minus the re-list and the margin. The lock is held through that wait: an
// add arriving during a batch waits for the item in flight (one hold, at most
// holdWorst+bucketWait), then goes before the next item.
const (
	holdWorst  = listTimeout + createTimeout + relistTimeout
	waitMargin = 5 * time.Second
	bucketWait = 20 * time.Second
)

// ChangeKind is what a change does.
type ChangeKind string

// The changes.
const (
	ChangeRename ChangeKind = "rename"
	ChangeRoles  ChangeKind = "roles"
	ChangeDelete ChangeKind = "delete"
)

// Change is one rename, roles change or delete of the emoji ID: one Discord call. Everything in
// it is untrusted; the emoji is found again in a list.
type Change struct {
	Kind ChangeKind
	ID   snowflake.ID
	// Name is a rename's new name.
	Name string
	// Roles are a roles change's roles; empty: everyone.
	Roles []snowflake.ID
	// Base is what a rename or roles change started from, an emoji without it being Stale; nil: the
	// change is made whatever the emoji has (a command's).
	Base *Base
}

// Base is the part of an emoji a change replaces, as its editor saw it: the name for a rename, the
// roles for a roles change.
type Base struct {
	Name  string
	Roles []snowflake.ID
}

// done reports whether e already is as the change would make it.
func (c Change) done(e discord.Emoji) bool {
	switch c.Kind {
	case ChangeRename:
		return e.Name == c.Name
	case ChangeRoles:
		return sameRoles(e.Roles, c.Roles)
	case ChangeDelete:
	}
	return false
}

// stale reports whether e no longer has the change's base.
func (c Change) stale(e discord.Emoji) bool {
	if c.Base == nil {
		return false
	}
	if c.Kind == ChangeRename {
		return e.Name != c.Base.Name
	}
	return !sameRoles(e.Roles, c.Base.Roles)
}

// Managed is the outcome of a change: the emoji as it is now (a delete: as it was), and whether
// nothing was sent because nothing would change.
type Managed struct {
	// Before is the emoji as listed before the change.
	Before    discord.Emoji
	Emoji     discord.Emoji
	Unchanged bool
	// Gone is a delete Discord answered 10014: the emoji was already gone.
	Gone bool
}

// ManageSession holds the manage slot. End it once.
type ManageSession struct {
	m *Module
}

// BeginManage takes the manage slot: Busy while another management operation runs. It never
// takes an add's slot.
func (m *Module) BeginManage() (*ManageSession, Refusal) {
	if !m.manage.TryAcquire(1) {
		return nil, Refusal{Kind: Busy, Msg: msgBusy()}
	}
	return &ManageSession{m: m}, Refusal{}
}

// End releases the manage slot.
func (s *ManageSession) End() { s.m.manage.Release(1) }

// PreparedChange is a change that passed PrepareManage. Run it once.
type PreparedChange struct {
	m     *Module
	actor Actor
	c     Change
}

// PrepareManage checks a change with no lock and no Discord call: a rename's name rule, the
// writes' backoff, and the part of the roles rule that needs no emoji (no @everyone, no
// repeats). The rest of the roles rule needs the roles the emoji holds, so Run applies it to
// the listed emoji.
func (s *ManageSession) PrepareManage(a Actor, c Change) (*PreparedChange, Refusal) {
	m := s.m
	switch c.Kind {
	case ChangeRename:
		c.Name = strings.TrimSpace(c.Name)
		if !ValidName(c.Name) {
			return nil, refused(msgNameInvalid())
		}
	case ChangeRoles:
		seen := make(map[snowflake.ID]bool, len(c.Roles))
		for _, r := range c.Roles {
			if r == m.guild || seen[r] {
				return nil, refused(msgRolesRefused())
			}
			seen[r] = true
		}
	case ChangeDelete:
	default:
		return nil, refused(msgNotChanged())
	}
	if until := m.pausedUntil(); !until.IsZero() {
		return nil, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}
	}
	return &PreparedChange{m: m, actor: a, c: c}, Refusal{}
}

// lockWaitFor is how long a change may wait for the lock: lockWait, cut to what is left of
// ctx's deadline minus the hold's worst case and the margin, so the answer comes before it.
func (m *Module) lockWaitFor(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return lockWait
	}
	return min(lockWait, deadline.Sub(m.now())-holdWorst-waitMargin)
}

// Run makes the change: the lock (Out of time. without waiting when its cut wait is gone), the
// pause, the bot's Manage Expressions, the list (the slot cache when under a minute old and the
// change has no base), the checks against the listed emoji, one PATCH or DELETE and, when its answer is ambiguous, the
// detached re-list.
func (p *PreparedChange) Run(ctx context.Context) (Managed, Refusal) {
	m := p.m
	if ref := m.acquire(ctx); ref.Kind != 0 {
		return Managed{}, ref
	}
	defer m.lock.Release(1)
	before, unchanged, ref := p.target(ctx)
	switch {
	case ref.Kind != 0:
		return Managed{}, ref
	case unchanged:
		return Managed{Before: before, Emoji: before, Unchanged: true}, Refusal{}
	}
	out, ref := p.write(ctx, before)
	if ref.Kind != 0 {
		return Managed{}, ref
	}
	out.Before = before
	m.changed(ctx, p, before, out)
	return out, Refusal{}
}

// acquire takes the lock within lockWaitFor: Out of time. when the wait is gone, or ran out
// after a cut (the deadline's) or with ctx over; Busy. after the full lockWait.
func (m *Module) acquire(ctx context.Context) Refusal {
	wait := m.lockWaitFor(ctx)
	if wait <= 0 || ctx.Err() != nil {
		return refused(msgOutOfTime())
	}
	lctx, cancel := context.WithTimeout(ctx, wait)
	err := m.lock.Acquire(lctx, 1)
	cancel()
	switch {
	case err == nil:
		return Refusal{}
	case ctx.Err() != nil || wait < lockWait:
		return refused(msgOutOfTime())
	}
	return Refusal{Kind: Busy, Msg: msgBusy()}
}

// target checks the change under the lock: the pause, the bot's Manage Expressions (before any
// call), the emoji found in the list and not managed, then a rename's name or a roles change's set:
// the same is unchanged, one that no longer has the change's base is Stale, and a name in use by
// another or roles against the rule are refused.
func (p *PreparedChange) target(ctx context.Context) (discord.Emoji, bool, Refusal) {
	m := p.m
	if until := m.pausedUntil(); !until.IsZero() {
		return discord.Emoji{}, false, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}
	}
	if !m.botMay(true) {
		return discord.Emoji{}, false, refused(msgMissingManage())
	}
	read := m.freshList
	if p.c.Base != nil {
		read = m.list // the cache may miss what the base is checked for
	}
	list, ref := read(ctx)
	if ref.Kind != 0 {
		return discord.Emoji{}, false, ref
	}
	i := slices.IndexFunc(list, func(e discord.Emoji) bool { return e.ID == p.c.ID })
	if i < 0 {
		return discord.Emoji{}, false, Refusal{Kind: NotFound, Msg: msgEmojiNotFound()}
	}
	before := list[i]
	if before.Managed {
		return discord.Emoji{}, false, refused(msgManaged())
	}
	if p.c.done(before) {
		return before, true, Refusal{}
	}
	if p.c.stale(before) {
		return discord.Emoji{}, false, Refusal{Kind: Stale}
	}
	switch p.c.Kind {
	case ChangeRename:
		for j := range list {
			if list[j].ID != before.ID && strings.EqualFold(list[j].Name, p.c.Name) {
				return discord.Emoji{}, false, refused(msgNameInUse(mention(list[j])))
			}
		}
	case ChangeRoles:
		return before, false, m.rolesRule(before.Roles, p.c.Roles)
	case ChangeDelete:
	}
	return before, false, Refusal{}
}

// freshList is the slot cache when under a minute old, else a list read (m.list).
func (m *Module) freshList(ctx context.Context) ([]discord.Emoji, Refusal) {
	if list, at, ok := m.cachedList(); ok && m.now().Sub(at) < slotsFresh {
		return list, Refusal{}
	}
	return m.list(ctx)
}

// rolesRule checks a roles change against the emoji's held roles: a held role round-trips
// whatever it is; an added one must be cached, not @everyone, nor an integration's, a bot's or a
// subscription role (the Server Booster role is allowed); at most MaxEmojiRoles, or as many as
// the emoji holds when that is more.
func (m *Module) rolesRule(held, want []snowflake.ID) Refusal {
	if len(want) > max(MaxEmojiRoles, len(held)) {
		return refused(msgRolesRefused())
	}
	for _, id := range want {
		if slices.Contains(held, id) {
			continue
		}
		r, ok := m.caches.Role(m.guild, id)
		if !ok || !addableRole(m.guild, r) {
			return refused(msgRolesRefused())
		}
	}
	return Refusal{}
}

// addableRole reports whether an emoji's roles may add r: not @everyone, nor a role an
// integration, a bot or a subscription manages. The Server Booster role is.
func addableRole(guild snowflake.ID, r discord.Role) bool {
	if r.ID == guild {
		return false
	}
	t := r.Tags
	return t == nil || t.BotID == nil && t.IntegrationID == nil && t.SubscriptionListingID == nil
}

// sameRoles reports whether a and b are the same set.
func sameRoles(a, b []snowflake.ID) bool {
	if len(a) != len(b) {
		return false
	}
	for _, id := range b {
		if !slices.Contains(a, id) {
			return false
		}
	}
	return true
}

// write sends the change through the no-retry client with its own createTimeout, the reason
// naming the actor, and reads the answer: done, refused, the backoff, or ambiguous (the
// detached re-list decides).
func (p *PreparedChange) write(ctx context.Context, before discord.Emoji) (Managed, Refusal) {
	m := p.m
	callTime, cut := writeTimeout(ctx)
	wctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	opts := []rest.RequestOpt{rest.WithCtx(wctx), rest.WithReason(p.reason(before))}
	var (
		got *discord.Emoji
		err error
	)
	switch p.c.Kind {
	case ChangeRename:
		name := p.c.Name
		got, err = m.rest.UpdateEmoji(m.guild, before.ID, discord.EmojiUpdate{Name: &name}, opts...)
	case ChangeRoles:
		roles := append([]snowflake.ID{}, p.c.Roles...)
		got, err = m.rest.UpdateEmoji(m.guild, before.ID, discord.EmojiUpdate{Roles: &roles}, opts...)
	case ChangeDelete:
		err = m.rest.DeleteEmoji(m.guild, before.ID, opts...)
	}
	if err == nil {
		if got == nil {
			return Managed{Emoji: before}, Refusal{}
		}
		return Managed{Emoji: *got}, Refusal{}
	}
	return p.failed(ctx, before, err, cut)
}

// writeTimeout is a write's call time: the send plus a known bucket's reset (bucketWait), cut
// (true) to ctx's deadline minus the re-list and the margin.
func writeTimeout(ctx context.Context) (time.Duration, bool) {
	d := createTimeout + bucketWait
	if deadline, ok := ctx.Deadline(); ok {
		if left := time.Until(deadline) - relistTimeout - waitMargin; left < d {
			return max(left, 0), true
		}
	}
	return d, false
}

// failed reads a write's error: never sent for want of time (a bucket's reset past a call cut
// to the caller's deadline, Out of time.), the backoff, never sent, Discord's refusals by code
// (10014 a done delete), or ambiguous (the detached re-list decides).
func (p *PreparedChange) failed(ctx context.Context, before discord.Emoji, err error, cut bool) (Managed, Refusal) {
	m := p.m
	if cut && errors.Is(err, restlimit.ErrNotSent) {
		return Managed{}, refused(msgOutOfTime())
	}
	if until, ok := m.backoffFrom(ctx, err); ok {
		return Managed{}, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}
	}
	if errors.Is(err, restlimit.ErrNotSent) {
		return Managed{}, refused(msgNotChanged()) // never sent: the caller's time ran out
	}
	f := discorderr.Classify(err)
	switch {
	case f.Code == rest.JSONErrorCodeUnknownEmoji && p.c.Kind == ChangeDelete:
		return Managed{Emoji: before, Gone: true}, Refusal{}
	case f.Code == rest.JSONErrorCodeUnknownEmoji:
		m.forget(before.ID)
		return Managed{}, Refusal{Kind: NotFound, Msg: msgEmojiNotFound()}
	case f.Code == rest.JSONErrorCodeMissingAccess, f.Code == rest.JSONErrorCodeLackPermissionsToPerformAction:
		return Managed{}, refused(msgMissingManage())
	case f.Code == rest.JSONErrorCodeInvalidFormBody && p.c.Kind == ChangeRename:
		return Managed{}, refused(msgNameInvalid())
	case f.Code == rest.JSONErrorCodeInvalidFormBody && p.c.Kind == ChangeRoles:
		return Managed{}, refused(msgRolesRefused())
	}
	if f.Kind == discorderr.Refused {
		return Managed{}, refused(msgNotChanged())
	}
	// Ambiguous (a server error, the network, a timeout, a cancel, nothing readable): the
	// write may have landed. The re-list decides.
	m.log.WarnContext(ctx, "emoji change ambiguous", slog.String("change", string(p.c.Kind)),
		slog.Uint64("emoji", uint64(before.ID)), slog.Any("err", err))
	return p.relist(ctx, before)
}

// relist settles an ambiguous write: a delete is done when the emoji is gone, a rename when it
// shows the new name, a roles change when it shows the new set; else Not changed. It runs on ctx
// without its cancel, with its own relistTimeout, so a caller's cut deadline doesn't skip it.
func (p *PreparedChange) relist(ctx context.Context, before discord.Emoji) (Managed, Refusal) {
	m := p.m
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), relistTimeout)
	defer cancel()
	gen := m.writeGen()
	list, err := m.rest.GetEmojis(m.guild, rest.WithCtx(rctx))
	if err != nil {
		m.backoffFrom(rctx, err)
		m.log.WarnContext(rctx, "emoji change unconfirmed", slog.String("change", string(p.c.Kind)),
			slog.Uint64("emoji", uint64(before.ID)), slog.Any("err", err))
		return Managed{}, Refusal{Kind: Unavailable, Msg: msgDiscordUnavailable()} // it may be done
	}
	m.setList(list, gen)
	i := slices.IndexFunc(list, func(e discord.Emoji) bool { return e.ID == before.ID })
	switch {
	case p.c.Kind == ChangeDelete && i < 0:
		return Managed{Emoji: before}, Refusal{}
	case i < 0, p.c.Kind == ChangeDelete:
	case p.c.Kind == ChangeRename && list[i].Name == p.c.Name,
		p.c.Kind == ChangeRoles && sameRoles(list[i].Roles, p.c.Roles):
		return Managed{Emoji: list[i]}, Refusal{}
	}
	return Managed{}, refused(msgNotChanged())
}

// forget drops an emoji Discord no longer has (10014) from the slot cache.
func (m *Module) forget(id snowflake.ID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.slots.list = slices.DeleteFunc(slices.Clone(m.slots.list), func(e discord.Emoji) bool { return e.ID == id })
	m.slots.writes++
}

// changed records a change Discord made: the slot cache updated in place, the log line and,
// unless the emoji was already gone, the mod-log line.
func (m *Module) changed(ctx context.Context, p *PreparedChange, before discord.Emoji, out Managed) {
	m.mu.Lock()
	if !m.slots.at.IsZero() {
		list := slices.Clone(m.slots.list)
		i := slices.IndexFunc(list, func(e discord.Emoji) bool { return e.ID == before.ID })
		switch {
		case i < 0:
		case p.c.Kind == ChangeDelete:
			list = slices.Delete(list, i, i+1)
		default:
			list[i] = out.Emoji
		}
		m.slots.list = list
	}
	m.slots.writes++
	m.mu.Unlock()
	if out.Gone {
		return
	}
	m.log.InfoContext(ctx, "emoji changed", slog.String("change", string(p.c.Kind)), slog.String("name", before.Name),
		slog.Uint64("emoji", uint64(before.ID)), slog.Uint64("by", uint64(p.actor.ID)), slog.String("via", string(p.actor.Via)))
	ch := m.shared.Current().Logs.Mod
	if ch == 0 {
		return
	}
	pr := m.locales.ForServer()
	by, via := p.actor.ID.String(), string(p.actor.Via)
	var line core.Msg
	switch p.c.Kind {
	case ChangeRename:
		line = msgLogRenamed(mention(out.Emoji), discordfmt.EscapeInline(before.Name), discordfmt.EscapeInline(out.Emoji.Name), by, via)
	case ChangeRoles:
		roles := pr.Text(msgRolesEveryone())
		if len(out.Emoji.Roles) > 0 {
			mentions := make([]string, len(out.Emoji.Roles))
			for i, r := range out.Emoji.Roles {
				mentions[i] = "<@&" + r.String() + ">"
			}
			roles = strings.Join(mentions, pr.Text(msgListSep()))
		}
		line = msgLogRoles(mention(out.Emoji), roles, by, via)
	case ChangeDelete:
		line = msgLogDeleted(discordfmt.EscapeInline(before.Name), before.ID.String(), by, via)
	}
	m.posts.Enqueue(context.WithoutCancel(ctx), ch, logpost.Post{Content: pr.Text(line)})
}

// reason is the change's audit log reason, in the server's language, cut to Discord's 512.
func (p *PreparedChange) reason(before discord.Emoji) string {
	s := p.m.locales.ForServer().Text(msgManageReason(p.actor.Name, p.actor.ID.String(), string(p.actor.Via),
		string(p.c.Kind), before.Name, p.c.Name))
	if r := []rune(s); len(r) > maxReason {
		s = string(r[:maxReason])
	}
	return s
}

// changeOne runs one change as its own management operation: the slot, Prepare and Run.
func (m *Module) changeOne(ctx context.Context, a Actor, c Change) (Managed, Refusal) {
	s, ref := m.BeginManage()
	if ref.Kind != 0 {
		return Managed{}, ref
	}
	defer s.End()
	p, ref := s.PrepareManage(a, c)
	if ref.Kind != 0 {
		return Managed{}, ref
	}
	return p.Run(ctx)
}

// deleteOutcome is one emoji's delete in a batch.
type deleteOutcome struct {
	id   snowflake.ID
	name string // the emoji's, when deleted
	done bool
	msg  core.Msg
}

// deleteAll deletes ids one after another under one management operation (s), each its own
// Prepare and Run, its lock wait cut so the batch answers before ctx's deadline. The first 429
// stops the batch: that item answers Rate limited., the rest Not deleted.; a bucket's reset is
// waited for (bucketWait); once no room is left for a wait, the item and the rest answer Out of
// time. without waiting.
func (s *ManageSession) deleteAll(ctx context.Context, a Actor, ids []snowflake.ID) []deleteOutcome {
	out := make([]deleteOutcome, len(ids))
	var stopped core.Msg
	for i, id := range ids {
		out[i].id = id
		switch {
		case stopped.ID != "":
			out[i].msg = stopped
			continue
		case s.m.lockWaitFor(ctx) <= 0 || ctx.Err() != nil:
			stopped = msgOutOfTime()
			out[i].msg = stopped
			continue
		}
		p, ref := s.PrepareManage(a, Change{Kind: ChangeDelete, ID: id})
		var res Managed
		if ref.Kind == 0 {
			res, ref = p.Run(ctx)
		}
		if ref.Kind != 0 {
			out[i].msg = ref.Msg
			switch {
			case ref.Kind == Paused:
				// The page shows until when (the list's pausedUntil); a Discord timestamp would
				// show raw there.
				out[i].msg = msgRateLimited()
				stopped = msgNotDeleted()
			case ref.Msg.ID == msgOutOfTime().ID:
				stopped = ref.Msg
			}
			continue
		}
		out[i].done, out[i].name, out[i].msg = true, res.Emoji.Name, msgDeleted(res.Emoji.Name)
	}
	return out
}
