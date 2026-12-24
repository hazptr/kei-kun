package dashboard

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/dashboard/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// store reads and writes the dashboard's tables (dashboard_sessions, dashboard_audit) for one
// guild.
type store struct {
	db      db.DBTX
	guildID snowflake.ID
	q       *queries.Queries
}

func newStore(dbtx db.DBTX, guildID snowflake.ID) *store {
	return &store{db: dbtx, guildID: guildID, q: queries.New()}
}

// sessionRow is a session as stored.
type sessionRow struct {
	userID snowflake.ID
	name   string
	avatar string // "" none
	admin  bool
	// roleIDs, permissions and owner are the member as of the last check.
	roleIDs     []snowflake.ID
	permissions discord.Permissions
	owner       bool
	// username and timeoutUntil (zero: none) are too.
	username     string
	timeoutUntil time.Time
	createdAt    time.Time
	seenAt       time.Time
	checkedAt    time.Time
	expiresAt    time.Time
}

func ids64(ids []snowflake.ID) []int64 {
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = db.ID64(id)
	}
	return out
}

func fromIDs64(ids []int64) []snowflake.ID {
	out := make([]snowflake.ID, len(ids))
	for i, id := range ids {
		out[i] = db.FromDB(id)
	}
	return out
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// createSession stores a new session under hash, checked and seen at now.
func (s *store) createSession(ctx context.Context, hash []byte, userID snowflake.ID, st Staff, now, expires time.Time,
) error {
	err := s.q.CreateSession(ctx, s.db, queries.CreateSessionParams{
		TokenHash: hash, GuildID: db.ID64(s.guildID), UserID: db.ID64(userID), DisplayName: st.Name,
		Avatar: optional(st.Avatar), Admin: st.Admin, RoleIds: ids64(st.RoleIDs), Permissions: int64(st.Permissions),
		Owner: st.Owner, Username: st.Username, TimeoutUntil: optionalTime(st.TimeoutUntil), Now: now, ExpiresAt: expires,
	})
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// liveSession returns the session stored under hash if it is before its absolute end and was
// seen after idleSince; ok is false when there is none.
func (s *store) liveSession(ctx context.Context, hash []byte, now, idleSince time.Time,
) (row sessionRow, ok bool, err error) {
	r, err := s.q.GetSession(ctx, s.db, queries.GetSessionParams{
		TokenHash: hash, GuildID: db.ID64(s.guildID), Now: now, IdleSince: idleSince,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return sessionRow{}, false, nil
	}
	if err != nil {
		return sessionRow{}, false, fmt.Errorf("get session: %w", err)
	}
	return sessionRow{
		userID: db.FromDB(r.UserID), name: r.DisplayName, avatar: deref(r.Avatar), admin: r.Admin,
		roleIDs: fromIDs64(r.RoleIds), permissions: discord.Permissions(r.Permissions), owner: r.Owner,
		username: r.Username, timeoutUntil: derefTime(r.TimeoutUntil),
		createdAt: r.CreatedAt, seenAt: r.SeenAt, checkedAt: r.CheckedAt, expiresAt: r.ExpiresAt,
	}, true, nil
}

// touchSession moves the session's seen_at to now if it is before seenBefore.
func (s *store) touchSession(ctx context.Context, hash []byte, now, seenBefore time.Time) error {
	err := s.q.TouchSession(ctx, s.db, queries.TouchSessionParams{
		TokenHash: hash, GuildID: db.ID64(s.guildID), Now: now, SeenBefore: seenBefore,
	})
	if err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

// recordCheck stores an allowed access check on every session of the user.
func (s *store) recordCheck(ctx context.Context, userID snowflake.ID, st Staff, at time.Time) error {
	err := s.q.RecordCheck(ctx, s.db, queries.RecordCheckParams{
		CheckedAt: at, Admin: st.Admin, DisplayName: st.Name, Avatar: optional(st.Avatar),
		RoleIds: ids64(st.RoleIDs), Permissions: int64(st.Permissions), Owner: st.Owner,
		Username: st.Username, TimeoutUntil: optionalTime(st.TimeoutUntil),
		GuildID: db.ID64(s.guildID), UserID: db.ID64(userID),
	})
	if err != nil {
		return fmt.Errorf("record access check: %w", err)
	}
	return nil
}

// deleteSession deletes the session stored under hash, if any.
func (s *store) deleteSession(ctx context.Context, hash []byte) error {
	if err := s.q.DeleteSession(ctx, s.db, queries.DeleteSessionParams{TokenHash: hash, GuildID: db.ID64(s.guildID)}); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// deleteUserSessions deletes every session of the user and returns how many there were.
func (s *store) deleteUserSessions(ctx context.Context, userID snowflake.ID) (int64, error) {
	n, err := s.q.DeleteUserSessions(ctx, s.db, queries.DeleteUserSessionsParams{
		GuildID: db.ID64(s.guildID), UserID: db.ID64(userID),
	})
	if err != nil {
		return 0, fmt.Errorf("delete sessions of user: %w", err)
	}
	return n, nil
}

// sweepSessions deletes sessions past their absolute end or idle since idleSince.
func (s *store) sweepSessions(ctx context.Context, now, idleSince time.Time) (int64, error) {
	n, err := s.q.SweepSessions(ctx, s.db, queries.SweepSessionsParams{
		GuildID: db.ID64(s.guildID), Now: now, IdleSince: idleSince,
	})
	if err != nil {
		return 0, fmt.Errorf("sweep sessions: %w", err)
	}
	return n, nil
}

// countSessions counts live sessions, up to limit.
func (s *store) countSessions(ctx context.Context, now, idleSince time.Time, limit int32) (int64, error) {
	n, err := s.q.CountSessions(ctx, s.db, queries.CountSessionsParams{
		GuildID: db.ID64(s.guildID), Now: now, IdleSince: idleSince, MaxRows: limit,
	})
	if err != nil {
		return 0, fmt.Errorf("count sessions: %w", err)
	}
	return n, nil
}

// auditEntry is one dashboard_audit row.
type auditEntry struct {
	userID  snowflake.ID
	method  string
	route   string // the registered pattern
	section string // "" for the dashboard's own routes
	status  int
	summary string // "" none
	at      time.Time
}

// insertAudit writes an audit row.
func (s *store) insertAudit(ctx context.Context, e auditEntry) error {
	err := s.q.InsertAudit(ctx, s.db, queries.InsertAuditParams{
		GuildID: db.ID64(s.guildID), UserID: db.ID64(e.userID), Method: e.method, Route: e.route,
		Section: optional(e.section), Status: int32(e.status), //nolint:gosec // an HTTP status
		Summary: optional(e.summary), At: e.at,
	})
	if err != nil {
		return fmt.Errorf("insert audit row: %w", err)
	}
	return nil
}

// auditFilter is a page of the audit list: the filters, the cursor and the page size.
type auditFilter struct {
	userID  snowflake.ID // 0: everyone
	section string       // "": every section
	failed  bool         // only status 400 and above
	from    *time.Time   // inclusive; nil: no bound
	to      *time.Time   // exclusive; nil: no bound
	before  int64        // the cursor: rows with a lower id; 0 for the newest
	limit   int
}

// listAudit reads a page of the audit, newest first by id. A date range becomes id bounds
// first, the ids of its earliest and latest rows through the (guild_id, at) index, so the scan
// stays on the id order: the upper bound joins the cursor, and rows below the lower one end the
// page. Ids follow insertion and at the clock just before it, so rows whose at disagrees with
// their id order (two requests finishing together, or the clock stepping back) can fall on the
// wrong side of a bound, which the bounds don't see (ADR 0013 §5 accepts the same for cases). Run
// it inside db.Read.
func (s *store) listAudit(ctx context.Context, q db.DBTX, f auditFilter) ([]auditRow, error) {
	before, lo := f.before, int64(0)
	if before == 0 {
		before = math.MaxInt64
	}
	if f.from != nil {
		id, err := s.q.AuditFirstIDFrom(ctx, q, queries.AuditFirstIDFromParams{GuildID: db.ID64(s.guildID), FromAt: *f.from})
		if errors.Is(err, pgx.ErrNoRows) {
			return []auditRow{}, nil // no row at or after from
		}
		if err != nil {
			return nil, fmt.Errorf("audit range start: %w", err)
		}
		lo = id
	}
	if f.to != nil {
		id, err := s.q.AuditLastIDBefore(ctx, q, queries.AuditLastIDBeforeParams{GuildID: db.ID64(s.guildID), ToAt: *f.to})
		if errors.Is(err, pgx.ErrNoRows) {
			return []auditRow{}, nil // no row before to
		}
		if err != nil {
			return nil, fmt.Errorf("audit range end: %w", err)
		}
		before = min(before, id+1)
	}
	var section *string
	if f.section != "" {
		section = &f.section
	}
	limit := int32(f.limit) //nolint:gosec // a page size, at most webapi.MaxLimit + 1
	var rows []queries.ListAuditRow
	var err error
	if f.userID != 0 {
		var byUser []queries.ListAuditByUserRow
		byUser, err = s.q.ListAuditByUser(ctx, q, queries.ListAuditByUserParams{
			Guilds: []int64{db.ID64(s.guildID)}, UserID: db.ID64(f.userID), Before: before, Section: section, Failed: f.failed,
			MaxRows: limit,
		})
		for _, r := range byUser {
			rows = append(rows, queries.ListAuditRow(r))
		}
	} else {
		rows, err = s.q.ListAudit(ctx, q, queries.ListAuditParams{
			Guilds: []int64{db.ID64(s.guildID)}, Before: before, Section: section, Failed: f.failed, MaxRows: limit,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("list audit: %w", err)
	}
	out := make([]auditRow, 0, len(rows))
	for _, r := range rows {
		if r.ID < lo {
			break // older than the range, as every row after it
		}
		out = append(out, auditRow{
			id: r.ID, userID: db.FromDB(r.UserID), method: r.Method, route: r.Route, section: deref(r.Section),
			status: int(r.Status), summary: deref(r.Summary), at: r.At,
		})
	}
	return out, nil
}

// auditRow is a dashboard_audit row as the list reads it.
type auditRow struct {
	id      int64
	userID  snowflake.ID
	method  string
	route   string
	section string // "" for the dashboard's own routes
	status  int
	summary string // "" none
	at      time.Time
}

// DeleteMember signs member out, and takes their sign-ins and their ID out of the audit trail; what
// they did as staff and the deletions stay.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	qs, id := queries.New(), db.ID64(member)
	if err := qs.DeleteMemberSessions(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's sessions: %w", err)
	}
	if err := qs.DeleteMemberSignIns(ctx, q, queries.DeleteMemberSignInsParams{UserID: id, Route: callbackRoute}); err != nil {
		return fmt.Errorf("delete a member's sign-ins: %w", err)
	}
	if err := qs.BlankMemberAudit(ctx, q, queries.BlankMemberAuditParams{UserID: id, Deletion: PathMemberData}); err != nil {
		return fmt.Errorf("take a member out of the audit trail: %w", err)
	}
	return nil
}
