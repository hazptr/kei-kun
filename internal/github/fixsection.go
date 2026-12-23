package github

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const (
	// capSettingsView views the Fixes page, as the settings pages.
	capSettingsView core.CapID = "settings.view"
	// discordMessageURL links a message: server, channel, message; discordChannelURL a channel.
	discordMessageURL = "https://discord.com/channels/%d/%d/%d"
	discordChannelURL = "https://discord.com/channels/%d/%d"
	// maxFixChannels is the channels a fix lists on the page.
	maxFixChannels = 20
)

// statuses are the values of the page's status filter.
var statuses = []FixStatus{ //nolint:gochecknoglobals // a constant list
	FixStatusWaiting, FixStatusOut, FixStatusRemoved, FixStatusByHand, FixStatusNotPlanned, FixStatusDuplicate, FixStatusNoVersion, FixStatusSeveral, FixStatusWithdrawn,
}

// fixFilter reads the page's status filter as a stored reason; nil for any.
func fixFilter(r *http.Request) (*string, error) {
	vals, ok := r.URL.Query()["status"]
	if !ok {
		return nil, nil //nolint:nilnil // no filter
	}
	if len(vals) != 1 || !slices.Contains(statuses, FixStatus(vals[0])) {
		return nil, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadParam("status")}
	}
	reason := vals[0]
	if reason == string(FixStatusWaiting) {
		reason = ""
	}
	return &reason, nil
}

// listFixes answers GET /fixes.
func (m *Module) listFixes(r *http.Request) (webapi.Page[Fix], error) {
	none := webapi.Page[Fix]{}
	if err := webapi.Params(r, "status", "before", "limit"); err != nil {
		return none, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return none, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	status, err := fixFilter(r)
	if err != nil {
		return none, err
	}
	var before *fixCursor
	if c := r.URL.Query().Get("before"); c != "" {
		before = &fixCursor{}
		err = webapi.DecodeCursor(c, before)
		if err != nil {
			return none, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
	}
	page := webapi.Page[Fix]{Items: []Fix{}}
	ctx := r.Context()
	sees := pickers.Sees(m.discord.Caches, m.guild, webapi.ViewerOf(r))
	err = db.Read(ctx, m.pool, func(q db.DBTX) error { return m.readFixes(ctx, q, sees, status, before, limit, &page) })
	return page, err
}

// readFixes reads into page at most limit closings with status (nil: any) after before, naming the
// channels the viewer sees; another shows as its ID.
func (m *Module) readFixes(ctx context.Context, q db.DBTX, sees func(discord.GuildChannel) bool, status *string, before *fixCursor, limit int, page *webapi.Page[Fix]) error {
	rows, err := fixPage(ctx, q, m.guild, status, before, limit+1)
	if err != nil {
		return err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		last := &rows[limit-1]
		page.Next = webapi.Cursor(fixCursor{At: last.closed, ID: last.id})
	}
	at, ids := make(map[int64]int, len(rows)), make([]int64, len(rows))
	for i := range rows {
		page.Items = append(page.Items, wireFix(&rows[i]))
		at[rows[i].id], ids[i] = i, rows[i].id
	}
	channels, err := fixMentions(ctx, q, m.guild, ids, maxFixChannels)
	if err != nil {
		return err
	}
	for i := range channels {
		c := &channels[i]
		f := &page.Items[at[c.ID]]
		f.Total = int(c.Total)
		ch := db.FromDB(c.ChannelID)
		wire := FixChannel{ID: ch, Jump: fmt.Sprintf(discordChannelURL, m.guild, ch), Result: FixResult(c.Result)}
		if c.MessageID != 0 {
			wire.Jump = fmt.Sprintf(discordMessageURL, m.guild, ch, db.FromDB(c.MessageID))
		}
		if cached, ok := m.discord.Caches.Channel(ch); ok && sees(cached) {
			wire.Name = cached.Name()
		}
		f.Channels = append(f.Channels, wire)
	}
	return nil
}

// wireFix is f on the wire, without its channels.
func wireFix(f *closedFix) Fix {
	out := Fix{
		ID: f.id, Repo: f.repoName, Number: f.ref.number, Title: f.title, URL: link(itemURL(f.repoName, f.ref.number, false)),
		Status: FixStatus(f.reason), Extensions: []FixExtension{}, ClosedAt: f.closed, Channels: []FixChannel{},
	}
	if f.reason == "" {
		out.Status = FixStatusWaiting
	}
	if !f.published.IsZero() {
		out.PublishedAt = &f.published
	}
	for _, p := range f.packages {
		out.Extensions = append(out.Extensions, FixExtension{Name: p.Name, Version: p.Version})
	}
	return out
}
