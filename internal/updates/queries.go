package updates

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/updates/internal/queries"
)

func dbID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

func ids64(ids []snowflake.ID) []int64 {
	out := make([]int64, len(ids)) // never nil: a NULL array matches nothing
	for i, id := range ids {
		out[i] = db.ID64(id)
	}
	return out
}

// fromRow is r without its names.
func fromRow(r *queries.StatusUpdate) update {
	return update{
		fields: fields{title: r.Title, text: r.Content, short: r.Short, publish: r.Publish},
		id:     r.ID.Bytes, state: State(r.State),
		createdBy: db.FromDB(r.CreatedBy), editedBy: db.FromDB(db.OrZero(r.EditedBy)), endedBy: db.FromDB(db.OrZero(r.EndedBy)),
		createdAt: r.CreatedAt, editedAt: db.OrZero(r.EditedAt), postedAt: db.OrZero(r.PostedAt), endedAt: db.OrZero(r.EndedAt),
		updatedAt: r.UpdatedAt,
		post: post{
			channel: db.FromDB(db.OrZero(r.ChannelID)), message: db.FromDB(db.OrZero(r.MessageID)), sent: r.Sent,
			attempt: r.Attempt.Bytes, triedAt: db.OrZero(r.TriedAt), published: r.Published,
		},
	}
}

// withNames are rows as updates, with what they are about.
func withNames(ctx context.Context, q db.DBTX, rows []queries.StatusUpdate) ([]update, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]update, len(rows))
	ids := make([]pgtype.UUID, len(rows))
	at := make(map[uuid.UUID]int, len(rows))
	for i := range rows {
		out[i] = fromRow(&rows[i])
		ids[i], at[out[i].id] = rows[i].ID, i
	}
	names, err := queries.New().Names(ctx, q, ids)
	if err != nil {
		return nil, fmt.Errorf("read what status updates are about: %w", err)
	}
	for _, n := range names {
		u := &out[at[n.UpdateID.Bytes]]
		u.names = append(u.names, about{pkg: db.OrZero(n.Pkg), name: n.Name, version: n.Version})
	}
	return out, nil
}

// load reads the update id; errGone without one.
func load(ctx context.Context, q db.DBTX, guild snowflake.ID, id uuid.UUID) (update, error) {
	r, err := queries.New().Update(ctx, q, queries.UpdateParams{ID: dbID(id), GuildID: db.ID64(guild)})
	if errors.Is(err, pgx.ErrNoRows) {
		return update{}, errGone
	}
	if err != nil {
		return update{}, fmt.Errorf("read a status update: %w", err)
	}
	us, err := withNames(ctx, q, []queries.StatusUpdate{r})
	if err != nil {
		return update{}, err
	}
	return us[0], nil
}

// posts reads the updates that are up, and those that have ended with a post still to be deleted.
func posts(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]update, error) {
	rows, err := queries.New().Posts(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("list status posts: %w", err)
	}
	return withNames(ctx, q, rows)
}

// count is how many updates are in state.
func count(ctx context.Context, q db.DBTX, guild snowflake.ID, state State) (int64, error) {
	n, err := queries.New().CountState(ctx, q, queries.CountStateParams{GuildID: db.ID64(guild), State: string(state)})
	if err != nil {
		return 0, fmt.Errorf("count status updates: %w", err)
	}
	return n, nil
}

// insert stores u, a draft.
func insert(ctx context.Context, q db.DBTX, guild snowflake.ID, u *update) error {
	if _, err := queries.New().Insert(ctx, q, queries.InsertParams{
		ID: dbID(u.id), GuildID: db.ID64(guild), Title: u.title, Content: u.text, Short: u.short, Publish: u.publish,
		CreatedBy: db.ID64(u.createdBy), At: u.createdAt,
	}); err != nil {
		return fmt.Errorf("store a status update: %w", err)
	}
	return addNames(ctx, q, u)
}

func addNames(ctx context.Context, q db.DBTX, u *update) error {
	for i, a := range u.names {
		var pkg *string
		if a.pkg != "" {
			pkg = &a.pkg
		}
		if err := queries.New().AddName(ctx, q, queries.AddNameParams{
			UpdateID: dbID(u.id), Position: int32(i), Pkg: pkg, Name: a.name, Version: a.version,
		}); err != nil {
			return fmt.Errorf("store what a status update is about: %w", err)
		}
	}
	return nil
}

