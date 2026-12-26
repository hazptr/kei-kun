package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/apicli"
	"github.com/hazptr/kei-kun/internal/clisock"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The local API (ADR 0043): the sections' and the dashboard's routes a second time, on a mux of its
// own that only the CLI's socket serves (serveLocal). The web server's handler never has it.

// ByHeader names the member a request over the socket acts as, by user ID; without it the bot acts. An empty
// one is refused: a command whose member came out empty must not get the bot's rights.
// The web server's gate reads no such header.
const ByHeader = apicli.ByHeader

// PathInstall answers POST with Installed: the group's stored settings are put in use. Only the
// socket has it.
const PathInstall = "/api/cli/settings/{group}"

// Installed is PathInstall's answer.
type Installed struct {
	Restart bool `json:"restart"` // it applies in full only after a restart
}

// ErrNoGroup is Deps.Install's error for a settings group there is none of.
var ErrNoGroup = errors.New("no such settings group")

// mountLocal builds the socket's handler over the sections: every route but those of a browser (its
// session, its address), behind localGate, with the web middleware's panic recovery, request log and
// /api rules.
func (d *Dashboard) mountLocal(secs []*webapi.Section) (http.Handler, error) {
	own := slices.DeleteFunc(d.ownRoutes(), func(o ownRoute) bool {
		return o.e.Cap == webapi.SessionOnly || o.e.Cap == webapi.Public
	})
	own = append(own, ownRoute{e: webapi.Endpoint{
		Method: http.MethodPost, Path: PathInstall, Kind: webapi.KindQuery, Cap: webapi.SessionOnly, Serve: d.installSettings,
	}}, ownRoute{e: webapi.Endpoint{
		Method: http.MethodGet, Path: apicli.PathCommands, Kind: webapi.KindRead, Cap: webapi.SessionOnly, Serve: d.commands,
	}}, ownRoute{e: webapi.Endpoint{
		Method: http.MethodGet, Path: apicli.PathMember, Kind: webapi.KindRead, Cap: webapi.SessionOnly, Serve: d.who,
	}})
	local := func() gate { return d.localGate }
	api, err := d.mountAPI(own, secs, func(ownRoute) func() gate { return local }, local, d.notFound)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	if err := register(mux, "/api/", named(api)); err != nil {
		return nil, err
	}
	return d.recoverPanics(AuditCLI, d.logRequests(d.noAPIRedirects(mux))), nil
}

// localGate is the gate of a request over the socket: whoever sends one runs in the bot's container
// as its user, so it only says who acts. The member ByHeader names must be able to use the dashboard
// now and is held by a timeout, as on the web; no session, back-off or rate limit is touched.
// Without the header the bot acts, as an administrator, and Discord isn't asked.
func (d *Dashboard) localGate(r *http.Request, k webapi.Kind) (webapi.Viewer, *webapi.Error) {
	by := r.Header.Values(ByHeader)
	if len(by) == 0 {
		return d.botViewer(), nil
	}
	userID, err := snowflake.Parse(by[0])
	if len(by) > 1 || err != nil || userID == 0 {
		return webapi.Viewer{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	}
	stateOf(r).userID = userID // a refused change is audited too
	ctx, cancel := context.WithTimeout(r.Context(), checkTimeout)
	defer cancel()
	st, err := d.askAccess(ctx, userID)
	switch {
	case errors.Is(err, ErrRefused):
		return webapi.Viewer{}, &webapi.Error{Status: http.StatusForbidden, Code: webapi.CodeForbidden}
	case err != nil:
		d.log.WarnContext(ctx, "access check failed", slog.String("user_id", userID.String()), slog.Any("err", err))
		return webapi.Viewer{}, discordUnavailable()
	case k == webapi.KindChange && st.timedOut(d.now()):
		return webapi.Viewer{}, &webapi.Error{Status: http.StatusForbidden, Code: webapi.CodeTimedOut}
	}
	return d.viewerOf(userID, st), nil
}

// botViewer is the bot as a viewer: its user and roles from the gateway's caches, and Administrator.
// Before READY it has the application's ID, which a bot's user shares, and no roles.
func (d *Dashboard) botViewer() webapi.Viewer {
	id := d.clientID
	st := Staff{Admin: true, Permissions: discord.PermissionAdministrator}
	if u, ok := d.self(); ok {
		id, st.Name, st.Username = u.ID, u.EffectiveName(), u.Username
	}
	if m, ok := d.names.Member(d.store.guildID, id); ok {
		st.Name, st.RoleIDs = m.EffectiveName(), m.RoleIDs
	}
	return d.viewerOf(id, st)
}

// installSettings answers POST PathInstall. It changes nothing stored, so it isn't audited.
func (d *Dashboard) installSettings(w http.ResponseWriter, r *http.Request) error {
	restart, err := d.install(r.Context(), r.PathValue("group"))
	if errors.Is(err, ErrNoGroup) {
		return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	if err != nil {
		return fmt.Errorf("install settings: %w", err)
	}
	return writeJSON(w, Installed{Restart: restart})
}

// who answers GET apicli.PathMember, without asking Discord.
func (d *Dashboard) who(w http.ResponseWriter, r *http.Request) error {
	id, ok := people.ParseID(r.PathValue("user"))
	if !ok {
		return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	p, in := d.people.Member(id)
	return writeJSON(w, apicli.Who{Name: p.Name, Left: !in, Loading: !d.listed()})
}

// commands answers GET apicli.PathCommands.
func (d *Dashboard) commands(w http.ResponseWriter, _ *http.Request) error {
	t, err := d.Commands()
	if err != nil {
		return fmt.Errorf("command table: %w", err)
	}
	return writeJSON(w, t)
}

// Commands are the CLI's: those of the mounted sections and the dashboard's own routes.
func (d *Dashboard) Commands() (apicli.Table, error) {
	own := d.ownRoutes()
	routes := make([]webapi.Endpoint, len(own))
	for i := range own {
		routes[i] = own[i].e
	}
	return apicli.NewTable(d.sections, routes, func(c core.CapID) bool { //nolint:wrapcheck // it names the route
		declared, ok := d.caps.Capability(c)
		return !ok || declared.Dangerous
	})
}

// serveLocal is the job cli: serve the local API on the socket until ctx ends. A failure, another bot
// on the socket included, is returned, and the host tries again with its backoff.
func (d *Dashboard) serveLocal(ctx context.Context) error {
	ln, err := clisock.Listen(ctx, d.socket)
	if err != nil {
		return fmt.Errorf("cli socket: %w", err)
	}
	d.setLocal(true)
	defer d.setLocal(false)
	return d.serveOn(ctx, ln, d.local)
}

// setLocal records whether the socket is served and wakes whoever waits for a change.
func (d *Dashboard) setLocal(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.localOn = on
	d.wake()
}

// installer puts a settings group's stored value in use and reports whether it needs a restart to
// apply in full; ErrNoGroup for an unknown group.
type installer func(ctx context.Context, group string) (restart bool, err error)
