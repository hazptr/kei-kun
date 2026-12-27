// Package accessapi is the dashboard's Access page API (ADR 0018 §8): the catalog and the access
// group resolved against it, a change to the group authorised against its base revision record
// by record (access.manage, or a scope's editor) and checked against the declarations before it
// is saved through settings.Group.Set, what one member holds and why, and the group's
// revisions. Its routes are the dashboard's own (/api/access…), mounted behind the dashboard's
// session, CSRF, rate limit and audit like every other. An editor like settingsapi: only
// cmd/kei-kun imports it; it lives under internal/access because it reads the access types.
package accessapi

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"log/slog"
	"net/http"
	"reflect"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// service is the access service (access.Service).
type service interface {
	Catalog() *access.Catalog
	Explain(m core.Member) access.Explanation
}

// editor is the access settings group (*settings.Group, registered).
type editor interface {
	Fields() []settings.FieldInfo
	Snapshot() settings.Doc
	Set(ctx context.Context, a settings.Actor, p settings.Patch) (settings.Doc, error)
	History(ctx context.Context, before int64, limit int) ([]settings.Change, error)
}

// roleCache is the server's roles from the bot's gateway cache (the client's Caches).
type roleCache interface {
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
}

// MemberReader reads a member as Discord has them now (the dashboard's access check, by REST):
// ErrNotMember (wrapped or not) for a user who isn't one; any other error is Discord failing.
type MemberReader interface {
	Member(ctx context.Context, user snowflake.ID) (core.Member, error)
}

// ErrNotMember is a MemberReader's answer for a user who isn't a member of the server.
var ErrNotMember = errors.New("not a member")

// directory names people (people.Resolver).
type directory interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// poster posts to a log channel (logpost.Poster).
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, p logpost.Post)
}

// locales picks the printer of a request, and the server's for the audit summaries and the mod
// log (i18n.Locales).
type locales interface {
	ForRequest(r *http.Request) *i18n.Printer
	ForServer() *i18n.Printer
}

// Deps are what the API uses.
type Deps struct {
	Service service      // required: the access service
	Group   editor       // required: the access settings group
	GuildID snowflake.ID // required: the bound server; @everyone's ID
	Roles   roleCache    // required
	Members MemberReader // required: for the member check
	People  directory    // required: names the member checked and the revisions' authors
	// Posts and Shared post each change to the mod log (shared.log_mod); Shared nil (the shared
	// group invalid) posts nothing.
	Posts  poster // required
	Shared core.Source[core.Shared]
	// Locales is required.
	Locales locales
	// Titles names a declarer (a module's label); false for one it doesn't know, which the
	// API names itself (the dashboard, the settings, access, status) or shows by name.
	Titles func(declarer string) (core.Msg, bool)
	// Home names the declarer a capability is shown under, when that is another one than its own (a
	// module's settings capability); nil: none is.
	Home func(c core.CapID) (declarer string, ok bool)
	// Picker is the capabilities gating a command Discord's picker hides, each with the permissions
	// it is shown to (cmdsync); nil none. Called per request.
	Picker func() map[core.CapID][]discord.Permissions
	Log    *slog.Logger // required
}

// API is the Access page's API. Create it with New.
type API struct {
	svc     service
	group   editor
	spec    settings.Spec[access.Settings]
	guild   snowflake.ID
	roles   roleCache
	members MemberReader
	people  directory
	posts   poster
	shared  core.Source[core.Shared]
	locales locales
	titles  func(string) (core.Msg, bool)
	home    func(core.CapID) (string, bool)
	picker  func() map[core.CapID][]discord.Permissions
	log     *slog.Logger
}

// New returns the API over deps.
func New(deps Deps) (*API, error) {
	switch {
	case deps.Service == nil || deps.Group == nil:
		return nil, errors.New("accessapi: no access service or group")
	case deps.GuildID == 0:
		return nil, errors.New("accessapi: no guild ID")
	case deps.Roles == nil || deps.Members == nil || deps.People == nil:
		return nil, errors.New("accessapi: no roles, members or people")
	case deps.Posts == nil || deps.Locales == nil || deps.Log == nil:
		return nil, errors.New("accessapi: no poster, locales or logger")
	}
	return &API{
		svc: deps.Service, group: deps.Group, spec: access.SettingsSpec(deps.GuildID), guild: deps.GuildID,
		roles: deps.Roles, members: deps.Members, people: deps.People, posts: deps.Posts, shared: deps.Shared,
		locales: deps.Locales, titles: deps.Titles, home: deps.Home, picker: deps.Picker, log: deps.Log.With(slog.String("module", "accessapi")),
	}, nil
}

