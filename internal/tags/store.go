package tags

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/tags/internal/queries"
)

// The store: the module's statements on tags, tag_names and tag_state, each on the db.DBTX it
// is given, so the cores, the import and the readers share them. Every write that changes a
// tag or a name runs in a transaction that also calls bump.

// stored is a tag as read with all its names.
type stored struct {
	ID        int64
	Name      string   // the primary name
	Aliases   []string // by name
	Folds     []string // SQL's lower() of Name, then of each alias, in that order
	Content   string
	Embed     *Embed // nil: none
	OwnerID   snowflake.ID
	Uses      int64
	CreatedAt time.Time
	UpdatedAt time.Time
	UpdatedBy *snowflake.ID
	Review    bool
	// ReviewNotes say why the body needs review; empty without review.
	ReviewNotes []string
	Options
}

// version is the server's tag version: it moves with every write but uses.
func version(ctx context.Context, q db.DBTX, guild snowflake.ID) (int64, error) {
	v, err := queries.New().Version(ctx, q, db.ID64(guild))
	if err != nil {
		return 0, fmt.Errorf("read tag version: %w", err)
	}
	return v, nil
}

// lockState takes the server's tag_state row lock, first in a transaction that changes tags
// or names: such writes run one at a time, so a cap or a check counted after it holds.
func lockState(ctx context.Context, q db.DBTX, guild snowflake.ID) error {
	if err := queries.New().LockState(ctx, q, db.ID64(guild)); err != nil {
		return fmt.Errorf("lock tags: %w", err)
	}
	return nil
}

// bump moves the server's tag version, in the transaction of a write.
func bump(ctx context.Context, q db.DBTX, guild snowflake.ID) error {
	if err := queries.New().BumpVersion(ctx, q, db.ID64(guild)); err != nil {
		return fmt.Errorf("bump tag version: %w", err)
	}
	return nil
}

// allTags reads every tag of the server with its names, by ID.
func allTags(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]stored, error) {
	rows, err := queries.New().AllNames(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("read tags: %w", err)
	}
	var out []stored
	for i := range rows {
		r := &rows[i]
		if len(out) == 0 || out[len(out)-1].ID != r.ID {
			out = append(out, stored{
				ID: r.ID, Content: r.Content, Embed: reply.DecodeEmbed(r.Embed), OwnerID: db.FromDB(r.OwnerID), Uses: r.Uses,
				CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Review: r.Review, ReviewNotes: notesOf(r.ReviewNotes),
				Options: Options{AllowedRoles: fromIDs(r.AllowedRoles), DeleteCall: r.DeleteCall},
			})
		}
		t := &out[len(out)-1]
		if r.IsPrimary {
			t.Name = r.Name
			t.Folds = append([]string{r.Fold}, t.Folds...)
		} else {
			t.Aliases = append(t.Aliases, r.Name)
			t.Folds = append(t.Folds, r.Fold)
		}
	}
	return out, nil
}

// countTags is how many tags the server has.
func countTags(ctx context.Context, q db.DBTX, guild snowflake.ID) (int, error) {
	n, err := queries.New().CountTags(ctx, q, db.ID64(guild))
	if err != nil {
		return 0, fmt.Errorf("count tags: %w", err)
	}
	return int(n), nil
}

// nameOwner is the tag a name (compared through SQL's lower()) belongs to.
type nameOwner struct {
	TagID   int64
	Name    string // as stored
	Primary bool
}

