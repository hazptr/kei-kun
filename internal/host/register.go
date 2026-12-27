package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/core"
)

// staged is one module checked by Register but not yet committed.
type staged struct {
	m          *module
	shards     int
	queueBytes int64
	subs       []core.Subscription
	cmds       []discord.ApplicationCommandCreate
	routes     []handler.Router
	groups     []group
	gates      []Gate
	offered    map[string]func() bool // by command path
}

// group is one command's router group, the module that owns it, the command's name and Caps,
// and what its Mount registered.
type group struct {
	owner string
	cmd   string
	caps  map[string]core.CapID
	r     handler.Route
	rec   []recorded
}

// Register adds modules: their subscriptions, commands, components and jobs. It fails, adding
// none of mods, for a command path or component pattern without a gate entry, a gate entry
// gating nothing, an Offered entry that is nil or none of the command's paths, an undeclared capability, overlapping entries with different capabilities, a
// Mount or With under a command's Mount or a module's Components (ADR 0018 §1), a core.Capable
// module whose capabilities the access service doesn't know, an invalid or duplicate name, an event the host doesn't support or whose
// intent isn't in Config.Intents, a command path its Mount doesn't handle, reaches through a
// shorter path's handler, or an earlier mount already takes, a command route that would take
// a module's components or modals, a message command whose path is a slash command's root (in
// either order, across modules) or that an earlier route takes, invalid limits or jobs, shards
// whose part of the queue bytes can't admit the largest estimate of an event the module
// subscribes to, and a Listener, Commander, MessageCommander, Interactive or Trigger on a host
// whose Config.GuildID is 0 (it drops every guild event and interaction). A module Config.Modules
// names Shadow has its commands and components left out, unchecked. Call it before Chain and
// Start.
func (h *Host) Register(mods ...core.Module) error {
	if h.started || h.stopping || h.chain != nil {
		return errors.New("register: call before Chain and Start")
	}
	var all []staged
	routes := h.routes
	groups := h.groups
	names := make(map[string]bool)
	for _, m := range h.mods {
		names[m.name] = true
	}
	roots := make(map[string]discord.ApplicationCommandType)
	for _, c := range h.cmds {
		roots["/"+c.CommandName()] = c.Type()
	}
	for _, mod := range mods {
		s, err := h.stage(mod, names, roots, routes)
		if err != nil {
			return err
		}
		names[s.m.name] = true
		for _, r := range s.routes {
			routes = append(routes, r)
		}
		groups = append(groups, s.groups...)
		all = append(all, s)
	}
	if err := checkCaptures(groups, names); err != nil {
		return err
	}
	for i := range all {
		if err := checkRoutesGated(all[i].groups); err != nil {
			return err
		}
	}
	for i := range all {
		s := &all[i]
		h.observe(s.m)
		h.mods = append(h.mods, s.m)
		for _, sub := range s.subs {
			h.subs[sub.Event] = append(h.subs[sub.Event], subscriber{m: s.m, sub: sub})
		}
		h.cmds = append(h.cmds, s.cmds...)
		for _, r := range s.routes {
			h.mux.Mount("", r)
			h.routes = append(h.routes, r)
		}
		h.groups = append(h.groups, s.groups...)
		h.gates = append(h.gates, s.gates...)
		maps.Copy(h.offered, s.offered)
	}
	return nil
}

