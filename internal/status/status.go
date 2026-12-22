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

// Name is the module's name and its capabilities' prefix.
const Name = "status"

// CapView is /status.
const CapView core.CapID = "status.view"

// Capabilities are the module's declarations (ADR 0018 §11).
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapView, Label: msgCapView(), Help: msgCapViewHelp(),
		Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}}, EveryoneOK: true,
	}}
}

// SilentLabel names an inner switch, by its setting key ("tags.shadow"), as it reads while it
// keeps a feature silent ("Prefix: silent"): the settings' text (settings.FieldInfo.Silent).
type SilentLabel func(key string) core.Msg

// label is key's message, or key itself when l is nil or doesn't know it.
func (l SilentLabel) label(key string) core.Msg {
	if l == nil {
		return core.Literal(key)
	}
	return l(key)
}

// Module is the status command.
type Module struct {
	version string
	started time.Time
	health  healthReader
	gateway latency
	locales locales
	silent  SilentLabel
}

var (
	_ core.Commander = (*Module)(nil)
	_ core.Capable   = (*Module)(nil)
)

// New returns the module for the bot's version, started at started; l renders the answer, silent
// names the inner switches a row reports silent.
func New(version string, started time.Time, h healthReader, gw latency, l locales, silent SilentLabel) *Module {
	return &Module{version: version, started: started, health: h, gateway: gw, locales: l, silent: silent}
}

// Name implements core.Module.
func (m *Module) Name() string { return Name }

// Capabilities implements core.Capable.
func (m *Module) Capabilities() []core.Capability { return Capabilities() }

// Commands implements core.Commander: /status, under status.view (the host's gate refuses
// anyone else).
func (m *Module) Commands() []core.Command {
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name:        "status",
			Description: "Bot status",
			Contexts:    []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Caps:  map[string]core.CapID{"/status": CapView},
		Mount: func(r handler.Router) { r.SlashCommand("/status", m.slash) },
	}}
}

// slash defers first: the health report asks every Reporter, each allowed 2 s. The answer is
// ephemeral, in the reader's locale.
func (m *Module) slash(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /status: %w", err)
	}
	embed := Embed(p, m.version, m.started, m.gateway.Latency(), m.health.Health(e.Ctx), m.silent)
	if _, err := e.UpdateInteractionResponse(discord.NewMessageUpdate().WithEmbeds(embed)); err != nil {
		return fmt.Errorf("answer /status: %w", err)
	}
	return nil
}

// Embed builds the status embed, rendered by p: version, uptime, gateway ping (to the
// millisecond), then a field per health row, as many as fit Discord's limits, its silent inner
// switches named by silent. The colour is the worst state of any row.
func Embed(p *i18n.Printer, version string, started time.Time, ping time.Duration, rows []core.ModuleHealth,
	silent SilentLabel,
) discord.Embed {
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
		value := discordfmt.Truncate(rowText(p, &rows[i], silent), 1024)
		chars += utf8.RuneCountInString(rows[i].Module) + utf8.RuneCountInString(value)
		if len(e.Fields) == maxFields || chars > maxChars {
			break
		}
		e = e.AddField(rows[i].Module, value, false)
	}
	return e
}

// rowText is one row: its state (with Shadow for a module in shadow mode) and detail (escaped:
// it may quote an error), its silent inner switches by their labels ("Prefix: silent"), its own
// fields, and what the host counted (zero counts left out), each line's items joined by
// status.list. An Off module's row is Off alone.
func rowText(p *i18n.Printer, r *core.ModuleHealth, silent SilentLabel) string {
	if r.Mode == core.ModeOff {
		return p.Text(msgOff())
	}
	state := msgState(r.Health.State.String())
	if r.Mode == core.ModeShadow {
		state = msgStateShadow(state)
	}
	if r.Health.Detail != "" {
		state = msgStateDetail(state, discordfmt.Escape(r.Health.Detail))
	}
	lines := []string{p.Text(state)}
	if len(r.Health.Silent) > 0 {
		names := make([]core.Msg, len(r.Health.Silent))
		for i, k := range r.Health.Silent {
			names[i] = silent.label(k)
		}
		lines = append(lines, p.Text(list(names)))
	}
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
