package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Access is the access check (ADR 0006 §7, ADR 0018 §8): the Discord member a user is now. It
// returns ErrRefused (wrapped or not) for a user who isn't one (not a member, pending membership
// screening); any other error means the check couldn't be made (Discord failing), and the
// dashboard fails closed. Whether the member may use the dashboard is dashboard.use, which the
// dashboard asks the access service.
type Access interface {
	Check(ctx context.Context, userID snowflake.ID) (Staff, error)
}

// Staff is what an allowed access check found about the member.
type Staff struct {
	Name     string // server nickname, else global name, else user name
	Username string // the account's user name
	Avatar   string // Discord avatar hash; "" none
	Admin    bool   // the guild owner or a member with Administrator, whom no timeout holds
	// RoleIDs, Permissions (server-wide) and Owner are the member capabilities are checked on.
	RoleIDs     []snowflake.ID
	Permissions discord.Permissions
	Owner       bool
	// TimeoutUntil is when the member's timeout ends, past or not; zero without one.
	TimeoutUntil time.Time
}

// timedOut reports whether the member is timed out at now. Discord times out neither the owner nor
// a member with Administrator; one given Administrator during a timeout is no longer held by it.
func (st Staff) timedOut(now time.Time) bool { return !st.Admin && st.TimeoutUntil.After(now) }

// Member is the core.Member of userID that st describes: the owner gets GuildOwnerID, so Check
// passes them without an Administrator role.
func (st Staff) Member(userID snowflake.ID) core.Member {
	m := core.Member{UserID: userID, RoleIDs: st.RoleIDs, Permissions: st.Permissions}
	if st.Owner {
		m.GuildOwnerID = userID
	}
	return m
}

// capChecker is the access service (access.Service): the capabilities a member holds.
type capChecker interface {
	Check(m core.Member, c core.CapID) (ok bool, missing discord.Permissions)
	Caps(m core.Member) []core.CapID
	Declared(c core.CapID) bool
	Label(c core.CapID) (core.Msg, bool)
	Capability(c core.CapID) (core.Capability, bool)
}

// ErrRefused is an access check's refusal.
var ErrRefused = errors.New("not dashboard staff")

// memberREST is what NewAccess reads from the bot's REST client.
type memberREST interface {
	GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error)
	GetGuild(guildID snowflake.ID, withCounts bool, opts ...rest.RequestOpt) (*discord.RestGuild, error)
}

// restAccess is the Access of the running bot: the member and the guild from the bot's REST
// client, so it works with the gateway down.
type restAccess struct {
	rest    memberREST
	guildID snowflake.ID
}

// NewAccess returns the access check of ADR 0006 §7 on the bot's REST client: the member
// (GetMember) and the guild's owner and roles with their permissions (GetGuild). Not a member
// (Unknown Member or Unknown User) or pending membership screening is ErrRefused; any other
// failure, another 404 included, is Discord's. The caller bounds the two calls with ctx.
func NewAccess(r memberREST, guildID snowflake.ID) Access {
	return &restAccess{rest: r, guildID: guildID}
}

// Check implements Access.
func (a *restAccess) Check(ctx context.Context, userID snowflake.ID) (Staff, error) {
	m, err := a.rest.GetMember(a.guildID, userID, rest.WithCtx(ctx))
	switch {
	case isUnknownMember(err):
		return Staff{}, fmt.Errorf("get member: %w", ErrRefused)
	case err != nil:
		return Staff{}, fmt.Errorf("get member: %w", err)
	case m.Pending:
		return Staff{}, fmt.Errorf("membership screening pending: %w", ErrRefused)
	}
	g, err := a.rest.GetGuild(a.guildID, false, rest.WithCtx(ctx))
	if err != nil {
		return Staff{}, fmt.Errorf("get guild: %w", err)
	}
	st := Staff{
		Name:        m.EffectiveName(), // server nickname, else global name, else user name
		Username:    m.User.Username,
		RoleIDs:     m.RoleIDs,
		Permissions: memberPermissions(a.guildID, g.Roles, m.RoleIDs),
		Owner:       userID == g.OwnerID,
	}
	st.Admin = st.Owner || st.Permissions.Has(discord.PermissionAdministrator)
	if m.User.Avatar != nil {
		st.Avatar = *m.User.Avatar
	}
	if m.CommunicationDisabledUntil != nil {
		st.TimeoutUntil = *m.CommunicationDisabledUntil
	}
	return st, nil
}

// memberPermissions is a member's server-wide permissions: those of @everyone (the role whose
// ID is the guild's) and of each of its roles; channel overwrites aside.
func memberPermissions(guildID snowflake.ID, roles []discord.Role, memberRoles []snowflake.ID) discord.Permissions {
	var p discord.Permissions
	for i := range roles {
		if roles[i].ID == guildID || slices.Contains(memberRoles, roles[i].ID) {
			p = p.Add(roles[i].Permissions)
		}
	}
	return p
}

