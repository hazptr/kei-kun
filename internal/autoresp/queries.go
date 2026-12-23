package autoresp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/autoresp/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// The module's statements on autoresponses, each on the db.DBTX it is given.

// fields are what an editor sets on a rule.
type fields struct {
	Name          string
	MatchType     Match
	Pattern       string
	IgnoreCase    bool
	Response      string         // "" with a tag
	TagID         int64          // the tag it answers with; 0: Response
	OnlyIn, NotIn []snowflake.ID // ascending
	NotForRoles   []snowflake.ID // ascending
	Reply         bool
	DeleteMessage bool
	Cooldown      time.Duration
	Enabled       bool
	ImagesIn      []snowflake.ID // ascending
	ShowExtension bool
}

// text is the response as stored: null with a tag.
func (f *fields) text() *string {
	if f.TagID != 0 {
		return nil
	}
	return &f.Response
}

// tag is the tag's ID as stored: null without one.
func (f *fields) tag() *int64 {
	if f.TagID == 0 {
		return nil
	}
	return &f.TagID
}

// orZero is *v, the zero value for nil.
func orZero[T any](v *T) T {
	if v == nil {
		return *new(T)
	}
	return *v
}

// stored is a rule as read.
type stored struct {
	fields
	ID                   int64
	Uses                 int64
	CreatedAt, UpdatedAt time.Time
	CreatedBy, UpdatedBy *snowflake.ID
}

func fromRow(r *queries.GetRuleRow) stored {
	return stored{
		fields: fields{
			Name: r.Name, MatchType: Match(r.MatchType), Pattern: r.Pattern, IgnoreCase: r.CaseInsensitive,
			Response: orZero(r.ResponseText), TagID: orZero(r.ResponseTagID), OnlyIn: fromIDs(r.AllowChannelIds), NotIn: fromIDs(r.DenyChannelIds),
			NotForRoles: fromIDs(r.IgnoredRoleIds), Reply: r.Reply,
			DeleteMessage: r.DeleteTrigger, Cooldown: time.Duration(r.CooldownSeconds) * time.Second, Enabled: r.Enabled,
			ImagesIn: fromIDs(r.ImageChannelIds), ShowExtension: r.ShowExtension,
		},
		ID: r.ID, Uses: r.Uses, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		CreatedBy: fromID(r.CreatedBy), UpdatedBy: fromID(r.UpdatedBy),
	}
}

// allRules reads every rule of the server, oldest first.
func allRules(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]stored, error) {
	rows, err := queries.New().AllRules(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("read auto responses: %w", err)
	}
	out := make([]stored, len(rows))
	for i := range rows {
		r := queries.GetRuleRow(rows[i])
		out[i] = fromRow(&r)
	}
	return out, nil
}

