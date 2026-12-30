package updates

import (
	"context"
	"log/slog"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extstatus"
)

// What support hints and auto responses are told of (ADR 0044 §5): the updates that are up, their post confirmed.

// sharedUpdates is where they read them (extstatus.Service).
type sharedUpdates interface {
	Publish(snap *extstatus.Snapshot)
	// Answering reports whether support hints are given.
	Answering() bool
}

// tell publishes the updates that are up as they are stored now. It is called after each commit that changes
// them.
func (m *Module) tell(ctx context.Context) {
	if _, err := m.publishUp(ctx); err != nil {
		m.log.ErrorContext(ctx, "status updates not read for hints", slog.Any("err", err))
	}
}

// publishUp is tell, giving the updates with a post it read (posts). When they can't be read none is told of
// until the job's next run: one that ended may be among those published before.
func (m *Module) publishUp(ctx context.Context) ([]update, error) {
	m.telling.Lock() // reads and publishes in one turn, so an older read never replaces a newer one
	defer m.telling.Unlock()
	ctx, cancel := db.Bound(context.WithoutCancel(ctx))
	defer cancel()
	all, err := posts(ctx, m.pool, m.guild)
	var out []extstatus.Update
	for i := range all {
		if u := &all[i]; u.told() {
			out = append(out, m.shared(u))
		}
	}
	if !m.off {
		m.status.Publish(extstatus.NewSnapshot(out))
	}
	return all, err
}

// told reports whether hints and auto responses tell of u.
func (u *update) told() bool { return u.status() == StatusUp && len(u.names) > 0 }

// shared is u as they read it.
func (m *Module) shared(u *update) extstatus.Update {
	names := make([]extstatus.Name, len(u.names))
	for i, a := range u.names {
		names[i] = extstatus.Name{Pkg: a.pkg, Name: a.name}
	}
	return extstatus.Update{
		ID: u.id.String(), Names: names, Short: u.short, URL: discord.MessageURL(m.guild, u.post.channel, u.post.message),
		Channel: u.post.channel, At: u.date(),
	}
}

// hintsProblem is that nobody is told in support of the updates all; nil when hints are given, or none has a name
// to be told for.
func (m *Module) hintsProblem(all []update) *core.Problem {
	if m.status.Answering() {
		return nil
	}
	for i := range all {
		if all[i].told() {
			return &core.Problem{State: core.StateDegraded, Subject: msgHealthHints(), Text: msgHealthHintsOff()}
		}
	}
	return nil
}