// isUnknownMember reports whether err is Discord saying the user isn't a member: Unknown
// Member (10007) or Unknown User (10013). Any other error, another 404 (Unknown Guild: the bot
// isn't in it) included, is Discord's or the configuration's, never the user's refusal.
func isUnknownMember(err error) bool {
	var re *rest.Error
	return errors.As(err, &re) && (re.Code == rest.JSONErrorCodeUnknownMember || re.Code == rest.JSONErrorCodeUnknownUser)
}

// Access rechecks (ADR 0006 §7).
const (
	readRecheck   = 5 * time.Minute  // any request rechecks a session checked longer ago
	changeRecheck = 30 * time.Second // a state-changing request rechecks one checked longer ago
	checkTimeout  = 5 * time.Second  // one check, both REST calls
)

// gate decides whether a request may reach an /api route of kind k: the viewer it is for, or
// the refusal to answer with. Every /api route is behind it; /api/setup and /api/brand, the
// public routes, behind the public one (rate limits only).
type gate func(r *http.Request, k webapi.Kind) (webapi.Viewer, *webapi.Error)

// recheckDue reports whether a request of kind k on a session last checked at checkedAt
// rechecks access first: after readRecheck for every kind, after changeRecheck for a change.
// Get and Query never force one.
func recheckDue(k webapi.Kind, checkedAt, now time.Time) bool {
	age := now.Sub(checkedAt)
	return age > readRecheck || (k == webapi.KindChange && age > changeRecheck)
}

// signedIn is the dashboard's gate: the request's live session (401 unauthenticated without
// one), CSRF on every kind but a read, the user's rate limit (429 rate_limited, ADR 0013 §3),
// then access rechecked when due (401 revoked when refused, 503 discord_unavailable when Discord
// fails), and a change by a member who is timed out refused (403 timed_out, ADR 0025 §10), as
// Discord refuses their commands; reading goes on. CSRF comes straight after the lookup, so a forged request changes nothing: no count,
// no seen_at, no access check, no audit row. A request over the limit changes nothing either:
// no seen_at, no access check, no audit row (so the limit bounds the audit writes too).
func (d *Dashboard) signedIn(r *http.Request, k webapi.Kind) (webapi.Viewer, *webapi.Error) {
	s, refused := d.lookup(r)
	if refused != nil {
		return webapi.Viewer{}, refused
	}
	if k != webapi.KindRead {
		if refused := d.checkCSRF(r, s); refused != nil {
			return webapi.Viewer{}, refused
		}
	}
	if refused := d.takeUser(r, s.row.userID, k); refused != nil {
		return webapi.Viewer{}, refused
	}
	d.admit(r, k, s)
	if recheckDue(k, s.row.checkedAt, d.now()) {
		st, refused := d.recheck(r, k, s.row.userID)
		if refused != nil {
			return webapi.Viewer{}, refused
		}
		s.staff = st
	}
	v := d.viewer(s)
	if !v.Can(webapi.CapUse) {
		// dashboard.use taken away since the session's last check: the grant applies now.
		return webapi.Viewer{}, d.revoke(r, k, s.row.userID)
	}
	if k == webapi.KindChange && s.staff.timedOut(d.now()) {
		return webapi.Viewer{}, &webapi.Error{Status: http.StatusForbidden, Code: webapi.CodeTimedOut}
	}
	return v, nil
}

// viewer is the request's viewer on session s: the session's member and the capabilities it
// holds under the access document in force now.
func (d *Dashboard) viewer(s *session) webapi.Viewer {
	return d.viewerOf(s.row.userID, s.staff)
}

// viewerOf is userID as a viewer: the member st describes and the capabilities it holds now.
func (d *Dashboard) viewerOf(userID snowflake.ID, st Staff) webapi.Viewer {
	m := st.Member(userID)
	return webapi.Viewer{
		UserID: userID, Name: st.Name, Username: st.Username, Admin: st.Admin, Member: m, Caps: d.caps.Caps(m),
	}
}

// revoke ends every session of userID, whose member lost dashboard.use, and answers 401 revoked:
// audited on a change's own row, else on a row of its own.
func (d *Dashboard) revoke(r *http.Request, k webapi.Kind, userID snowflake.ID) *webapi.Error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), ownWriteTimeout)
	defer cancel()
	n, err := d.store.deleteUserSessions(ctx, userID)
	if err != nil {
		return d.storeFailed(r, "revoke sessions", err)
	}
	d.log.InfoContext(ctx, "access revoked", slog.String("user_id", userID.String()), slog.Int64("sessions", n))
	summary := d.serverText(msgAuditRevoked())
	if k == webapi.KindChange {
		webapi.SetAuditSummary(r, summary)
	} else {
		d.audit(ctx, auditEntry{
			userID: userID, via: AuditDashboard, method: r.Method, route: stateOf(r).route, section: stateOf(r).section,
			status: http.StatusUnauthorized, summary: summary, at: d.now(),
		})
	}
	return &webapi.Error{Status: http.StatusUnauthorized, Code: webapi.CodeRevoked}
}

