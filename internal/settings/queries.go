package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/settings/internal/queries"
)

// row is a group's stored row.
type row struct {
	values    map[string]json.RawMessage
	version   int64
	updatedAt time.Time
	updatedBy snowflake.ID // 0: the seed, or a CLI write naming nobody
	via       string       // how the version was written (ViaSeed, ViaCLI, ViaDashboard, ViaUpgrade); "" unknown
}

// newRow converts the columns every row query returns.
func newRow(value []byte, version int64, updatedAt time.Time, updatedBy *int64) (row, error) {
	values, err := decodeDocument(value)
	if err != nil {
		return row{}, err
	}
	r := row{values: values, version: version, updatedAt: updatedAt}
	if updatedBy != nil {
		r.updatedBy = db.FromDB(*updatedBy)
	}
	return r, nil
}

func decodeDocument(value []byte) (map[string]json.RawMessage, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(value, &values); err != nil {
		return nil, fmt.Errorf("decode stored document: %w", err)
	}
	if values == nil {
		values = map[string]json.RawMessage{}
	}
	return values, nil
}

func encodeDocument(values map[string]json.RawMessage) ([]byte, error) {
	b, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode document: %w", err)
	}
	return b, nil
}

// toRow converts a row query's result: false for no row, errors wrapped with what failed.
func toRow(what, grp string, err error, value []byte, version int64, updatedAt time.Time, updatedBy *int64) (row, bool, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, false, nil
	}
	if err != nil {
		return row{}, false, fmt.Errorf("%s settings group %s: %w", what, grp, err)
	}
	r, err := newRow(value, version, updatedAt, updatedBy)
	if err != nil {
		return row{}, false, fmt.Errorf("%s settings group %s: %w", what, grp, err)
	}
	return r, true, nil
}

// withVia sets the via of a row toRow returned.
func withVia(via string) func(row, bool, error) (row, bool, error) {
	return func(r row, ok bool, err error) (row, bool, error) {
		if ok {
			r.via = via
		}
		return r, ok, err
	}
}

// readRow reads a group's row; false when there is none.
func readRow(ctx context.Context, q db.DBTX, guild snowflake.ID, grp string) (row, bool, error) {
	r, err := queries.New().GetSettings(ctx, q, queries.GetSettingsParams{GuildID: db.ID64(guild), Grp: grp})
	return withVia(r.Via)(toRow("read", grp, err, r.Value, r.Version, r.UpdatedAt, r.UpdatedBy))
}

// lockRow reads a group's row and locks it until the transaction q ends; false when there is
// none.
func lockRow(ctx context.Context, q db.DBTX, guild snowflake.ID, grp string) (row, bool, error) {
	r, err := queries.New().LockSettings(ctx, q, queries.LockSettingsParams{GuildID: db.ID64(guild), Grp: grp})
	return withVia(r.Via)(toRow("lock", grp, err, r.Value, r.Version, r.UpdatedAt, r.UpdatedBy))
}

// seedRow inserts version 1 of a group; false when the row exists already (another process
// seeded it first).
func seedRow(ctx context.Context, q db.DBTX, guild snowflake.ID, grp string, values map[string]json.RawMessage) (row, bool, error) {
	doc, err := encodeDocument(values)
	if err != nil {
		return row{}, false, fmt.Errorf("seed settings group %s: %w", grp, err)
	}
	r, err := queries.New().SeedSettings(ctx, q, queries.SeedSettingsParams{GuildID: db.ID64(guild), Grp: grp, Value: doc})
	return withVia(ViaSeed)(toRow("seed", grp, err, r.Value, r.Version, r.UpdatedAt, r.UpdatedBy))
}

// updateRow writes the version after base of a group's row; false when the row isn't at base.
func updateRow(ctx context.Context, q db.DBTX, guild snowflake.ID, grp string, base int64, values map[string]json.RawMessage,
	by snowflake.ID,
) (row, bool, error) {
	doc, err := encodeDocument(values)
	if err != nil {
		return row{}, false, fmt.Errorf("update settings group %s: %w", grp, err)
	}
	r, err := queries.New().UpdateSettings(ctx, q, queries.UpdateSettingsParams{
		GuildID: db.ID64(guild), Grp: grp, BaseVersion: base, Value: doc, UpdatedBy: optionalID(by),
	})
	return toRow("update", grp, err, r.Value, r.Version, r.UpdatedAt, r.UpdatedBy)
}

