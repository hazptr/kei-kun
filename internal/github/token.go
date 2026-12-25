package github

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/hazptr/kei-kun/internal/githubapi"
)

// tokenOK reports whether the sync job may request this run (ADR 0011 §3): the token isn't
// rejected, or the probe due now (GET /rate_limit, every 15 minutes while rejected) answered
// 200, which resumes syncing where each repository left off. A probe GitHub's rate limit holds
// waits it out.
func (m *Module) tokenOK(ctx context.Context) bool {
	now := m.now()
	m.mu.Lock()
	rejected, due := m.rejected, !now.Before(m.probeAt)
	m.mu.Unlock()
	if !rejected {
		return true
	}
	if !due {
		return false
	}
	err := m.client.RateLimit(ctx)
	var rl *githubapi.RateLimitError
	switch {
	case err == nil:
		m.mu.Lock()
		m.rejected = false
		m.mu.Unlock()
		m.log.InfoContext(ctx, "token accepted")
		return true
	case errors.As(err, &rl):
		m.setProbe(rl.Until)
	case ctx.Err() != nil:
		// Stopping: the next start probes at once.
	case errors.Is(err, githubapi.ErrTokenRejected):
		m.setProbe(m.now().Add(probeEvery))
	default:
		m.log.WarnContext(ctx, "token probe failed", slog.Any("err", err))
		m.setProbe(m.now().Add(probeEvery))
	}
	return false
}

// reject enters the token_rejected state after a 401 (§3), logged once: syncs and live lookups
// stop until the probe, due in probeEvery, answers 200.
func (m *Module) reject(ctx context.Context) {
	now := m.now()
	m.mu.Lock()
	was := m.rejected
	if !was {
		m.rejected, m.probeAt = true, now.Add(probeEvery)
	}
	m.mu.Unlock()
	if !was {
		m.log.ErrorContext(ctx, "token rejected")
	}
}

// tokenRejected reports whether the module is in the token_rejected state.
func (m *Module) tokenRejected() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rejected
}

// setProbe sets when the next token probe is due.
func (m *Module) setProbe(at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.probeAt = at
}
