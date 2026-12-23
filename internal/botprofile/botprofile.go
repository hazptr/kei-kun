// Package botprofile keeps the bot's profile in Discord as the shared settings group has it: the
// online status and the activity over the gateway (Presence), the description over REST. A shared
// service registered as the module botprofile (jobs and health).
package botprofile

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
)

// Name is the module's name.
const Name = "botprofile"

const (
	// checkEvery is how often the jobs compare the settings with what Discord has been given.
	checkEvery = time.Second
	// callTimeout bounds one description read or write.
	callTimeout = 15 * time.Second
)

// applications is the bot's own application in Discord. The client must not retry a 429
// (restlimit.NoRetry): the description job waits by itself.
type applications interface {
	GetCurrentApplication(opts ...rest.RequestOpt) (*discord.Application, error)
	UpdateCurrentApplication(update discord.ApplicationUpdate, opts ...rest.RequestOpt) (*discord.Application, error)
}

// Deps are what the service uses.
type Deps struct {
	Settings core.Source[core.Shared]
	// Revision is the shared group's revision: a description Discord refused is tried again once
	// it changes.
	Revision func() int64
	Presence *Presence // the one the client's gateway was built with (Presence.GatewayOpts)
	Gateway  sender
	REST     applications
	Now      func() time.Time
	Log      *slog.Logger
}

// Module keeps the profile. Create it with New.
type Module struct {
	settings core.Source[core.Shared]
	revision func() int64
	presence *Presence
	gateway  sender
	rest     applications
	now      func() time.Time
	log      *slog.Logger

	// written is what the description job did last; only that job uses it.
	written written

	mu      sync.Mutex
	problem *core.Problem // the last description write's; nil when it worked
}

var (
	_ core.Worker   = (*Module)(nil)
	_ core.Reporter = (*Module)(nil)
)

// New returns the service; d.Presence sends d.Settings from now on.
func New(d Deps) *Module {
	d.Presence.follow(d.Settings)
	return &Module{
		settings: d.Settings, revision: d.Revision, presence: d.Presence, gateway: d.Gateway, rest: d.REST,
		now: d.Now, log: d.Log.With(slog.String("module", Name)),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// Jobs implements core.Worker: one job each, so a slow REST call doesn't hold up the status.
func (m *Module) Jobs() []core.Job {
	every := func() time.Duration { return checkEvery }
	return []core.Job{
		core.Every("presence", every, m.sendPresence),
		core.Every("description", every, m.writeDescription),
	}
}

// Health implements core.Reporter: Degraded while the description set isn't the one in Discord.
func (m *Module) Health(context.Context) core.Health {
	m.mu.Lock()
	defer m.mu.Unlock()
	var h core.Health
	if m.problem != nil {
		h.Add(*m.problem)
	}
	return h
}
