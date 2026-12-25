package modes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// ErrShadow is the error of a write a Shadow module's REST client refused.
var ErrShadow = errors.New("refused: the module runs in shadow mode")

// ShadowREST is a Shadow module's Discord REST client over inner, the bot's (so its requests
// share the bot's rate limiter and its global reset, restlimit): it sends GET and HEAD
// requests and refuses every other one with ErrShadow, logged at warning. A module in Shadow
// may read Discord, never change it (ADR 0020 §1).
func ShadowREST(inner rest.Client, log *slog.Logger) rest.Rest {
	return rest.New(shadowClient{Client: inner, log: log})
}

type shadowClient struct {
	rest.Client
	log *slog.Logger
}

// Do sends a read through the inner client and refuses a write.
func (c shadowClient) Do(endpoint *rest.CompiledEndpoint, rqBody, rsBody any, opts ...rest.RequestOpt) error {
	if m := endpoint.Endpoint.Method; m != http.MethodGet && m != http.MethodHead {
		c.log.Warn("shadow mode: Discord write refused", slog.String("method", m),
			slog.String("route", endpoint.Endpoint.Route))
		return fmt.Errorf("%s %s: %w", m, endpoint.Endpoint.Route, ErrShadow)
	}
	return c.Client.Do(endpoint, rqBody, rsBody, opts...) //nolint:wrapcheck // the inner client's error, passed through as disgo returns it
}

// poster is what ShadowPoster passes posts to (logpost.Poster).
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, p logpost.Post)
	EnqueueEdit(ctx context.Context, channelID snowflake.ID, e logpost.Edit)
	EditNow(ctx context.Context, channelID, messageID snowflake.ID, mu discord.MessageUpdate) error
}

// ShadowPoster is a Shadow module's log poster over the bot's: it passes posts and edits to
// the mod log channel as shared names it at the call (shared.log_mod: the skipped-action alerts,
// staff-only) and drops every other one, logged at warning. With the mod log unset everything is
// dropped.
type ShadowPoster struct {
	inner  poster
	shared core.Source[core.Shared]
	log    *slog.Logger
}

// NewShadowPoster returns the poster over inner, reading the mod log channel from shared on each
// call.
func NewShadowPoster(inner poster, shared core.Source[core.Shared], log *slog.Logger) *ShadowPoster {
	return &ShadowPoster{inner: inner, shared: shared, log: log}
}

// Enqueue passes p on when channelID is the mod log.
func (p *ShadowPoster) Enqueue(ctx context.Context, channelID snowflake.ID, post logpost.Post) {
	if p.modLog(ctx, channelID, "post") {
		p.inner.Enqueue(ctx, channelID, post)
	}
}

// EnqueueEdit passes e on when channelID is the mod log.
func (p *ShadowPoster) EnqueueEdit(ctx context.Context, channelID snowflake.ID, e logpost.Edit) {
	if p.modLog(ctx, channelID, "edit") {
		p.inner.EnqueueEdit(ctx, channelID, e)
	}
}

// EditNow passes the edit on when channelID is the mod log, and refuses it with ErrShadow otherwise.
func (p *ShadowPoster) EditNow(ctx context.Context, channelID, messageID snowflake.ID, mu discord.MessageUpdate) error {
	if !p.modLog(ctx, channelID, "edit") {
		return fmt.Errorf("edit log post %d: %w", messageID, ErrShadow)
	}
	return p.inner.EditNow(ctx, channelID, messageID, mu) //nolint:wrapcheck // the poster's own error
}

func (p *ShadowPoster) modLog(ctx context.Context, channelID snowflake.ID, what string) bool {
	if mod := p.shared.Current().Logs.Mod; mod != 0 && channelID == mod {
		return true
	}
	p.log.WarnContext(ctx, "shadow mode: log post refused", slog.String("kind", what),
		slog.Uint64("channel", uint64(channelID)))
	return false
}
