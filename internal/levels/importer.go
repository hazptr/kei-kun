package levels

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
)

// ErrImportRunning is another import holding the import lock.
var ErrImportRunning = errors.New("import running")

// ImportOptions are one Amari import's choices.
type ImportOptions struct {
	// DryRun reports and writes nothing, in a READ ONLY transaction.
	DryRun bool
	// Replace writes although earlier imports wrote rows.
	Replace bool
	// AllowIncomplete writes an export that says it missed pages or rows out of order, warned.
	AllowIncomplete bool
	// Map is MapLevels ("" too) or MapRaw.
	Map string
	// Actor is who imports, recorded on each xp_changes row; 0 for none (the CLI without --by).
	Actor snowflake.ID
	// Reason is the xp_changes rows' reason, rendered for the server; "" is the English one.
	Reason string
}

// mapMode is o's mapping, MapLevels by default.
func (o ImportOptions) mapMode() string {
	if o.Map == MapRaw {
		return MapRaw
	}
	return MapLevels
}

// ImportAmari imports f's XP into guild (ADR 0015 §12): in one transaction, first taking the
// import lock (ErrImportRunning when another import holds it); for a write also the flush's lock,
// so flushes wait until it commits and add their deltas on top. It maps every member, counts what
// it would insert, change and leave, and checks the refusals: another server's file, an incomplete
// export (unless AllowIncomplete), a curve mismatch, rows of an earlier import (unless Replace),
// counted under the lock. A dry run or a refused run writes nothing and answers the report; a
// write sets each changed member's XP, their rows locked in user order first, and records one
// xp_changes row each and the import itself (LastImport). Members we hold that f lacks are left alone
// and no role sync is queued.
func ImportAmari(ctx context.Context, pool *pgxpool.Pool, guild snowflake.ID, f *AmariFile, o ImportOptions) (ImportReport, error) {
	if o.Reason == "" {
		o.Reason = msgImportReason().English()
	}
	mode := pgx.ReadWrite
	if o.DryRun {
		mode = pgx.ReadOnly
	}
	var rep ImportReport
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: mode}, func(tx pgx.Tx) error {
		var err error
		rep, err = importTx(ctx, tx, guild, f, o)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrImportRunning) {
			return ImportReport{}, ErrImportRunning
		}
		return ImportReport{}, fmt.Errorf("import: %w", err)
	}
	return rep, nil
}

// importTx is ImportAmari's work on tx.
func importTx(ctx context.Context, tx db.DBTX, guild snowflake.ID, f *AmariFile, o ImportOptions) (ImportReport, error) {
	q, g := queries.New(), db.ID64(guild)
	locked, err := q.TryImportLock(ctx, tx, g)
	if err != nil {
		return ImportReport{}, fmt.Errorf("import lock: %w", err)
	}
	if !locked {
		return ImportReport{}, ErrImportRunning
	}
	if !o.DryRun {
		if _, lerr := (pgFlushTx{q: tx, guild: guild}).lockSeq(ctx); lerr != nil {
			return ImportReport{}, lerr
		}
	}
	imported, err := q.ImportedCount(ctx, tx, g)
	if err != nil {
		return ImportReport{}, fmt.Errorf("earlier imports: %w", err)
	}
	cur, err := currentXP(ctx, tx, guild, f, !o.DryRun)
	if err != nil {
		return ImportReport{}, err
	}
	ours, err := q.Rewards(ctx, tx, g)
	if err != nil {
		return ImportReport{}, fmt.Errorf("rewards: %w", err)
	}
	rewards := make([]reward, len(ours))
	for i, r := range ours {
		rewards[i] = reward{role: db.FromDB(r.RoleID), level: int(r.Level)}
	}
	rows, rep := planImport(f, guild, cur, o)
	rep.Imported = imported
	rep.Rewards = rewardMatches(f, rewards)
	if imported > 0 && !o.Replace {
		rep.Refusals = append(rep.Refusals, ProblemImported)
	}
	if o.DryRun || len(rep.Refusals) > 0 {
		return rep, nil
	}
	if werr := writeImport(ctx, tx, guild, rows, o); werr != nil {
		return ImportReport{}, werr
	}
	err = q.RecordImport(ctx, tx, queries.RecordImportParams{
		GuildID: g, Inserted: int32(rep.Insert), Changed: int32(rep.Change), //nolint:gosec // the file bounds them
	})
	if err != nil {
		return ImportReport{}, fmt.Errorf("record import: %w", err)
	}
	rep.Written = true
	return rep, nil
}