// patchBodyLimit bounds a PATCH: a whole document of 128 grants of 25 roles fits.
const patchBodyLimit = 256 << 10

// Endpoints are the routes, for the dashboard to mount as its own: every one under
// dashboard.use; the PATCH checks the capability each difference needs itself.
func (a *API) Endpoints() []webapi.Endpoint {
	return []webapi.Endpoint{
		{Method: http.MethodGet, Path: PathAccess, Kind: webapi.KindRead, Cap: webapi.CapUse, Serve: a.get, Resp: reflect.TypeFor[Access]()},
		{
			Method: http.MethodPatch, Path: PathAccess, Kind: webapi.KindChange, Cap: webapi.CapUse,
			BodyLimit: patchBodyLimit, Serve: a.patch, Confirm: true, Req: reflect.TypeFor[Patch](), Resp: reflect.TypeFor[Access](),
		},
		{Method: http.MethodGet, Path: PathCheck, Kind: webapi.KindRead, Cap: webapi.CapUse, Serve: a.check, Resp: reflect.TypeFor[Check]()},
		{Method: http.MethodGet, Path: PathHistory, Kind: webapi.KindRead, Cap: webapi.CapUse, Serve: a.history, Resp: reflect.TypeFor[History]()},
	}
}

// get answers GET /api/access.
func (a *API) get(w http.ResponseWriter, r *http.Request) error {
	if err := webapi.Params(r); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return answer(w, a.view(r, a.group.Snapshot()))
}

// answer writes v as 200.
func answer(w http.ResponseWriter, v any) error {
	return webapi.WriteJSON(w, http.StatusOK, v) //nolint:wrapcheck // the response's own write
}

// view is the page for doc, the stored document, as the request's viewer sees it.
func (a *API) view(r *http.Request, doc settings.Doc) Access {
	v := webapi.ViewerOf(r)
	p := a.locales.ForRequest(r)
	cat := a.svc.Catalog()
	stored, problems := settings.Decode(a.spec, doc.Values)
	res := cat.Resolve(stored)
	// What the viewer may change is judged as a save judges it: on the stored document.
	holds := cat.Holder(stored)
	can := func(c core.CapID) bool { return holds(v.Member, c) }
	out := Access{
		Revision: doc.Version, Via: doc.Via, Restart: doc.Restart, Everyone: a.guild,
		Problems: a.problems(p, problems), Manage: can(access.CapManage), Skipped: []Skipped{},
		Limits: Limits{
			CustomGroups: access.MaxCustomGroups, GroupRoles: access.MaxGroupRoles, GroupID: access.MaxGroupID,
			GroupName: access.MaxGroupName,
		},
	}
	if doc.Exists && !doc.UpdatedAt.IsZero() {
		at := doc.UpdatedAt
		out.UpdatedAt = &at
	}
	if doc.UpdatedBy != 0 {
		out.UpdatedBy = doc.UpdatedBy.String()
	}
	out.Roles, out.RolesKnown = a.serverRoles()
	out.Groups = a.groupsView(p, stored)
	ignored := map[string]access.Record{}
	for _, rec := range res.Skipped {
		ignored[rec.Kind+" "+rec.ID] = rec
		out.Skipped = append(out.Skipped, Skipped{Kind: rec.Kind, ID: rec.ID, Stale: rec.Stale, Reason: p.Text(a.reason(rec, stored))})
	}
	picker := map[core.CapID][]discord.Permissions{}
	if a.picker != nil {
		picker = a.picker()
	}
	for _, d := range a.atHome(cat.Declarers()) {
		if len(d.Caps)+len(d.Scopes) > 0 {
			out.Declarers = append(out.Declarers, a.declarerView(p, can, d, stored, res, ignored, picker))
		}
	}
	return out
}

