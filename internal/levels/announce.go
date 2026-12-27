package levels

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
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

// Level-up announcements (ADR 0015 §16): a flush that landed hands its level-ups here; they are
// grouped by the channel they go to, one message per channel of at most announceLines lines,
// each pinging only its member, and queued on the announcement queue under the channel limit.
// A courtesy, never durable: whatever is dropped is counted, not retried.

const (
	// announceEvery is a channel's limit: one announcement per channel per 10 s.
	announceEvery = 10 * time.Second
	// announceLines bounds one message; the members past it are dropped and counted.
	announceLines = 10
	// maxLimited bounds the channel limit's map, maxPaused the paused channels: past either the
	// expired entries go, then the oldest (the pause ending soonest).
	maxLimited = 1000
	maxPaused  = 1000
	// pauseFor is how long a channel gets no announcement after Discord refused one for
	// permissions.
	pauseFor = time.Hour

	// The announcement queue (§16): one worker, 200 items of ~1 KiB, 10 s each, expiring after a
	// minute (an announcement later than that is stale).
	announceWorkers     = 1
	announceQueueSize   = 200
	announceQueueBytes  = 256 << 10
	announceTimeout     = 10 * time.Second
	announceBookkeeping = 5 * time.Second
	announceMaxAge      = time.Minute
	announceBacklog     = 100
	announceBacklogAge  = 30 * time.Second
	// routeAnnounce is the announcements' one route: CreateMessage.
	routeAnnounce actionq.Route = "announce"
)

// announceRoutes is every announcement's Item.Routes.
var announceRoutes = []actionq.Route{routeAnnounce} //nolint:gochecknoglobals // shared by every item, never written

// announceConfig is the announcement queue's configuration: paused by global and by
// failures as every queue is (ADR 0014 G3). No Report: a dropped announcement is counted, not noted.
func announceConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: announceWorkers, MaxItems: announceQueueSize, MaxBytes: announceQueueBytes, Timeout: announceTimeout,
		Bookkeeping: announceBookkeeping, BacklogDepth: announceBacklog, BacklogAge: announceBacklogAge,
		Global: global, MaxAge: announceMaxAge,
		Pause: actionq.DefaultPause(),
	}
}

// discordREST is what the module does on Discord.
type discordREST interface {
	roleREST
	GetUser(userID snowflake.ID, opts ...rest.RequestOpt) (*discord.User, error)
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// announceLimits are the channel limit and the channels paused for missing permissions, in
// memory: a restart forgets them.
type announceLimits struct {
	mu     sync.Mutex
	last   map[snowflake.ID]time.Time // each channel's last announcement
	paused map[snowflake.ID]time.Time // until when
}

func newAnnounceLimits() *announceLimits {
	return &announceLimits{last: map[snowflake.ID]time.Time{}, paused: map[snowflake.ID]time.Time{}}
}

// allow reports whether ch may get an announcement at now, and if so counts it.
func (l *announceLimits) allow(ch snowflake.ID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[ch]; ok && now.Sub(t) < announceEvery {
		return false
	}
	if _, ok := l.last[ch]; !ok && len(l.last) >= maxLimited {
		evict(l.last, func(t time.Time) bool { return now.Sub(t) >= announceEvery })
	}
	l.last[ch] = now
	return true
}

// pause stops announcements in ch for pauseFor from now.
func (l *announceLimits) pause(ch snowflake.ID, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.paused[ch]; !ok && len(l.paused) >= maxPaused {
		evict(l.paused, func(until time.Time) bool { return !now.Before(until) })
	}
	l.paused[ch] = now.Add(pauseFor)
}

// isPaused reports whether ch is paused at now.
func (l *announceLimits) isPaused(ch snowflake.ID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.paused[ch]
	return ok && now.Before(until)
}

// pausedChannels are the channels paused at now, in ID order; expired pauses are dropped.
func (l *announceLimits) pausedChannels(now time.Time) []snowflake.ID {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]snowflake.ID, 0, len(l.paused))
	for id, until := range l.paused {
		if now.Before(until) {
			out = append(out, id)
		} else {
			delete(l.paused, id)
		}
	}
	slices.Sort(out)
	return out
}

// evict deletes m's expired entries and, if none was, its earliest one, making room for one.
func evict(m map[snowflake.ID]time.Time, expired func(time.Time) bool) {
	var oldest snowflake.ID
	n := len(m)
	for id, t := range m {
		switch {
		case expired(t):
			delete(m, id)
		case oldest == 0 || t.Before(m[oldest]):
			oldest = id
		}
	}
	if len(m) == n && oldest != 0 {
		delete(m, oldest)
	}
}

