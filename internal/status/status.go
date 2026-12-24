// Package status answers /status: the bot's version, uptime and gateway latency, then the host's
// health report: the modules with problems, the running features and the services.
package status

import (
	"context"
	"fmt"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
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

// SilentLabel names an inner switch, by its setting key ("github.hints"), as it reads while it
// keeps a feature silent ("Issue hints: Shadow"): the settings' text (settings.FieldInfo.Silent).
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
