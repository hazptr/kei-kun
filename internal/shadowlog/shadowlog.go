// Package shadowlog is the shared shadow log (ADR 0031): what features would have done while they run
// in Shadow, the module's or a feature's own, stored for the dashboard. Features hand it entries through a
// Recorder; it writes them in batches off the event path, keeps 14 days of them and at most 5,000 of
// each feature, and is the dashboard's Shadow log section.
package shadowlog

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Name is the service's name and its capabilities' prefix.
const Name = "shadowlog"

// CapView reads the log: members' messages among it.
const CapView core.CapID = "shadowlog.view"

// Capabilities are the service's capabilities.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapView, Label: msgCapView(), Help: msgCapViewHelp(),
		Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}}, Sensitive: true,
	}}
}

const (
	// Retention is how long an entry is kept.
	Retention = 14 * 24 * time.Hour
	// MaxPerModule is how many entries of a module are kept.
	MaxPerModule = 5000

	// maxWaiting bounds a module's entries waiting to be written: a role sync of every member fills
	// its own share only. An entry is at most ~4 KiB, mostly under 1.
	maxWaiting = 500
	// batchSize is how many entries one statement writes.
	batchSize = 250
	// writeEvery is how long an entry waits at most, wakeAt how many waiting are written at once.
	writeEvery   = 2 * time.Second
	wakeAt       = 50
	writeTimeout = 10 * time.Second
	trimEvery    = 10 * time.Minute
	// warnEvery is how often drops are logged, and how long health shows the last one.
	warnEvery = time.Minute
)

// guildCache is what the service reads of the server (the client's Caches).
type guildCache interface {
	pickers.ChannelCache
	Role(guildID, roleID snowflake.ID) (discord.Role, bool)
}

// peopleResolver names the members of a page (people.Resolver). It may wait on Discord for up to its
// budget: the section calls it from requests only.
type peopleResolver interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// locales picks the printer of a request (i18n.Locales).
type locales interface {
	ForRequest(r *http.Request) *i18n.Printer
}

// FeatureInfo is a feature that has a Shadow mode, for the page's filter and links.
type FeatureInfo struct {
	Name  string
	Label core.Msg
	Group string // its settings group; "" for none
}

// Deps are the service's dependencies. Without the dashboard, People, Locales and Features go unused.
type Deps struct {
	Pool     *pgxpool.Pool
	GuildID  snowflake.ID
	Caches   guildCache
	People   peopleResolver
	Locales  locales
	Features []FeatureInfo
	Now      func() time.Time
	Log      *slog.Logger
}

// Service is the shadow log.
type Service struct {
	d    Deps
	log  *slog.Logger
	wake chan struct{}
	// writing holds one token: whoever writes the waiting entries.
	writing chan struct{}

	mu       sync.Mutex
	waiting  []row          // oldest first
	share    map[string]int // of waiting, by module
	dropped  map[string]int64
	total    int64 // of dropped
	unlogged int64
	lastDrop time.Time
	loggedAt time.Time
	failed   bool // the last write
	// del are the deleted messages, delChannels the deleted threads and channels.
	del, delChannels deletions
	// lostDeletes counts those of both whose stored entries kept their text.
	lostDeletes int64
}

var (
	_ core.Worker     = (*Service)(nil)
	_ core.Reporter   = (*Service)(nil)
	_ core.Listener   = (*Service)(nil)
	_ core.Limited    = (*Service)(nil)
	_ core.Capable    = (*Service)(nil)
	_ webapi.Provider = (*Service)(nil)
)

// New returns the service.
func New(d Deps) *Service {
	return &Service{
		d: d, log: d.Log.With(slog.String("module", Name)), wake: make(chan struct{}, 1), writing: make(chan struct{}, 1),
		share: map[string]int{}, dropped: map[string]int64{}, del: deletions{gone: map[int64]struct{}{}}, delChannels: deletions{gone: map[int64]struct{}{}},
	}
}

// Name implements core.Module.
func (*Service) Name() string { return Name }

// Capabilities implements core.Capable.
func (*Service) Capabilities() []core.Capability { return Capabilities() }

// Recorder takes one module's entries.
type Recorder struct {
	s      *Service
	module string
}

// For is module's recorder.
func (s *Service) For(module string) *Recorder { return &Recorder{s: s, module: module} }

// Record keeps e: the module would have done it now. It never waits (memory and the gateway caches
// only), so it may be called on the event path; past maxWaiting of the module e is dropped and counted.
// What a member wrote, and an answer that may repeat it, is kept only where @everyone can read.
func (r *Recorder) Record(ctx context.Context, e Entry) {
	s := r.s
	w := row{
		Module: r.module, Kind: e.Kind, At: s.d.Now(), Channel: nullID(e.Channel), Message: nullID(e.Message),
		Users: make([]int64, 0, min(len(e.Users), maxList)),
	}
	for _, id := range first(e.Users) {
		if id != 0 {
			w.Users = append(w.Users, db.ID64(id))
		}
	}
	public := false
	if e.Channel != 0 {
		w.Place = w.Channel // of one the cache lacks: owner and Administrators only
		if ch, ok := s.d.Caches.Channel(e.Channel); ok {
			// As a member without roles: the guild's ID is no user's, so neither the owner's.
			public = pickers.Reads(s.d.Caches, s.d.GuildID, webapi.Viewer{UserID: s.d.GuildID})(ch)
			if p := ch.ParentID(); core.IsThread(ch.Type()) && p != nil {
				w.Place, w.PrivateThread = nullID(*p), ch.Type() == discord.ChannelTypeGuildPrivateThread
			}
		}
	}
	private := e.Message != 0 && !public
	w.Detail = e.Detail.bounded(private)
	if !private {
		w.Content = clean(e.Content, maxText)
	}
	s.add(ctx, &w)
}