// stage checks mod against names already taken, command roots already registered (each
// command's "/<name>" and type, which stage adds mod's to) and routes already mounted, and
// builds what Register commits.
func (h *Host) stage(mod core.Module, names map[string]bool, roots map[string]discord.ApplicationCommandType,
	routes []handler.Route,
) (staged, error) {
	name := mod.Name()
	if err := checkName(name); err != nil {
		return staged{}, err
	}
	if names[name] {
		return staged{}, fmt.Errorf("register %q: name already registered", name)
	}
	if err := h.checkGuild(mod); err != nil {
		return staged{}, fmt.Errorf("register %q: %w", name, err)
	}
	info, ok := h.cfg.Modules[name]
	switch {
	case !ok && h.cfg.Modules != nil:
		return staged{}, fmt.Errorf("register %q: no label (host.Config.Modules)", name)
	case !ok:
		info.Label = core.Literal(name)
	}
	m := &module{
		name: name, mod: mod, log: h.log.With(slog.String("module", name)), timeout: defaultTimeout,
		info: info,
	}
	s := staged{m: m, shards: h.cfg.Shards, queueBytes: h.cfg.MaxQueueBytes}
	if err := s.limits(); err != nil {
		return staged{}, fmt.Errorf("register %q: %w", name, err)
	}
	if err := h.stageListener(&s); err != nil {
		return staged{}, fmt.Errorf("register %q: %w", name, err)
	}
	if err := h.checkDeclared(mod); err != nil {
		return staged{}, fmt.Errorf("register %q: %w", name, err)
	}
	if m.info.Mode != core.ModeShadow { // Shadow registers no command or component (ADR 0020 §1)
		if err := h.stageCommands(&s, roots, routes); err != nil {
			return staged{}, fmt.Errorf("register %q: %w", name, err)
		}
		if err := h.stageMessageCommands(&s, roots, routes); err != nil {
			return staged{}, fmt.Errorf("register %q: %w", name, err)
		}
		if err := h.stageComponents(&s); err != nil {
			return staged{}, fmt.Errorf("register %q: %w", name, err)
		}
	}
	if err := stageJobs(&s); err != nil {
		return staged{}, fmt.Errorf("register %q: %w", name, err)
	}
	return s, nil
}

func checkName(name string) error {
	if name == "" {
		return errors.New("register: empty module name")
	}
	if name == chainName || name == routerName {
		return fmt.Errorf("register %q: name is reserved", name)
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return fmt.Errorf("register %q: name must be [a-z0-9-]", name)
		}
	}
	return nil
}

// checkGuild refuses a guild-bound capability on a host serving no guild.
func (h *Host) checkGuild(mod core.Module) error {
	if h.cfg.GuildID != 0 {
		return nil
	}
	var capability string
	switch mod.(type) {
	case core.Listener:
		capability = "Listener"
	case core.Commander:
		capability = "Commander"
	case core.MessageCommander:
		capability = "MessageCommander"
	case core.Interactive:
		capability = "Interactive"
	case core.Trigger:
		capability = "Trigger"
	default:
		return nil
	}
	return fmt.Errorf("%s needs Config.GuildID: the host drops every guild event and interaction", capability)
}

// limits applies the module's core.Limits, if it sets any.
func (s *staged) limits() error {
	l, ok := s.m.mod.(core.Limited)
	if !ok {
		return nil
	}
	lim := l.Limits()
	if lim.Timeout < 0 || lim.Shards < 0 || lim.QueueBytes < 0 {
		return errors.New("negative timeout, shards or queue bytes")
	}
	if lim.Timeout > 0 {
		s.m.timeout = lim.Timeout
	}
	if lim.Shards > 0 {
		s.shards = lim.Shards
	}
	if lim.QueueBytes > 0 {
		s.queueBytes = lim.QueueBytes
	}
	return nil
}

func (h *Host) stageListener(s *staged) error {
	l, ok := s.m.mod.(core.Listener)
	if !ok {
		return nil
	}
	subs := &core.Subscriptions{}
	l.Listen(subs)
	classes := make(map[class]bool)
	var infos []eventInfo
	for _, sub := range subs.List() {
		info, ok := h.events[sub.Event]
		switch {
		case !ok:
			return fmt.Errorf("event %v is not supported by the host", sub.Event)
		case !h.cfg.Intents.Has(info.intent):
			return fmt.Errorf("event %s needs an intent the client doesn't request", info.name)
		case sub.Handle == nil:
			return fmt.Errorf("event %s: nil handler", info.name)
		}
		classes[info.class] = true
		infos = append(infos, info)
	}
	s.subs = subs.List()
	if len(s.subs) == 0 {
		return nil
	}
	// Subscribed to both classes, content keeps a quarter of each shard free.
	s.m.shards = newShards(s.shards, h.cfg.MaxQueue, s.queueBytes, len(classes) == 2, &s.m.c)
	for _, info := range infos {
		if err := s.m.shards.admits(info); err != nil {
			return err
		}
	}
	return nil
}

