package shadowlog

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/shadowlog/internal/queries"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Shadow log section (ADR 0031): the entries, newest first, without those of channels
// the viewer can't read in Discord.

const discordChannelURL = "https://discord.com/channels/%d/%d" // guild, channel

// Title implements webapi.Provider.
func (*Service) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider.
func (*Service) Cap() core.CapID { return CapView }

// API implements webapi.Provider.
func (s *Service) API(r *webapi.Router) {
	webapi.Get(r.Need(CapView), PathEntries, s.entries)
}

// entries answers GET /entries.
func (s *Service) entries(r *http.Request) (Entries, error) {
	ask, limit, err := s.parse(r)
	if err != nil {
		return Entries{}, err
	}
	places := pickers.PlacesFor(s.d.Caches, s.d.GuildID, webapi.ViewerOf(r))
	ask.SeesAll, ask.Visible, ask.Managed = places.All, ids64(places.Visible), ids64(places.Managed)
	ctx := r.Context()
	var rows []queries.EntriesRow
	if err := db.Read(ctx, s.d.Pool, func(q db.DBTX) (err error) {
		rows, err = queries.New().Entries(ctx, q, ask)
		return err //nolint:wrapcheck // named below
	}); err != nil {
		return Entries{}, fmt.Errorf("shadow log: %w", err)
	}
	p := s.d.Locales.ForRequest(r)
	out := Entries{
		Items: make([]Row, 0, len(rows)), Channels: map[snowflake.ID]string{}, Roles: map[snowflake.ID]string{},
		Features: s.features(p),
	}
	if len(rows) > limit {
		rows = rows[:limit]
		out.Next = webapi.Cursor(rows[limit-1].ID)
	}
	var users []snowflake.ID
	for i := range rows {
		row, err := s.wire(&rows[i], p)
		if err != nil {
			return Entries{}, err
		}
		s.name(&row, &out)
		users = append(users, row.Users...)
		out.Items = append(out.Items, row)
	}
	out.People = s.d.People.Resolve(ctx, users, nil)
	return out, nil
}

func ids64(ids []snowflake.ID) []int64 {
	out := make([]int64, len(ids)) // never nil: NULL would match nothing, but as unknown
	for i, id := range ids {
		out[i] = db.ID64(id)
	}
	return out
}

func (s *Service) features(p *i18n.Printer) []Feature {
	out := make([]Feature, len(s.d.Features))
	for i, f := range s.d.Features {
		out[i] = Feature{Name: f.Name, Label: p.Text(f.Label), Group: f.Group}
	}
	return out
}

// wire is row for the dashboard, its label rendered by p.
func (s *Service) wire(row *queries.EntriesRow, p *i18n.Printer) (Row, error) {
	out := Row{
		ID: row.ID, At: row.At, Module: row.Module, Kind: row.Kind, Label: p.Text(Kind(row.Kind).label()),
		Users: make([]snowflake.ID, len(row.UserIds)), Content: row.Content,
	}
	if err := json.Unmarshal(row.Detail, &out.Detail); err != nil {
		return Row{}, fmt.Errorf("shadow log entry %d: detail: %w", row.ID, err)
	}
	for i, id := range row.UserIds {
		out.Users[i] = db.FromDB(id)
	}
	if row.ChannelID != nil {
		ch := db.FromDB(*row.ChannelID)
		out.ChannelID = &ch
		if row.MessageID != nil && !out.Detail.Deleted {
			out.URL = discord.MessageURL(s.d.GuildID, ch, db.FromDB(*row.MessageID))
		} else {
			out.URL = fmt.Sprintf(discordChannelURL, s.d.GuildID, ch)
		}
	}
	return out, nil
}

// name adds the names of row's channel and roles to out, as far as they are cached.
func (s *Service) name(row *Row, out *Entries) {
	if id := row.ChannelID; id != nil {
		if ch, ok := s.d.Caches.Channel(*id); ok {
			out.Channels[*id] = ch.Name()
		}
	}
	for _, ids := range [][]snowflake.ID{row.Detail.Add, row.Detail.Remove} {
		for _, id := range ids {
			if r, ok := s.d.Caches.Role(s.d.GuildID, id); ok {
				out.Roles[id] = r.Name
			}
		}
	}
}

// parse reads the request's parameters: an unknown one, one given twice or a value that doesn't parse is
// 400 bad_request, a bad cursor 400 bad_cursor. Entries past Retention, waiting for the trim, aren't
// asked for. The int is the page's limit; the query's is one more, which tells whether another follows.
func (s *Service) parse(r *http.Request) (queries.EntriesParams, int, error) {
	ask := queries.EntriesParams{GuildID: db.ID64(s.d.GuildID), Before: math.MaxInt64, FromAt: s.d.Now().Add(-Retention)}
	if err := webapi.Params(r, "module", "member", "from", "to", "before", "limit"); err != nil {
		return ask, 0, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q := r.URL.Query()
	for name, vals := range q {
		if len(vals) > 1 {
			return ask, 0, badParam(name)
		}
	}
	if q.Has("module") {
		name := q.Get("module")
		if !s.isFeature(name) {
			return ask, 0, badParam("module")
		}
		ask.Module = &name
	}
	if q.Has("member") {
		id, perr := snowflake.Parse(q.Get("member"))
		if perr != nil || id == 0 || id > math.MaxInt64 {
			return ask, 0, badParam("member")
		}
		ask.UserID = new(db.ID64(id))
	}
	if err := parseRange(q, &ask); err != nil {
		return ask, 0, err
	}
	if q.Has("before") {
		if err := webapi.DecodeCursor(q.Get("before"), &ask.Before); err != nil {
			return ask, 0, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
	}
	limit, err := webapi.Limit(r)
	ask.MaxRows = int32(limit) + 1 //nolint:gosec // at most webapi.MaxLimit
	return ask, limit, err         //nolint:wrapcheck // a *webapi.Error for the viewer
}

func (s *Service) isFeature(name string) bool {
	for _, f := range s.d.Features {
		if f.Name == name {
			return true
		}
	}
	return false
}

// parseRange reads from and to into ask; from must be before to.
func parseRange(q url.Values, ask *queries.EntriesParams) error {
	var from *time.Time
	for _, p := range []struct {
		name string
		to   **time.Time
	}{{"from", &from}, {"to", &ask.ToAt}} {
		if !q.Has(p.name) {
			continue
		}
		t, err := time.Parse(time.RFC3339, q.Get(p.name))
		if err != nil {
			return badParam(p.name)
		}
		*p.to = &t
	}
	if from == nil {
		return nil
	}
	if ask.ToAt != nil && !from.Before(*ask.ToAt) {
		return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadRange()}
	}
	if from.After(ask.FromAt) {
		ask.FromAt = *from
	}
	return nil
}

// badParam is 400 bad_request naming the parameter.
func badParam(name string) error {
	return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadParam(name)}
}
