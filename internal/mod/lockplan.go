package mod

import (
	"cmp"
	"maps"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// What locking a channel changes, and how that is put back (ADR 0025 §7). Pure: the channel as
// Discord sent it goes in, the next change comes out. Every permission is looked at on its own and
// changed only from the state the plan expects, so both directions can be repeated from any point
// and what someone else changed meanwhile stays.

// lockPermissions are the four permissions a lock takes.
const lockPermissions = discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads |
	discord.PermissionCreatePublicThreads | discord.PermissionCreatePrivateThreads

// lockPlan is what a lock changes, in the order it does.
type lockPlan struct {
	// Thread: the thread's own locked flag, off before, and nothing else.
	Thread     bool              `json:"thread,omitempty"`
	Overwrites []overwriteChange `json:"overwrites,omitempty"`
}

// empty reports whether there is nothing to lock.
func (p lockPlan) empty() bool { return !p.Thread && len(p.Overwrites) == 0 }

// Whose overwrite a change is, in the order a lock makes them: those who keep writing come before
// @everyone loses it.
const (
	stepExempt   = 1
	stepBot      = 2
	stepEveryone = 3
	stepOthers   = 4
)

// overwriteChange is what a lock changes in one overwrite: the permissions that differ between
// Before and Set, and nothing else of it.
type overwriteChange struct {
	ID      snowflake.ID  `json:"id"`
	Step    int           `json:"step"`
	Existed bool          `json:"existed,omitempty"` // the channel had the overwrite
	Before  overwriteBits `json:"before"`
	Set     overwriteBits `json:"set"`
}

// overwriteBits are an overwrite's allowed and denied permissions; one in neither is neutral.
type overwriteBits struct {
	Allow discord.Permissions `json:"allow,omitempty"`
	Deny  discord.Permissions `json:"deny,omitempty"`
}

// of is b's part in p.
func (b overwriteBits) of(p discord.Permissions) overwriteBits {
	return overwriteBits{Allow: b.Allow & p, Deny: b.Deny & p}
}

// with is b with to's state for the permissions in p.
func (b overwriteBits) with(p discord.Permissions, to overwriteBits) overwriteBits {
	return overwriteBits{Allow: b.Allow&^p | to.Allow&p, Deny: b.Deny&^p | to.Deny&p}
}

// changed are the permissions c changes.
func (c overwriteChange) changed() discord.Permissions {
	return (c.Before.Allow ^ c.Set.Allow) | (c.Before.Deny ^ c.Set.Deny)
}

// member reports whether the overwrite is a member's, the bot's; the others are roles'.
func (c overwriteChange) member() bool { return c.Step == stepBot }

// overwriteKey names an overwrite in a channel.
type overwriteKey struct {
	id     snowflake.ID
	member bool
}

// overwritesOf are ch's overwrites.
func overwritesOf(ch discord.GuildChannel) map[overwriteKey]overwriteBits {
	out := map[overwriteKey]overwriteBits{}
	for _, o := range ch.PermissionOverwrites() {
		switch o := o.(type) {
		case discord.RolePermissionOverwrite:
			out[overwriteKey{id: o.RoleID}] = overwriteBits{Allow: o.Allow, Deny: o.Deny}
		case discord.MemberPermissionOverwrite:
			out[overwriteKey{id: o.UserID, member: true}] = overwriteBits{Allow: o.Allow, Deny: o.Deny}
		}
	}
	return out
}

// lockScene is what planning a lock looks at.
type lockScene struct {
	everyone snowflake.ID // @everyone, whose ID is the server's
	bot      snowflake.ID
	botRoles []snowflake.ID
	exempt   []snowflake.ID // the roles that keep writing
	// roles are the server's, with their server-wide permissions, @everyone among them.
	roles map[snowflake.ID]discord.Role
	// overwrites are the channel's.
	overwrites map[overwriteKey]overwriteBits
}

// permissions are a member's in the channel, by their roles besides @everyone, and by their own
// overwrite when they have an ID.
func (s lockScene) permissions(member snowflake.ID, roles ...snowflake.ID) discord.Permissions {
	p := s.roles[s.everyone].Permissions
	var byRole overwriteBits
	for _, r := range roles {
		p |= s.roles[r].Permissions
		o := s.overwrites[overwriteKey{id: r}]
		byRole.Allow |= o.Allow
		byRole.Deny |= o.Deny
	}
	if p.Has(discord.PermissionAdministrator) {
		return discord.PermissionsAll
	}
	layers := []overwriteBits{s.overwrites[overwriteKey{id: s.everyone}], byRole}
	if member != 0 {
		layers = append(layers, s.overwrites[overwriteKey{id: member, member: true}])
	}
	for _, o := range layers {
		p = p&^o.Deny | o.Allow
	}
	return p
}

// staffed reports whether someone keeps writing in a locked channel by a role: one of the exempt is
// the server's.
func (s lockScene) staffed() bool {
	return slices.ContainsFunc(s.exempt, func(id snowflake.ID) bool {
		_, ok := s.roles[id]
		return ok && id != s.everyone
	})
}

// administrator reports whether role, alone or with @everyone, passes every overwrite.
func (s lockScene) administrator(role snowflake.ID) bool {
	return (s.roles[role].Permissions | s.roles[s.everyone].Permissions).Has(discord.PermissionAdministrator)
}

// botsOwn reports whether role is the one Discord gave the bot, which nobody else has.
func (s lockScene) botsOwn(role snowflake.ID) bool {
	tags := s.roles[role].Tags
	return tags != nil && tags.BotID != nil && *tags.BotID == s.bot
}

// ofBot reports whether role is one Discord gave a bot, any.
func (s lockScene) ofBot(role snowflake.ID) bool {
	tags := s.roles[role].Tags
	return tags != nil && tags.BotID != nil
}

// byRoles is whether those a lock is for see the channel by some role, and which of the four
// permissions they have in it by some role, but for the roles skip names. The two may come from
// different roles, so each is looked for alone: a lock too many, when no one has both, is put back like
// any other.
func (s lockScene) byRoles(skip func(role snowflake.ID) bool) (sees bool, writes discord.Permissions) {
	for id := range s.roles {
		if slices.Contains(s.exempt, id) || s.administrator(id) || skip(id) {
			continue
		}
		var p discord.Permissions
		if id == s.everyone {
			p = s.permissions(0)
		} else {
			p = s.permissions(0, id)
		}
		sees = sees || p.Has(discord.PermissionViewChannel)
		writes |= p & lockPermissions
	}
	return sees, writes
}

// public reports whether a lockdown is for the channel: people who aren't staff see it and write in
// it by their roles. Members with an overwrite of their own and other bots don't make it one, so the
// log and staff channels they are let into are left alone.
func (s lockScene) public() bool {
	sees, writes := s.byRoles(s.ofBot)
	return sees && writes != 0
}

// open are the four permissions that those a lock is for have in the channel, by any role; none when
// nobody of them sees it, by a role or by an overwrite of their own.
func (s lockScene) open() discord.Permissions {
	sees, writes := s.byRoles(s.botsOwn)
	for k, o := range s.overwrites {
		sees = sees || k.member && k.id != s.bot && o.Allow.Has(discord.PermissionViewChannel)
	}
	if !sees {
		return 0
	}
	return writes
}

// plan is what locking the channel changes; empty when nobody it is for could write.
func (s lockScene) plan() lockPlan {
	open := s.open()
	if open == 0 {
		return lockPlan{}
	}
	var p lockPlan
	add := func(step int, id snowflake.ID, set func(before overwriteBits) (discord.Permissions, overwriteBits)) {
		c := overwriteChange{ID: id, Step: step}
		var before overwriteBits
		before, c.Existed = s.overwrites[overwriteKey{id: id, member: c.member()}]
		mask, to := set(before)
		if mask != 0 {
			c.Before, c.Set = before.of(mask), to.of(mask)
			p.Overwrites = append(p.Overwrites, c)
		}
	}
	// allowed is had, those of it not allowed by the overwrite itself yet.
	allowed := func(had discord.Permissions) func(overwriteBits) (discord.Permissions, overwriteBits) {
		return func(before overwriteBits) (discord.Permissions, overwriteBits) {
			mask := had & lockPermissions &^ before.Allow
			return mask, overwriteBits{Allow: mask}
		}
	}
	for _, id := range s.exempt {
		if _, ok := s.roles[id]; !ok || id == s.everyone || s.administrator(id) {
			continue
		}
		// Staff may see the channel and write by another role, which the lock takes it from. Whoever
		// can't see it gets nothing by this.
		add(stepExempt, id, allowed(s.permissions(0, id)|open))
	}
	if had := s.permissions(s.bot, s.botRoles...); !had.Has(discord.PermissionAdministrator) {
		add(stepBot, s.bot, allowed(had))
	}
	add(stepEveryone, s.everyone, func(before overwriteBits) (discord.Permissions, overwriteBits) {
		mask := lockPermissions &^ before.Deny
		return mask, overwriteBits{Deny: mask}
	})
	var others []snowflake.ID
	for k := range s.overwrites {
		if !k.member && k.id != s.everyone && !slices.Contains(s.exempt, k.id) {
			others = append(others, k.id)
		}
	}
	slices.Sort(others)
	for _, id := range others {
		add(stepOthers, id, func(before overwriteBits) (discord.Permissions, overwriteBits) {
			return before.Allow & lockPermissions, overwriteBits{}
		})
	}
	return p
}

// again is the plan to close the channel once more, which p locked and someone may have changed since:
// that of locking it as an unlock would leave it now, so taking it back gives the same. A permission
// that someone allowed since stays, unless it was allowed before the lock too.
func (s lockScene) again(p lockPlan) lockPlan {
	now := s.overwrites
	s.overwrites = p.lifted(now)
	was, changes := p.byKey(), s.plan().byKey()
	for key, c := range changes {
		// Allowed since: in neither of c's states then, so it is kept, both ways. One p didn't change
		// is no part of the plan either: set back by hand, it would look like the lock's own.
		since := now[key].Allow &^ c.Set.Allow &^ was[key].Before.Allow
		c.Before.Allow &^= since
		mine := ^(since &^ was[key].changed())
		c.Before, c.Set = c.Before.of(mine), c.Set.of(mine)
		changes[key] = c
	}
	for key, old := range was {
		have, exists := now[key]
		if !exists {
			continue
		}
		c, ok := changes[key]
		if !ok {
			c = overwriteChange{ID: old.ID, Step: old.Step, Existed: old.Existed}
		}
		left := old.changed() &^ c.changed() &^ (have.Allow ^ old.Set.Allow) &^ (have.Deny ^ old.Set.Deny)
		c.Before, c.Set = c.Before.with(left, old.Before), c.Set.with(left, old.Set)
		changes[key] = c
	}
	var out lockPlan
	for _, c := range changes {
		if c.changed() != 0 {
			out.Overwrites = append(out.Overwrites, c)
		}
	}
	slices.SortFunc(out.Overwrites, func(a, b overwriteChange) int { return cmp.Or(cmp.Compare(a.Step, b.Step), cmp.Compare(a.ID, b.ID)) })
	return out
}

// byKey are p's changes by their overwrite.
func (p lockPlan) byKey() map[overwriteKey]overwriteChange {
	out := make(map[overwriteKey]overwriteChange, len(p.Overwrites))
	for _, c := range p.Overwrites {
		out[overwriteKey{id: c.ID, member: c.member()}] = c
	}
	return out
}

// lifted are the overwrites have once p is taken back.
func (p lockPlan) lifted(have map[overwriteKey]overwriteBits) map[overwriteKey]overwriteBits {
	have = maps.Clone(have)
	for {
		w, more, _ := p.next(have, true)
		switch {
		case !more:
			return have
		case w.remove:
			delete(have, w.key)
		default:
			have[w.key] = w.to
		}
	}
}

// overwriteWrite is one change of a channel's overwrites on Discord: delete it, or give it bits.
type overwriteWrite struct {
	index  int // of the plan's change
	key    overwriteKey
	remove bool
	to     overwriteBits // the whole overwrite
}

// next is the first change of p the channel, whose overwrites are have, still needs: to lock it, or
// lift to put it back. Without one it is done, and kept is how many permissions someone else
// changed, which stay as they are.
func (p lockPlan) next(have map[overwriteKey]overwriteBits, lift bool) (w overwriteWrite, more bool, kept int) {
	for _, i := range p.order(lift) {
		c := p.Overwrites[i]
		key := overwriteKey{id: c.ID, member: c.member()}
		now, exists := have[key]
		if lift && !exists && c.Existed {
			continue // the role, or the overwrite, was deleted: it isn't made anew
		}
		to, changed, others := c.step(now, lift)
		kept += others
		remove := lift && exists && !c.Existed && to == overwriteBits{}
		if changed || remove {
			return overwriteWrite{index: i, key: key, remove: remove, to: to}, true, 0
		}
	}
	return overwriteWrite{}, false, kept
}

// without is p but for its change at index i.
func (p lockPlan) without(i int) lockPlan {
	p.Overwrites = slices.Delete(slices.Clone(p.Overwrites), i, i+1)
	return p
}

// order are the indexes of p's changes in the order they are made. Lifting goes back from the last
// step to the first, but for the bot's own, which is last, so staff and the bot write throughout.
func (p lockPlan) order(lift bool) []int {
	out := make([]int, 0, len(p.Overwrites))
	steps := []int{stepExempt, stepBot, stepEveryone, stepOthers}
	if lift {
		steps = []int{stepOthers, stepEveryone, stepExempt, stepBot}
	}
	for _, step := range steps {
		for i := range p.Overwrites {
			if p.Overwrites[i].Step == step {
				out = append(out, i)
			}
		}
	}
	return out
}

// step is the overwrite now with c made, or with lift taken back: each permission of c still in the
// state it leaves gets the other. changed is whether that is anything, kept how many are in neither.
func (c overwriteChange) step(now overwriteBits, lift bool) (to overwriteBits, changed bool, kept int) {
	from, set := c.Before, c.Set
	if lift {
		from, set = set, from
	}
	to = now
	for mask := c.changed(); mask != 0; mask &= mask - 1 {
		bit := mask & -mask
		switch now.of(bit) {
		case from.of(bit):
			to, changed = to.with(bit, set), true
		case set.of(bit):
		default:
			kept++
		}
	}
	return to, changed, kept
}