// stageCommands mounts each command in its own group and checks every full path of Create: it
// must reach the handler registered for exactly that path in the group (not a shorter path's,
// which would take it by prefix), and no route mounted before may match it as a command or
// its autocomplete. Patterns match by prefix, so the second check also catches a route
// shadowing another module's command. A command whose root is a message command's path is
// refused (claimRoot).
func (h *Host) stageCommands(s *staged, roots map[string]discord.ApplicationCommandType, routes []handler.Route) error {
	c, ok := s.m.mod.(core.Commander)
	if !ok {
		return nil
	}
	all := c.Commands()
	for i := range all {
		if err := claimRoot(roots, all[i].Create.Name, discord.ApplicationCommandTypeSlash); err != nil {
			return err
		}
		g, err := h.stageCommand(s, &all[i], routes)
		if err != nil {
			return err
		}
		routes = append(routes, g)
	}
	return nil
}

// stageCommand stages one command of s's module: its checks, its group with the guard and the
// gate, its gates. routes are the routes staged before it.
func (h *Host) stageCommand(s *staged, cmd *core.Command, routes []handler.Route) (*handler.Mux, error) {
	if cmd.Mount == nil || cmd.Timeout < 0 {
		return nil, fmt.Errorf("command %q: nil Mount or negative timeout", cmd.Create.Name)
	}
	timeout := cmd.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	if h.cfg.Access == nil || h.cfg.Members == nil {
		return nil, errNoAccess
	}
	paths := commandPaths(cmd.Create)
	if err := h.checkCaps("command /"+cmd.Create.Name+" Caps", cmd.Caps, paths); err != nil {
		return nil, err
	}
	for p, offered := range cmd.Offered {
		if offered == nil || !slices.Contains(paths, p) {
			return nil, fmt.Errorf("command %q: Offered entry %s is nil or none of its paths", cmd.Create.Name, p)
		}
		s.offer(p, offered)
	}
	if err := checkOptions(cmd.Create); err != nil {
		return nil, fmt.Errorf("command %q: %w", cmd.Create.Name, err)
	}
	g := handler.New()
	g.Use(h.guard(s.m, timeout), h.gate(s.m, "", maps.Clone(cmd.Caps)))
	var rec []recorded
	if err := mount(func() { cmd.Mount(&recorder{Router: g, routes: &rec}) }); err != nil {
		return nil, fmt.Errorf("command %q: %w", cmd.Create.Name, err)
	}
	for _, p := range paths {
		if err := checkPath(p, discord.ApplicationCommandTypeSlash, g, rec, routes); err != nil {
			return nil, err
		}
	}
	s.routes = append(s.routes, g)
	for _, p := range paths {
		s.gates = append(s.gates, Gate{Module: s.m.name, Kind: GateCommand, Key: p, Cap: cmd.Caps[p]})
	}
	s.groups = append(s.groups, group{owner: s.m.name, cmd: cmd.Create.Name, caps: cmd.Caps, r: g, rec: rec})
	s.cmds = append(s.cmds, cmd.Create)
	return g, nil
}

// offer keeps a path's Offered.
func (s *staged) offer(p string, offered func() bool) {
	if s.offered == nil {
		s.offered = make(map[string]func() bool)
	}
	s.offered[p] = offered
}

// commandOption is what checkOptions reads of an option: every type sends these under the same keys.
type commandOption struct {
	Name     string          `json:"name"`
	Required bool            `json:"required"`
	Options  []commandOption `json:"options"`
}

