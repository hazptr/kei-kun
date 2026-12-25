package binding

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/gwext"
)

// The bound server's members. A new gateway session leaves disgo's member cache as the lost one had
// it, and the member list read after it only adds and replaces, so whoever left in between would
// stay cached. The guard therefore makes every request itself (disgo's own chunking is off) and,
// once the list has arrived in full, drops the cached members who weren't in it and didn't join
// meanwhile. No event is dispatched for them: when they left isn't known.

const (
	// listTimeout is how long a list may bring nothing before it is given up and requested again.
	// Discord answers a second request within 30 s with a rate limit instead of a list, and disgo
	// waits for that one for good.
	listTimeout = 2 * time.Minute
	// dropStep is how many cached members are checked in one hold of mu, which the gateway loop
	// takes for each join and leave.
	dropStep = 500
	// listRetry is how long after a failed list the next is requested, doubled with each failure in a
	// row up to maxListRetry: one that can never be read shouldn't be sent in full every few minutes.
	listRetry    = time.Minute
	maxListRetry = time.Hour
	// listFailuresShown in a row are a problem in health. One alone isn't: Discord's rate limit after two
	// sessions in quick succession causes it.
	listFailuresShown = 2
)

// memberList is one request of the bound server's members, running on its own goroutine. The
// guard's mu guards it.
type memberList struct {
	// here is true for the members the list brought and those who joined since it was requested,
	// false for those who left since. nil once the list ended or was given up.
	here map[snowflake.ID]bool
	// heard is when the list was requested or last brought a member.
	heard time.Time
	// nonce is disgo's for the request, known once a member arrived. chunks are the indexes of the
	// parts that arrived, of count; twice is set when one came again. disgo then ends the list a part
	// early, and what comes after isn't cached.
	nonce  string
	chunks map[int]bool
	count  int
	twice  bool
}

// noteChunk notes c as arrived when it is one of l's.
func (l *memberList) noteChunk(c *gwext.GuildMembersChunk) {
	if c.Nonce == l.nonce && c.Index >= 0 && c.Index < c.Count {
		l.twice = l.twice || l.chunks[c.Index]
		l.chunks[c.Index], l.count = true, c.Count
	}
}

// MembersListed reports whether the member cache holds exactly the bound server's members: false
// from each new gateway session, join or outage until the member list has been read and the members
// who had left are dropped.
func (g *Guard) MembersListed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.listed
}

// giveUpList forgets the running list: its end drops nobody. The caller holds mu.
func (g *Guard) giveUpList() {
	g.listed = false
	if g.list != nil {
		g.list.here, g.list.chunks = nil, nil // disgo keeps an unanswered request, and with it the list
		g.list = nil
	}
}

// failList gives up the running list and makes another due after a wait. It returns the level to log
// the failure at: only the first in a row is a warning. The caller holds mu.
func (g *Guard) failList() slog.Level {
	g.giveUpList()
	g.membersDue = true
	wait := maxListRetry
	if g.listFailures < 6 { // 32 minutes; the next would be over the hour
		wait = listRetry << g.listFailures
	}
	g.listAfter = g.now().Add(wait)
	g.listFailures++
	if g.listFailures > 1 {
		return slog.LevelDebug
	}
	return slog.LevelWarn
}

// chunkArrived notes a part of a member list, before its members arrive.
func (g *Guard) chunkArrived(c *gwext.GuildMembersChunk) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.chunk = *c
	if g.list != nil && g.list.nonce != "" {
		g.list.noteChunk(c)
	}
}

// memberJoined notes a join of the bound server. It caches the member again: the drop may have
// taken an earlier membership of theirs for the one disgo has just cached.
func (g *Guard) memberJoined(guild snowflake.ID, m discord.Member) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.bound == 0 || guild != g.bound {
		return
	}
	g.caches.AddMember(m)
	if g.list != nil {
		g.list.here[m.User.ID] = true
	}
}

// memberLeft notes a leave of the bound server.
func (g *Guard) memberLeft(guild, user snowflake.ID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.list != nil && guild == g.bound {
		g.list.here[user] = false
	}
}

// memberArrived notes a member l brought, on the gateway loop right after disgo cached them. Who
// left since l was requested is taken out again.
func (g *Guard) memberArrived(l *memberList, guild, user snowflake.ID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.list != l {
		return
	}
	l.heard = g.now()
	if l.nonce == "" {
		l.nonce = g.chunk.Nonce
		l.noteChunk(&g.chunk)
	}
	if here, noted := l.here[user]; noted && !here {
		g.caches.RemoveMember(guild, user)
		return
	}
	l.here[user] = true
}

