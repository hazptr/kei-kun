package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Member search (ADR 0013 §3): never a full list.
const (
	// maxMembers is the most people one search returns.
	maxMembers = 25
	// departedMin is the shortest q that searches people who left, in characters: the trigram
	// index's minimum.
	departedMin = 3
	// Snowflakes in q are 17 to 19 digits (snowflakes stay below MaxInt64): every Discord ID since
	// 2015 has at least 17.
	snowflakeMin = 17
	snowflakeMax = 19
)

// directory names people and finds members (people.Resolver).
type directory interface {
	Member(id snowflake.ID) (people.Person, bool)
	Members(q string, limit int) []people.Person
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// departed is what the bot recorded about people who left (modlog's store, through main):
// Search finds up to limit of them by last-known name, one per person, newest first; Last is a
// person's newest names, false when none are recorded.
type departed interface {
	Search(ctx context.Context, q string, limit int) ([]people.Person, error)
	Last(ctx context.Context, id snowflake.ID) (people.Person, bool, error)
}

// members answers GET /api/members?q=: at most maxMembers people, each once, in this order:
// the person a snowflake q names (in the server or not, named or not); members of the server
// whose names start with q, then those whose names contain it; then, when q has departedMin
// characters or more, people who left found by their last-known names, minus anyone in the
// member cache. A search of people who left past the read timeout leaves them out: the answer is
// the tiers before it.
func (d *Dashboard) members(w http.ResponseWriter, r *http.Request) error {
	if err := webapi.Params(r, "q"); err != nil {
		return fmt.Errorf("member search: %w", err)
	}
	q, ok, err := webapi.Text(r, "q")
	if err != nil {
		return fmt.Errorf("member search: %w", err)
	}
	if !ok {
		return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: msgSearchRequired()}
	}
	out := make([]people.Person, 0, maxMembers)
	seen := make(map[snowflake.ID]bool, maxMembers)
	add := func(p people.Person) {
		if len(out) < maxMembers && !seen[p.ID] {
			seen[p.ID] = true
			out = append(out, p)
		}
	}
	if id, ok := snowflakeIn(q); ok {
		p, err := d.person(r.Context(), id)
		if err != nil {
			return err
		}
		add(p)
	}
	for _, p := range d.people.Members(q, maxMembers) {
		add(p)
	}
	if d.departed != nil && len(out) < maxMembers && utf8.RuneCountInString(q) >= departedMin {
		left, err := d.searchDeparted(r, q)
		if err != nil {
			return err
		}
		for _, p := range left {
			add(p)
		}
	}
	return writeJSON(w, Members{Items: out})
}

// searchDeparted is the member search's tier of people who left: those d.departed finds by q,
// minus anyone in the member cache, each marked Left. A search past the read timeout is logged
// and finds no one, so the tiers before it are the answer.
func (d *Dashboard) searchDeparted(r *http.Request, q string) ([]people.Person, error) {
	found, err := d.departed.Search(r.Context(), q, maxMembers)
	if errors.Is(err, db.ErrReadTimeout) {
		d.log.InfoContext(r.Context(), "member search: people who left timed out", slog.String("request_id", stateOf(r).id))
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("search people who left: %w", err)
	}
	out := make([]people.Person, 0, len(found))
	for _, p := range found {
		if _, in := d.people.Member(p.ID); !in {
			p.Left = true
			out = append(out, p)
		}
	}
	return out, nil
}

// person names id for the search: the member cache, else the newest names recorded for them,
// else the people resolver (earlier lookups, then Discord); unnamed if none knows them.
func (d *Dashboard) person(ctx context.Context, id snowflake.ID) (people.Person, error) {
	if p, ok := d.people.Member(id); ok {
		return p, nil
	}
	var hints map[snowflake.ID]people.Person
	if d.departed != nil {
		last, ok, err := d.departed.Last(ctx, id)
		if err != nil {
			return people.Person{}, fmt.Errorf("last names of %d: %w", id, err)
		}
		if ok {
			hints = map[snowflake.ID]people.Person{id: last}
		}
	}
	return d.people.Resolve(ctx, []snowflake.ID{id}, hints)[id], nil
}

// snowflakeIn reads q as a user ID: snowflakeMin to snowflakeMax ASCII digits without a
// leading zero, at most math.MaxInt64 (the database stores IDs as BIGINT), bare or as a pasted
// mention (<@id> or <@!id>).
func snowflakeIn(q string) (snowflake.ID, bool) {
	if inner, ok := strings.CutPrefix(q, "<@"); ok {
		inner, ok = strings.CutSuffix(inner, ">")
		if !ok {
			return 0, false
		}
		q = strings.TrimPrefix(inner, "!")
	}
	if len(q) < snowflakeMin || len(q) > snowflakeMax || q[0] == '0' {
		return 0, false
	}
	for _, c := range []byte(q) {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(q, 10, 63) // 63 bits: at most math.MaxInt64
	if err != nil {
		return 0, false
	}
	return snowflake.ID(n), true
}
