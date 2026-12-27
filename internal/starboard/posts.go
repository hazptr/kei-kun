package starboard

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The posts that are up, in memory (ADR 0042 §5): what an edit, a deletion or a closed channel is looked up
// in. An event decides here what becomes of a post; the job then stores that, and only then is anything
// deleted on Discord.

// fate is what becomes of a post.
type fate uint8

const (
	stays        fate = iota
	comesOff          // it is to be deleted; its message can be posted again
	comesOffGood      // and it can't
	deletedStaff      // staff deleted it: its message is never posted again
	lostBoard         // it went with its starboard; its message can be posted in another
)

const (
	// maxEarly bounds the deletions kept until the posts are read, at the start.
	maxEarly = 10_000
	// maxStrays bounds the deletions remembered while a post has no ID yet.
	maxStrays = 1000
)

// standing is a message that is on the starboard, or considered for it.
type standing struct {
	channel, parent snowflake.ID // parent: a thread's channel, else 0
	starboard       snowflake.ID
	post            snowflake.ID // 0: being sent, or not known
	anyEmoji        bool         // any emoji counts, not only the star
	stored          bool         // it has a row; else it is only considered
	want            fate         // decided and not yet stored
}

// place is the channel whose settings the original's go by.
func (s *standing) place() snowflake.ID { return cmp.Or(s.parent, s.channel) }

// removal is a post to be deleted, which the table says too.
type removal struct {
	since, next time.Time // since: known; next: when to try
	fails       int
	running     bool
	earlier     bool // marked before this run, which may have tried
}

// deletion is one of a message, or of a channel or thread.
type deletion struct {
	id        snowflake.ID
	channel   snowflake.ID // a message's; 0: a channel's deletion
	isChannel bool
}

// posts holds them. It is safe for concurrent use.
type posts struct {
	mu     sync.Mutex
	loaded bool
	up     map[snowflake.ID]standing     // by message
	byPost map[snowflake.ID]snowflake.ID // the message of each post
	off    map[snowflake.ID]*removal     // by message, all of them in up
	wanted map[snowflake.ID]struct{}     // the messages whose fate isn't stored
	early  []deletion                    // before loaded
	// strays are messages deleted in a starboard while a post there had no ID yet: it may have been that one.
	strays  map[snowflake.ID]struct{}
	sending map[snowflake.ID]int // posts without an ID, by starboard
}

func newPosts() *posts {
	return &posts{
		up: map[snowflake.ID]standing{}, byPost: map[snowflake.ID]snowflake.ID{}, off: map[snowflake.ID]*removal{},
		wanted: map[snowflake.ID]struct{}{}, strays: map[snowflake.ID]struct{}{}, sending: map[snowflake.ID]int{},
	}
}

// load adds what the table lists, and applies the deletions that came before.
func (p *posts) load(list []listing, now time.Time) {
	p.mu.Lock()
	for _, l := range list {
		p.put(l.message, l.at)
		if l.removing {
			p.off[l.message] = &removal{since: now, next: now, earlier: true}
		}
	}
	early := p.early
	p.early, p.loaded = nil, true
	p.mu.Unlock()
	for _, d := range early {
		if d.isChannel {
			p.channelDeleted(d.id)
		} else {
			p.messagesDeleted(d.channel, []snowflake.ID{d.id})
		}
	}
}

// put sets message's standing. The caller holds mu.
func (p *posts) put(message snowflake.ID, s standing) {
	p.leave(message)
	p.up[message] = s
	switch {
	case s.post != 0:
		p.byPost[s.post] = message
	case s.stored:
		p.sending[s.starboard]++
	}
}

// leave takes message out of all but off. The caller holds mu.
func (p *posts) leave(message snowflake.ID) {
	s, ok := p.up[message]
	if !ok {
		return
	}
	delete(p.up, message)
	delete(p.byPost, s.post)
	if s.stored && s.post == 0 {
		p.sending[s.starboard]--
		if p.sending[s.starboard] <= 0 {
			delete(p.sending, s.starboard)
		}
		if len(p.sending) == 0 {
			clear(p.strays)
		}
	}
}