// checkOptions refuses a required option after an optional one, in c or a subcommand of it. Discord
// refuses all of the bot's commands for it, so without this it would only show at a start.
func checkOptions(c discord.SlashCommandCreate) error {
	b, err := json.Marshal(c.Options)
	if err != nil {
		return fmt.Errorf("options: %w", err)
	}
	var opts []commandOption
	if err := json.Unmarshal(b, &opts); err != nil {
		return fmt.Errorf("options: %w", err)
	}
	return requiredFirst(opts)
}

func requiredFirst(opts []commandOption) error {
	for i, o := range opts {
		if o.Required && i > 0 && !opts[i-1].Required {
			return fmt.Errorf("required option %q after optional %q", o.Name, opts[i-1].Name)
		}
		if err := requiredFirst(o.Options); err != nil {
			return err
		}
	}
	return nil
}

// claimRoot records the command name of type t in roots, refusing one whose path another type
// already took: paths are untyped in Caps, the gates and CommandCap, so a slash command and a
// message command may not share one (ADR 0022 §1). The same name and type twice is left to
// earlierMatch.
func claimRoot(roots map[string]discord.ApplicationCommandType, name string, t discord.ApplicationCommandType) error {
	p := "/" + name
	if other, ok := roots[p]; ok && other != t {
		return fmt.Errorf("command path %s is both a %s and a %s command", p, typeName(other), typeName(t))
	}
	roots[p] = t
	return nil
}

func typeName(t discord.ApplicationCommandType) string {
	if t == discord.ApplicationCommandTypeMessage {
		return "message"
	}
	return "slash"
}

// checkPath checks the command path p of type t (slash or message) against its group g, what
// its Mount recorded (nil for a message command, which has no Mount) and the routes staged
// before it.
func checkPath(p string, t discord.ApplicationCommandType, g *handler.Mux, rec []recorded, routes []handler.Route) error {
	if !g.Match(p, discord.InteractionTypeApplicationCommand, int(t)) {
		return fmt.Errorf("command path %s has no handler in its Mount", p)
	}
	for _, r := range rec {
		if !r.slash || !matches(r.pattern, p) {
			continue
		}
		if len(splitPath(r.pattern)) != len(splitPath(p)) {
			return fmt.Errorf("command path %s reaches the handler for %s; register longer paths first", p, r.pattern)
		}
		break
	}
	if earlierMatch(p, t, routes) {
		return fmt.Errorf("command path %s is already handled by an earlier route", p)
	}
	return nil
}

// earlierMatch reports whether an earlier route would take p's command of type t or, for a
// slash command, its autocomplete.
func earlierMatch(p string, t discord.ApplicationCommandType, routes []handler.Route) bool {
	for _, r := range routes {
		if r.Match(p, discord.InteractionTypeApplicationCommand, int(t)) ||
			t == discord.ApplicationCommandTypeSlash && r.Match(p, discord.InteractionTypeAutocomplete, 0) {
			return true
		}
	}
	return false
}

// Discord's limits: a context-menu command's name, and message commands per guild (a sixth
// fails cmdsync's whole overwrite).
const (
	maxMessageCommandName = 32
	maxMessageCommands    = 5
)

// stageMessageCommands mounts each message command in its own group, after the module's slash
// commands, and checks it (stageMessageCommand) against the routes staged before it, the
// module's slash commands included.
func (h *Host) stageMessageCommands(s *staged, roots map[string]discord.ApplicationCommandType, routes []handler.Route) error {
	mc, ok := s.m.mod.(core.MessageCommander)
	if !ok {
		return nil
	}
	routes = slices.Clone(routes)
	for _, r := range s.routes {
		routes = append(routes, r)
	}
	all := mc.MessageCommands()
	for i := range all {
		g, err := h.stageMessageCommand(s, &all[i], roots, routes)
		if err != nil {
			return err
		}
		routes = append(routes, g)
	}
	return nil
}

