// Package cases records moderation cases, numbered per guild, and posts each to the mod log.
// Features that act on members (anti-spam, the mod commands) open cases through it.
package cases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cases/internal/queries"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// New is a case to open.
type New struct {
	GuildID     snowflake.ID
	Action      string
	TargetID    snowflake.ID
	ModeratorID snowflake.ID
	Reason      string // "" stores no reason
	Source      string // one of Sources; "" means SourceBot
	ExpiresAt   *time.Time
	DM          DM // DMPending for an action about to DM the member, DMOff if it won't; DMNone sends none
	Extra       map[string]any
}

// Case is a stored case.
type Case struct {
	ID          int64
	GuildID     snowflake.ID
	Number      int
	Action      string
	TargetID    snowflake.ID
	ModeratorID snowflake.ID
	Reason      string // "" if none
	Source      string // one of Sources
	CreatedAt   time.Time
	ExpiresAt   *time.Time
	// LogChannelID and LogMessageID are the case's post in the mod log; zero until it is sent,
	// and for a case opened while the mod log was off.
	LogChannelID snowflake.ID
	LogMessageID snowflake.ID
	// LogDetail is what the post carried after the case's embed: the acting feature's alert
	// embeds, as sent. Empty without a post.
	LogDetail []discord.Embed
	// ReasonEditedBy and ReasonEditedAt are the last reason edit; zero and nil if none.
	ReasonEditedBy snowflake.ID
	ReasonEditedAt *time.Time
	// DM is what became of the DM the action sends the member; DMNone for an action that sends
	// none. It doesn't depend on the action: any action may DM.
	DM           DM
	Active       bool
	AuditEntryID snowflake.ID // zero unless Source is audit
	// End is how the action ended, once Close recorded it; the zero End before.
	End   End
	Extra map[string]any
}

// Page is one page of a member's cases, newest first: its number (from 1), how many pages and
// cases there are in all, and the cases on it.
type Page struct {
	Number int
	Pages  int
	Total  int
	Cases  []Case
}

// Where a case came from: the cases.source column's values.
const (
	SourceBot      = "bot"      // a moderator's command
	SourceAntispam = "antispam" // anti-spam acting on its own
	SourceAudit    = "audit"    // an action taken outside the bot, read from the audit log
	// SourceDashboard is a staff action taken from the dashboard (ADR 0013 §11); it counts as a
	// staff action wherever SourceBot does.
	SourceDashboard = "dashboard"
	// SourceExpiry is the bot lifting a temporary ban at its end (ADR 0025 §3).
	SourceExpiry = "expiry"
)

// ErrUnknownSource is returned for a source that isn't one of Sources.
var ErrUnknownSource = errors.New("unknown case source")

// checkSource returns ErrUnknownSource for a source that isn't one of the Source constants.
func checkSource(source string) error {
	switch source {
	case SourceBot, SourceAntispam, SourceAudit, SourceDashboard, SourceExpiry:
		return nil
	default:
		return fmt.Errorf("source %q: %w", source, ErrUnknownSource)
	}
}

// DM is what became of the DM an action sends the member.
type DM string

// What became of a case's DM.
const (
	DMNone    DM = ""        // the action sends none
	DMPending DM = "pending" // not sent yet; left so if the bot stopped while sending
	DMSent    DM = "sent"    // delivered
	DMFailed  DM = "failed"  // any send error: closed DMs, no shared server, a block, Discord failing
	DMOff     DM = "off"     // the moderator chose not to send one
	DMSkipped DM = "skipped" // not sent: the DM rate limit (no token, or a 40003 cool-off)
)

// MaxReason is the most characters a case's reason may have. Escaped for an embed it still fits
// the Reason field (1024: escaping at most doubles it), and it is the most Discord keeps of an
// audit log reason.
const MaxReason = 512

// ErrReasonTooLong is returned for a reason over MaxReason characters.
var ErrReasonTooLong = errors.New("reason over the length limit")

// CheckReason returns ErrReasonTooLong for a reason over MaxReason characters.
func CheckReason(reason string) error {
	if n := utf8.RuneCountInString(reason); n > MaxReason {
		return fmt.Errorf("%d characters: %w", n, ErrReasonTooLong)
	}
	return nil
}

// ErrReasonChanged is returned for a reason edit whose Base isn't the case's reason anymore.
var ErrReasonChanged = errors.New("reason changed since")

