package host

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/core"
)

// The access gate (ADR 0018 §1): every command path and component pattern names a capability
// or core.Public, and one middleware on each command group and each module's "/<name>" route
// checks it at dispatch, against the declared map, before any handler runs. What matches no
// entry is refused, so what reaches a handler is decided by the map, not by which handlers
// registration saw.

// Gate is one entry of the gates Register installed: a command path ("/tags/create", with user
// and message commands by name) or a component pattern ("/tags/edit/{id}/{since}", under the
// module's mount) and the capability it needs, or core.Public.
type Gate struct {
	Module string
	Kind   GateKind
	Key    string
	Cap    core.CapID
}

// GateKind is what a Gate covers.
type GateKind string

// The gate kinds.
const (
	GateCommand   GateKind = "command"
	GateComponent GateKind = "component"
)

// Gates are the gates of every registered command path and component pattern, in registration
// order: what the access docs and the registration test walk.
func (h *Host) Gates() []Gate { return slices.Clone(h.gates) }

// CommandCap is the capability gating the command path p ("/ban"), or core.Public; false for a
// path no registered command has.
func (h *Host) CommandCap(p string) (core.CapID, bool) {
	for _, g := range h.gates {
		if g.Kind == GateCommand && g.Key == p {
			return g.Cap, true
		}
	}
	return "", false
}

// Modules are the registered modules, in registration order.
func (h *Host) Modules() []core.Module {
	out := make([]core.Module, len(h.mods))
	for i, m := range h.mods {
		out[i] = m.mod
	}
	return out
}

// accessChecker is what the gates ask (access.Service).
type accessChecker interface {
	Check(m core.Member, c core.CapID) (ok bool, missing discord.Permissions)
	Declared(c core.CapID) bool
	ScopeDeclared(s core.ScopeID) bool
}

// errNoAccess is a module with commands or components on a host without Config.Access.
var errNoAccess = errors.New("commands and components need Config.Access and Config.Members")

// checkCaps checks a gate map against the patterns it gates: every pattern has an entry, every
// entry is a pattern, each value is core.Public or a declared capability, and no two keys
// overlapping as prefixes carry different capabilities (disgo matches by prefix, so the gate
// would depend on match order). what names the map in errors.
func (h *Host) checkCaps(what string, caps map[string]core.CapID, patterns []string) error {
	var errs []error
	for _, p := range patterns {
		if _, ok := caps[p]; !ok {
			errs = append(errs, fmt.Errorf("%s: %s has no entry", what, p))
		}
	}
	keys := make([]string, 0, len(caps))
	for k := range caps {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for i, k := range keys {
		c := caps[k]
		switch {
		case !slices.Contains(patterns, k):
			errs = append(errs, fmt.Errorf("%s: entry %s gates nothing registered", what, k))
		case c == "":
			errs = append(errs, fmt.Errorf("%s: entry %s names no capability", what, k))
		case c != core.Public && !h.cfg.Access.Declared(c):
			errs = append(errs, fmt.Errorf("%s: %s names %s, which nobody declared", what, k, c))
		}
		for _, o := range keys[i+1:] {
			if overlap(k, o) && caps[o] != c {
				errs = append(errs, fmt.Errorf("%s: %s (%s) and %s (%s) overlap with different capabilities",
					what, k, c, o, caps[o]))
			}
		}
	}
	return errors.Join(errs...)
}

// overlap reports whether some path matches both patterns the way handler.Mux matches, by
// prefix and part by part, "{var}" parts matching anything.
func overlap(a, b string) bool {
	pa, pb := splitPath(a), splitPath(b)
	for i := range min(len(pa), len(pb)) {
		if pa[i] != pb[i] && !isVar(pa[i]) && !isVar(pb[i]) {
			return false
		}
	}
	return true
}

// gateFor finds path's capability in caps: the entry it matches (overlapping entries agree,
// checkCaps saw to it); false when it matches none.
func gateFor(caps map[string]core.CapID, path string) (core.CapID, bool) {
	for k, c := range caps {
		if matches(k, path) {
			return c, true
		}
	}
	return "", false
}

// gate is the access middleware of one command group (prefix "") or one module's components
// (prefix "/<name>"): it takes the interaction's path below prefix and refuses one that matches
// no entry of caps; for a capability it builds the caller's member from the cache and asks the
// access service. A refusal is answered here, ephemerally, Not allowed. or Missing: <permission>.
// when only the Required permission failed; a refused autocomplete gets no choices. A member
// the cache can't resolve is an error (the guard answers it), never let through.
func (h *Host) gate(m *module, prefix string, caps map[string]core.CapID) handler.Middleware {
	return func(next handler.Handler) handler.Handler {
		return func(e *handler.InteractionEvent) error {
			kind, path := interactionPath(e.Interaction)
			c, ok := gateFor(caps, strings.TrimPrefix(path, prefix))
			if !ok {
				m.log.ErrorContext(e.Ctx, "interaction matches no gate entry, refused", slog.String("kind", kind),
					slog.String("path", path))
				return h.refuse(e, core.MsgNotAllowed())
			}
			if c == core.Public {
				return next(e)
			}
			rm := e.Member()
			if rm == nil {
				return h.refuse(e, core.MsgNotAllowed())
			}
			mem, err := core.MemberFromCache(h.cfg.Members, h.cfg.GuildID, rm.User.ID, &rm.Member)
			if err != nil {
				return fmt.Errorf("access check of %d for %s: %w", rm.User.ID, path, err)
			}
			allowed, missing := h.cfg.Access.Check(mem, c)
			switch {
			case allowed:
				return next(e)
			case missing != 0:
				return h.refuse(e, core.MsgMissingPermission(strings.Join(core.PermissionNames(missing), ", ")))
			default:
				return h.refuse(e, core.MsgNotAllowed())
			}
		}
	}
}

// refuse answers a refused interaction: no choices for autocomplete, else the message
// ephemerally in the reader's locale.
func (h *Host) refuse(e *handler.InteractionEvent, msg core.Msg) error {
	var err error
	if e.Type() == discord.InteractionTypeAutocomplete {
		err = e.AutocompleteResult([]discord.AutocompleteChoice{})
	} else {
		err = e.CreateMessage(discord.NewMessageCreate().WithContent(h.forInteraction(e).Text(msg)).WithEphemeral(true).
			WithAllowedMentions(&discord.AllowedMentions{}))
	}
	if err != nil {
		return fmt.Errorf("answer refusal: %w", err)
	}
	return nil
}

// checkDeclared fails a core.Capable or core.Scoped module whose capabilities or scopes the
// access service doesn't know: main left them out of the catalog, so their grants or groups
// couldn't be configured, and a scope's In would answer false for everyone. The setup host
// (GuildID 0) gates nothing and has no access service, so it checks nothing.
func (h *Host) checkDeclared(mod core.Module) error {
	c, capable := mod.(core.Capable)
	sc, scoped := mod.(core.Scoped)
	if !capable && !scoped || h.cfg.GuildID == 0 {
		return nil
	}
	if h.cfg.Access == nil {
		return errNoAccess
	}
	if capable {
		caps := c.Capabilities()
		for i := range caps {
			if !h.cfg.Access.Declared(caps[i].ID) {
				return fmt.Errorf("capability %s isn't in the access catalog", caps[i].ID)
			}
		}
	}
	if scoped {
		scopes := sc.Scopes()
		for i := range scopes {
			if !h.cfg.Access.ScopeDeclared(scopes[i].ID) {
				return fmt.Errorf("scope %s isn't in the access catalog", scopes[i].ID)
			}
		}
	}
	return nil
}