// channelUps are the level-ups announced in one channel.
type channelUps struct {
	ch  snowflake.ID
	ups []levelUp
}

// announcing reports whether level-ups are announced.
func announcing(s *Settings) bool { return s.Announce == AnnounceHere || s.Announce == AnnounceChannel }

// announce announces ups, the level-ups of a flush that landed (§16): nothing while announce is
// off, and only the promotions with announce_levels roles (announcedOf); one message per channel, at
// most announceLines lines, under the channel limit, logged rather than queued in Shadow. It makes
// no Discord call and doesn't block.
func (m *Module) announce(ctx context.Context, ups []levelUp) {
	s := m.settings.Current()
	if !announcing(&s) {
		return
	}
	if ups = m.announcedOf(&s, ups); len(ups) == 0 {
		return
	}
	now := m.mono()
	for _, g := range byChannel(&s, ups) {
		m.announceIn(ctx, &s, g, now)
	}
}

// byChannel groups ups by the channel each is announced in, in channel order, each group in the
// order of ups: the award's channel in here mode, announce_channel in channel mode.
func byChannel(s *Settings, ups []levelUp) []channelUps {
	if s.Announce == AnnounceChannel {
		return []channelUps{{ch: s.AnnounceChannel, ups: ups}}
	}
	sorted := slices.Clone(ups)
	slices.SortStableFunc(sorted, func(a, b levelUp) int { return cmp.Compare(a.ch, b.ch) })
	var out []channelUps
	for _, u := range sorted {
		if n := len(out); n > 0 && out[n-1].ch == u.ch {
			out[n-1].ups = append(out[n-1].ups, u)
			continue
		}
		out = append(out, channelUps{ch: u.ch, ups: []levelUp{u}})
	}
	return out
}

// announceIn announces g: the lines past announceLines, a configured channel the cache lacks, a
// paused channel and a channel over its limit drop what they hold and count it; in Shadow
// the message is logged and counted; else it is queued, keyed by the channel.
func (m *Module) announceIn(ctx context.Context, s *Settings, g channelUps, now time.Time) {
	ups := g.ups
	if len(ups) > announceLines {
		m.announceDropped.Add(int64(len(ups) - announceLines))
		ups = ups[:announceLines]
	}
	n := int64(len(ups))
	if g.ch == 0 || (s.Announce == AnnounceChannel && !m.channelCached(g.ch)) || m.limits.isPaused(g.ch, now) ||
		!m.limits.allow(g.ch, now) {
		m.announceDropped.Add(n)
		return
	}
	if m.inShadow {
		m.wouldAnnounce.Add(n)
		m.log.InfoContext(ctx, "would announce", slog.Uint64("channel", uint64(g.ch)), slog.String("members", upsText(ups)))
		m.recordAnnouncement(ctx, g.ch, ups)
		return
	}
	mc := announcement(m.locales.ForServer().Text, s.AnnounceLevels, ups)
	m.queue.Enqueue(ctx, actionq.Item{
		Key:    g.ch,
		Name:   "announce",
		Routes: announceRoutes,
		Run:    func(ctx context.Context) error { return m.sendAnnouncement(ctx, s, g.ch, mc, n) },
		Drop: func() int {
			m.announceDropped.Add(n)
			return int(n)
		},
		Size: m.size(&mc),
	})
}

// recordAnnouncement keeps the announcement of ups in ch in the shadow log.
func (m *Module) recordAnnouncement(ctx context.Context, ch snowflake.ID, ups []levelUp) {
	e := shadowlog.Entry{Kind: shadowlog.KindLevelUp, Channel: ch}
	for _, u := range ups {
		e.Users, e.Detail.Levels = append(e.Users, u.user), append(e.Detail.Levels, u.level)
	}
	m.wouldLog.Record(ctx, e)
}

// upsText is ups as the shadow log lists them: user:level, space-separated.
func upsText(ups []levelUp) string {
	parts := make([]string, len(ups))
	for i, u := range ups {
		parts[i] = u.user.String() + ":" + strconv.Itoa(u.level)
	}
	return strings.Join(parts, " ")
}