// atHome is ds with each capability under the declarer Home names, after that one's own; a declarer
// that isn't among them leaves it where it is.
func (a *API) atHome(ds []access.Declarer) []access.Declarer {
	if a.home == nil {
		return ds
	}
	moved := make([][]core.Capability, len(ds))
	for i := range ds {
		ds[i].Caps = slices.DeleteFunc(slices.Clone(ds[i].Caps), func(c core.Capability) bool {
			name, ok := a.home(c.ID)
			to := slices.IndexFunc(ds, func(d access.Declarer) bool { return d.Name == name })
			if !ok || to < 0 || to == i {
				return false
			}
			moved[to] = append(moved[to], c)
			return true
		})
	}
	for i := range ds {
		ds[i].Caps = append(ds[i].Caps, moved[i]...)
	}
	return ds
}

// declarerView is one declarer's capabilities and scopes.
func (a *API) declarerView(p *i18n.Printer, can func(core.CapID) bool, d access.Declarer, stored access.Settings, res access.Resolved,
	ignored map[string]access.Record, picker map[core.CapID][]discord.Permissions,
) Declarer {
	out := Declarer{Name: d.Name, Title: p.Text(a.title(d.Name)), Caps: []Capability{}, Scopes: []Scope{}}
	for i := range d.Caps {
		c := &d.Caps[i]
		cv := Capability{
			ID: string(c.ID), Label: p.Text(c.Label), Help: p.Text(c.Help), Default: wireGrant(c.Default),
			Grant: wireGrant(res.Grants[c.ID]), Changed: res.CapChanged[c.ID], Required: c.Required,
			Dangerous: c.Dangerous, Locked: c.Locked, Sensitive: c.Sensitive, EveryoneOK: c.EveryoneOK,
			Picker: []string{},
		}
		for _, perm := range picker[c.ID] {
			cv.Picker = append(cv.Picker, core.PermissionName(perm))
		}
		if c.Permission != 0 {
			cv.Permission = core.PermissionName(c.Permission)
		}
		if j := slices.IndexFunc(stored.Grants, func(g access.GrantRecord) bool { return g.Capability == string(c.ID) }); j >= 0 {
			g := stored.Grants[j]
			cv.Stored = &Grant{Groups: orEmpty(g.Groups), Roles: orEmpty(g.Roles), Hand: g.Hand}
		}
		if rec, ok := ignored[access.KindGrant+" "+string(c.ID)]; ok {
			cv.Ignored = p.Text(a.reason(rec, stored))
		}
		out.Caps = append(out.Caps, cv)
	}
	cat := a.svc.Catalog()
	for i := range d.Scopes {
		sc, _ := cat.Scope(d.Scopes[i].ID) // declared: the declarer's own
		sv := Scope{
			ID: string(sc.ID), Label: p.Text(sc.Label), Help: p.Text(sc.Help), Search: p.Text(sc.Search), Default: wireMembers(access.Members{Groups: sc.Default}),
			Members: wireMembers(res.Scopes[sc.ID]), Changed: res.ScopeChanged[sc.ID], Editor: string(sc.Editor), Editable: can(sc.Editor),
		}
		if rec, ok := ignored[access.KindScope+" "+string(sc.ID)]; ok {
			// Only Remove (access.manage) changes a record the bot doesn't apply.
			sv.Ignored, sv.Editable = p.Text(a.reason(rec, stored)), can(access.CapManage)
		}
		out.Scopes = append(out.Scopes, sv)
	}
	return out
}

// title is a declarer's heading.
func (a *API) title(name string) core.Msg {
	if a.titles != nil {
		if m, ok := a.titles(name); ok {
			return m
		}
	}
	switch name {
	case "dashboard":
		return msgTitleDashboard()
	case "settings":
		return msgTitleSettings()
	case access.Name:
		return msgTitleAccess()
	case "status":
		return msgTitleStatus()
	case "shadowlog":
		return msgTitleShadowLog()
	}
	return core.Literal(name)
}