// change stores u's fields, who changed them when, and whether its post is to be published.
func change(ctx context.Context, q db.DBTX, u *update) error {
	if err := queries.New().Edit(ctx, q, queries.EditParams{
		ID: dbID(u.id), Title: u.title, Content: u.text, Short: u.short, Publish: u.publish, Published: u.post.published,
		By: db.ID64(u.editedBy), At: u.editedAt,
	}); err != nil {
		return fmt.Errorf("change a status update: %w", err)
	}
	if err := queries.New().DropNames(ctx, q, dbID(u.id)); err != nil {
		return fmt.Errorf("change what a status update is about: %w", err)
	}
	return addNames(ctx, q, u)
}

// setListed stores the name and version of a, an extension of the update id.
func setListed(ctx context.Context, q db.DBTX, id uuid.UUID, a *about) error {
	if err := queries.New().SetListed(ctx, q, queries.SetListedParams{UpdateID: dbID(id), Pkg: a.pkg, Name: a.name, Version: a.version}); err != nil {
		return fmt.Errorf("store an extension's name and version: %w", err)
	}
	return nil
}

// startPost stores u's post as it is about to be sent.
func startPost(ctx context.Context, q db.DBTX, u *update) error {
	if err := queries.New().StartPost(ctx, q, queries.StartPostParams{
		ID: dbID(u.id), ChannelID: db.ID64(u.post.channel), Sent: u.post.sent, Attempt: dbID(u.post.attempt), Published: u.post.published, At: u.postedAt,
	}); err != nil {
		return fmt.Errorf("start a status post: %w", err)
	}
	return nil
}

func tryAgain(ctx context.Context, q db.DBTX, u *update) error {
	if err := queries.New().TryAgain(ctx, q, queries.TryAgainParams{ID: dbID(u.id), Attempt: dbID(u.post.attempt), At: u.post.triedAt}); err != nil {
		return fmt.Errorf("record an attempt at a status post: %w", err)
	}
	return nil
}

// confirm records the message Discord made of u's post; false when the post is over meanwhile.
func confirm(ctx context.Context, q db.DBTX, u *update, message snowflake.ID) (bool, error) {
	n, err := queries.New().Confirm(ctx, q, queries.ConfirmParams{ID: dbID(u.id), Attempt: dbID(u.post.attempt), MessageID: db.ID64(message)})
	if err != nil {
		return false, fmt.Errorf("confirm a status post: %w", err)
	}
	return n > 0, nil
}

// refused makes u, whose post Discord refused, what it was before.
func refused(ctx context.Context, q db.DBTX, u, before *update) error {
	p := queries.RefusedParams{ID: dbID(u.id), Attempt: dbID(u.post.attempt), State: string(before.state), UpdatedAt: before.updatedAt}
	if !before.postedAt.IsZero() {
		p.PostedAt = &before.postedAt
	}
	if err := queries.New().Refused(ctx, q, p); err != nil {
		return fmt.Errorf("take back a refused status post: %w", err)
	}
	return nil
}

func end(ctx context.Context, q db.DBTX, id uuid.UUID, by snowflake.ID, at time.Time) error {
	if err := queries.New().End(ctx, q, queries.EndParams{ID: dbID(id), By: db.ID64(by), At: at}); err != nil {
		return fmt.Errorf("end a status update: %w", err)
	}
	return nil
}

// postOver records that u's post isn't there.
func postOver(ctx context.Context, q db.DBTX, u *update) error {
	if err := queries.New().PostOver(ctx, q, queries.PostOverParams{ID: dbID(u.id), Attempt: dbID(u.post.attempt)}); err != nil {
		return fmt.Errorf("drop a status post: %w", err)
	}
	return nil
}

// edited records that the post message says sent.
func edited(ctx context.Context, q db.DBTX, message snowflake.ID, sent string) error {
	if err := queries.New().Edited(ctx, q, queries.EditedParams{MessageID: db.ID64(message), Sent: sent}); err != nil {
		return fmt.Errorf("record an edit of a status post: %w", err)
	}
	return nil
}

