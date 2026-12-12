package dashboard

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	userID    snowflake.ID
	name      string
	avatar    string // "" none
	admin     bool
	createdAt time.Time
	seenAt    time.Time
	checkedAt time.Time
	expiresAt time.Time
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

// createSession stores a new session under hash, checked and seen at now.
func (s *store) createSession(ctx context.Context, hash []byte, userID snowflake.ID, st Staff, now, expires time.Time,
) error {
	err := s.q.CreateSession(ctx, s.db, queries.CreateSessionParams{
		TokenHash: hash, GuildID: db.ID64(s.guildID), UserID: db.ID64(userID), DisplayName: st.Name,
		Avatar: optional(st.Avatar), Admin: st.Admin, Now: now, ExpiresAt: expires,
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
