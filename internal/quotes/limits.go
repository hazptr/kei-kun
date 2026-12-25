package quotes

import (
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/reply"
)

const (
	// everyMember and everyChannel are the least times between two quotes by a member and in a channel.
	everyMember  = time.Minute
	everyChannel = 15 * time.Second
	// maxCooldowns bounds the cooldowns held, two a quote.
	maxCooldowns = 2000
)

// limits are the cooldowns of quoting: its own, and the one of all posts members have the bot make. In
// memory: a restart forgets them.
type limits struct {
	own    *reply.Cooldowns[snowflake.ID] // by member and by channel
	shared *posthere.Service
	now    func() time.Time
}

func newLimits(shared *posthere.Service, now func() time.Time) *limits {
	return &limits{own: reply.NewCooldowns[snowflake.ID](maxCooldowns), shared: shared, now: now}
}

// take starts the cooldowns for a quote i asks for; release gives them back. While one runs release is
// nil, and until is when it ends.
func (l *limits) take(i discord.Interaction) (release func(), until time.Time) {
	member, ch, now := i.User().ID, i.Channel().ID(), l.now()
	if !l.own.Allow(member, ch, now, everyMember) {
		return nil, l.ends(member, now)
	}
	freeMember := func() { l.own.Release(member, now, everyMember) }
	if !l.own.Allow(ch, ch, now, everyChannel) {
		freeMember()
		return nil, l.ends(ch, now)
	}
	free := func() {
		freeMember()
		l.own.Release(ch, now, everyChannel)
	}
	slot, until := l.shared.Start(i)
	if slot == nil {
		free()
		return nil, until
	}
	return func() {
		free()
		slot.Release()
	}, time.Time{}
}

// ends is when key's cooldown does; a member's from now when there was no room for one.
func (l *limits) ends(key snowflake.ID, now time.Time) time.Time {
	if t := l.own.Until(key, key); t.After(now) {
		return t
	}
	return now.Add(everyMember)
}