// requestMembers requests the bound server's member list when it is due and none runs. The request
// has its own goroutine, with ctx's values and no cancel or deadline: disgo closes a request's
// channel when it is cancelled, and closing it twice, when the last part arrives just then, would
// end the process. One that is never answered (its session was lost) keeps its goroutine, but not
// the members.
func (g *Guard) requestMembers(ctx context.Context) {
	g.mu.Lock()
	if !g.membersDue || g.list != nil || g.now().Before(g.listAfter) {
		g.mu.Unlock()
		return
	}
	g.membersDue = false
	l := &memberList{here: map[snowflake.ID]bool{}, chunks: map[int]bool{}, heard: g.now()}
	g.list = l
	guild := g.bound
	g.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	go func() {
		// Refusing each member keeps disgo from collecting them, and its gateway loop from waiting on us.
		_, err := g.chunker.RequestMembersWithFilter(ctx, guild, false, func(m discord.Member) bool {
			g.memberArrived(l, guild, m.User.ID)
			return false
		})
		if err != nil {
			g.mu.Lock()
			if g.list != l {
				g.mu.Unlock()
				return
			}
			level := g.failList()
			g.mu.Unlock()
			g.log.Log(ctx, level, "binding: request members failed", slog.Uint64("guild_id", uint64(guild)),
				slog.Any("err", err))
			return
		}
		g.dropGone(ctx, l, guild)
		g.poke() // a list due meanwhile is requested now
	}()
}

// spare is how many members a list may lack of the count the server has, which disgo keeps with each
// join and leave: the count can be a few off, and refusing the list for that would request it for ever.
// Members a list lacks are dropped though they are there, so it stays small: each new session brings a
// new count, so errors don't add up. None in a server so small that a few are a large share.
func spare(count int) int { return min(count/10, 5+count/5000) }

// checkList reports whether l has arrived in full: disgo ends a list by the number of its parts, so
// one sent twice hides one missing. If not, l has failed and nobody is dropped.
func (g *Guard) checkList(ctx context.Context, l *memberList, guild snowflake.ID) bool {
	self, _ := g.caches.SelfUser()
	server, cached := g.caches.Guild(guild)
	g.mu.Lock()
	if g.list != l {
		g.mu.Unlock()
		return false
	}
	members := 0
	for _, here := range l.here {
		if here {
			members++
		}
	}
	chunks, count, bot := len(l.chunks), l.count, l.here[self.ID]
	whole := count > 0 && chunks == count && !l.twice
	if cached && whole && bot && members >= server.MemberCount-spare(server.MemberCount) {
		g.mu.Unlock()
		return true
	}
	level := g.failList()
	g.mu.Unlock()
	g.log.Log(ctx, level, "binding: member list incomplete", slog.Int("members", members), slog.Int("member_count", server.MemberCount),
		slog.Int("parts", chunks), slog.Int("part_count", count), slog.Bool("self", bot))
	return false
}

// dropGone ends l, which disgo says has arrived: the cached members it lacks are dropped if it is
// complete. It stops where it is when l is given up meanwhile.
func (g *Guard) dropGone(ctx context.Context, l *memberList, guild snowflake.ID) {
	if !g.checkList(ctx, l, guild) {
		return
	}
	// The IDs first: mu isn't taken while the cache is locked, as memberJoined locks them the other way round.
	ids := make([]snowflake.ID, 0, g.caches.MembersLen(guild))
	for m := range g.caches.Members(guild) {
		ids = append(ids, m.User.ID)
	}
	dropped := 0
	for batch := range slices.Chunk(ids, dropStep) {
		n, ok := g.dropBatch(l, guild, batch)
		if !ok {
			return
		}
		dropped += n
	}
	g.mu.Lock()
	if g.list != l {
		g.mu.Unlock()
		return
	}
	g.giveUpList()
	g.listed = !g.membersDue
	g.listFailures, g.listAfter = 0, time.Time{}
	g.mu.Unlock()
	g.log.InfoContext(ctx, "binding: members read", slog.Int("cached", len(ids)-dropped), slog.Int("dropped", dropped))
}

// dropBatch drops those of ids who aren't here by l, and counts them; false when l was given up.
func (g *Guard) dropBatch(l *memberList, guild snowflake.ID, ids []snowflake.ID) (int, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.list != l {
		return 0, false
	}
	dropped := 0
	for _, id := range ids {
		if !l.here[id] {
			g.caches.RemoveMember(guild, id)
			dropped++
		}
	}
	return dropped, true
}

// retryList gives up a list that has brought nothing for listTimeout and makes another due.
func (g *Guard) retryList(ctx context.Context) {
	g.mu.Lock()
	if g.list == nil || g.now().Sub(g.list.heard) < listTimeout {
		g.mu.Unlock()
		return
	}
	level := g.failList()
	g.mu.Unlock()
	g.log.Log(ctx, level, "binding: members not received")
}