// groupsView is Staff, Moderators and doc's custom groups, each with the records naming it.
func (a *API) groupsView(p *i18n.Printer, doc access.Settings) []Group {
	used := func(id string) []string {
		out := []string{}
		for _, g := range doc.Grants {
			if slices.Contains(g.Groups, id) {
				out = append(out, g.Capability)
			}
		}
		for _, s := range doc.Scopes {
			if slices.Contains(s.Groups, id) {
				out = append(out, s.Scope)
			}
		}
		return out
	}
	staff, _ := access.BuiltinName(core.GroupStaff)
	mods, _ := access.BuiltinName(core.GroupModerators)
	out := make([]Group, 0, 2+len(doc.Groups))
	out = append(out,
		Group{ID: string(core.GroupStaff), Name: p.Text(staff), Builtin: true, Roles: orEmpty(doc.StaffRoles), UsedBy: used(string(core.GroupStaff))},
		Group{
			ID: string(core.GroupModerators), Name: p.Text(mods), Builtin: true, Roles: orEmpty(doc.ModeratorRoles),
			UsedBy: used(string(core.GroupModerators)),
		},
	)
	for _, g := range doc.Groups {
		out = append(out, Group{ID: g.ID, Name: g.Name, Roles: orEmpty(g.Roles), UsedBy: used(g.ID)})
	}
	return out
}

// serverRoles are the server's roles from the cache, highest first; false while it has none
// (the server isn't cached).
func (a *API) serverRoles() ([]Role, bool) {
	out := []Role{}
	for r := range a.roles.Roles(a.guild) {
		out = append(out, Role{ID: r.ID, Name: r.Name, Color: r.Color, Position: r.Position, Managed: r.Managed})
	}
	slices.SortFunc(out, func(x, y Role) int {
		return cmp.Or(cmp.Compare(y.Position, x.Position), cmp.Compare(x.ID, y.ID))
	})
	return out, len(out) > 0
}

// problems renders a stored document's problems; [] none.
func (a *API) problems(p *i18n.Printer, problems []core.FieldError) []webapi.FieldError {
	out := make([]webapi.FieldError, 0, len(problems))
	fields := a.group.Fields()
	for _, e := range problems {
		out = append(out, webapi.FieldError{
			Field: e.Field(), Code: string(e.Msg().ID), Message: settings.FormMessage(p, fields, e, a.roleNames()),
		})
	}
	return out
}

// roleNames names a role in a problem as "@name" from the cache.
func (a *API) roleNames() settings.Names {
	names := map[snowflake.ID]string{}
	for r := range a.roles.Roles(a.guild) {
		names[r.ID] = r.Name
	}
	return func(_ settings.Kind, id snowflake.ID) (string, bool) {
		n, ok := names[id]
		return "@" + n, ok
	}
}

// reason is why a record isn't applied, for the page.
func (a *API) reason(rec access.Record, doc access.Settings) core.Msg {
	switch {
	case rec.Stale:
		return msgReasonStale()
	case rec.Reason == access.ReasonLocked:
		return msgReasonLocked()
	case rec.Reason == access.ReasonHand:
		return msgReasonHand()
	case rec.Reason == access.ReasonEveryone && rec.Via != "":
		return msgReasonEveryoneVia(groupName(doc, rec.Via))
	case rec.Reason == access.ReasonEveryone:
		return msgReasonEveryone()
	}
	return core.Literal(rec.Reason)
}

// groupName is a custom group's name in doc, else its ID.
func groupName(doc access.Settings, id string) string {
	for _, g := range doc.Groups {
		if g.ID == id {
			return g.Name
		}
	}
	return id
}

func wireGrant(g core.Grant) Grant {
	return Grant{Groups: groupStrings(g.Groups), Roles: orEmpty(g.Roles), Hand: g.Hand}
}

func wireMembers(m access.Members) Members {
	return Members{Groups: groupStrings(m.Groups), Roles: orEmpty(m.Roles)}
}

func groupStrings(gs []core.GroupID) []string {
	out := make([]string, len(gs))
	for i, g := range gs {
		out[i] = string(g)
	}
	return out
}

// orEmpty is s, or an empty slice for nil, so the wire has [] and never null.
func orEmpty[E any](s []E) []E {
	if s == nil {
		return []E{}
	}
	return s
}