func published(ctx context.Context, q db.DBTX, message snowflake.ID) error {
	if err := queries.New().Published(ctx, q, db.ID64(message)); err != nil {
		return fmt.Errorf("record a published status post: %w", err)
	}
	return nil
}

// postsDeleted records that the messages ids are deleted; it gives how many were posts.
func postsDeleted(ctx context.Context, q db.DBTX, ids []snowflake.ID) (int64, error) {
	n, err := queries.New().PostsDeleted(ctx, q, ids64(ids))
	if err != nil {
		return 0, fmt.Errorf("drop deleted status posts: %w", err)
	}
	return n, nil
}

func channelDeleted(ctx context.Context, q db.DBTX, channel snowflake.ID) (int64, error) {
	n, err := queries.New().ChannelDeleted(ctx, q, db.ID64(channel))
	if err != nil {
		return 0, fmt.Errorf("drop the status posts of a deleted channel: %w", err)
	}
	return n, nil
}

// discard deletes the draft id; false when there is none.
func discard(ctx context.Context, q db.DBTX, guild snowflake.ID, id uuid.UUID) (bool, error) {
	n, err := queries.New().Discard(ctx, q, queries.DiscardParams{ID: dbID(id), GuildID: db.ID64(guild)})
	if err != nil {
		return false, fmt.Errorf("discard a status update: %w", err)
	}
	return n > 0, nil
}

// known are those of the messages ids that are the post of an update.
func known(ctx context.Context, q db.DBTX, ids []snowflake.ID) (map[snowflake.ID]bool, error) {
	rows, err := queries.New().Known(ctx, q, ids64(ids))
	if err != nil {
		return nil, fmt.Errorf("look up status posts: %w", err)
	}
	out := make(map[snowflake.ID]bool, len(rows))
	for _, id := range rows {
		out[db.FromDB(id)] = true
	}
	return out, nil
}

// links are the updates besides u, up or drafts, whose text links to u's post.
func links(ctx context.Context, q db.DBTX, guild snowflake.ID, u *update) ([]Linked, error) {
	out := []Linked{}
	if u.state != StateUp || u.post.message == 0 {
		return out, nil
	}
	rows, err := queries.New().Links(ctx, q, queries.LinksParams{
		GuildID: db.ID64(guild), ID: dbID(u.id), Link: "/" + u.post.channel.String() + "/" + u.post.message.String(),
	})
	if err != nil {
		return nil, fmt.Errorf("look for links to a status post: %w", err)
	}
	for _, r := range rows {
		out = append(out, Linked{ID: uuid.UUID(r.ID.Bytes).String(), Title: r.Title})
	}
	return out, nil
}

// position is a row's place in the list, its cursor.
type position struct {
	At time.Time `json:"at"`
	ID uuid.UUID `json:"id"`
}

// page reads at most n updates in state, the one changed last first, after before (nil: from the first).
func page(ctx context.Context, q db.DBTX, guild snowflake.ID, state State, before *position, n int) ([]update, error) {
	p := queries.PageParams{GuildID: db.ID64(guild), State: string(state), Most: int32(n)} //nolint:gosec // at most webapi.MaxLimit+1
	if before != nil {
		p.BeforeAt, p.BeforeID = &before.At, dbID(before.ID)
	}
	rows, err := queries.New().Page(ctx, q, p)
	if err != nil {
		return nil, fmt.Errorf("list status updates: %w", err)
	}
	return withNames(ctx, q, rows)
}

// titles are the updates in states with their title, state and version only: those that are up before the drafts,
// the one changed last first.
func titles(ctx context.Context, q db.DBTX, guild snowflake.ID, states ...State) ([]update, error) {
	in := make([]string, len(states))
	for i, s := range states {
		in[i] = string(s)
	}
	rows, err := queries.New().Titles(ctx, q, queries.TitlesParams{GuildID: db.ID64(guild), States: in})
	if err != nil {
		return nil, fmt.Errorf("list the titles of status updates: %w", err)
	}
	out := make([]update, len(rows))
	for i, r := range rows {
		out[i] = update{fields: fields{title: r.Title}, id: r.ID.Bytes, state: State(r.State), updatedAt: r.UpdatedAt}
	}
	return out, nil
}
