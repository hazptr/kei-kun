package modlog

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Messages section (ADR 0013 §6): the recorded deletes and edits, and the logged channels for
// its filter. Every holder of modlog.messages sees every logged channel (§4): no route narrows by
// viewer.

var _ webapi.Provider = (*Module)(nil)

// Discord's links to a channel and a message (the section's title and refusals are catalog
// messages: webapi's, and modlog's).
const (
	discordChannelURL = "https://discord.com/channels/%d/%d"    // guild, channel
	discordMessageURL = "https://discord.com/channels/%d/%d/%d" // guild, channel, message
)

// reader runs fn inside db.Read on the bot's pool.
type reader func(ctx context.Context, fn func(q db.DBTX) error) error

// namer names people for a page (people.Resolver). Resolve may wait up to its budget, so only
// the section's handlers call it, never a gateway handler.
type namer interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// Pages is what the section reads through: the bound server, bounded reads on the pool, the
// people resolver and the cases (for the cases behind a person's kicks and bans). Without the
// dashboard the section isn't mounted and Read, People and Cases go unused.
type Pages struct {
	GuildID snowflake.ID
	Read    reader
	People  namer
	Cases   caseFinder
}

// The date ranges of the list as durations (ADR 0013 §6).
const (
	defaultRange = DefaultRangeDays * 24 * time.Hour
	maxTextRange = MaxTextRangeDays * 24 * time.Hour
)

// msgCursor is the position of the messages list: the last row's id.
type msgCursor struct {
	ID int64 `json:"id"`
}

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: the section is modlog.messages.
func (*Module) Cap() core.CapID { return CapMessages }

// API implements webapi.Provider: the section's routes, under modlog.messages.
func (s *Module) API(r *webapi.Router) {
	read := r.Need(CapMessages)
	webapi.Get(read, PathMessages, s.messages)
	webapi.Get(read, PathChannels, s.channels)
	webapi.Get(read, PathPerson, s.profile)
}