// ReasonEdit is a new reason for a case, who set it and when.
type ReasonEdit struct {
	Reason string // "" removes the reason
	// Base is the reason the edit was made on; nil to replace whichever there is.
	Base *string
	By   snowflake.ID
	At   time.Time
}

// Service opens, reads and updates cases, and keeps their mod-log posts. Its reads and writes
// run on the db.DBTX each call is given, so a caller can commit a case together with its own
// rows; it never begins a transaction. Posting comes after the commit, from the caller (Post,
// RefreshPost); the bookkeeping that follows a post (recording its message, rebuilding an edit)
// runs on the pool given to NewService, outside any caller's transaction.
type Service struct {
	pool    db.DBTX
	shared  core.Source[core.Shared]
	posts   poster
	dms     dmSender
	dmLimit *dmLimit
	log     *slog.Logger
}

// NewService returns a Service posting to the mod log of shared through posts and sending
// members DMs through dms (the client's Rest). pool is the database pool, for the work done after
// a post is sent; now is the DM rate limit's clock.
func NewService(pool db.DBTX, shared core.Source[core.Shared], posts poster, dms dmSender, now func() time.Time,
	log *slog.Logger,
) *Service {
	return &Service{
		pool: pool, shared: shared, posts: posts, dms: dms, dmLimit: newDMLimit(now),
		log: log.With(slog.String("module", "cases")),
	}
}

// Create opens a case with the guild's next case number. Numbering and insert are one
// statement (CreateCase in queries.sql), so a rejected case uses up no number, and concurrent
// cases of one guild get distinct, consecutive numbers. A reason over MaxReason is
// ErrReasonTooLong, a source other than Sources ErrUnknownSource. Once q's
// transaction commits, the caller posts the case (Post).
func (s *Service) Create(ctx context.Context, q db.DBTX, c New) (Case, error) {
	if err := CheckReason(c.Reason); err != nil {
		return Case{}, fmt.Errorf("create %s case: %w", c.Action, err)
	}
	if c.Source == "" {
		c.Source = SourceBot
	}
	if err := checkSource(c.Source); err != nil {
		return Case{}, fmt.Errorf("create %s case: %w", c.Action, err)
	}
	if c.Extra == nil {
		c.Extra = map[string]any{}
	}
	extra, err := json.Marshal(c.Extra)
	if err != nil {
		return Case{}, fmt.Errorf("encode case extra: %w", err)
	}
	row, err := queries.New().CreateCase(ctx, q, queries.CreateCaseParams{
		GuildID: db.ID64(c.GuildID), Action: c.Action, TargetID: db.ID64(c.TargetID), ModeratorID: db.ID64(c.ModeratorID),
		Reason: optional(c.Reason), Source: c.Source, ExpiresAt: c.ExpiresAt, Dm: optional(string(c.DM)), Extra: extra,
	})
	if err != nil {
		return Case{}, fmt.Errorf("create %s case: %w", c.Action, err)
	}
	return fromRow(row)
}

// Get returns the guild's case number; false if there is none.
func (s *Service) Get(ctx context.Context, q db.DBTX, guildID snowflake.ID, number int) (Case, bool, error) {
	// Numbers outside INTEGER can't exist; the check also keeps the int32 conversion exact.
	if number < 1 || number > maxNumber {
		return Case{}, false, nil
	}
	row, err := queries.New().GetCase(ctx, q, queries.GetCaseParams{GuildID: db.ID64(guildID), Number: int32(number)})
	return found(row, err, fmt.Sprintf("get case %d", number))
}

// ByID returns the case with database ID id; false if there is none.
func (s *Service) ByID(ctx context.Context, q db.DBTX, id int64) (Case, bool, error) {
	return getByID(ctx, q, id)
}

// ByIDs returns the cases with database IDs ids, by ID; one there is none for is left out.
func (s *Service) ByIDs(ctx context.Context, q db.DBTX, ids []int64) (map[int64]Case, error) {
	rows, err := queries.New().ListCasesByID(ctx, q, ids)
	if err != nil {
		return nil, fmt.Errorf("get %d cases: %w", len(ids), err)
	}
	out := make(map[int64]Case, len(rows))
	for i := range rows {
		c, err := fromRow(rows[i])
		if err != nil {
			return nil, err
		}
		out[c.ID] = c
	}
	return out, nil
}

