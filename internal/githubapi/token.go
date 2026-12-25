package githubapi

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// ProbeEvery is how often the token is probed while it is rejected (§3).
const ProbeEvery = 15 * time.Minute

// TokenOK reports whether requests may be made (§3, ADR 0039 §2): the token isn't rejected, or the
// probe due now (GET /rate_limit, every 15 minutes while rejected) answered 200. A caller asks before
// its requests: the first to ask when a probe is due sends it, and until its answer the others are
// told no. A probe GitHub's rate limit holds waits it out.
func (c *Client) TokenOK(ctx context.Context) bool {
	now := c.now()
	c.mu.Lock()
	rejected, due := c.rejected, c.probeAt
	turn := rejected && !now.Before(due)
	if turn {
		c.probeAt = now.Add(ProbeEvery)
	}
	c.mu.Unlock()
	if !turn {
		return !rejected
	}
	err := c.rateLimit(ctx)
	var rl *RateLimitError
	switch {
	case err == nil:
		c.mu.Lock()
		c.rejected = false
		c.mu.Unlock()
		c.log.InfoContext(ctx, "token accepted")
		return true
	case errors.As(err, &rl):
		c.setProbe(rl.Until)
	case ctx.Err() != nil:
		c.setProbe(due) // the caller left: the next to ask probes
	case errors.Is(err, ErrTokenRejected):
		c.setProbe(c.now().Add(ProbeEvery))
	default:
		c.log.WarnContext(ctx, "token probe failed", slog.Any("err", err))
		c.setProbe(c.now().Add(ProbeEvery))
	}
	return false
}

// TokenRejected reports whether the token is rejected: every request but the probe then fails with
// ErrTokenRejected without being sent.
func (c *Client) TokenRejected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rejected
}

// reject enters the token_rejected state after a 401 (§3), logged once: requests stop until the probe,
// due in ProbeEvery, answers 200.
func (c *Client) reject(ctx context.Context) {
	now := c.now()
	c.mu.Lock()
	was := c.rejected
	if !was {
		c.rejected, c.probeAt = true, now.Add(ProbeEvery)
	}
	c.mu.Unlock()
	if !was {
		c.log.ErrorContext(ctx, "token rejected")
	}
}

// setProbe sets when the next token probe is due.
func (c *Client) setProbe(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.probeAt = at
}
