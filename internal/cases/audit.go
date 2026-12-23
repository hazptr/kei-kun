package cases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/cases/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// ErrRecordedMeanwhile is returned for an audit log entry whose case another transaction opened at
// the same moment. It ends the caller's transaction, whose numbers go back.
var ErrRecordedMeanwhile = errors.New("audit log entry recorded meanwhile")

// The unique index on cases.audit_entry_id (migration 00002) and the error code of breaking it.
const (
	auditEntryIndex = "cases_audit_entry_idx"
	uniqueViolation = "23505"
)

// AuditAction is an action taken outside the bot, as its audit log entry has it.
type AuditAction struct {
	GuildID     snowflake.ID
	EntryID     snowflake.ID
	Action      string
	TargetID    snowflake.ID
	ModeratorID snowflake.ID // zero when the entry names nobody
	Reason      string
	ExpiresAt   *time.Time
}

// CreateAudit opens the case of an audit log entry (SourceAudit), once: false for an entry that has
// one already, which takes no number, and ErrRecordedMeanwhile for one getting it at the same moment.
func (s *Service) CreateAudit(ctx context.Context, q db.DBTX, a AuditAction) (Case, bool, error) {
	if err := CheckReason(a.Reason); err != nil {
		return Case{}, false, fmt.Errorf("case of audit log entry %d: %w", a.EntryID, err)
	}
	row, err := queries.New().CreateAuditCase(ctx, q, queries.CreateAuditCaseParams{
		GuildID: db.ID64(a.GuildID), AuditEntryID: db.ID64(a.EntryID), Action: a.Action, TargetID: db.ID64(a.TargetID),
		ModeratorID: db.ID64(a.ModeratorID), Reason: optional(a.Reason), ExpiresAt: a.ExpiresAt,
	})
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == uniqueViolation && pe.ConstraintName == auditEntryIndex {
		return Case{}, false, fmt.Errorf("case of audit log entry %d: %w", a.EntryID, ErrRecordedMeanwhile)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Case{}, false, nil
	}
	return found(row, err, fmt.Sprintf("case of audit log entry %d", a.EntryID))
}

// At is when c's action was taken: the time in its audit log entry's ID, or for the bot's own when
// the case was opened.
func (c *Case) At() time.Time {
	if c.AuditEntryID != 0 {
		return c.AuditEntryID.Time()
	}
	return c.CreatedAt
}
