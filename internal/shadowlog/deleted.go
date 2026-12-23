package shadowlog

import (
	"context"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/gwext"
)

const (
	// maxDeleted bounds the deleted messages held, those to blank in the table and those remembered, and
	// as many threads and channels.
	maxDeleted = 10_000
	// rememberFor is how long a deleted message is remembered for entries still to come: a feature may
	// answer it later than its delete arrives (an image takes up to a minute to read).
	rememberFor = 5 * time.Minute
	// eventBytes bounds the events waiting for the service: its handlers take memory only.
	eventBytes = 4 << 20
)

// deletions are the messages, or the threads and channels, deleted in Discord lately. The two are kept
// apart: a thread has the ID of the message it was started from.
type deletions struct {
	blank []int64            // whose stored entries are still to be blanked
	gone  map[int64]struct{} // those remembered
	order []goneAt           // of gone, oldest first
}

type goneAt struct {
	id int64
	at time.Time
}

// remember keeps id as deleted at now, and forgets the oldest past rememberFor and maxDeleted.
func (d *deletions) remember(id int64, now time.Time) {
	if _, ok := d.gone[id]; ok {
		return
	}
	d.gone[id] = struct{}{}
	d.order = append(d.order, goneAt{id: id, at: now})
	n := 0
	for n < len(d.order) && (len(d.order)-n > maxDeleted || now.Sub(d.order[n].at) >= rememberFor) {
		delete(d.gone, d.order[n].id)
		n++
	}
	d.order = d.order[n:]
}

// add keeps ids as deleted at now, and reports how many past maxDeleted won't be blanked in the table.
func (d *deletions) add(ids []snowflake.ID, now time.Time) (lost int) {
	for _, sf := range ids {
		id := db.ID64(sf)
		d.remember(id, now)
		if len(d.blank) < maxDeleted {
			d.blank = append(d.blank, id)
		} else {
			lost++
		}
	}
	return lost
}

// has reports whether id was deleted lately.
func (d *deletions) has(id *int64) bool {
	if id == nil {
		return false
	}
	_, ok := d.gone[*id]
	return ok
}

// isGone reports whether the message that led to w was deleted lately, alone or with its thread or
// channel. An entry no message led to has the bot's own words.
func (s *Service) isGone(w *row) bool {
	return w.Message != nil && (s.del.has(w.Message) || s.delChannels.has(w.Channel))
}

// blank takes out what the deleted message said, and the answer, which may repeat it.
func (w *row) blank() {
	w.Content, w.Detail.Text, w.Detail.Deleted = "", "", true
}

// Listen implements core.Listener: a message deleted in Discord, alone or with
// its thread or channel, loses its text here too. No delete comes for the messages of a deleted thread.
func (s *Service) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID }, s.onDelete)
	core.On(subs, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.ChannelID }, s.onBulkDelete)
	core.On(subs, func(e *events.ThreadDelete) snowflake.ID { return e.ThreadID }, s.onThreadDelete)
	core.On(subs, func(e *events.GuildChannelDelete) snowflake.ID { return e.ChannelID }, s.onChannelDelete)
}

// Limits implements core.Limited.
func (*Service) Limits() core.Limits { return core.Limits{QueueBytes: eventBytes} }

func (s *Service) onDelete(ctx context.Context, e *events.GuildMessageDelete) error {
	s.deleted(ctx, &s.del, []snowflake.ID{e.MessageID})
	return nil
}

func (s *Service) onBulkDelete(ctx context.Context, e *gwext.GuildMessageDeleteBulk) error {
	s.deleted(ctx, &s.del, e.MessageIDs)
	return nil
}

func (s *Service) onThreadDelete(ctx context.Context, e *events.ThreadDelete) error {
	s.deleted(ctx, &s.delChannels, []snowflake.ID{e.ThreadID})
	return nil
}

func (s *Service) onChannelDelete(ctx context.Context, e *events.GuildChannelDelete) error {
	s.deleted(ctx, &s.delChannels, []snowflake.ID{e.ChannelID})
	return nil
}

// deleted keeps ids in d, one of the service's, blanks their waiting entries at once and leaves the stored
// ones to the writer, which blanks all of a turn's in one statement. An entry recorded later finds its
// message gone.
func (s *Service) deleted(ctx context.Context, d *deletions, ids []snowflake.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.d.Now()
	if lost := d.add(ids, now); lost > 0 {
		s.lostDeletes += int64(lost)
		s.lastDrop = now
		s.log.WarnContext(ctx, "deletes not blanked in the shadow log", slog.Int("deletes", lost))
	}
	for i := range s.waiting {
		if s.isGone(&s.waiting[i]) {
			s.waiting[i].blank()
		}
	}
}