// findName returns the tag name belongs to; ok is false when it is free.
func findName(ctx context.Context, q db.DBTX, guild snowflake.ID, name string) (nameOwner, bool, error) {
	r, err := queries.New().FindName(ctx, q, queries.FindNameParams{GuildID: db.ID64(guild), Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return nameOwner{}, false, nil
	}
	if err != nil {
		return nameOwner{}, false, fmt.Errorf("find tag name: %w", err)
	}
	return nameOwner{TagID: r.TagID, Name: r.Name, Primary: r.IsPrimary}, true, nil
}

// getTag reads one tag with its names; ok is false without one.
func getTag(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (stored, bool, error) {
	qs := queries.New()
	r, err := qs.GetTag(ctx, q, queries.GetTagParams{GuildID: db.ID64(guild), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return stored{}, false, nil
	}
	if err != nil {
		return stored{}, false, fmt.Errorf("read tag %d: %w", id, err)
	}
	names, err := qs.TagNames(ctx, q, queries.TagNamesParams{GuildID: db.ID64(guild), TagID: id})
	if err != nil {
		return stored{}, false, fmt.Errorf("read names of tag %d: %w", id, err)
	}
	t := stored{
		ID: r.ID, Content: r.Content, Embed: reply.DecodeEmbed(r.Embed), OwnerID: db.FromDB(r.OwnerID), Uses: r.Uses,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Review: r.Review, ReviewNotes: notesOf(r.ReviewNotes),
		Options: Options{AllowedRoles: fromIDs(r.AllowedRoles), DeleteCall: r.DeleteCall},
	}
	if r.UpdatedBy != nil {
		by := db.FromDB(*r.UpdatedBy)
		t.UpdatedBy = &by
	}
	for _, n := range names {
		if n.IsPrimary {
			t.Name = n.Name
		} else {
			t.Aliases = append(t.Aliases, n.Name)
		}
	}
	return t, true, nil
}

// countAliases is how many aliases tag id has.
func countAliases(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (int, error) {
	n, err := queries.New().CountAliases(ctx, q, queries.CountAliasesParams{GuildID: db.ID64(guild), TagID: id})
	if err != nil {
		return 0, fmt.Errorf("count aliases of tag %d: %w", id, err)
	}
	return int(n), nil
}

// newTag is a tag to insert. CreatedAt nil is now; Uses, CreatedAt, Review and ReviewNotes are
// an import's.
type newTag struct {
	Name        string
	Aliases     []string
	Body        Body
	OwnerID     snowflake.ID
	Uses        int64
	CreatedAt   *time.Time
	Review      bool
	ReviewNotes []string
	Options     Options
}

// insertTag inserts t with its primary name and aliases (created by t's owner) and returns its
// ID. A name taken is errNameTaken.
func insertTag(ctx context.Context, q db.DBTX, guild snowflake.ID, t *newTag) (int64, error) {
	embed, err := reply.EncodeEmbed(t.Body.Embed)
	if err != nil {
		return 0, err //nolint:wrapcheck // names the embed itself
	}
	qs := queries.New()
	id, err := qs.InsertTag(ctx, q, queries.InsertTagParams{
		GuildID: db.ID64(guild), Content: t.Body.Content, Embed: embed, OwnerID: db.ID64(t.OwnerID), Uses: t.Uses,
		Review: t.Review, ReviewNotes: toNotes(t.ReviewNotes), AllowedRoles: toIDs(t.Options.AllowedRoles),
		DeleteCall: t.Options.DeleteCall, CreatedAt: t.CreatedAt,
	})
	if err != nil {
		return 0, fmt.Errorf("insert tag %q: %w", t.Name, err)
	}
	if err := insertName(ctx, q, guild, id, t.Name, true, t.OwnerID); err != nil {
		return 0, err
	}
	for _, a := range t.Aliases {
		if err := insertName(ctx, q, guild, id, a, false, t.OwnerID); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// errNameTaken is a name another tag (or this one) has, found by the unique index.
var errNameTaken = errors.New("tag name taken")

// insertName gives tag id the name; a name taken is errNameTaken.
func insertName(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, name string, primary bool,
	by snowflake.ID,
) error {
	var createdBy *int64
	if by != 0 {
		v := db.ID64(by)
		createdBy = &v
	}
	err := queries.New().InsertName(ctx, q, queries.InsertNameParams{
		GuildID: db.ID64(guild), Name: name, TagID: id, IsPrimary: primary, CreatedBy: createdBy,
	})
	if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return fmt.Errorf("name %q: %w", name, errNameTaken)
	}
	if err != nil {
		return fmt.Errorf("insert tag name %q: %w", name, err)
	}
	return nil
}

// updateTag sets tag id's body (text and embed) and options, by (0: no one, an import), and its
// review flag and notes; ok is false when the tag is gone.
func updateTag(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, b Body, o Options, by snowflake.ID,
	review bool, notes []string,
) (bool, error) {
	var updatedBy *int64
	if by != 0 {
		v := db.ID64(by)
		updatedBy = &v
	}
	embed, err := reply.EncodeEmbed(b.Embed)
	if err != nil {
		return false, err //nolint:wrapcheck // names the embed itself
	}
	n, err := queries.New().UpdateTag(ctx, q, queries.UpdateTagParams{
		GuildID: db.ID64(guild), ID: id, Content: b.Content, Embed: embed, UpdatedBy: updatedBy, Review: review,
		ReviewNotes: toNotes(notes), AllowedRoles: toIDs(o.AllowedRoles), DeleteCall: o.DeleteCall,
	})
	if err != nil {
		return false, fmt.Errorf("update tag %d: %w", id, err)
	}
	return n == 1, nil
}

// deleteTag deletes tag id with its names; ok is false when it was gone.
func deleteTag(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (bool, error) {
	n, err := queries.New().DeleteTag(ctx, q, queries.DeleteTagParams{GuildID: db.ID64(guild), ID: id})
	if err != nil {
		return false, fmt.Errorf("delete tag %d: %w", id, err)
	}
	return n == 1, nil
}

// deleteAlias removes the alias name of tag id, never its primary name; ok is false when the
// tag has no such alias.
func deleteAlias(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, name string) (bool, error) {
	n, err := queries.New().DeleteAlias(ctx, q, queries.DeleteAliasParams{GuildID: db.ID64(guild), TagID: id, Name: name})
	if err != nil {
		return false, fmt.Errorf("delete alias %q of tag %d: %w", name, id, err)
	}
	return n == 1, nil
}

// addUse counts one use of tag id; a tag gone meanwhile counts nothing.
func addUse(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) error {
	if err := queries.New().AddUse(ctx, q, queries.AddUseParams{GuildID: db.ID64(guild), ID: id}); err != nil {
		return fmt.Errorf("count use of tag %d: %w", id, err)
	}
	return nil
}

// listRow is one row of the dashboard's list.
type listRow = queries.ListTagsRow

// listTags reads up to limit tags v may use by primary name after after ("" from the start),
// matching q ("" any; escaped for ILIKE already).
func listTags(ctx context.Context, q db.DBTX, guild snowflake.ID, v viewer, after, match string, limit int) ([]listRow, error) {
	p := queries.ListTagsParams{
		GuildID: db.ID64(guild), Manager: v.manager, Roles: toIDs(v.roles),
		Lim: int32(min(limit, MaxTags+1)), //nolint:gosec // bounded above
	}
	if after != "" {
		p.After = &after
	}
	if match != "" {
		p.Q = &match
	}
	rows, err := queries.New().ListTags(ctx, q, p)
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	return rows, nil
}

// toIDs is ids as the database stores them; never nil, so an empty list is '{}'.
func toIDs(ids []snowflake.ID) []int64 {
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = db.ID64(id)
	}
	return out
}

// fromIDs is the stored ids; nil for none.
func fromIDs(v []int64) []snowflake.ID {
	if len(v) == 0 {
		return nil
	}
	out := make([]snowflake.ID, len(v))
	for i, id := range v {
		out[i] = db.FromDB(id)
	}
	return out
}

// toNotes is notes as the database stores them; never nil, so none is '{}'.
func toNotes(notes []string) []string {
	if notes == nil {
		return []string{}
	}
	return notes
}

// notesOf is the stored notes; nil for none.
func notesOf(v []string) []string {
	if len(v) == 0 {
		return nil
	}
	return v
}
