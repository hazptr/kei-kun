package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// Access is the access check (ADR 0006 §7): whether a Discord user may use the dashboard now,
// by core.Shared.IsStaff. It returns ErrRefused (wrapped or not) for a user who may not (not a
// member, pending membership screening, not staff); any other error means the check couldn't
// be made (Discord failing), and the dashboard fails closed.
type Access interface {
	Check(ctx context.Context, userID snowflake.ID) (Staff, error)
}

// Staff is what an allowed access check found about the member.
type Staff struct {
	Name   string // server nickname, else global name, else user name
	Avatar string // Discord avatar hash; "" none
	Admin  bool   // the guild owner or a member with Administrator
}

// ErrRefused is an access check's refusal.
var ErrRefused = errors.New("not dashboard staff")

// AccessUnavailable is the Access of a build without sign-in: no session can exist, so it is
// never asked; asked anyway, every check fails as Discord unavailable.
type AccessUnavailable struct{}

// Check implements Access: it always fails.
func (AccessUnavailable) Check(context.Context, snowflake.ID) (Staff, error) {
	return Staff{}, errors.New("access check unavailable")
}

// Access rechecks (ADR 0006 §7).
const (
	readRecheck   = 5 * time.Minute  // any request rechecks a session checked longer ago
	changeRecheck = 30 * time.Second // a state-changing request rechecks one checked longer ago
	checkTimeout  = 5 * time.Second  // one check, both REST calls
)

// gate decides whether a request may reach an /api route of kind k: the viewer it is for, or
// the refusal to answer with. Every /api route is behind it.
type gate func(r *http.Request, k webapi.Kind) (webapi.Viewer, *webapi.Error)

// recheckDue reports whether a request of kind k on a session last checked at checkedAt
// rechecks access first: after readRecheck for every kind, after changeRecheck for a change.
// Get and Query never force one.
func recheckDue(k webapi.Kind, checkedAt, now time.Time) bool {
	age := now.Sub(checkedAt)
	return age > readRecheck || (k == webapi.KindChange && age > changeRecheck)
}

// signedIn is the dashboard's gate: the request's live session (401 unauthenticated without
// one), CSRF on every kind but a read, then access rechecked when due (401 revoked when refused,
// 503 discord_unavailable when Discord fails). CSRF comes straight after the lookup, so a forged
// request changes nothing: no seen_at, no access check, no audit row.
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
	d.admit(r, s)
	if recheckDue(k, s.row.checkedAt, d.now()) {
		st, refused := d.recheck(r, k, s.row.userID)
		if refused != nil {
			return webapi.Viewer{}, refused
		}
		s.staff = st
	}
	return webapi.Viewer{UserID: s.row.userID, Name: s.staff.Name, Admin: s.staff.Admin}, nil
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
	return webapi.Viewer{UserID: s.row.userID, Name: s.staff.Name, Admin: s.staff.Admin}, nil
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
				userID: userID, method: r.Method, route: stateOf(r).route, section: stateOf(r).section,
				status:  http.StatusUnauthorized,
				summary: auditRevoked, at: d.now(),
			})
		}
		return st, err
	})
	switch {
	case errors.Is(err, ErrRefused):
		webapi.SetAuditSummary(r, auditRevoked) // a change's own row; no slot on reads
		return Staff{}, &webapi.Error{Status: http.StatusUnauthorized, Code: webapi.CodeRevoked, Msg: msgRevoked}
	case errors.Is(err, errDiscord):
		return Staff{}, discordUnavailable()
	case err != nil:
		return Staff{}, d.storeFailed(r, "access check", err)
	}
	st, _ := v.(Staff) // checkAccess returns a Staff
	return st, nil
}

func discordUnavailable() *webapi.Error {
	return &webapi.Error{
		Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable, Msg: msgDiscordUnavailable,
	}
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

// checkAccess asks Access about userID and stores the outcome: allowed, the check on every
// session of the user; refused, every session of the user deleted (ErrRefused); Discord
// failing, nothing changed and the health row Degraded (errDiscord).
func (d *Dashboard) checkAccess(ctx context.Context, userID snowflake.ID) (Staff, error) {
	st, err := d.access.Check(ctx, userID)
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