// stageMessageCommand stages one message command of s's module at "/<name>", with the guard
// and the gate of its Cap: a valid name, a Cap that is Public or declared, a path no slash
// command's root takes (claimRoot) and no earlier route takes.
func (h *Host) stageMessageCommand(s *staged, cmd *core.MessageCommand, roots map[string]discord.ApplicationCommandType,
	routes []handler.Route,
) (*handler.Mux, error) {
	name := cmd.Create.Name
	if err := checkMessageCommandName(name); err != nil {
		return nil, err
	}
	if cmd.Handle == nil || cmd.Timeout < 0 {
		return nil, fmt.Errorf("message command %q: nil Handle or negative timeout", name)
	}
	if h.cfg.Access == nil || h.cfg.Members == nil {
		return nil, errNoAccess
	}
	p := "/" + name
	caps := map[string]core.CapID{p: cmd.Cap}
	if err := h.checkCaps("message command "+p+" Cap", caps, []string{p}); err != nil {
		return nil, err
	}
	n := 0
	for _, t := range roots {
		if t == discord.ApplicationCommandTypeMessage {
			n++
		}
	}
	if n >= maxMessageCommands {
		return nil, fmt.Errorf("message command %q: over Discord's %d message commands", name, maxMessageCommands)
	}
	if err := claimRoot(roots, name, discord.ApplicationCommandTypeMessage); err != nil {
		return nil, err
	}
	timeout := cmd.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	g := handler.New()
	g.Use(h.guard(s.m, timeout), h.gate(s.m, "", caps))
	if err := mount(func() { g.MessageCommand(p, cmd.Handle) }); err != nil {
		return nil, fmt.Errorf("message command %q: %w", name, err)
	}
	if err := checkPath(p, discord.ApplicationCommandTypeMessage, g, nil, routes); err != nil {
		return nil, err
	}
	s.routes = append(s.routes, g)
	s.gates = append(s.gates, Gate{Module: s.m.name, Kind: GateCommand, Key: p, Cap: cmd.Cap})
	if cmd.Offered != nil {
		s.offer(p, cmd.Offered)
	}
	s.cmds = append(s.cmds, cmd.Create)
	return g, nil
}

// checkMessageCommandName refuses a name Discord or the router can't take: empty or blank,
// with leading or trailing white space, over 32 characters, holding a "/" (a path separator) or
// a "{var}" (it would match every name).
func checkMessageCommandName(name string) error {
	if strings.TrimSpace(name) != name || name == "" || utf8.RuneCountInString(name) > maxMessageCommandName ||
		strings.Contains(name, "/") || isVar(name) {
		return fmt.Errorf("message command %q: name empty, padded, over %d characters, holding a / or a {var}",
			name, maxMessageCommandName)
	}
	return nil
}

// componentTypes are the component types a route can be registered for.
func componentTypes() []discord.ComponentType {
	return []discord.ComponentType{
		discord.ComponentTypeButton, discord.ComponentTypeStringSelectMenu, discord.ComponentTypeUserSelectMenu,
		discord.ComponentTypeRoleSelectMenu, discord.ComponentTypeMentionableSelectMenu,
		discord.ComponentTypeChannelSelectMenu,
	}
}

// checkCaptures fails if a command group would take a component or modal under a module's
// "/<name>/": a component, modal or any-type route whose first part is a module's name or a
// variable, or (for what a mounted router hides) one that matches a probe path. Command groups
// come before a module's components in the router, so such a route would run in their place.
func checkCaptures(groups []group, names map[string]bool) error {
	probes := make([]string, 0, 1+len(names))
	probes = append(probes, "/_") // no module can be named "_": only catch-alls match it
	for n := range names {
		probes = append(probes, "/"+n)
	}
	for _, g := range groups {
		for _, r := range g.rec {
			if first := splitPath(r.pattern)[0]; r.component && (isVar(first) || names[first]) {
				return fmt.Errorf("register %q: command route %s takes the component or modal /%s/…",
					g.owner, r.pattern, first)
			}
		}
		for _, base := range probes {
			for _, p := range []string{base, base + "/x"} {
				if takesComponent(g.r, p) {
					return fmt.Errorf("register %q: a command route takes the component or modal %s",
						g.owner, p)
				}
			}
		}
	}
	return nil
}