// getRule reads one rule; ok is false without one.
func getRule(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (stored, bool, error) {
	r, err := queries.New().GetRule(ctx, q, queries.GetRuleParams{GuildID: db.ID64(guild), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return stored{}, false, nil
	}
	if err != nil {
		return stored{}, false, fmt.Errorf("read auto response %d: %w", id, err)
	}
	return fromRow(&r), true, nil
}

// errNameTaken is a name another rule has, found by the unique index.
var errNameTaken = errors.New("auto response name taken")

// nameErr is err as errNameTaken when the unique index refused the name.
func nameErr(err error) error {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return errNameTaken
	}
	return err
}

// insertRule inserts f, made by by, and returns its ID; a name taken is errNameTaken.
func insertRule(ctx context.Context, q db.DBTX, guild snowflake.ID, f *fields, by snowflake.ID) (int64, error) {
	id, err := queries.New().InsertRule(ctx, q, queries.InsertRuleParams{
		GuildID: db.ID64(guild), Name: f.Name, MatchType: string(f.MatchType), Pattern: f.Pattern, CaseInsensitive: f.IgnoreCase,
		AllowChannelIds: toIDs(f.OnlyIn), DenyChannelIds: toIDs(f.NotIn), IgnoredRoleIds: toIDs(f.NotForRoles), ResponseText: f.text(), ResponseTagID: f.tag(), Reply: f.Reply,
		DeleteTrigger: f.DeleteMessage, CooldownSeconds: seconds(f.Cooldown), Enabled: f.Enabled, CreatedBy: db.ID64(by),
		ImageChannelIds: toIDs(f.ImagesIn), ShowExtension: f.ShowExtension,
	})
	if err != nil {
		return 0, fmt.Errorf("insert auto response %q: %w", f.Name, nameErr(err))
	}
	return id, nil
}

// updateRule replaces rule id's fields with f, changed by by; ok is false when the rule is gone, a
// name taken is errNameTaken.
func updateRule(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, f *fields, by snowflake.ID) (bool, error) {
	n, err := queries.New().UpdateRule(ctx, q, queries.UpdateRuleParams{
		GuildID: db.ID64(guild), ID: id, Name: f.Name, MatchType: string(f.MatchType), Pattern: f.Pattern,
		CaseInsensitive: f.IgnoreCase, AllowChannelIds: toIDs(f.OnlyIn), DenyChannelIds: toIDs(f.NotIn), IgnoredRoleIds: toIDs(f.NotForRoles), ResponseText: f.text(), ResponseTagID: f.tag(),
		Reply: f.Reply, DeleteTrigger: f.DeleteMessage, CooldownSeconds: seconds(f.Cooldown), Enabled: f.Enabled,
		UpdatedBy: db.ID64(by), ImageChannelIds: toIDs(f.ImagesIn), ShowExtension: f.ShowExtension,
	})
	if err != nil {
		return false, fmt.Errorf("update auto response %d: %w", id, nameErr(err))
	}
	return n == 1, nil
}

// deleteRule deletes rule id; ok is false when it was gone.
func deleteRule(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (bool, error) {
	n, err := queries.New().DeleteRule(ctx, q, queries.DeleteRuleParams{GuildID: db.ID64(guild), ID: id})
	if err != nil {
		return false, fmt.Errorf("delete auto response %d: %w", id, err)
	}
	return n == 1, nil
}

// addUse counts one use of rule id; a rule gone meanwhile counts nothing.
func addUse(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) error {
	if err := queries.New().AddUse(ctx, q, queries.AddUseParams{GuildID: db.ID64(guild), ID: id}); err != nil {
		return fmt.Errorf("count use of auto response %d: %w", id, err)
	}
	return nil
}

// ruleCursor is the list's position: the last row's match type, as its place in the order, and ID.
type ruleCursor struct {
	Type int64 `json:"type"`
	ID   int64 `json:"id"`
}

// listRow is one row of the dashboard's list.
type listRow = queries.ListRulesRow

// listRules reads up to limit rules in match order after after, holding match in their name,
// pattern or response ("" any), or answering with one of tags.
func listRules(ctx context.Context, q db.DBTX, guild snowflake.ID, after ruleCursor, match string, tags []int64, limit int) ([]listRow, error) {
	order := matchOrder()
	types := make([]string, len(order))
	for i, t := range order {
		types[i] = string(t)
	}
	rows, err := queries.New().ListRules(ctx, q, queries.ListRulesParams{
		GuildID: db.ID64(guild), Types: types, AfterType: after.Type, AfterID: after.ID, Q: match, TagIds: tags,
		Lim: int32(min(limit, MaxRules+1)), //nolint:gosec // bounded above
	})
	if err != nil {
		return nil, fmt.Errorf("list auto responses: %w", err)
	}
	return rows, nil
}

// seconds is a checked cooldown (at most maxCooldown) as stored.
func seconds(d time.Duration) int32 {
	return int32(min(d, maxCooldown) / time.Second) //nolint:gosec // at most 86400
}

func fromID(v *int64) *snowflake.ID {
	if v == nil {
		return nil
	}
	id := db.FromDB(*v)
	return &id
}

// toIDs is ids as the database stores them; never nil, so an empty list is '{}'.
func toIDs(ids []snowflake.ID) []int64 {
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = db.ID64(id)
	}
	return out
}

// fromIDs is the stored ids; never nil, as the wire has them.
func fromIDs(v []int64) []snowflake.ID {
	out := make([]snowflake.ID, len(v))
	for i, id := range v {
		out[i] = db.FromDB(id)
	}
	return out
}