// announcement is the message announcing ups, rendered by text (the server's printer): a line
// per member with their mention, which pings them and nobody else, and with levels roles the role of
// the reward passed.
func announcement(text func(core.Msg) string, levels AnnounceLevels, ups []levelUp) discord.MessageCreate {
	lines := make([]string, len(ups))
	users := make([]snowflake.ID, len(ups))
	for i, u := range ups {
		msg := msgAnnounce(discord.UserMention(u.user), u.level)
		if levels == AnnounceRoles {
			msg = msgAnnounceRole(discord.UserMention(u.user), u.level, discord.RoleMention(u.reward.role))
		}
		lines[i] = text(msg)
		users[i] = u.user
	}
	return discord.MessageCreate{
		Content:         strings.Join(lines, "\n"),
		AllowedMentions: &discord.AllowedMentions{Users: users},
	}
}

// channelCached reports whether the channel cache holds ch.
func (m *Module) channelCached(ch snowflake.ID) bool {
	_, ok := m.caches.Channel(ch)
	return ok
}

// sendAnnouncement sends mc, the announcement of n members queued under was for ch. Another
// announce (off included), announce_levels or (channel mode) announce_channel meanwhile, role changes off
// for a promotion, or ch paused, sends nothing.
// A refusal for missing access or permissions pauses ch for pauseFor; Unknown Channel marks it
// missing for health; both are logged and return nil. Every failure counts the members as dropped;
// any other is returned. The call is observed under routeAnnounce, which pauses the queue on
// transient failures.
func (m *Module) sendAnnouncement(ctx context.Context, was *Settings, ch snowflake.ID, mc discord.MessageCreate, n int64) error {
	s := m.settings.Current()
	if s.Announce != was.Announce || (s.Announce == AnnounceChannel && s.AnnounceChannel != ch) ||
		s.AnnounceLevels != was.AnnounceLevels || (s.AnnounceLevels == AnnounceRoles && m.rolesDropped(&s)) || m.limits.isPaused(ch, m.mono()) {
		m.announceDropped.Add(n)
		return nil
	}
	_, err := m.rest.CreateMessage(ch, mc, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeAnnounce, err)
	if err == nil {
		m.announced.Add(n)
		m.unknownChannel.CompareAndSwap(uint64(ch), 0)
		return nil
	}
	m.announceDropped.Add(n)
	switch {
	case discorderr.MissingPermissions(err):
		m.limits.pause(ch, m.mono())
		m.log.WarnContext(ctx, "announcements paused: missing permissions", slog.Uint64("channel", uint64(ch)),
			slog.Int("code", int(discorderr.Classify(err).Code)))
		return nil
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownChannel:
		m.unknownChannel.Store(uint64(ch))
		m.log.WarnContext(ctx, "announcement channel unknown", slog.Uint64("channel", uint64(ch)))
		return nil
	}
	return fmt.Errorf("send announcement in %d: %w", ch, err)
}

// announceHealth adds the announcements' part of health while they are on: those made and dropped,
// in Shadow those logged, and a problem while the channel of channel mode is missing (the cache
// lacks it or Discord answered Unknown Channel), per paused channel they still go to, and while
// there can be no promotion to announce.
func (m *Module) announceHealth(s *Settings, now time.Time, h *core.Health, since, shadow *core.Group) {
	since.Figures = append(since.Figures,
		core.Figure{Label: msgHealthAnnounced(), Value: core.Count(m.announced.Load())})
	if n := m.announceDropped.Load(); n > 0 {
		h.Headline(msgHealthAnnounceDropped(), core.Count(n))
	}
	if m.inShadow {
		shadow.Figures = append(shadow.Figures,
			core.Figure{Label: msgHealthWouldAnnounce(), Value: core.Count(m.wouldAnnounce.Load())})
	}
	if s.Announce == AnnounceChannel &&
		(!m.channelCached(s.AnnounceChannel) || m.unknownChannel.Load() == uint64(s.AnnounceChannel)) {
		h.Add(core.Problem{
			State: core.StateDegraded, Text: msgHealthNoChannel(), Fix: core.FixSetting("levels", "announce_channel"),
		})
	}
	m.promotionsHealth(s, h)
	var paused []core.Problem
	for _, ch := range m.limits.pausedChannels(now) {
		if s.Announce == AnnounceHere || ch == s.AnnounceChannel {
			paused = append(paused, core.Problem{
				State: core.StateDegraded, Subject: core.ChannelID(ch), Text: core.MsgHealthMissingPermissions(),
			})
		}
	}
	h.AddAll(paused)
}