// checkRoutesGated fails for a command or autocomplete route a command's Mount registered that
// no Caps entry overlaps: one no path of the command can reach (a user, message or entry point
// command, a stray pattern). The gate refuses it at dispatch anyway; Register says so first.
// Component routes there are checkCaptures' concern.
func checkRoutesGated(groups []group) error {
	for _, g := range groups {
		for _, r := range g.rec {
			if r.component && !r.slash {
				continue
			}
			if !slices.ContainsFunc(slices.Collect(maps.Keys(g.caps)), func(k string) bool { return overlap(k, r.pattern) }) {
				return fmt.Errorf("register %q: command /%s: route %s has no Caps entry", g.owner, g.cmd, r.pattern)
			}
		}
	}
	return nil
}

func takesComponent(r handler.Route, p string) bool {
	if r.Match(p, discord.InteractionTypeModalSubmit, 0) {
		return true
	}
	for _, t := range componentTypes() {
		if r.Match(p, discord.InteractionTypeComponent, int(t)) {
			return true
		}
	}
	return false
}

// recorded is one route a command's Mount or a module's Components registered.
type recorded struct {
	pattern   string // full pattern, with the prefixes of enclosing Routes
	slash     bool   // can take a slash command
	component bool   // can take a component or modal
}

// recorder wraps the router handed to a Mount and records, in order, every route it
// registers, so the host can tell which handler each command path reaches and whether a route
// would take components. The router matches routes in registration order, depth first, which
// is the order recorded.
type recorder struct {
	handler.Router
	prefix string
	routes *[]recorded
}

func (r *recorder) note(pattern string, slash, component bool) {
	*r.routes = append(*r.routes, recorded{pattern: r.prefix + pattern, slash: slash, component: component})
}

func (r *recorder) child(sub handler.Router, prefix string) *recorder {
	return &recorder{Router: sub, prefix: r.prefix + prefix, routes: r.routes}
}

// Interaction records the pattern and registers h.
func (r *recorder) Interaction(pattern string, h handler.InteractionHandler) {
	r.note(pattern, true, true)
	r.Router.Interaction(pattern, h)
}

// Command records the pattern and registers h.
func (r *recorder) Command(pattern string, h handler.CommandHandler) {
	r.note(pattern, true, false)
	r.Router.Command(pattern, h)
}

// SlashCommand records the pattern and registers h.
func (r *recorder) SlashCommand(pattern string, h handler.SlashCommandHandler) {
	r.note(pattern, true, false)
	r.Router.SlashCommand(pattern, h)
}

// Component records the pattern and registers h.
func (r *recorder) Component(pattern string, h handler.ComponentHandler) {
	r.note(pattern, false, true)
	r.Router.Component(pattern, h)
}

// ButtonComponent records the pattern and registers h.
func (r *recorder) ButtonComponent(pattern string, h handler.ButtonComponentHandler) {
	r.note(pattern, false, true)
	r.Router.ButtonComponent(pattern, h)
}

// SelectMenuComponent records the pattern and registers h.
func (r *recorder) SelectMenuComponent(pattern string, h handler.SelectMenuComponentHandler) {
	r.note(pattern, false, true)
	r.Router.SelectMenuComponent(pattern, h)
}

// Modal records the pattern and registers h.
func (r *recorder) Modal(pattern string, h handler.ModalHandler) {
	r.note(pattern, false, true)
	r.Router.Modal(pattern, h)
}

