// Package status answers /status: the bot's version, uptime, gateway latency and a line per
// module from the host's health report.
package status

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// Discord's limits for one embed: fields, and characters of all its text together.
const (
	maxFields = 25
	maxChars  = 6000
)

// healthReader is the host's health report (host.Host).
type healthReader interface {
	Health(ctx context.Context) []core.ModuleHealth
}

// latency is the gateway's heartbeat latency (the client's gateway).
type latency interface {
	Latency() time.Duration
}

// locales picks the printer of the answer (i18n.Locales): it is ephemeral, so the reader's.
type locales interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
}

// Module is the status command.
type Module struct {
	version string
	started time.Time
	health  healthReader
	gateway latency
	shared  core.Source[core.Shared]
	caches  core.MemberCache
	locales locales
}

var _ core.Commander = (*Module)(nil)

// New returns the module for the bot's version, started at started. shared and caches answer
// the staff rule (core.Shared.IsStaff, core.MemberFromCache); l renders the answers.
func New(version string, started time.Time, h healthReader, gw latency, shared core.Source[core.Shared],
	caches core.MemberCache, l locales,
) *Module {
	return &Module{version: version, started: started, health: h, gateway: gw, shared: shared, caches: caches, locales: l}
}

// Name implements core.Module.
func (m *Module) Name() string { return "status" }

// Commands implements core.Commander: /status. Discord shows it to everyone in the guild; the
// handler answers staff only (core.Shared.IsStaff).
func (m *Module) Commands() []core.Command {
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name:        "status",
			Description: "Bot status",
			Contexts:    []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Mount: func(r handler.Router) { r.SlashCommand("/status", m.slash) },
	}}
}

// slash answers staff only; anyone else gets an ephemeral refusal. For staff it defers first:
// the health report asks every Reporter, each allowed 2 s. A member the cache can't answer the
// staff rule for is an error (the host answers it), never let through. Both answers are
// ephemeral, in the reader's locale.
func (m *Module) slash(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	staff, err := m.isStaff(e)
	if err != nil {
		return err
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if !staff {
		if err := e.CreateMessage(discord.NewMessageCreate().
			WithContent(p.Text(msgNotStaff())).WithEphemeral(true)); err != nil {
			return fmt.Errorf("refuse /status: %w", err)
		}
		return nil
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /status: %w", err)
	}
	embed := Embed(p, m.version, m.started, m.gateway.Latency(), m.health.Health(e.Ctx))
	if _, err := e.UpdateInteractionResponse(discord.NewMessageUpdate().WithEmbeds(embed)); err != nil {
		return fmt.Errorf("answer /status: %w", err)
	}
	return nil
}

// isStaff applies the staff rule to the member who ran the command.
func (m *Module) isStaff(e *handler.CommandEvent) (bool, error) {
	guildID, member := e.GuildID(), e.Member()
	if guildID == nil || member == nil {
		return false, nil
	}
	mem, err := core.MemberFromCache(m.caches, *guildID, member.User.ID, &member.Member)
	if err != nil {
		return false, fmt.Errorf("/status staff check: %w", err)
	}
	return m.shared.Current().IsStaff(mem), nil
}

// Embed builds the status embed, rendered by p: version, uptime, gateway ping (to the
// millisecond), then a field per health row, as many as fit Discord's limits. The colour is the
// worst state of any row.
func Embed(p *i18n.Printer, version string, started time.Time, ping time.Duration, rows []core.ModuleHealth) discord.Embed {
	worst := core.StateOK
	for i := range rows {
		worst = max(worst, rows[i].Health.State)
	}
	color := map[core.State]int{
		core.StateOK: discordfmt.ColorBlue, core.StateDegraded: discordfmt.ColorOrange, core.StateDown: discordfmt.ColorRed,
	}[worst]
	e := discord.NewEmbed().
		WithTitle(p.Text(msgTitle(version))).
		WithColor(color).
		AddField(p.Text(msgUpSince()), discordfmt.Relative(started), true).
		AddField(p.Text(msgGatewayPing()), p.Text(msgPing(ping.Round(time.Millisecond))), true)
	chars := utf8.RuneCountInString(e.Title)
	for _, f := range e.Fields {
		chars += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
	}
	for i := range rows {
		value := discordfmt.Truncate(rowText(p, &rows[i]), 1024)
		chars += utf8.RuneCountInString(rows[i].Module) + utf8.RuneCountInString(value)
		if len(e.Fields) == maxFields || chars > maxChars {
			break
		}
		e = e.AddField(rows[i].Module, value, false)
	}
	return e
}

// rowText is one row: its state and detail (escaped: it may quote an error), its own fields,
// and what the host counted (zero counts left out), each line's items joined by status.list.
func rowText(p *i18n.Printer, r *core.ModuleHealth) string {
	state := msgState(r.Health.State.String())
	if r.Health.Detail != "" {
		state = msgStateDetail(state, discordfmt.Escape(r.Health.Detail))
	}
	lines := []string{p.Text(state)}
	fields := make([]core.Msg, 0, len(r.Health.Fields))
	for _, f := range r.Health.Fields {
		fields = append(fields, msgField(f.Name, f.Value))
	}
	h := r.Host
	var stats []core.Msg
	for _, s := range []struct {
		n   int64
		msg core.Msg
	}{
		{h.Handled, msgHandled(int(h.Handled))},
		{h.Errors, msgErrors(int(h.Errors))},
		{h.Panics, msgPanics(int(h.Panics))},
		{h.Queued, msgQueued(int(h.Queued))},
		{h.QueuedBytes, msgQueuedSize(core.Size(h.QueuedBytes))},
		{h.Dropped, msgDropped(int(h.Dropped))},
		{h.DroppedProtected, msgDroppedProtected(int(h.DroppedProtected))},
		{h.Discarded, msgDiscarded(int(h.Discarded))},
		{h.JobRestarts, msgJobRestarts(int(h.JobRestarts))},
	} {
		if s.n != 0 {
			stats = append(stats, s.msg)
		}
	}
	for _, line := range [][]core.Msg{fields, stats} {
		if len(line) > 0 {
			lines = append(lines, p.Text(list(line)))
		}
	}
	return strings.Join(lines, "\n")
}

// list is items joined by status.list, pairwise from the end: a · (b · c). items isn't empty.
func list(items []core.Msg) core.Msg {
	m := items[len(items)-1]
	for i := len(items) - 2; i >= 0; i-- {
		m = msgList(items[i], m)
	}
	return m
}
