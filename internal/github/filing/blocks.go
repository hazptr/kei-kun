package filing

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/github/filing/internal/queries"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Blocking a member from filing (ADR 0026 §8).

// blockDays are how long a block may last; 0: for good.
func blockDays() []int { return []int{7, 30, 0} }

// isBlocked reports whether user is blocked at now.
func isBlocked(ctx context.Context, q db.DBTX, guild, user snowflake.ID, now time.Time) (bool, error) {
	blocked, err := queries.New().IsBlocked(ctx, q, queries.IsBlockedParams{GuildID: db.ID64(guild), UserID: db.ID64(user), Now: now})
	if err != nil {
		return false, fmt.Errorf("read block: %w", err)
	}
	return blocked, nil
}

func purgeBlocks(ctx context.Context, q db.DBTX, guild snowflake.ID, now time.Time) error {
	if err := queries.New().PurgeBlocks(ctx, q, queries.PurgeBlocksParams{GuildID: db.ID64(guild), Now: now}); err != nil {
		return fmt.Errorf("purge blocks: %w", err)
	}
	return nil
}

// block stores b and ends what its member has in the queue, under the lock that submitting and sending
// take: nothing of theirs gets past it.
func (s *Service) block(ctx context.Context, b *Block) error {
	err := s.inTx(ctx, func(q db.DBTX) error {
		if err := lockFilings(ctx, q, s.GuildID); err != nil {
			return err
		}
		err := queries.New().PutBlock(ctx, q, queries.PutBlockParams{
			GuildID: db.ID64(s.GuildID), UserID: db.ID64(b.UserID), Until: b.Until, Reason: b.Reason, BlockedBy: db.ID64(b.By), BlockedAt: b.At,
		})
		if err != nil {
			return fmt.Errorf("store block: %w", err)
		}
		_, err = queries.New().RejectMember(ctx, q, queries.RejectMemberParams{
			GuildID: db.ID64(s.GuildID), UserID: db.ID64(b.UserID), Reason: string(reasonBlocked), Now: b.At,
		})
		if err != nil {
			return fmt.Errorf("reject blocked member's filings: %w", err)
		}
		return nil
	})
	if err == nil {
		s.kickSend() // which tells them
	}
	return err
}

func (s *Service) postBlock(r *http.Request, in NewBlock) (Block, error) {
	reason := strings.TrimSpace(in.Reason)
	if in.UserID == 0 || in.UserID >= 1<<63 || !slices.Contains(blockDays(), in.Days) || utf8.RuneCountInString(reason) > MaxBlockReason ||
		strings.ContainsRune(reason, 0) {
		return Block{}, badRequest(core.Msg{})
	}
	b := Block{UserID: in.UserID, Reason: reason, By: webapi.ViewerOf(r).UserID, At: s.stamp()}
	summary := msgAuditBlock(in.UserID.String())
	if in.Days > 0 {
		until := b.At.Add(time.Duration(in.Days) * duration.Day)
		b.Until = &until
		summary = msgAuditBlockDays(in.UserID.String(), in.Days)
	}
	if err := s.block(r.Context(), &b); err != nil {
		return Block{}, err
	}
	s.audit(r, summary)
	return b, nil
}

// deleteBlock ends {user}'s block; one that is over already is none.
func (s *Service) deleteBlock(r *http.Request) (struct{}, error) {
	user, err := idParam(r.PathValue("user"), "user")
	if err != nil {
		return struct{}{}, err
	}
	n, err := queries.New().DeleteBlock(r.Context(), s.Pool, queries.DeleteBlockParams{GuildID: db.ID64(s.GuildID), UserID: db.ID64(user)})
	if err != nil {
		return struct{}{}, fmt.Errorf("delete block: %w", err)
	}
	if n > 0 {
		s.audit(r, msgAuditUnblock(user.String()))
	}
	return struct{}{}, nil
}

// blockCursor is a position in the list of blocks.
type blockCursor struct {
	At   time.Time    `json:"at"`
	User snowflake.ID `json:"user"`
}

func (s *Service) getBlocks(r *http.Request) (Blocks, error) {
	out := Blocks{Items: []Block{}}
	if err := webapi.Params(r, "user", "before", "limit"); err != nil {
		return out, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return out, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	ask := queries.BlockPageParams{GuildID: db.ID64(s.GuildID), Now: s.stamp(), MaxRows: int32(limit) + 1} //nolint:gosec // at most webapi.MaxLimit
	if ask.UserID, err = idFilter(r, "user"); err != nil {
		return out, err
	}
	if c := r.URL.Query().Get("before"); c != "" {
		var at blockCursor
		if derr := webapi.DecodeCursor(c, &at); derr != nil {
			return out, derr //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		ask.BeforeAt, ask.BeforeUser = &at.At, db.ID64(at.User)
	}
	var rows []queries.BlockPageRow
	ctx := r.Context()
	err = db.Read(ctx, s.Pool, func(q db.DBTX) error {
		var rerr error
		if rows, rerr = queries.New().BlockPage(ctx, q, ask); rerr != nil {
			return fmt.Errorf("list blocks: %w", rerr)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		last := &rows[limit-1]
		out.Next = webapi.Cursor(blockCursor{At: last.BlockedAt, User: db.FromDB(last.UserID)})
	}
	ids := make([]snowflake.ID, 0, 2*len(rows))
	for i := range rows {
		b := &rows[i]
		out.Items = append(out.Items, Block{UserID: db.FromDB(b.UserID), Until: b.Until, Reason: b.Reason, By: db.FromDB(b.BlockedBy), At: b.BlockedAt})
		ids = append(ids, db.FromDB(b.UserID), db.FromDB(b.BlockedBy))
	}
	out.People = s.People.Resolve(ctx, ids, nil)
	return out, nil
}

func badRequest(msg core.Msg) error {
	return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: msg}
}

// idParam reads the ID v of parameter name.
func idParam(v, name string) (snowflake.ID, error) {
	id, err := snowflake.Parse(v)
	if err != nil || id == 0 || id > 1<<63-1 {
		return 0, badRequest(webapi.MsgBadParam(name))
	}
	return id, nil
}

// idFilter is the query's ID name as stored; nil without one.
func idFilter(r *http.Request, name string) (*int64, error) {
	v, ok, err := filter(r, name)
	if err != nil || !ok {
		return nil, err
	}
	id, err := idParam(v, name)
	if err != nil {
		return nil, err
	}
	stored := db.ID64(id)
	return &stored, nil
}

// filter is the query's one value of name; false without it.
func filter(r *http.Request, name string) (string, bool, error) {
	vals, ok := r.URL.Query()[name]
	if ok && (len(vals) != 1 || utf8.RuneCountInString(vals[0]) > maxFilter || strings.ContainsRune(vals[0], 0)) {
		return "", false, badRequest(webapi.MsgBadParam(name))
	}
	if !ok {
		return "", false, nil
	}
	return vals[0], true, nil
}