func nullID(id snowflake.ID) *int64 {
	if id == 0 {
		return nil
	}
	return new(db.ID64(id))
}

func (s *Service) add(ctx context.Context, w *row) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.share[w.Module] >= maxWaiting {
		s.dropped[w.Module]++
		s.total++
		s.unlogged++
		s.lastDrop = w.At
		if w.At.Sub(s.loggedAt) >= warnEvery {
			s.log.WarnContext(ctx, "shadow log entries dropped", slog.Int64("dropped", s.unlogged), slog.String("of", w.Module))
			s.unlogged, s.loggedAt = 0, w.At
		}
		return
	}
	if s.isGone(w) {
		w.blank()
	}
	s.share[w.Module]++
	s.waiting = append(s.waiting, *w)
	if len(s.waiting) >= wakeAt {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// Jobs implements core.Worker: the writer, and the trim.
func (s *Service) Jobs() []core.Job {
	return []core.Job{
		{Name: "write", Run: s.writeJob},
		core.Every("trim", func() time.Duration { return trimEvery }, s.trim),
	}
}

// writeJob writes what waits every writeEvery, sooner when woken. A failed write is returned, so the
// host tries again with backoff; the entries wait.
func (s *Service) writeJob(ctx context.Context) error {
	t := time.NewTicker(writeEvery)
	defer t.Stop()
	for {
		if err := s.write(ctx); err != nil {
			if ctx.Err() != nil {
				return nil // stopping: Close writes them
			}
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.wake:
		case <-t.C:
		}
	}
}

// write blanks the stored entries of deleted messages and stores what waits, oldest first, until neither
// is left. In turns: a message deleted while its entry is being stored is blanked in the next.
func (s *Service) write(ctx context.Context) error {
	select {
	case s.writing <- struct{}{}:
		defer func() { <-s.writing }()
	case <-ctx.Done():
		return fmt.Errorf("write shadow log: %w", ctx.Err())
	}
	for {
		s.mu.Lock()
		gone, channels := slices.Clone(s.del.blank), slices.Clone(s.delChannels.blank)
		batch := slices.Clone(s.waiting[:min(len(s.waiting), batchSize)])
		s.mu.Unlock()
		if len(gone)+len(channels)+len(batch) == 0 {
			return nil
		}
		err := s.store(ctx, gone, channels, batch)
		s.mu.Lock()
		s.failed = err != nil
		if err == nil {
			s.del.blank = slices.Delete(s.del.blank, 0, len(gone))
			s.delChannels.blank = slices.Delete(s.delChannels.blank, 0, len(channels))
			s.waiting = slices.Delete(s.waiting, 0, len(batch))
			for i := range batch {
				s.share[batch[i].Module]--
			}
		}
		s.mu.Unlock()
		if err != nil {
			return err
		}
	}
}

// store blanks the stored entries of the messages gone and of the channels gone, then stores batch.
func (s *Service) store(ctx context.Context, gone, channels []int64, batch []row) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if err := blankRows(ctx, s.d.Pool, gone, channels); err != nil {
		return err
	}
	if len(batch) == 0 {
		return nil
	}
	return insertRows(ctx, s.d.Pool, s.d.GuildID, batch)
}

// trim deletes the entries past Retention and past MaxPerModule.
func (s *Service) trim(ctx context.Context) error {
	n, err := trimRows(ctx, s.d.Pool, s.d.GuildID, s.d.Now().Add(-Retention), MaxPerModule)
	if err != nil {
		return err
	}
	if n > 0 {
		s.log.DebugContext(ctx, "shadow log trimmed", slog.Int64("entries", n))
	}
	return nil
}

// Settle writes what waits, so that a member's entries can be deleted with none left to be written after.
func (s *Service) Settle(ctx context.Context) error { return s.write(ctx) }

// Close writes what still waits, within ctx: after the host has stopped, as the modules' queues record
// while they drain. What is left is lost, and the error says how much.
func (s *Service) Close(ctx context.Context) error {
	if err := s.write(ctx); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return fmt.Errorf("%d entries lost: %w", len(s.waiting), err)
	}
	return nil
}

// Health implements core.Reporter: the entries waiting and dropped, by module those dropped; a problem
// for a minute after a drop and while writing fails.
func (s *Service) Health(context.Context) core.Health {
	s.mu.Lock()
	defer s.mu.Unlock()
	var h core.Health
	q := core.QueueHealth{Label: msgHealthEntries(), Waiting: len(s.waiting), Dropped: s.total}
	if len(s.waiting) > 0 {
		q.OldestAt = s.waiting[0].At
	}
	h.Queues = append(h.Queues, q, core.QueueHealth{Label: msgHealthDeletes(), Waiting: len(s.del.blank) + len(s.delChannels.blank), Dropped: s.lostDeletes})
	lost := core.Group{Title: msgHealthDropped()}
	for _, f := range s.d.Features {
		if n := s.dropped[f.Name]; n > 0 {
			lost.Figures = append(lost.Figures, core.Figure{Label: f.Label, Value: core.Count(n)})
		}
	}
	if len(lost.Figures) > 0 {
		h.Groups = append(h.Groups, lost)
	}
	if s.failed {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthFailed()})
	}
	if !s.lastDrop.IsZero() && s.d.Now().Sub(s.lastDrop) < warnEvery {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthDropping()})
	}
	return h
}