// UserCommand records the pattern and registers h.
func (r *recorder) UserCommand(pattern string, h handler.UserCommandHandler) {
	r.note(pattern, false, false)
	r.Router.UserCommand(pattern, h)
}

// MessageCommand records the pattern and registers h.
func (r *recorder) MessageCommand(pattern string, h handler.MessageCommandHandler) {
	r.note(pattern, false, false)
	r.Router.MessageCommand(pattern, h)
}

// EntryPointCommand records the pattern and registers h.
func (r *recorder) EntryPointCommand(pattern string, h handler.EntryPointCommandHandler) {
	r.note(pattern, false, false)
	r.Router.EntryPointCommand(pattern, h)
}

// Route records the routes registered inside fn under pattern, and returns the sub-router
// wrapped, so routes registered on it later are recorded too.
func (r *recorder) Route(pattern string, fn func(r handler.Router)) handler.Router {
	var child *recorder
	r.Router.Route(pattern, func(sub handler.Router) {
		child = r.child(sub, pattern)
		fn(child)
	})
	return child
}

// Group records the routes registered inside fn.
func (r *recorder) Group(fn func(r handler.Router)) {
	r.Router.Group(func(sub handler.Router) { fn(r.child(sub, "")) })
}

// Mount is refused: a mounted router hides its patterns from the gate's completeness check
// (ADR 0018 §1). mount turns the panic into Register's error.
func (r *recorder) Mount(pattern string, _ handler.Router) {
	panic(fmt.Sprintf("Mount(%q): refused, register each pattern so its gate can be checked", r.prefix+pattern)) //nolint:forbidigo // mount turns it into Register's error
}

// With is refused, as Mount: disgo's With returns a router the recorder doesn't wrap.
func (r *recorder) With(...handler.Middleware) handler.Router {
	panic(fmt.Sprintf("With under %q: refused, register each pattern so its gate can be checked", r.prefix+"/")) //nolint:forbidigo // mount turns it into Register's error
}

// Autocomplete records the pattern and registers h.
func (r *recorder) Autocomplete(pattern string, h handler.AutocompleteHandler) {
	r.note(pattern, false, false)
	r.Router.Autocomplete(pattern, h)
}

// matches reports whether path matches pattern the way handler.Mux does: by prefix, part by
// part, with "{var}" parts matching anything.
func matches(pattern, path string) bool {
	pp, parts := splitPath(pattern), splitPath(path)
	if len(parts) < len(pp) {
		return false
	}
	for i, x := range pp {
		if !isVar(x) && x != parts[i] {
			return false
		}
	}
	return true
}

func isVar(part string) bool {
	return strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}")
}

func splitPath(p string) []string {
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// componentsOnly is a module with Components but without ComponentCaps: no core.Interactive,
// which the host would otherwise skip silently, leaving its custom IDs unanswered.
type componentsOnly interface {
	Components(r handler.Router)
}

// stageComponents mounts the module's components under "/<name>" with its timeout and the gate
// of its ComponentCaps, which must cover exactly the patterns Components registers.
func (h *Host) stageComponents(s *staged) error {
	in, ok := s.m.mod.(core.Interactive)
	if !ok {
		if _, half := s.m.mod.(componentsOnly); half {
			return errors.New("components without ComponentCaps")
		}
		return nil
	}
	if h.cfg.Access == nil || h.cfg.Members == nil {
		return errNoAccess
	}
	caps := maps.Clone(in.ComponentCaps())
	var rec []recorded
	g := handler.New()
	err := mount(func() {
		g.Route("/"+s.m.name, func(r handler.Router) {
			r.Use(h.guard(s.m, s.m.timeout), h.gate(s.m, "/"+s.m.name, caps))
			in.Components(&recorder{Router: r, routes: &rec})
		})
	})
	if err != nil {
		return fmt.Errorf("components: %w", err)
	}
	patterns := make([]string, len(rec))
	for i, r := range rec {
		patterns[i] = r.pattern
	}
	if err := h.checkCaps("ComponentCaps", caps, patterns); err != nil {
		return err
	}
	s.routes = append(s.routes, g)
	for _, p := range patterns {
		s.gates = append(s.gates, Gate{Module: s.m.name, Kind: GateComponent, Key: "/" + s.m.name + p, Cap: caps[p]})
	}
	return nil
}

// mount runs a module's Mount or Components, turning disgo's panics on a bad pattern into an
// error.
func mount(fn func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("mount panicked: %v", p)
		}
	}()
	fn()
	return nil
}