// currentXP is the stored XP of f's members who have a row; with lock, their rows locked in user
// order.
func currentXP(ctx context.Context, tx db.DBTX, guild snowflake.ID, f *AmariFile, lock bool) (map[snowflake.ID]int64, error) {
	ids := make([]int64, len(f.Members))
	for i := range f.Members {
		ids[i] = db.ID64(f.Members[i].User)
	}
	q, g := queries.New(), db.ID64(guild)
	cur := make(map[snowflake.ID]int64, len(ids))
	if lock {
		got, err := q.LockXP(ctx, tx, queries.LockXPParams{GuildID: g, UserIds: ids})
		if err != nil {
			return nil, fmt.Errorf("lock members' xp: %w", err)
		}
		for _, r := range got {
			cur[db.FromDB(r.UserID)] = r.Xp
		}
		return cur, nil
	}
	got, err := q.ImportCurrent(ctx, tx, queries.ImportCurrentParams{GuildID: g, UserIds: ids})
	if err != nil {
		return nil, fmt.Errorf("read members' xp: %w", err)
	}
	for _, r := range got {
		cur[db.FromDB(r.UserID)] = r.Xp
	}
	return cur, nil
}

// writeImport writes the changed rows, upsertRows per statement in user order, and their
// xp_changes rows.
func writeImport(ctx context.Context, tx db.DBTX, guild snowflake.ID, rows []importRow, o ImportOptions) error {
	changed := make([]importRow, 0, len(rows))
	for i := range rows {
		if rows[i].changed() {
			changed = append(changed, rows[i])
		}
	}
	slices.SortFunc(changed, func(a, b importRow) int { return compareIDs(a.m.User, b.m.User) })
	var actor *int64
	if o.Actor != 0 {
		a := db.ID64(o.Actor)
		actor = &a
	}
	q, g := queries.New(), db.ID64(guild)
	for len(changed) > 0 {
		part := changed[:min(len(changed), upsertRows)]
		changed = changed[len(part):]
		ids, olds, news := make([]int64, len(part)), make([]int64, len(part)), make([]int64, len(part))
		for i := range part {
			ids[i], olds[i], news[i] = db.ID64(part[i].m.User), part[i].cur, part[i].mapped
		}
		if _, err := q.WriteImportedXP(ctx, tx, queries.WriteImportedXPParams{GuildID: g, UserIds: ids, Xps: news}); err != nil {
			return fmt.Errorf("write xp: %w", err)
		}
		if _, err := q.InsertImportChanges(ctx, tx, queries.InsertImportChangesParams{
			GuildID: g, ActorID: actor, UserIds: ids, OldXps: olds, NewXps: news, Reason: o.Reason,
		}); err != nil {
			return fmt.Errorf("record xp changes: %w", err)
		}
	}
	return nil
}

// compareIDs orders snowflakes as their BIGINT column values, the order Postgres sorts and locks
// them in.
func compareIDs(a, b snowflake.ID) int { return cmp.Compare(db.ID64(a), db.ID64(b)) }

// importDB runs the Amari import for the module's server (ImportAmari) and keeps what it did.
type importDB interface {
	importAmari(ctx context.Context, f *AmariFile, o ImportOptions) (ImportReport, error)
	// last is the last written import, nil for none.
	last(ctx context.Context) (*LastImport, error)
	// marked records that the members who left are marked since the import of at.
	marked(ctx context.Context, at time.Time) error
}

// pgImport is importDB over the pool, for guild.
type pgImport struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgImport) importAmari(ctx context.Context, f *AmariFile, o ImportOptions) (ImportReport, error) {
	return ImportAmari(ctx, p.pool, p.guild, f, o)
}

func (p pgImport) last(ctx context.Context) (*LastImport, error) {
	r, err := queries.New().LastImport(ctx, p.pool, db.ID64(p.guild))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no import is no error
	}
	if err != nil {
		return nil, fmt.Errorf("read last import: %w", err)
	}
	return &LastImport{
		At: r.ImportedAt, Insert: int(r.Inserted), Change: int(r.Changed), Marked: r.MarkedAt != nil, Synced: r.SyncedAt != nil,
	}, nil
}

func (p pgImport) marked(ctx context.Context, at time.Time) error {
	err := queries.New().MarkImport(ctx, p.pool, queries.MarkImportParams{GuildID: db.ID64(p.guild), ImportedAt: at})
	if err != nil {
		return fmt.Errorf("mark import: %w", err)
	}
	return nil
}
