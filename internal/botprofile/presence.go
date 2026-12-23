package botprofile

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"

	"github.com/hazptr/kei-kun/internal/core"
)

const (
	// presenceEvery spaces the updates: Discord takes 5 in 20 s. A change within it waits, and
	// only the last one is sent.
	presenceEvery = 5 * time.Second
	// sendTimeout bounds one update's wait for the gateway's own rate limit.
	sendTimeout = 5 * time.Second
)

// sender sends a gateway command (the client's Gateway). disgo's Client.SetPresence isn't used: it
// changes the presence the next identify sends in place, unguarded, and keeps the last activity
// when none is given.
type sender interface {
	Send(ctx context.Context, op gateway.Opcode, d gateway.MessageData) error
}

// Presence is the bot's online status and activity on the gateway. Every identify carries the
// settings of that moment; a change after it goes out as an update (Module's job), as does the
// last update again after a resume, which may have lost it. It is built before the client, whose
// gateway takes GatewayOpts and whose listeners include it. Create it with NewPresence.
type Presence struct {
	// identify is the presence disgo's identify sends. disgo reads it, and the hook writes it,
	// holding the connection's lock.
	identify *gateway.MessageDataPresenceUpdate

	mu       sync.Mutex
	settings core.Source[core.Shared]
	// sent is what the session has; nil: unknown, or not what is set.
	sent *profile
	// session counts identifies, updated is whether an update was sent since the last one.
	session int
	updated bool
	next    time.Time // the earliest next update
}

// profile is the settings a presence is made of.
type profile struct {
	online core.BotPresence
	status core.BotStatusType
	text   string
}

var _ bot.EventListener = (*Presence)(nil)

// NewPresence returns the presence, Online with no status until New gives it the settings.
func NewPresence() *Presence {
	return &Presence{settings: core.Fixed(core.Shared{})}
}

// GatewayOpts make the gateway send the presence with each identify. The hook is an identify rate
// limiter around logins: disgo waits for it before every connection that will identify, and before
// no other.
func (p *Presence) GatewayOpts(logins gateway.IdentifyRateLimiter) []gateway.ConfigOpt {
	return []gateway.ConfigOpt{
		gateway.WithPresenceOpts(func(d *gateway.MessageDataPresenceUpdate) { p.identify = d }),
		gateway.WithIdentifyRateLimiter(identifyHook{logins, p}),
	}
}

type identifyHook struct {
	gateway.IdentifyRateLimiter
	p *Presence
}

// Wait waits for the limiter, then sets the presence the identify is about to send.
func (h identifyHook) Wait(ctx context.Context, shard int) error {
	if err := h.IdentifyRateLimiter.Wait(ctx, shard); err != nil {
		return err //nolint:wrapcheck // disgo reads it
	}
	p := h.p
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.current()
	*p.identify = now.message()
	p.sent, p.updated = &now, false
	p.session++
	return nil
}

// OnEvent implements bot.EventListener: after a resume the session keeps its presence, but an
// update written to the lost connection may not have arrived, so it is sent once more.
func (p *Presence) OnEvent(e bot.Event) {
	if _, ok := e.(*events.Resumed); !ok {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.updated {
		p.sent = nil
	}
}

func (p *Presence) follow(s core.Source[core.Shared]) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.settings = s
}

// current is the profile set now, without the text no status uses; without settings, the defaults.
// The caller holds mu.
func (p *Presence) current() profile {
	s := p.settings.Current().Bot
	s.Presence = cmp.Or(s.Presence, core.BotOnline)
	s.StatusType = cmp.Or(s.StatusType, core.BotStatusNone)
	if s.StatusType == core.BotStatusNone {
		s.StatusText = ""
	}
	return profile{online: s.Presence, status: s.StatusType, text: s.StatusText}
}

// message is the profile as the gateway takes it. No activity is an empty list, never null.
func (f profile) message() gateway.MessageDataPresenceUpdate {
	d := gateway.MessageDataPresenceUpdate{Status: discord.OnlineStatusOnline, Activities: []discord.Activity{}}
	switch f.online {
	case core.BotIdle:
		d.Status = discord.OnlineStatusIdle
	case core.BotDND:
		d.Status = discord.OnlineStatusDND
	case core.BotOnline:
	}
	switch f.status {
	case core.BotStatusCustom:
		gateway.WithCustomActivity(f.text)(&d)
	case core.BotStatusPlaying:
		gateway.WithPlayingActivity(f.text)(&d)
	case core.BotStatusWatching:
		gateway.WithWatchingActivity(f.text)(&d)
	case core.BotStatusListening:
		gateway.WithListeningActivity(f.text)(&d)
	case core.BotStatusCompeting:
		gateway.WithCompetingActivity(f.text)(&d)
	case core.BotStatusNone:
	}
	return d
}

// take is the update due at now, marked as sent, and the session it is for; false for none.
func (p *Presence) take(now time.Time) (profile, int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	want := p.current()
	if p.sent != nil && *p.sent == want || now.Before(p.next) {
		return profile{}, 0, false
	}
	p.sent, p.updated = &want, true
	return want, p.session, true
}

// done records how the update ended: one that failed, or went out while another session began, is
// due again. Only one that was tried on a connection counts for the spacing.
func (p *Presence) done(now time.Time, session int, tried, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if tried {
		p.next = now.Add(presenceEvery)
	}
	if !ok || p.session != session {
		p.sent = nil
	}
}

// sendPresence sends the presence set when the session has another one. While the gateway isn't
// connected nothing is sent: the identify carries it, or the next run after a resume does.
func (m *Module) sendPresence(ctx context.Context) error {
	want, session, due := m.presence.take(m.now())
	if !due {
		return nil
	}
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	err := m.gateway.Send(sctx, gateway.OpcodePresenceUpdate, want.message())
	offline := errors.Is(err, discord.ErrShardNotReady) || errors.Is(err, discord.ErrShardNotConnected) ||
		errors.Is(err, discord.ErrNoGateway)
	m.presence.done(m.now(), session, !offline, err == nil)
	if err != nil && !offline && ctx.Err() == nil {
		m.log.WarnContext(ctx, "send presence", slog.Any("err", err))
	}
	return nil
}