// watch notes that message is considered, to be posted as s says, so that its deletion from here on is known.
func (p *posts) watch(message snowflake.ID, s standing) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.put(message, s)
}

// unwatch ends watch for a message that got no row.
func (p *posts) unwatch(message snowflake.ID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.up[message]; ok && !s.stored {
		p.drop(message)
	}
}

// store notes that message has a row, before its post is sent. False when it was deleted meanwhile: it is not
// to be posted.
func (p *posts) store(message snowflake.ID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.up[message]
	if !ok || s.want != stays {
		return false
	}
	s.stored = true
	p.put(message, s)
	return true
}

// posted notes message's post, and reports whether that one was deleted already.
func (p *posts) posted(message, post snowflake.ID) (deleted bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.up[message]
	if !ok {
		return false
	}
	_, deleted = p.strays[post] // before put, which may forget them
	s.post = post
	p.put(message, s)
	return deleted
}

// forget ends message's time on the starboard.
func (p *posts) forget(message snowflake.ID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.drop(message)
}

func (p *posts) drop(message snowflake.ID) {
	p.leave(message)
	delete(p.off, message)
	delete(p.wanted, message)
}

// known reports whether the posts are read.
func (p *posts) known() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loaded
}

// get is message's standing; false when it isn't up, or its post is about to go.
func (p *posts) get(message snowflake.ID) (standing, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.up[message]
	return s, ok && s.want == stays && p.off[message] == nil
}

// isUp reports whether message is up, as get does.
func (p *posts) isUp(message snowflake.ID) bool {
	_, ok := p.get(message)
	return ok
}

// going reports whether message's post is still to be deleted.
func (p *posts) going(message snowflake.ID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.off[message] != nil || p.up[message].want != stays
}

// of is the message post is of; false when it is none of the starboard's.
func (p *posts) of(post snowflake.ID) (snowflake.ID, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	message, ok := p.byPost[post]
	return message, ok
}

// decide sets what becomes of message's post, and reports whether that is new. What was decided before
// stands, unless f is worse.
func (p *posts) decide(message snowflake.ID, f fate) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.decideLocked(message, f)
}

func (p *posts) decideLocked(message snowflake.ID, f fate) bool {
	s, ok := p.up[message]
	if ok && f == lostBoard && (s.want == comesOffGood || s.want == deletedStaff) {
		f = deletedStaff // gone and for good
	}
	if !ok || f <= s.want {
		return false
	}
	s.want = f
	p.up[message] = s
	if s.stored {
		p.wanted[message] = struct{}{}
	}
	return true
}

// messagesDeleted notes that ids were deleted in channel: originals, whose posts come off, or posts, which
// only staff delete but for those marked before. It returns how many were either.
func (p *posts) messagesDeleted(channel snowflake.ID, ids []snowflake.ID) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, id := range ids {
		if !p.loaded {
			if len(p.early) < maxEarly {
				p.early = append(p.early, deletion{id: id, channel: channel})
			}
			continue
		}
		if p.decideLocked(id, comesOff) {
			n++
			continue
		}
		if message, ok := p.byPost[id]; ok {
			if p.off[message] == nil && p.decideLocked(message, deletedStaff) {
				n++
			}
		} else if p.sending[channel] > 0 && len(p.strays) < maxStrays {
			p.strays[id] = struct{}{}
		}
	}
	return n
}

// channelDeleted notes that a channel or thread was deleted: with the originals in it, or as a starboard with
// its posts. It returns how many were concerned.
func (p *posts) channelDeleted(id snowflake.ID) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.loaded {
		if len(p.early) < maxEarly {
			p.early = append(p.early, deletion{id: id, isChannel: true})
		}
		return 0
	}
	n := 0
	for message, s := range p.up {
		f := stays
		switch id {
		case s.starboard:
			f = lostBoard
		case s.channel, s.parent:
			f = comesOff
		}
		if f != stays && p.decideLocked(message, f) {
			n++
		}
	}
	return n
}

// unstored are the messages whose fate the table doesn't have yet, by that.
func (p *posts) unstored() map[fate][]snowflake.ID {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[fate][]snowflake.ID{}
	for message := range p.wanted {
		f := p.up[message].want
		out[f] = append(out[f], message)
	}
	return out
}

