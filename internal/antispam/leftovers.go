package antispam

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// A honeypot ban deletes the member's messages, but Discord sometimes leaves the latest ones up or
// lets one arrive after it. So their messages are noted from the honeypot message on, a delete event
// takes its message off the list, and what is still on it when the ban's claim ends (recentFor) is
// deleted. A message that arrives after the ban is deleted at once.

const (
	// maxLeftovers is the most messages noted for one member: the latest, as those are what stays up.
	maxLeftovers = 100
	// leftoverTick is how often the job looks for lists that are due.
	leftoverTick = 5 * time.Second
)

// honeypotBan is a ban that worked and deleted messages.
type honeypotBan struct {
	hit  time.Time     // when the honeypot message was sent, on Discord's clock
	at   time.Time     // when the ban was done
	span time.Duration // how far back it deleted messages; above 0
}

// covers reports whether the ban was to delete message id of a member who joined at joined (nil:
// unknown, so not since): not one from before its span, nor one sent since they joined again (after a
// softban, or an unban by hand).
func (b honeypotBan) covers(id snowflake.ID, joined *time.Time) bool {
	sent := id.Time()
	if sent.Before(b.at.Add(-b.span)) {
		return false
	}
	return joined == nil || !joined.After(b.hit) || sent.Before(*joined)
}

// leftover is what a member's honeypot action may leave up. It belongs to the action's claim and is
// gone with it, unless the action banned them.
type leftover struct {
	hit  time.Time
	who  sender       // as the ban found them; set with ban
	ban  *honeypotBan // nil until the ban worked; never changed then
	msgs []MessageRef // in arrival order, at most maxLeftovers
}

// add notes ref, forgetting the oldest message at maxLeftovers.
func (l *leftover) add(ref MessageRef) {
	if len(l.msgs) == maxLeftovers {
		l.msgs = slices.Delete(l.msgs, 0, 1)
	}
	l.msgs = append(l.msgs, ref)
}

// watch starts the list of user's honeypot claim token, made for the message hit: what d holds of
// theirs, and hit. observe adds what comes until the ban.
func (r *recent) watch(d *Detector, user snowflake.ID, token uint64, hit MessageRef) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, c := r.find(user, token)
	if c == nil {
		return
	}
	msgs := append(d.messages(user), hit)
	msgs = msgs[max(len(msgs)-maxLeftovers, 0):]
	c.left = &leftover{hit: hit.MessageID.Time(), msgs: slices.Clone(msgs)}
}

// banned marks the action of who's honeypot claim token as a ban done at now that deleted messages back
// to span. Without it, or with span 0, the list is dropped with the claim.
func (r *recent) banned(who sender, token uint64, now time.Time, span time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, c := r.find(who.User.ID, token); c != nil && c.left != nil && span > 0 {
		c.left.who, c.left.ban = who, &honeypotBan{hit: c.left.hit, at: now, span: span}
	}
}

// noteLeft returns the ban of p's author at now if it covers p. Before their waiting ban p goes on
// the list instead. r.mu must be held.
func (r *recent) noteLeft(p Post, now time.Time) *honeypotBan {
	u := r.users[p.UserID]
	if u == nil || u.honeypot.left == nil || !u.honeypot.held(now) {
		return nil
	}
	l := u.honeypot.left
	switch {
	case l.ban == nil && u.honeypot.pending:
		l.add(MessageRef{ChannelID: p.ChannelID, MessageID: p.MessageID})
	case l.ban != nil && l.ban.covers(p.MessageID, p.Joined):
		return l.ban
	}
	return nil
}

// deleted takes the messages ids off the lists. It looks through all of them: outside a raid there
// are none.
func (r *recent) deleted(ids ...snowflake.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.users {
		if l := u.honeypot.left; l != nil {
			l.msgs = slices.DeleteFunc(l.msgs, func(m MessageRef) bool { return slices.Contains(ids, m.MessageID) })
		}
	}
}

// takeDue returns the lists of the bans whose claim has ended by now, each once.
func (r *recent) takeDue(now time.Time) []leftover {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expire(now)
	due := r.due
	r.due = nil
	return due
}

// leftoverJob deletes what the bans left up once it is due, looking every s.leftTick.
func (s *Module) leftoverJob() core.Job {
	return core.Every("leftovers", func() time.Duration { return s.leftTick }, func(ctx context.Context) error {
		s.deleteLeftovers(ctx)
		return nil
	})
}

// deleteLeftovers queues the deletes of what is still up of the bans that are due.
func (s *Module) deleteLeftovers(ctx context.Context) {
	due := s.recent.takeDue(s.now())
	for i := range due {
		l := &due[i]
		s.log.InfoContext(ctx, "messages left after the ban", slog.Uint64("user", uint64(l.who.User.ID)),
			slog.Int("messages", len(l.msgs)))
		s.queueLeftovers(ctx, l.who, l.ban, l.msgs...)
	}
}

// afterBan deletes ref, a message of who's that came after their ban.
func (s *Module) afterBan(ctx context.Context, who sender, ban *honeypotBan, ref MessageRef) {
	s.log.InfoContext(ctx, "message after the ban", slog.Uint64("user", uint64(who.User.ID)),
		slog.Uint64("message", uint64(ref.MessageID)))
	s.queueLeftovers(ctx, who, ban, ref)
}

func (s *Module) queueLeftovers(ctx context.Context, who sender, ban *honeypotBan, refs ...MessageRef) {
	ds := make([]pendingDelete, len(refs))
	for i, ref := range refs {
		ds[i] = pendingDelete{
			guildID: s.guildID, who: who, msg: discord.Message{ID: ref.MessageID, ChannelID: ref.ChannelID}, reason: honeypotReason,
			ban: ban, what: fmt.Sprintf("honeypot leftover of %d", who.User.ID),
		}
	}
	s.queueDelete(ctx, who.User.ID, ds...)
}

// stillLeft reports whether d, a leftover of who's, is still to be deleted: the ban covers it, as far
// back as the settings now say too.
func stillLeft(cfg Settings, d *pendingDelete, who sender) bool {
	ban := *d.ban
	ban.span = min(ban.span, cfg.HoneypotDeleteSpan)
	return ban.span > 0 && ban.covers(d.msg.ID, who.joined())
}
