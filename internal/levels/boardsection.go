package levels

import (
	"context"
	"fmt"
	"net/http"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// boardCursor is the dashboard leaderboard's position (ADR 0015 §11): the last row and its place,
// from which the next page's places go on without counting.
type boardCursor struct {
	XP      int64        `json:"xp"`
	User    snowflake.ID `json:"user"`
	Rank    int64        `json:"rank"`
	Ordinal int64        `json:"ordinal"`
}

// boardStart is before every row: no XP ties with it, and every row has less.
func boardStart() boardCursor { return boardCursor{XP: MaxXP + 1} }

// valid reports whether c is a row's place.
func (c boardCursor) valid() bool {
	return c.XP >= 1 && c.XP <= MaxXP && c.User != 0 && c.User < 1<<63 && c.Rank >= 1 && c.Rank <= c.Ordinal
}

// boardRequest is a request for a page of the leaderboard.
type boardRequest struct {
	limit  int
	from   boardCursor
	search bool // only the members q names
	q      string
}

func parseBoard(r *http.Request) (boardRequest, error) {
	if err := webapi.Params(r, "q", "before", "limit"); err != nil {
		return boardRequest{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	req := boardRequest{from: boardStart()}
	var err error
	if req.limit, err = webapi.Limit(r); err != nil {
		return boardRequest{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if req.q, req.search, err = webapi.Text(r, "q"); err != nil {
		return boardRequest{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if c := r.URL.Query().Get("before"); c != "" {
		if err := webapi.DecodeCursor(c, &req.from); err != nil {
			return boardRequest{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		if !req.from.valid() {
			return boardRequest{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadCursor}
		}
	}
	return req, nil
}

// getLeaderboard answers GET /leaderboard: a page of the members in the server with saved XP, most
// first, as /leaderboard lists them; with q only those it names, at their places among all.
func (m *Module) getLeaderboard(r *http.Request) (Leaderboard, error) {
	req, err := parseBoard(r)
	if err != nil {
		return Leaderboard{}, err
	}
	page := Leaderboard{Items: []BoardRow{}, People: map[snowflake.ID]people.Person{}}
	var named []snowflake.ID
	if req.search {
		if named = m.namedBy(req.q); len(named) == 0 {
			return page, nil
		}
	}
	ctx := r.Context()
	var rows []lbEntry
	var messages map[snowflake.ID]int64
	if err := m.board.readBoard(ctx, func(b lbReader) error {
		var err error
		if rows, err = boardPage(ctx, b, named, req.from, req.limit+1); err != nil || len(rows) == 0 {
			return err
		}
		messages, err = b.messages(ctx, usersOf(rows))
		return err
	}); err != nil {
		return Leaderboard{}, fmt.Errorf("leaderboard: %w", err)
	}
	if len(rows) == 0 {
		return page, nil
	}
	if len(rows) > req.limit {
		rows = rows[:req.limit]
		last := rows[req.limit-1]
		page.Next = webapi.Cursor(boardCursor{XP: last.xp, User: last.user, Rank: last.rank, Ordinal: last.ordinal})
	}
	for _, e := range rows {
		row := BoardRow{Rank: e.rank, User: e.user, Level: Level(e.xp), XP: e.xp}
		if n, ok := messages[e.user]; ok {
			row.Messages = &n
		}
		page.Items = append(page.Items, row)
	}
	page.People = m.people.Resolve(ctx, usersOf(rows), nil)
	return page, nil
}

func usersOf(rows []lbEntry) []snowflake.ID {
	out := make([]snowflake.ID, len(rows))
	for i, e := range rows {
		out[i] = e.user
	}
	return out
}

// boardPage is the n rows after from: of the members named, or of all when nil.
func boardPage(ctx context.Context, b lbReader, named []snowflake.ID, from boardCursor, n int) ([]lbEntry, error) {
	if named != nil {
		return b.of(ctx, named, from.XP, from.User, n)
	}
	rows, err := b.after(ctx, from.XP, from.User, n)
	if err != nil {
		return nil, err
	}
	return placeRows(rows, lbEntry{lbRow: lbRow{user: from.User, xp: from.XP}, rank: from.Rank, ordinal: from.Ordinal}), nil
}

// namedBy is who q names: the members in the server whose names contain it, and the ID it is.
func (m *Module) namedBy(q string) []snowflake.ID {
	ids := m.people.MatchIDs(q)
	if id, ok := people.ParseID(q); ok {
		ids = append(ids, id)
	}
	return ids
}