// TimeoutsEnding returns, for each member of ends in the guild, the newest timeout case that gave
// their timeout its end: within a second, since Discord keeps milliseconds. One without such a case is
// left out.
func (s *Service) TimeoutsEnding(ctx context.Context, q db.DBTX, guildID snowflake.ID, ends map[snowflake.ID]time.Time,
) (map[snowflake.ID]Case, error) {
	p := queries.ListTimeoutsEndingParams{GuildID: db.ID64(guildID)}
	for id, end := range ends {
		p.Targets, p.Ends = append(p.Targets, db.ID64(id)), append(p.Ends, end)
	}
	rows, err := queries.New().ListTimeoutsEnding(ctx, q, p)
	if err != nil {
		return nil, fmt.Errorf("timeouts of %d members: %w", len(ends), err)
	}
	out := make(map[snowflake.ID]Case, len(rows))
	for i := range rows {
		c, err := fromRow(rows[i])
		if err != nil {
			return nil, err
		}
		out[c.TargetID] = c
	}
	return out, nil
}

// getByID returns the case with database ID id; false if there is none.
func getByID(ctx context.Context, q db.DBTX, id int64) (Case, bool, error) {
	row, err := queries.New().GetCaseByID(ctx, q, id)
	return found(row, err, fmt.Sprintf("get case id %d", id))
}

// History returns page (from 1) of the member's cases in the guild, size per page, newest
// first: two reads, the count and then the page. A page past the last (or below 1) gives the
// last (or the first); a member without cases has one empty page.
func (s *Service) History(ctx context.Context, q db.DBTX, guildID, targetID snowflake.ID, page, size int) (Page, error) {
	if size < 1 || size > maxPageSize {
		return Page{}, fmt.Errorf("history of %d: page size %d out of range", targetID, size)
	}
	qs := queries.New()
	total, err := qs.CountTargetCases(ctx, q, queries.CountTargetCasesParams{GuildID: db.ID64(guildID), TargetID: db.ID64(targetID)})
	if err != nil {
		return Page{}, fmt.Errorf("count cases of %d: %w", targetID, err)
	}
	pages := max(1, int((total+int64(size)-1)/int64(size)))
	page = min(max(page, 1), pages)
	// The offset is below the count, which INTEGER case numbers bound; checked so the conversion
	// is exact.
	offset := (page - 1) * size
	if offset < 0 || offset > maxNumber {
		return Page{}, fmt.Errorf("history of %d: offset %d out of range", targetID, offset)
	}
	rows, err := qs.ListTargetCases(ctx, q, queries.ListTargetCasesParams{
		GuildID: db.ID64(guildID), TargetID: db.ID64(targetID), PageOffset: int32(offset), PageSize: int32(size),
	})
	if err != nil {
		return Page{}, fmt.Errorf("list cases of %d: %w", targetID, err)
	}
	p := Page{Number: page, Pages: pages, Total: int(total), Cases: make([]Case, 0, len(rows))}
	for i := range rows {
		c, err := fromRow(rows[i])
		if err != nil {
			return Page{}, err
		}
		p.Cases = append(p.Cases, c)
	}
	return p, nil
}

// UpdateReason sets the reason of the guild's case number, recording who and when, and returns
// the case; false if there is none. A reason over MaxReason is ErrReasonTooLong,
// one changed since e.Base ErrReasonChanged. Once q's
// transaction commits, the caller brings the case's post up to date (RefreshPost).
func (s *Service) UpdateReason(ctx context.Context, q db.DBTX, guildID snowflake.ID, number int, e ReasonEdit,
) (Case, bool, error) {
	if err := CheckReason(e.Reason); err != nil {
		return Case{}, false, fmt.Errorf("update reason of case %d: %w", number, err)
	}
	// As in Get.
	if number < 1 || number > maxNumber {
		return Case{}, false, nil
	}
	row, err := queries.New().UpdateCaseReason(ctx, q, queries.UpdateCaseReasonParams{
		GuildID: db.ID64(guildID), Number: int32(number), Reason: optional(e.Reason), EditedBy: db.ID64(e.By), EditedAt: e.At, Base: e.Base,
	})
	if e.Base != nil && errors.Is(err, pgx.ErrNoRows) {
		if _, ok, getErr := s.Get(ctx, q, guildID, number); getErr != nil || !ok {
			return Case{}, false, getErr
		}
		return Case{}, false, fmt.Errorf("case %d: %w", number, ErrReasonChanged)
	}
	return found(row, err, fmt.Sprintf("update reason of case %d", number))
}