func stageJobs(s *staged) error {
	w, ok := s.m.mod.(core.Worker)
	if !ok {
		return nil
	}
	seen := make(map[string]bool)
	for _, j := range w.Jobs() {
		if j.Name == "" || j.Run == nil || seen[j.Name] {
			return fmt.Errorf("job %q: empty or repeated name, or nil Run", j.Name)
		}
		seen[j.Name] = true
		s.m.jobs = append(s.m.jobs, j)
	}
	return nil
}

// commandPaths lists the full paths of c as the router sees them: "/name", or one per
// subcommand ("/name/sub", "/name/group/sub").
func commandPaths(c discord.SlashCommandCreate) []string {
	base := "/" + c.Name
	var out []string
	for _, o := range c.Options {
		switch o := o.(type) {
		case discord.ApplicationCommandOptionSubCommand:
			out = append(out, base+"/"+o.Name)
		case discord.ApplicationCommandOptionSubCommandGroup:
			for _, sub := range o.Options {
				out = append(out, base+"/"+o.Name+"/"+sub.Name)
			}
		default: // a plain option: the command itself is the path
		}
	}
	if len(out) == 0 {
		out = []string{base}
	}
	return out
}

// Chain sets the message chain: steps run in order for each guild message, sharded by author.
// It fails unless every step is a registered module, none repeats, every registered Trigger
// is a step, the client receives guild messages, and a shard admits the largest message create.
// Call it once, after Register and before
// Start.
func (h *Host) Chain(steps ...core.Trigger) error {
	if h.started || h.chain != nil {
		return errors.New("chain: call once, before Start")
	}
	if len(steps) > 0 && !h.cfg.Intents.Has(gateway.IntentGuildMessages) {
		return errors.New("chain: needs the guild messages intent")
	}
	c := &chain{log: h.log.With(slog.String("module", chainName))}
	in := make(map[*module]bool)
	for _, t := range steps {
		m := h.moduleOf(t)
		if m == nil {
			return fmt.Errorf("chain: step %T is not a registered module", t)
		}
		if in[m] {
			return fmt.Errorf("chain: %q appears twice", m.name)
		}
		in[m] = true
		c.steps = append(c.steps, step{m: m, t: t})
	}
	for _, m := range h.mods {
		if _, ok := m.mod.(core.Trigger); ok && !in[m] {
			return fmt.Errorf("chain: trigger %q is not in the chain", m.name)
		}
	}
	c.shards = newShards(h.cfg.Shards, h.cfg.MaxQueue, h.cfg.MaxQueueBytes, false, &c.c) // creates only
	if len(steps) > 0 {
		if err := c.shards.admits(h.events[reflect.TypeFor[*events.GuildMessageCreate]()]); err != nil {
			return fmt.Errorf("chain: %w", err)
		}
	}
	h.chain = c
	return nil
}

// moduleOf finds the registered module that is t. A comparable type holding an uncomparable
// value makes == panic; such a step matches nothing.
func (h *Host) moduleOf(t core.Trigger) (found *module) {
	defer func() {
		if recover() != nil {
			found = nil
		}
	}()
	tt := reflect.TypeOf(t)
	if tt == nil || !tt.Comparable() {
		return nil
	}
	for _, m := range h.mods {
		if reflect.TypeOf(m.mod) == tt && any(m.mod) == any(t) {
			return m
		}
	}
	return nil
}