// sessionOnly is the gate of sign-out: the session and CSRF, no access check, so a member
// whose access ended, or a Discord outage, never keeps anyone signed in.
func (d *Dashboard) sessionOnly(r *http.Request, _ webapi.Kind) (webapi.Viewer, *webapi.Error) {
	s, refused := d.lookup(r)
	if refused != nil {
		return webapi.Viewer{}, refused
	}
	if refused := d.checkCSRF(r, s); refused != nil {
		return webapi.Viewer{}, refused
	}
	stateOf(r).userID = s.row.userID
	return d.viewer(s), nil
}

// errDiscord marks an access check that failed on Discord's side.
var errDiscord = errors.New("access check failed")

// discordBackoff is how long a user's access check that Discord failed is remembered: their
// requests due a check are answered 503 meanwhile, without asking Discord again.
const discordBackoff = 10 * time.Second

// recheck runs the access check for userID, shared with every request of that user that asks
// while it runs (singleflight), on a context of its own so one client going away doesn't fail
// the others. Within discordBackoff of the user's last check Discord failed it answers 503 at
// once. A revocation is audited once: on the request's own row for a change, else as a row of
// its own written by the check.
func (d *Dashboard) recheck(r *http.Request, k webapi.Kind, userID snowflake.ID) (Staff, *webapi.Error) {
	if d.discordBackingOff(userID) {
		return Staff{}, discordUnavailable()
	}
	v, err, _ := d.checks.Do(userID.String(), func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), checkTimeout)
		defer cancel()
		st, err := d.checkAccess(ctx, userID)
		if errors.Is(err, ErrRefused) && k != webapi.KindChange {
			d.audit(ctx, auditEntry{
				userID: userID, via: AuditDashboard, method: r.Method, route: stateOf(r).route, section: stateOf(r).section,
				status:  http.StatusUnauthorized,
				summary: d.serverText(msgAuditRevoked()), at: d.now(),
			})
		}
		return st, err
	})
	switch {
	case errors.Is(err, ErrRefused):
		webapi.SetAuditSummary(r, d.serverText(msgAuditRevoked())) // a change's own row; no slot on reads
		return Staff{}, &webapi.Error{Status: http.StatusUnauthorized, Code: webapi.CodeRevoked}
	case errors.Is(err, errDiscord):
		return Staff{}, discordUnavailable()
	case err != nil:
		return Staff{}, d.storeFailed(r, "access check", err)
	}
	st, _ := v.(Staff) // checkAccess returns a Staff
	return st, nil
}

func discordUnavailable() *webapi.Error {
	return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
}

// discordBackingOff reports whether userID's last access check failed on Discord's side less
// than discordBackoff ago, forgetting an older failure.
func (d *Dashboard) discordBackingOff(userID snowflake.ID) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	at, ok := d.discordFailed[userID]
	if !ok {
		return false
	}
	if d.now().Sub(at) < discordBackoff {
		return true
	}
	delete(d.discordFailed, userID)
	return false
}

// askAccess is the access check of userID: Access's member, refused (ErrRefused) unless it
// holds dashboard.use.
func (d *Dashboard) askAccess(ctx context.Context, userID snowflake.ID) (Staff, error) {
	st, err := d.access.Check(ctx, userID)
	if err != nil {
		return Staff{}, err //nolint:wrapcheck // Access names the step; callers test ErrRefused
	}
	if ok, _ := d.caps.Check(st.Member(userID), webapi.CapUse); !ok {
		return Staff{}, fmt.Errorf("no %s: %w", webapi.CapUse, ErrRefused)
	}
	return st, nil
}

// checkAccess asks about userID (askAccess) and stores the outcome: allowed, the check on every
// session of the user; refused, every session of the user deleted (ErrRefused); Discord
// failing, nothing changed and the health row Degraded (errDiscord).
func (d *Dashboard) checkAccess(ctx context.Context, userID snowflake.ID) (Staff, error) {
	st, err := d.askAccess(ctx, userID)
	switch {
	case errors.Is(err, ErrRefused):
		n, delErr := d.store.deleteUserSessions(ctx, userID)
		if delErr != nil {
			return Staff{}, delErr
		}
		d.log.InfoContext(ctx, "access revoked", slog.String("user_id", userID.String()), slog.Int64("sessions", n))
		return Staff{}, ErrRefused
	case err != nil:
		d.mu.Lock()
		d.discordFailedAt = d.now()
		d.discordFailed[userID] = d.discordFailedAt
		d.mu.Unlock()
		d.log.WarnContext(ctx, "access check failed", slog.String("user_id", userID.String()), slog.Any("err", err))
		return Staff{}, fmt.Errorf("%w: %w", errDiscord, err)
	}
	if err := d.store.recordCheck(ctx, userID, st, d.now()); err != nil {
		return Staff{}, err
	}
	d.mu.Lock()
	delete(d.discordFailed, userID)
	d.mu.Unlock()
	return st, nil
}
