// Package settingsapi is the dashboard's settings section (ADR 0006 §8): it lists every settings
// group with its fields for the form, saves a change to one group through settings.Group.Set (so
// it is validated, stored, audited and live as every editor's is), lists the groups' revisions
// with what each changed, and lists the server's channels and roles from the bot's cache for the
// pickers. An editor, like settingscli: it
// imports shared packages only, and only cmd/kei-kun imports it.
package settingsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Editor is what the section uses of a settings group (*settings.Group, added with
// settings.Register).
type Editor interface {
	Name() string
	Module() string
	Title() core.Msg
	Fields() []settings.FieldInfo
	Scopes() []settings.ScopeInfo
	Defaults() (map[string]json.RawMessage, error)
	Snapshot() settings.Doc
	Set(ctx context.Context, a settings.Actor, p settings.Patch) (settings.Doc, error)
	History(ctx context.Context, before int64, limit int) ([]settings.Change, error)
}

// Revisions lists every group's revisions (*settings.Registry).
type Revisions interface {
	History(ctx context.Context, f settings.HistoryFilter) ([]settings.GroupChange, error)
}

// Directory names people (people.Resolver).
type Directory interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// Cache is what the section reads from the bot's gateway caches (the client's Caches): channels
// and roles, and a member's permissions in a channel, for which channels the viewer may see.
type Cache interface {
	ChannelsForGuild(guildID snowflake.ID) iter.Seq[discord.GuildChannel]
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
	Role(guildID, roleID snowflake.ID) (discord.Role, bool)
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// Scopes names a scope, for the scope lists, and a capability, for the
// refusals (access.Service).
type Scopes interface {
	ScopeLabel(scope core.ScopeID) (core.Msg, bool)
	Label(c core.CapID) (core.Msg, bool)
}

// locales picks the printer of a request, and the server's for the audit summaries
// (i18n.Locales).
type locales interface {
	ForRequest(r *http.Request) *i18n.Printer
	ForServer() *i18n.Printer
}

// Deps are what the section uses.
type Deps struct {
	Groups  []Editor     // in registration order; the access group is left out
	Cache   Cache        // required
	GuildID snowflake.ID // required: the bound server
	// Locales picks the printer of each request, which renders the groups' text and field errors,
	// and the server's, which renders the audit summaries (i18n.NewLocales); required.
	Locales locales
	// Scopes names each group's scope lists; required.
	Scopes Scopes
	// Revisions lists the groups' history and People names its members; required.
	Revisions Revisions
	People    Directory
	// Running is the mode each feature module runs in (ADR 0020 §5), "" for a name that is no
	// feature module: a group's Restart is also set when the modules group stores another mode
	// for its module, and the modules group's when it does for any. nil: no mode applies.
	Running func(module string) core.Mode
	// Description reads the bot's description from Discord; required.
	Description func(ctx context.Context) (string, error)
}

// API is the settings section, a webapi.Provider. Create it with New.
type API struct {
	groups  []Editor
	cache   Cache
	guildID snowflake.ID
	locales locales
	scopes  Scopes
	history Revisions
	people  Directory
	running func(module string) core.Mode

	readDescription func(ctx context.Context) (string, error)
}

var _ webapi.Provider = (*API)(nil)

// New returns the section over deps' groups.
func New(deps Deps) (*API, error) {
	switch {
	case deps.Cache == nil:
		return nil, errors.New("settingsapi: no cache")
	case deps.GuildID == 0:
		return nil, errors.New("settingsapi: no guild ID")
	case deps.Locales == nil:
		return nil, errors.New("settingsapi: no locales")
	case deps.Scopes == nil:
		return nil, errors.New("settingsapi: no scopes")
	case deps.Revisions == nil:
		return nil, errors.New("settingsapi: no revisions")
	case deps.People == nil:
		return nil, errors.New("settingsapi: no directory")
	case deps.Description == nil:
		return nil, errors.New("settingsapi: no description")
	}
	groups := make([]Editor, 0, len(deps.Groups))
	for _, g := range deps.Groups {
		if g == nil {
			return nil, errors.New("settingsapi: nil group")
		}
		if g.Name() != accessGroup {
			groups = append(groups, g)
		}
	}
	return &API{
		groups: groups, cache: deps.Cache, guildID: deps.GuildID, locales: deps.Locales, scopes: deps.Scopes,
		history: deps.Revisions, people: deps.People, running: deps.Running,
		readDescription: deps.Description,
	}, nil
}

// Name implements webapi.Provider: the section mounts under /api/m/settings.
func (a *API) Name() string { return "settings" }

// Title implements webapi.Provider.
func (a *API) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: settings.view.
func (a *API) Cap() core.CapID { return CapView }

// Capabilities implements core.Capable: Capabilities of the section's groups.
func (a *API) Capabilities() []core.Capability { return Capabilities(a.groups) }

// API implements webapi.Provider. Every route is under settings.view; a PATCH checks the group's
// capability, and settings.protected for a protected key, itself (checkKeys).
func (a *API) API(r *webapi.Router) {
	view := r.Need(CapView)
	webapi.Get(view, PathGroups, a.index)
	webapi.Patch(view, PathGroup, a.patch)
	webapi.Get(view, PathHistory, a.revisions)
	webapi.Get(view, PathRevision, a.revision)
	webapi.Get(view, PathChannels, a.channels)
	webapi.Get(view, PathRoles, a.roles)
	webapi.Get(view, PathDescription, a.description)
}

// description answers GET /bot/description.
func (a *API) description(r *http.Request) (Description, error) {
	text, err := a.readDescription(r.Context())
	if err != nil {
		return Description{}, fmt.Errorf("%w: %w", &webapi.Error{
			Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable,
		}, err)
	}
	return Description{Description: text}, nil
}

// index answers GET /groups.
func (a *API) index(r *http.Request) (Index, error) {
	v := webapi.ViewerOf(r)
	p := a.locales.ForRequest(r)
	sees := a.channelView(v)
	out := Index{Groups: make([]Group, 0, len(a.groups))}
	for _, g := range a.groups {
		wire, err := a.wireGroup(g, g.Snapshot(), v, p, sees)
		if err != nil {
			return Index{}, err
		}
		out.Groups = append(out.Groups, wire)
	}
	return out, nil
}

// group finds the group the request's {group} names; a 404 is audited with the name.
func (a *API) group(r *http.Request) (Editor, error) {
	name := r.PathValue("group")
	for _, g := range a.groups {
		if g.Name() == name {
			return g, nil
		}
	}
	a.audit(r, msgAuditNoGroup(core.Quoted(name)))
	return nil, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
}

// patch answers PATCH /groups/{group}: the change is checked for keys the group doesn't have
// and for the capabilities it needs (the group's, settings.protected for a protected key), then saved with Set, which validates the document, writes it with
// its history row (the viewer as author, via dashboard) and installs it for the running bot.
// 200 with the group as it is now (unchanged, same version, when the change changes nothing);
// 409 conflict with the group as it is now in the envelope's data; 422 validation with every
// problem of the patched document. The body is decoded as a Patch here, once the group is
// known, so a refused body is audited with the group.
func (a *API) patch(r *http.Request, body jsontext.Value) (Group, error) {
	g, err := a.group(r)
	if err != nil {
		return Group{}, err
	}
	a.audit(r, msgAuditBadRequest(g.Name()))
	var req Patch
	if derr := webapi.Decode(bytes.NewReader(body), &req); derr != nil {
		return Group{}, fmt.Errorf("settings group %s: %w", g.Name(), derr) // a 400 *webapi.Error
	}
	// Named first, so a refused attempt is audited with what it tried.
	keys := patchKeys(req)
	tried := strings.Join(keys, ", ")
	a.audit(r, msgAuditPatch(g.Name(), tried, "no", 0, ""))
	v := webapi.ViewerOf(r)
	fields := g.Fields()
	if refused := checkKeys(fields, req); refused != nil {
		return Group{}, refused
	}
	if refused := a.checkKeyCaps(g, fields, keys, v); refused != nil {
		return Group{}, refused
	}
	p := a.locales.ForRequest(r)
	sees := a.channelView(v)
	before := g.Snapshot()
	doc, err := g.Set(r.Context(), settings.Actor{UserID: v.UserID, Via: settings.ViaDashboard}, settings.Patch{
		BaseVersion: req.BaseVersion, Values: maps.Clone(req.Values), Reset: slices.Clone(req.Reset),
	})
	if after := g.Snapshot(); err != nil && after.Version != before.Version {
		// A refused attempt put another stored version in use than the one the group showed (a
		// CLI write since; ADR 0004 §5: Set installs the row on a conflict or refusal too).
		a.audit(r, msgAuditPatch(g.Name(), tried, "yes", int(after.Version), after.Via))
	}
	var invalid settings.ValidationError
	switch {
	case errors.Is(err, settings.ErrConflict):
		cur, werr := a.wireGroup(g, doc, v, p, sees)
		if werr != nil {
			return Group{}, werr
		}
		return Group{}, &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Data: cur}
	case errors.As(err, &invalid):
		return Group{}, &webapi.Error{
			Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: msgInvalid(),
			Fields: a.fieldErrors(p, fields, invalid.Fields, sees),
		}
	case err != nil:
		return Group{}, fmt.Errorf("save settings group %s: %w", g.Name(), err)
	}
	if doc.Version == req.BaseVersion {
		a.audit(r, msgAuditNoChange(g.Name()))
	} else {
		changed := keys
		if before.Version == req.BaseVersion {
			changed = changedKeys(fields, before.Values, doc.Values)
		}
		normalised := "no"
		if len(changed) == 0 {
			normalised = "yes" // only stored forms rewritten
		}
		a.audit(r, msgAuditSaved(g.Name(), int(doc.Version), normalised, strings.Join(changed, ", ")))
	}
	return a.wireGroup(g, doc, v, p, sees)
}

// audit sets the request's audit summary to m, rendered now in the server's locale: the row
// keeps it as written (ADR 0007 §1).
func (a *API) audit(r *http.Request, m core.Msg) {
	webapi.SetAuditSummary(r, a.locales.ForServer().Text(m))
}

// checkKeys refuses a patch naming a key the group has no field for (400 unknown_setting; a
// stored key no field knows can't be reset here) or a key both set and reset (400).
func checkKeys(fields []settings.FieldInfo, req Patch) error {
	for _, key := range patchKeys(req) {
		if !slices.ContainsFunc(fields, func(f settings.FieldInfo) bool { return f.Key == key }) {
			return &webapi.Error{
				Status: http.StatusBadRequest, Code: CodeUnknownSetting, Msg: msgUnknownSetting(key),
			}
		}
	}
	for _, key := range req.Reset {
		if _, ok := req.Values[key]; ok {
			return &webapi.Error{
				Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: msgSetAndReset(key),
			}
		}
	}
	return nil
}

// checkKeyCaps refuses a viewer without the group's capability, or without what a key among keys
// (all of them fields, checkKeys saw to it) needs besides (lacks).
func (a *API) checkKeyCaps(g Editor, fields []settings.FieldInfo, keys []string, v webapi.Viewer) *webapi.Error {
	if !v.Can(CapGroup(g.Name())) {
		return a.missing(CapGroup(g.Name()))
	}
	for i := range fields {
		if !slices.Contains(keys, fields[i].Key) {
			continue
		}
		if c := lacks(&fields[i], v); c != "" {
			return a.missing(c)
		}
	}
	return nil
}

// lacks is the first capability v is missing to change f, besides its group's: CapProtected for a
// protected setting, then the setting's own in order (settings.Opts.Caps). "" for none.
func lacks(f *settings.FieldInfo, v webapi.Viewer) core.CapID {
	if f.Protected && !v.Can(CapProtected) {
		return CapProtected
	}
	for _, c := range f.Caps {
		if !v.Can(c) {
			return c
		}
	}
	return ""
}

// patchKeys are the keys a patch sets or resets, sorted, once each.
func patchKeys(req Patch) []string {
	keys := slices.Collect(maps.Keys(req.Values))
	keys = append(keys, req.Reset...)
	slices.Sort(keys)
	return slices.Compact(keys)
}

// changedKeys are the fields' keys whose value in use differs between two documents, in spec
// order: a key absent from one stands for the default, which reads the same on both sides, so
// only a stored key compared with a stored value or its absence counts.
func changedKeys(fields []settings.FieldInfo, before, after map[string]json.RawMessage) []string {
	var out []string
	for i := range fields {
		f := &fields[i]
		b, inB := before[f.Key]
		c, inC := after[f.Key]
		if inB != inC || inB && !settings.SameValue(*f, b, c) {
			out = append(out, f.Key)
		}
	}
	return out
}

// Restart reports whether doc, the document in use of the group g, applies in full only after a restart:
// its module has been down since start, or modeRestart.
func (a *API) Restart(g Editor, doc settings.Doc) bool { return doc.Restart || a.modeRestart(g) }

// modeRestart reports whether a restart would change a module mode that concerns g: for the
// modules group, any feature module's stored mode differing from the one it runs in; for another
// group, its own module's (ADR 0020 §5).
func (a *API) modeRestart(g Editor) bool {
	if a.running == nil {
		return false
	}
	i := slices.IndexFunc(a.groups, func(e Editor) bool { return e.Name() == settings.ModulesGroup })
	if i < 0 {
		return false
	}
	modules := a.groups[i]
	stored, _ := settings.ModesOf(modules.Fields(), modules.Snapshot().Values)
	if g.Name() == settings.ModulesGroup {
		for name, mode := range stored {
			if run := a.running(name); run != "" && run != mode {
				return true
			}
		}
		return false
	}
	mode, ok := stored[g.Module()]
	run := a.running(g.Module())
	return ok && run != "" && run != mode
}
