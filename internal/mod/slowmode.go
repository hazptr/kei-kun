package mod

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/duration"
)

// Slowmode (ADR 0025 §6): one call, made where it was asked for, not on the queue.

// maxSlowmode is Discord's longest slowmode.
const maxSlowmode = 6 * time.Hour

// prepareSlowmode checks setting p's slowmode to delay, as written. Run records and sets it. In a
// forum it is the time between a member's new posts.
func (m *Module) prepareSlowmode(a Actor, p place, delay string) (Prepared, core.Msg, error) {
	if r, err := m.slowmodeRefusal(a, p); err != nil || refused(r) {
		return Prepared{}, r, err
	}
	d, err := duration.Parse(strings.TrimSpace(delay))
	if err != nil || d < 0 || d > maxSlowmode || d%time.Second != 0 {
		return Prepared{}, msgSlowmodeRange(maxSlowmode), nil //nolint:nilerr // not a duration: the refusal
	}
	n := int(d / time.Second)
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) { return m.runSlowmode(ctx, a, p, n) }}, core.Msg{}, nil
}

// slowmodeRefusal is why a can't set p's slowmode: it has none, is archived, or a or the bot lacks a
// permission there. By the cache alone.
func (m *Module) slowmodeRefusal(a Actor, p place) (core.Msg, error) {
	if r := slowmodeKindRefusal(p); refused(r) {
		return r, nil
	}
	perm := slowmodePermission(p)
	return m.placeRefusal(a, p, perm, perm)
}

// slowmodeKindRefusal is why nobody can set p's slowmode: it has none, or is archived.
func slowmodeKindRefusal(p place) core.Msg {
	switch {
	case slowmodeUpdate(p.ch.Type(), 0) == nil:
		return msgSlowmodeNoneHere()
	case archived(p.ch):
		return msgSlowmodeArchived()
	default:
		return core.Msg{}
	}
}

// slowmodePermission is what setting p's slowmode takes.
func slowmodePermission(p place) discord.Permissions {
	if core.IsThread(p.ch.Type()) {
		return discord.PermissionManageThreads
	}
	return discord.PermissionManageChannels
}

// archived reports whether ch is an archived thread.
func archived(ch discord.GuildChannel) bool {
	th, ok := ch.(discord.GuildThread)
	return ok && th.ThreadMetadata.Archived
}

// slowmodeUpdate is the change of the slowmode alone, for a channel of type t; nil for one Discord
// has none for.
func slowmodeUpdate(t discord.ChannelType, n int) discord.ChannelUpdate {
	switch t {
	case discord.ChannelTypeGuildText:
		return discord.GuildTextChannelUpdate{RateLimitPerUser: &n}
	case discord.ChannelTypeGuildVoice:
		return discord.GuildVoiceChannelUpdate{RateLimitPerUser: &n}
	case discord.ChannelTypeGuildStageVoice:
		return discord.GuildStageVoiceChannelUpdate{RateLimitPerUser: &n}
	case discord.ChannelTypeGuildForum:
		return discord.GuildForumChannelUpdate{RateLimitPerUser: &n}
	case discord.ChannelTypeGuildMedia:
		return discord.GuildMediaChannelUpdate{RateLimitPerUser: &n}
	case discord.ChannelTypeGuildNewsThread, discord.ChannelTypeGuildPublicThread, discord.ChannelTypeGuildPrivateThread:
		return discord.GuildThreadUpdate{RateLimitPerUser: &n}
	default:
		return nil
	}
}

// slowmodeOf is ch's delay in seconds; 0 for none, or a channel without slowmode.
func slowmodeOf(ch discord.GuildChannel) int {
	switch c := ch.(type) {
	case discord.GuildThread:
		return threadSlowmode(c)
	case discord.GuildForumChannel:
		return c.RateLimitPerUser
	case discord.GuildMediaChannel:
		return c.RateLimitPerUser
	case discord.GuildMessageChannel:
		return c.RateLimitPerUser()
	default:
		return 0
	}
}

// threadSlowmode is th's delay in seconds. disgo v0.20 keeps it but answers 0 from
// GuildThread.RateLimitPerUser, so it is read from the thread's JSON, the only way out.
func threadSlowmode(th discord.GuildThread) int {
	var v struct {
		RateLimitPerUser int `json:"rate_limit_per_user"`
	}
	data, err := json.Marshal(th)
	if err != nil || json.Unmarshal(data, &v) != nil {
		return 0 // can't happen: it is disgo's own JSON
	}
	return v.RateLimitPerUser
}

// runSlowmode records the slowmode, sets it and records how that went.
func (m *Module) runSlowmode(ctx context.Context, a Actor, p place, n int) (Outcome, core.Msg, error) {
	row, err := m.begin(ctx, a, p, ActionSlowmode, actionDetails{Delay: &n})
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	_, err = m.rest.UpdateChannel(row.channel, slowmodeUpdate(p.ch.Type(), n), rest.WithCtx(ctx), m.auditReason(a))
	delay, id := seconds(n), channelText(row.channel)
	out := Outcome{Asked: ActionSlowmode, Action: ActionSlowmode, Err: err}
	switch {
	case err == nil:
		row.state, out.Done = StateDone, true
		out.Audit, out.Msg = msgAuditSlowmode(id, delay, "done"), msgSlowmodeSet(delay)
		if n == 0 {
			out.Msg = msgSlowmodeOff()
		}
	case discorderr.Classify(err).Definite():
		row.state, row.details.Cause = StateFailed, string(channelCause(err))
		out.Audit, out.Msg = msgAuditSlowmode(id, delay, "failed"), msgChannelFailed(ActionSlowmode, row.details.Cause)
	default:
		row.state, row.details.Unclear = StateInterrupted, true
		out.Audit, out.Msg = msgAuditSlowmode(id, delay, "unknown"), msgNoAnswer(ActionSlowmode, "no")
	}
	if err != nil {
		m.log.WarnContext(ctx, "set slowmode", slog.Int64("id", row.id), slog.Any("err", err))
	}
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	out.Row = m.finish(ctx, row, a.Username)
	return out, core.Msg{}, nil
}