// written notes that the table has f for messages. What was decided since is still to be stored.
func (p *posts) written(messages []snowflake.ID, f fate, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, message := range messages {
		s, ok := p.up[message]
		if !ok {
			continue
		}
		if f == comesOff || f == comesOffGood {
			p.setOff(message, now)
		}
		if s.want != f {
			continue
		}
		if f == deletedStaff || f == lostBoard {
			p.drop(message)
			continue
		}
		s.want = stays
		p.up[message] = s
		delete(p.wanted, message)
	}
}

func (p *posts) setOff(message snowflake.ID, now time.Time) {
	if p.off[message] == nil {
		p.off[message] = &removal{since: now, next: now}
	}
}

// marked adds the posts the table says are to be deleted: Delete data marks them there.
func (p *posts) marked(list []listing, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range list {
		if _, ok := p.up[l.message]; !ok {
			p.put(l.message, l.at)
		}
		p.setOff(l.message, now)
	}
}

// remove are the messages whose posts to delete now, the newest first, so many that at most maxRemovals are
// being deleted, and how long until the next is due. tried ends each.
func (p *posts) remove(now time.Time) ([]snowflake.ID, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	wait, most := time.Minute, maxRemovals
	var out []snowflake.ID
	for message, r := range p.off {
		switch {
		case r.running:
			most--
		case now.Before(r.next):
			wait = min(wait, r.next.Sub(now))
		default:
			out = append(out, message)
		}
	}
	slices.SortFunc(out, func(a, b snowflake.ID) int { return cmp.Compare(b, a) })
	out = out[:min(len(out), max(most, 0))] // the end of one wakes the job
	for _, message := range out {
		p.off[message].running = true
	}
	return out, wait
}

// tried ends an attempt to delete message's post, which is made again: it wasn't deleted.
func (p *posts) tried(message snowflake.ID, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.off[message]
	if r == nil {
		return
	}
	r.running = false
	r.next = now.Add(min(retryFirst<<min(r.fails, 10), restLong))
	r.fails++
}

// untried reports whether message's post wasn't tried to be deleted before the attempt that runs.
func (p *posts) untried(message snowflake.ID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.off[message]
	return r != nil && r.fails == 0 && !r.earlier
}

// spare ends an attempt at a post that isn't to be deleted after all.
func (p *posts) spare(message snowflake.ID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.off, message)
}

// oldest is since when the post waits that has waited longest to be deleted; zero for none.
func (p *posts) oldest() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out time.Time
	for _, r := range p.off {
		if out.IsZero() || r.since.Before(out) {
			out = r.since
		}
	}
	return out
}

// between is a starboard and a channel its posts are from.
type between struct{ starboard, place snowflake.ID }

// pairs are how many posts are up between each starboard and channel, those about to go aside.
func (p *posts) pairs() map[between]int {
	out := map[between]int{}
	p.each(func(_ snowflake.ID, s *standing) { out[between{s.starboard, s.place()}]++ })
	return out
}

// newest are the messages with a post is accepts, not one about to go, the newest post first.
func (p *posts) newest(is func(s *standing) bool) []snowflake.ID {
	type found struct{ message, post snowflake.ID }
	var list []found
	p.each(func(message snowflake.ID, s *standing) {
		if is(s) {
			list = append(list, found{message, s.post})
		}
	})
	slices.SortFunc(list, func(a, b found) int { return cmp.Compare(b.post, a.post) })
	out := make([]snowflake.ID, len(list))
	for i := range list {
		out[i] = list[i].message
	}
	return out
}

func (p *posts) each(fn func(message snowflake.ID, s *standing)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for message, s := range p.up {
		if s.post != 0 && s.want == stays && p.off[message] == nil {
			fn(message, &s)
		}
	}
}

// open are the messages whose post may have been sent: nothing says whether it was.
func (p *posts) open() map[snowflake.ID]snowflake.ID {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[snowflake.ID]snowflake.ID{}
	for message, s := range p.up {
		if s.post == 0 && p.off[message] == nil {
			out[message] = s.channel
		}
	}
	return out
}