// insertAudit records a version of a group as written, at the time its row was updated.
func insertAudit(ctx context.Context, q db.DBTX, guild snowflake.ID, grp string, r row, via string) error {
	doc, err := encodeDocument(r.values)
	if err != nil {
		return fmt.Errorf("audit settings group %s: %w", grp, err)
	}
	err = queries.New().InsertAudit(ctx, q, queries.InsertAuditParams{
		GuildID: db.ID64(guild), Grp: grp, Version: r.version, Value: doc,
		ActorID: optionalID(r.updatedBy), Via: via, At: r.updatedAt,
	})
	if err != nil {
		return fmt.Errorf("audit settings group %s version %d: %w", grp, r.version, err)
	}
	return nil
}

// listAudit reads up to limit versions of a group below before (all when before is 0), newest
// first.
func listAudit(ctx context.Context, q db.DBTX, guild snowflake.ID, grp string, before int64, limit int32) ([]Change, error) {
	var below *int64
	if before > 0 {
		below = &before
	}
	rows, err := queries.New().ListAudit(ctx, q, queries.ListAuditParams{
		GuildID: db.ID64(guild), Grp: grp, BeforeVersion: below, MaxRows: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("read history of settings group %s: %w", grp, err)
	}
	out := make([]Change, len(rows))
	for i, r := range rows {
		if out[i], err = newChange(grp, r.Version, r.Value, r.Before, r.ActorID, r.Via, r.At); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// settingSince reads when key of a group took the value it has; zero for a group without history.
func settingSince(ctx context.Context, q db.DBTX, guild snowflake.ID, grp, key string) (time.Time, error) {
	rows, err := queries.New().SettingSince(ctx, q, queries.SettingSinceParams{GuildID: db.ID64(guild), Grp: grp, Key: key})
	if err != nil {
		return time.Time{}, fmt.Errorf("read since when %s.%s is as it is: %w", grp, key, err)
	}
	if len(rows) == 0 {
		return time.Time{}, nil
	}
	return rows[0], nil
}

// newChange converts the columns the history queries return; with an error, what isn't a document.
func newChange(grp string, version int64, value, before []byte, actor *int64, via string, at time.Time) (Change, error) {
	c := Change{Version: version, Via: via, At: at}
	if actor != nil {
		c.ActorID = db.FromDB(*actor)
	}
	after, err := decodeDocument(value)
	if err != nil {
		return c, fmt.Errorf("read history of settings group %s version %d: %w", grp, version, err)
	}
	if before != nil {
		if c.Before, err = decodeDocument(before); err != nil {
			return c, fmt.Errorf("read history of settings group %s before version %d: %w", grp, version, err)
		}
	}
	c.After = after
	return c, nil
}

// listRevisions reads the revisions f picks, newest first. The table takes any JSON, so a row that
// isn't a document comes back Unreadable instead of failing the list.
func listRevisions(ctx context.Context, q db.DBTX, guild snowflake.ID, f HistoryFilter) ([]GroupChange, error) {
	p := queries.ListRevisionsParams{
		GuildID: db.ID64(guild), LeftOut: f.Except, ActorID: optionalID(f.Actor), FromAt: f.From, ToAt: f.To,
		MaxRows: int32(f.Limit), //nolint:gosec // at most maxHistory (Registry.History)
	}
	if p.LeftOut == nil {
		p.LeftOut = []string{} // NULL would exclude every row
	}
	if f.Group != "" {
		p.Grp = &f.Group
	}
	if f.Before != nil {
		p.BeforeAt, p.BeforeGrp, p.BeforeVersion = &f.Before.At, f.Before.Group, f.Before.Version
	}
	rows, err := queries.New().ListRevisions(ctx, q, p)
	if err != nil {
		return nil, fmt.Errorf("list revisions: %w", err)
	}
	out := make([]GroupChange, len(rows))
	for i := range rows {
		r := &rows[i]
		c, err := newChange(r.Grp, r.Version, r.Value, r.Before, r.ActorID, r.Via, r.At)
		out[i] = GroupChange{Group: r.Grp, Change: c}
		if err != nil || string(r.Value) == "null" || string(r.Before) == "null" {
			out[i].Before, out[i].After, out[i].Unreadable = nil, nil, true
		}
	}
	return out, nil
}

// optionalID is a nullable ID column's value: nil for 0.
func optionalID(id snowflake.ID) *int64 {
	if id == 0 {
		return nil
	}
	v := db.ID64(id)
	return &v
}

// Guilds are the servers with stored settings, by ID: the bound one, and those bound before.
func Guilds(ctx context.Context, q db.DBTX) ([]snowflake.ID, error) {
	ids, err := queries.New().ListGuilds(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("servers with settings: %w", err)
	}
	out := make([]snowflake.ID, len(ids))
	for i, id := range ids {
		out[i] = db.FromDB(id)
	}
	return out, nil
}