// messages answers GET /messages: a page of the recorded deletes and edits, newest first, and
// the people its authors are.
func (s *Module) messages(r *http.Request) (Messages, error) {
	f, err := s.parseMessages(r)
	if err != nil {
		return Messages{}, err
	}
	limit := int(f.limit)
	f.limit++ // one more tells whether a next page exists
	ctx := r.Context()
	var rows []logEntry
	if err := s.pages.Read(ctx, func(q db.DBTX) error {
		var readErr error
		rows, readErr = listMessageLog(ctx, q, f)
		return readErr
	}); err != nil {
		return Messages{}, fmt.Errorf("messages list: %w", err)
	}
	page := Messages{Items: make([]MessageEntry, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		page.Next = webapi.Cursor(msgCursor{ID: rows[limit-1].id})
	}
	var ids []snowflake.ID
	hints := map[snowflake.ID]people.Person{}
	for i := range rows {
		row := &rows[i]
		page.Items = append(page.Items, s.entry(row))
		if row.authorID == 0 {
			continue
		}
		if _, seen := hints[row.authorID]; !seen {
			ids = append(ids, row.authorID)
			// The newest row's name and avatar: rows come newest first.
			hints[row.authorID] = people.Person{ID: row.authorID, Name: row.authorName, Avatar: row.authorAvatar}
		}
	}
	page.People = s.pages.People.Resolve(ctx, ids, hints)
	page.From = *f.from
	page.Threads = s.threadNames(rows)
	return page, nil
}

// threadNames names the threads and forum posts of rows that the channel cache holds; an
// archived thread may not be there.
func (s *Module) threadNames(rows []logEntry) map[snowflake.ID]string {
	out := map[snowflake.ID]string{}
	for i := range rows {
		id := rows[i].channelID
		if rows[i].parentID == 0 {
			continue
		}
		if _, done := out[id]; done {
			continue
		}
		if c, ok := s.caches.Channel(id); ok {
			out[id] = c.Name()
		}
	}
	return out
}

// entry is row on the wire.
func (s *Module) entry(row *logEntry) MessageEntry {
	e := MessageEntry{
		ID: row.id, Kind: row.kind, MessageID: row.messageID, ChannelID: row.channelID, Cached: row.cached,
		Bulk: row.bulk, Content: row.content, After: row.after, Attachments: messageFiles(row.attachments, s.now()),
		SentAt: row.sentAt, At: row.at,
	}
	if row.parentID != 0 {
		e.ParentID = &row.parentID
	}
	if row.authorID != 0 {
		e.AuthorID = &row.authorID
	}
	if row.afterAttachments != nil {
		after := messageFiles(row.afterAttachments, s.now())
		e.AfterAttachments = &after
	}
	// A deleted message has nothing left to jump to: its channel instead.
	if row.kind == KindEdited {
		e.Jump = fmt.Sprintf(discordMessageURL, s.pages.GuildID, row.channelID, row.messageID)
	} else {
		e.Jump = fmt.Sprintf(discordChannelURL, s.pages.GuildID, row.channelID)
	}
	return e
}

// messageFiles is atts on the wire, never nil; now dates their expiry hints.
func messageFiles(atts []Attachment, now time.Time) []MessageFile {
	out := make([]MessageFile, 0, len(atts))
	for _, a := range atts {
		out = append(out, MessageFile{
			ID: a.ID, Filename: a.Filename, URL: a.URL, Size: a.Size, ContentType: a.ContentType,
			ExpiresAt: urlExpiry(a.URL, now),
		})
	}
	return out
}

// maxExpiry is how far ahead an ex parameter may be believed: Discord signs links for about a day,
// and a time past year 9999 wouldn't encode, failing the whole page.
const maxExpiry = 365 * 24 * time.Hour

// urlExpiry is when a signed Discord CDN URL runs out: its ex parameter, Unix seconds in hex. nil
// without one, when it doesn't parse or when it is more than maxExpiry after now; a hint only,
// since Discord may remove a file sooner.
func urlExpiry(raw string, now time.Time) *time.Time {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	ex := u.Query().Get("ex")
	if ex == "" || len(ex) > 16 {
		return nil
	}
	n, err := strconv.ParseInt(ex, 16, 64)
	if err != nil || n <= 0 {
		return nil
	}
	t := time.Unix(n, 0).UTC()
	if t.After(now.Add(maxExpiry)) {
		return nil
	}
	return &t
}

// channels answers GET /channels: the logged channels that hold messages (text, announcement,
// forum, media, and voice and stage channels for their text chat), by position.
func (s *Module) channels(*http.Request) (Channels, error) {
	logs := s.shared.Current().Logs
	ignored := s.settings.Current().IgnoredChannels
	out := Channels{Channels: []Channel{}}
	for c := range s.caches.ChannelsForGuild(s.pages.GuildID) {
		switch c.Type() {
		case discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum,
			discord.ChannelTypeGuildMedia, discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice:
		default: // categories, directories and threads (found under their channel)
			continue
		}
		if !messageLogged(logs, ignored, c.ID(), 0) {
			continue
		}
		ch := Channel{ID: c.ID(), Name: c.Name(), Type: int(c.Type()), Position: c.Position()}
		if p := c.ParentID(); p != nil && *p != 0 {
			parent := *p
			ch.ParentID = &parent
		}
		out.Channels = append(out.Channels, ch)
	}
	slices.SortFunc(out.Channels, func(x, y Channel) int {
		return cmp.Or(cmp.Compare(x.Position, y.Position), cmp.Compare(x.ID, y.ID))
	})
	return out, nil
}

// parseMessages reads GET /messages' parameters into a filter: what it selects, then the date
// range with its defaults and limits, the cursor and the page size.
func (s *Module) parseMessages(r *http.Request) (logFilter, error) {
	q, err := params(r, []string{"author", "channel"}, "kind", "from", "to", "q", "message", "before", "limit")
	if err != nil {
		return logFilter{}, err
	}
	f := logFilter{guildID: s.pages.GuildID, hidden: s.hiddenChannels()}
	for _, parse := range []func(*http.Request, url.Values, *logFilter) error{
		parseSelect, s.parseRange, parsePage,
	} {
		if err := parse(r, q, &f); err != nil {
			return logFilter{}, err
		}
	}
	if f.channels != nil {
		// A hidden channel asked for by its ID shows nothing: dropped here, so the list may end
		// up asking for none (an empty page). A thread is hidden by its own ID in the query.
		f.channels = slices.DeleteFunc(f.channels, func(id snowflake.ID) bool { return slices.Contains(f.hidden, id) })
	}
	return f, nil
}

// hiddenChannels are the channels whose rows no list shows, as the settings are now: the ignored
// channels and the log channels, the set the channel rule refuses (messageLogged). Rows recorded
// before a channel was ignored are hidden with it, and shown again if it is un-ignored.
func (s *Module) hiddenChannels() []snowflake.ID {
	logs := s.shared.Current().Logs
	out := slices.Clone(s.settings.Current().IgnoredChannels)
	for _, id := range []snowflake.ID{logs.Messages, logs.Members, logs.MemberUpdates, logs.Mod} {
		if id != 0 {
			out = append(out, id)
		}
	}
	if out == nil {
		out = []snowflake.ID{}
	}
	return out
}

// parseSelect reads author, channel, message, kind and q into f.
func parseSelect(r *http.Request, q url.Values, f *logFilter) error {
	var err error
	if f.authors, err = idsParam(q, "author"); err != nil {
		return err
	}
	if f.channels, err = idsParam(q, "channel"); err != nil {
		return err
	}
	if v, ok := q["message"]; ok {
		if f.message, err = idParam(v[0], "message"); err != nil {
			return err
		}
	}
	if v, ok := q["kind"]; ok {
		if v[0] != KindDeleted && v[0] != KindEdited {
			return badParam("kind")
		}
		f.kind = v[0]
	}
	if f.text, _, err = webapi.Text(r, "q"); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return nil
}

// parsePage reads before (the cursor) and limit into f.
func parsePage(r *http.Request, q url.Values, f *logFilter) error {
	if v, ok := q["before"]; ok {
		var c msgCursor
		if err := webapi.DecodeCursor(v[0], &c); err != nil {
			return err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		if c.ID <= 0 { // ids start at 1; 0 would mean "from the newest"
			return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadCursor}
		}
		f.before = c.ID
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	f.limit = int32(limit) //nolint:gosec // at most webapi.MaxLimit
	return nil
}

// parseRange reads from and to (RFC 3339) into f. Without from, the range is defaultRange
// (or the retention, if shorter) before to, or before now without to; one message's rows have
// no default (any date). A range is at most the retention long, and at most maxTextRange with a
// text search; without to it runs to now.
func (s *Module) parseRange(_ *http.Request, q url.Values, f *logFilter) error {
	for _, p := range []struct {
		name string
		to   **time.Time
	}{{"from", &f.from}, {"to", &f.to}} {
		v, ok := q[p.name]
		if !ok {
			continue
		}
		t, err := time.Parse(time.RFC3339, v[0])
		if err != nil {
			return badParam(p.name)
		}
		*p.to = &t
	}
	if f.from != nil && f.to != nil && !f.from.Before(*f.to) {
		return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadRange()}
	}
	retention := s.settings.Current().LogTTL
	end := s.now()
	if f.to != nil {
		end = *f.to
	}
	if f.from == nil {
		if f.message != 0 {
			s.clampToRetention(f)
			return nil
		}
		start := end.Add(-min(defaultRange, retention))
		f.from = &start
	}
	span := end.Sub(*f.from)
	if span > retention {
		return rangeTooLong(retention)
	}
	if f.text != "" && span > maxTextRange {
		return rangeTooLong(maxTextRange)
	}
	s.clampToRetention(f)
	return nil
}

// clampToRetention starts f no earlier than now minus the retention, on every path (one message's
// rows and explicit ranges too): rows past it are expired, waiting for the hourly purge.
func (s *Module) clampToRetention(f *logFilter) {
	floor := s.now().Add(-s.settings.Current().LogTTL)
	if f.from == nil || f.from.Before(floor) {
		f.from = &floor
	}
}

// rangeTooLong is 400 range_too_long naming the longest range, in whole days.
func rangeTooLong(longest time.Duration) error {
	return &webapi.Error{
		Status: http.StatusBadRequest, Code: CodeRangeTooLong,
		Msg: msgRangeTooLong(int(longest / (24 * time.Hour))),
	}
}

// params reads the request's query: a parameter not in repeatable or once (webapi.Params), or
// one of once given twice, is 400 bad_request.
func params(r *http.Request, repeatable []string, once ...string) (url.Values, error) {
	if err := webapi.Params(r, slices.Concat(repeatable, once)...); err != nil {
		return nil, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q := r.URL.Query()
	for _, k := range once {
		if len(q[k]) > 1 {
			return nil, badParam(k)
		}
	}
	return q, nil
}

// idsParam reads a repeatable ID parameter: each a snowflake, repeats dropped, at most
// MaxFilterIDs; nil when absent.
func idsParam(q url.Values, name string) ([]snowflake.ID, error) {
	vals := q[name]
	if len(vals) == 0 {
		return nil, nil
	}
	if len(vals) > maxIDValues {
		return nil, tooManyIDs(name)
	}
	out := make([]snowflake.ID, 0, len(vals))
	for _, v := range vals {
		id, err := idParam(v, name)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) > MaxFilterIDs {
		return nil, tooManyIDs(name)
	}
	return out, nil
}

// maxIDValues bounds how many values of an ID parameter are read at all, repeats included.
const maxIDValues = 100

// tooManyIDs is 400 bad_request: more than MaxFilterIDs values of name.
func tooManyIDs(name string) error {
	return &webapi.Error{
		Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgTooManyIDs(MaxFilterIDs, name),
	}
}

// idParam reads one ID: a snowflake in decimal, not 0, that fits a BIGINT.
func idParam(v, name string) (snowflake.ID, error) {
	id, err := snowflake.Parse(v)
	if err != nil || id == 0 || uint64(id) > uint64(1<<63-1) {
		return 0, badParam(name)
	}
	return id, nil
}

// badParam is 400 bad_request naming the parameter.
func badParam(name string) error {
	return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadParam(name)}
}