// SetDM records what became of the DM the action of case caseID sent the member; DMNone stores
// none. Call it before posting the case (Post), so the post shows it.
func (s *Service) SetDM(ctx context.Context, q db.DBTX, caseID int64, dm DM) error {
	n, err := queries.New().SetCaseDM(ctx, q, queries.SetCaseDMParams{ID: caseID, Dm: optional(string(dm))})
	if err != nil {
		return fmt.Errorf("set DM of case id %d: %w", caseID, err)
	}
	if n == 0 {
		return fmt.Errorf("set DM of case id %d: no such case", caseID)
	}
	return nil
}

// setLogMessage records the case's post and the detail embeds it carried, and returns the case
// as it is now.
func setLogMessage(ctx context.Context, q db.DBTX, caseID int64, channelID, messageID snowflake.ID, detail []discord.Embed,
) (Case, error) {
	if detail == nil {
		detail = []discord.Embed{}
	}
	extra, err := json.Marshal(detail)
	if err != nil {
		return Case{}, fmt.Errorf("encode log detail of case id %d: %w", caseID, err)
	}
	row, err := queries.New().SetLogMessage(ctx, q, queries.SetLogMessageParams{
		ID: caseID, LogChannelID: db.ID64(channelID), LogMessageID: db.ID64(messageID), LogExtra: extra,
	})
	if err != nil {
		return Case{}, fmt.Errorf("set log message of case id %d: %w", caseID, err)
	}
	return fromRow(row)
}

// clearLogMessage forgets the case's post messageID, gone from Discord; a newer post stays.
func clearLogMessage(ctx context.Context, q db.DBTX, caseID int64, messageID snowflake.ID) error {
	if _, err := queries.New().ClearLogMessage(ctx, q, queries.ClearLogMessageParams{
		ID: caseID, LogMessageID: db.ID64(messageID),
	}); err != nil {
		return fmt.Errorf("clear log message of case id %d: %w", caseID, err)
	}
	return nil
}

// maxNumber is the largest case number the INTEGER column holds.
const maxNumber = 1<<31 - 1

// maxPageSize bounds a history page.
const maxPageSize = 100

// found turns a single-row query's result into a Case, with pgx.ErrNoRows as false.
func found(row queries.Case, err error, what string) (Case, bool, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return Case{}, false, nil
	}
	if err != nil {
		return Case{}, false, fmt.Errorf("%s: %w", what, err)
	}
	c, err := fromRow(row)
	if err != nil {
		return Case{}, false, err
	}
	return c, true, nil
}

func fromRow(r queries.Case) (Case, error) {
	c := Case{
		ID: r.ID, GuildID: db.FromDB(r.GuildID), Number: int(r.Number), Action: r.Action,
		TargetID: db.FromDB(r.TargetID), ModeratorID: db.FromDB(r.ModeratorID), Source: r.Source,
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, ReasonEditedAt: r.ReasonEditedAt, Active: r.Active,
		LogChannelID: id(r.LogChannelID), LogMessageID: id(r.LogMessageID), ReasonEditedBy: id(r.ReasonEditedBy),
		AuditEntryID: id(r.AuditEntryID),
	}
	if r.Reason != nil {
		c.Reason = *r.Reason
	}
	if r.Dm != nil {
		c.DM = DM(*r.Dm)
	}
	if err := json.Unmarshal(r.Extra, &c.Extra); err != nil {
		return Case{}, fmt.Errorf("decode extra of case %d: %w", r.Number, err)
	}
	c.End = takeEnd(c.Extra)
	if err := json.Unmarshal(r.LogExtra, &c.LogDetail); err != nil {
		return Case{}, fmt.Errorf("decode log detail of case %d: %w", r.Number, err)
	}
	if len(c.LogDetail) == 0 {
		c.LogDetail = nil
	}
	return c, nil
}

// id converts a nullable BIGINT ID column; NULL is zero.
func id(v *int64) snowflake.ID {
	if v == nil {
		return 0
	}
	return db.FromDB(*v)
}

// optional stores "" as NULL.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// DeleteMember deletes the cases of member, but that of a temporary ban still in force.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	if err := queries.New().DeleteMember(ctx, q, db.ID64(member)); err != nil {
		return fmt.Errorf("delete a member's cases: %w", err)
	}
	return nil
}
