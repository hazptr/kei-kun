package emoji

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Emoji section (ADR 0022 §7): the server's emoji and slots under dashboard.use;
// resolving pasted text and both adds under emoji.add, through the commands' core with the viewer
// as the actor (Via dashboard); edits and deletes under emoji.manage through the manage core
// (managesection.go). The writes have a longer time limit: an add's worst case (addWorst), or a lock
// wait and a hold, is past the routes' 15 s.

// addRouteTimeout bounds a write route: an add at its worst, or a batch of deletes cut to fit,
// and the answer's margin.
const addRouteTimeout = 90 * time.Second

// maxNamePart is the longest "name" part an upload form may carry, in bytes.
const maxNamePart = 256

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: every staff member may view the section (dashboard.use).
func (*Module) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider: the list under dashboard.use, resolving and adding under
// emoji.add, as the suggestions; editing, deleting and the roles an edit may add under emoji.manage.
func (m *Module) API(r *webapi.Router) {
	all, w, mg := r.Need(webapi.CapUse), r.Need(CapAdd), r.Need(CapManage)
	r.Home(PathEmoji)
	webapi.GetPlain(all, PathEmoji, m.getEmoji)
	webapi.Query(w, PathResolve, m.resolve)
	webapi.Raw(w, http.MethodPost, PathEmoji, m.postEmoji,
		webapi.RawOpts{Req: reflect.TypeFor[AddEmoji](), Resp: reflect.TypeFor[Added](), Timeout: addRouteTimeout})
	webapi.Raw(w, http.MethodPost, PathUpload, m.postUpload,
		webapi.RawOpts{
			BodyLimit: MaxUploadBody, Timeout: addRouteTimeout, Multipart: true,
			Req: reflect.TypeFor[UploadForm](), Resp: reflect.TypeFor[Added](),
		})
	webapi.Get(w, PathSearch, m.getSearch)
	webapi.Raw(w, http.MethodGet, PathPreview+"/{source}/{id}", m.getPreview,
		webapi.RawOpts{Files: true})
	slow := mg.Within(addRouteTimeout)
	webapi.GetPlain(mg, PathEmojiID, m.getOne)
	webapi.Patch(slow, PathEmojiID, m.patchEmoji)
	webapi.Post(slow, PathDelete, m.postDelete)
	webapi.GetPlain(mg, PathRoles, m.getRoles)
	webapi.GetPlain(w, PathSuggestions, m.getSuggestions)
	webapi.Delete(w, PathSuggestion, m.declineSuggestion)
	webapi.Post(w.Confirm(), PathDecline, m.declineSuggestions)
	webapi.Raw(w, http.MethodGet, PathSuggestionImage, m.getSuggestionImage, webapi.RawOpts{Files: true})
	slowAdd := w.Within(addRouteTimeout)
	webapi.Post(slowAdd, PathSuggestionAdd, m.postWinner)
	webapi.Post(slowAdd, PathVotes, m.postVote)
	webapi.Post(slowAdd.Confirm(), PathVoteStop, m.postStop)
}

// getEmoji answers GET /emoji: the slot cache when under a minute old, else a fresh list. While
// the rate-limit pause runs nothing is asked of Discord: the cache, however old, or without one
// 503 paused. A refused list with an older cache answers the older list. The uses are the database's.
func (m *Module) getEmoji(r *http.Request) (List, error) {
	list, refusal := m.serverEmoji(r.Context())
	switch refusal.Kind {
	case 0:
	case Paused:
		return List{}, pausedError(refusal.Until)
	default:
		return List{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	}
	now := m.now()
	sums, err := m.useStore.since(r.Context(), now)
	if err != nil {
		return List{}, err
	}
	s, a := m.slotCounts(list)
	set := m.set.Current()
	out := List{
		Emoji:     make([]Emoji, 0, len(list)),
		Uses:      make(map[snowflake.ID]int64, len(sums.byEmoji)),
		Static:    SlotCount(s),
		Animated:  SlotCount(a),
		CanAdd:    webapi.ViewerOf(r).Can(CapAdd),
		CanManage: webapi.ViewerOf(r).Can(CapManage),
		Sources:   Sources{SevenTV: set.SevenTV, BTTV: set.BTTV},
	}
	if st := m.seven.status(); !st.DownUntil.IsZero() {
		out.SevenTVDownUntil = st.DownUntil.UTC().Format(time.RFC3339)
	}
	if sums.since > firstUseDay(now) {
		out.CountedSince = sums.since.date().Format(time.DateOnly)
	}
	for _, e := range list {
		out.Emoji = append(out.Emoji, wireEmoji(e))
		if n := sums.byEmoji[e.ID]; n > 0 {
			out.Uses[e.ID] = n
		}
	}
	slices.SortFunc(out.Emoji, func(x, y Emoji) int {
		return cmp.Or(cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), cmp.Compare(x.ID, y.ID))
	})
	if until := m.pausedUntil(); !until.IsZero() {
		out.PausedUntil = until.UTC().Format(time.RFC3339)
	}
	return out, nil
}

// wireEmoji is e for the wire.
func wireEmoji(e discord.Emoji) Emoji {
	out := Emoji{
		ID: e.ID, Name: e.Name, Animated: e.Animated, Available: e.Available, Managed: e.Managed,
		Roles: append([]snowflake.ID{}, e.Roles...), CreatedAt: e.ID.Time().UTC().Format(time.RFC3339),
	}
	if e.Creator != nil {
		out.CreatorID, out.CreatorName = e.Creator.ID, e.Creator.Username
	}
	return out
}

// resolve answers POST /emoji/resolve: the candidates of the text, or the parser's refusal (409
// refused). A 7TV link costs its emote(id) read (its name and kind; one 7TV doesn't serve is
// refused); nothing is downloaded. A source switched off refuses its links.
func (m *Module) resolve(r *http.Request, req ResolveText) (Resolved, error) {
	if len([]rune(req.Text)) > MaxText {
		return Resolved{}, refusedError(msgTooMany(maxAdd))
	}
	cands, refusal := Parse(req.Text)
	if refusal.ID != "" {
		return Resolved{}, refusedError(refusal)
	}
	set := m.set.Current()
	out := Resolved{Candidates: make([]ResolvedEmoji, 0, len(cands))}
	for _, c := range cands {
		if !set.sourceOn(c.Kind) {
			return Resolved{}, refusalError(Refusal{Kind: SourceOff, Msg: msgOff()})
		}
		switch c.Kind {
		case Kind7TV:
			e, ref := m.sevenTVEmote(r.Context(), c.Ref)
			if ref.Kind != 0 {
				return Resolved{}, refusalError(ref)
			}
			m.shown.add(Source7TV, e.ID)
			out.Candidates = append(out.Candidates, ResolvedEmoji{
				Source: Source7TV, Ref: e.ID, ID: e.ID, Animated: e.Flags.Animated, Name: CleanName(e.DefaultName),
				Preview: previewPath(Source7TV, e.ID),
			})
		case KindBTTV:
			m.shown.add(SourceBTTV, c.Ref)
			out.Candidates = append(out.Candidates, ResolvedEmoji{
				Source: SourceBTTV, Ref: c.Ref, ID: c.Ref, Animated: c.Animated, Preview: previewPath(SourceBTTV, c.Ref),
			})
		default:
			out.Candidates = append(out.Candidates, ResolvedEmoji{
				Source: SourceDiscord, Ref: PickValue(c), ID: c.ID.String(), Animated: c.Animated, Name: c.Name,
				Preview: PreviewURL(c.ID, c.Animated),
			})
		}
	}
	return out, nil
}

// previewPath is the section's preview route of an emote, as the page requests it.
func previewPath(source, id string) string {
	return webapi.SectionPrefix + Name + PathPreview + "/" + source + "/" + id
}

// postEmoji answers POST /emoji: one candidate added by its source and ref, re-read as untrusted
// input: a Discord pick value, a 7TV ID (read again by Prepare) or a BTTV ID.
func (m *Module) postEmoji(w http.ResponseWriter, r *http.Request) error {
	var req AddEmoji
	if err := webapi.Decode(r.Body, &req); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var c Candidate
	ok := false
	switch req.Source {
	case SourceDiscord:
		c, ok = ParsePick(req.Ref)
	case Source7TV:
		var id string
		id, ok = ParseSevenTV(req.Ref)
		c = Candidate{Kind: Kind7TV, Ref: id}
	case SourceBTTV:
		ok = bttvID().MatchString(req.Ref)
		c = Candidate{Kind: KindBTTV, Ref: req.Ref}
	}
	if !ok {
		return webapi.BadRequest()
	}
	return m.add(w, r, Input{Candidate: c}, strings.TrimSpace(req.Name))
}

// getSearch answers GET /emoji/search?q=&page=&period=: a page of SearchPageSize 7TV results,
// from the cache when it holds it; with q empty once folded, the hot list for period (absent:
// DefaultPeriod). 400 for a period with a q or an unknown one, 409 source_off while 7TV is off,
// 503 source_busy while the search budget's reserve holds, 503 source_unavailable while 7TV
// fails.
func (m *Module) getSearch(r *http.Request) (SearchResults, error) {
	if err := webapi.Params(r, "q", "page", "period"); err != nil {
		return SearchResults{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q := r.URL.Query()
	page := 1
	if v := q.Get("page"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxSearchPage {
			return SearchResults{}, webapi.BadRequest()
		}
		page = n
	}
	text := q.Get("q")
	if len([]rune(text)) > MaxQuery {
		return SearchResults{}, webapi.BadRequest()
	}
	period := DefaultPeriod
	if q.Has("period") {
		period = Period(q.Get("period"))
		if _, ok := periodSort(period); !ok || foldQuery(text) != "" {
			return SearchResults{}, webapi.BadRequest()
		}
	}
	if set := m.set.Current(); !set.SevenTV {
		return SearchResults{}, refusalError(Refusal{Kind: SourceOff, Msg: msgOff()})
	}
	res, err := m.seven.search(r.Context(), text, searchSort(text, period), page, SearchPageSize)
	switch {
	case errors.Is(err, errSearchPaused):
		return SearchResults{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeSourceBusy, Msg: msgSearchBusy()}
	case err != nil:
		m.log.WarnContext(r.Context(), "7tv search", slog.Any("err", err))
		return SearchResults{}, refusalError(Refusal{Kind: SourceUnavailable, Msg: msgSeventvUnavailable()})
	}
	out := SearchResults{Items: make([]SearchItem, 0, len(res.Items)), Page: page, Pages: min(res.PageCount, MaxSearchPage)}
	for _, it := range res.Items {
		m.shown.add(Source7TV, it.ID)
		out.Items = append(out.Items, SearchItem{
			ID: it.ID, Name: CleanName(it.Name), Animated: it.Animated, Px: it.Px, Bytes: it.Size, Fits: it.Fits,
			Preview: previewPath(Source7TV, it.ID),
		})
	}
	return out, nil
}

// getPreview answers GET /emoji/preview/{source}/{id}: the emote's smallest image (7TV's or
// BTTV's 1x) through the fetcher, at most 64 KiB, served with the type its bytes say and cached
// privately for a day (IDs are immutable). Only emotes the section listed or resolved in the last
// 10 minutes (shownSet); 404 for any other, a source switched off, or no image within the cap;
// 503 while 7TV backs off or the CDN can't be reached.
func (m *Module) getPreview(w http.ResponseWriter, r *http.Request) error {
	source, id := r.PathValue("source"), r.PathValue("id")
	urls, err := m.previewURLs(source, id)
	if err != nil {
		return err
	}
	b, format, err := m.fetchPreview(r.Context(), urls)
	if err != nil {
		m.log.WarnContext(r.Context(), "emoji preview", slog.String("source", source), slog.Any("err", err))
		return refusalError(Refusal{Kind: SourceUnavailable, Msg: msgDownloadFailed()})
	}
	if b == nil {
		return webapi.NotFound()
	}
	return writeImage(w, b, format)
}

// writeImage answers b with the type its bytes say, cached privately for a day: what the address names
// never changes.
func writeImage(w http.ResponseWriter, b []byte, format Format) error {
	h := w.Header()
	h.Set("Content-Type", "image/"+string(format))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("write emoji image: %w", err)
	}
	return nil
}

// previewURLs are the preview files to try for source's emote id: 404 unless the section showed
// it lately, its ID is of the source's form and the source is on; 503 while 7TV backs off.
func (m *Module) previewURLs(source, id string) ([]string, error) {
	set := m.set.Current()
	switch {
	case !m.shown.has(source, id):
	case source == Source7TV && sevenTVID().MatchString(id) && set.SevenTV:
		if m.seven.down() {
			return nil, refusalError(Refusal{Kind: SourceUnavailable, Msg: msgSeventvUnavailable()})
		}
		return sevenTVPreview(id), nil
	case source == SourceBTTV && bttvID().MatchString(id) && set.BTTV:
		return bttvPreview(id), nil
	}
	return nil, webapi.NotFound()
}

// fetchPreview downloads the first of urls that serves an image: a file missing, refused or too
// large passes to the next. Nil bytes when none serves one; an error when the CDN can't be
// reached.
func (m *Module) fetchPreview(ctx context.Context, urls []string) ([]byte, Format, error) {
	for _, u := range urls {
		b, err := m.fetch.preview(ctx, u)
		var se *fetchStatusError
		switch {
		case errors.Is(err, errFetchTooLarge), errors.Is(err, errFetchGone), errors.As(err, &se):
			continue
		case err != nil:
			return nil, "", err
		}
		if sn, ok := Sniff(b); ok {
			return b, sn.Format, nil
		}
		return nil, "", nil
	}
	return nil, "", nil
}

// postUpload answers POST /emoji/upload: the multipart form's "file" (over 256 KiB refused
// before the add) under its "name".
func (m *Module) postUpload(w http.ResponseWriter, r *http.Request) error {
	name, file, filename, err := readUpload(r)
	if err != nil {
		return err
	}
	if len(file) > maxImage {
		return refusedError(msgTooLarge())
	}
	in := Input{
		Candidate: Candidate{Kind: KindAttachment},
		Upload:    Upload{Size: len(file), Filename: filename, Data: file},
	}
	return m.add(w, r, in, name)
}

// readUpload reads the upload form: one "file" part and at most one "name", other parts refused. The
// file is read to one byte past maxImage, so its size is known without holding more.
func readUpload(r *http.Request) (name string, file []byte, filename string, err error) {
	err = webapi.ReadForm(r, func(p *multipart.Part) (err error) {
		switch p.FormName() {
		case "name":
			var b []byte
			b, err = webapi.ReadPart(p, maxNamePart, webapi.BadRequest())
			name = strings.TrimSpace(string(b))
		case "file":
			filename = p.FileName()
			file, err = io.ReadAll(io.LimitReader(p, maxImage+1))
		default:
			err = webapi.BadRequest()
		}
		return err
	}, "file")
	return name, file, filename, err //nolint:wrapcheck // a *webapi.Error for the viewer
}

// add runs one add for the viewer and writes its answer: 201 Added, 409 refused, 503 busy or
// discord_unavailable.
func (m *Module) add(w http.ResponseWriter, r *http.Request, in Input, name string) error {
	ctx := r.Context()
	prep, refusal, err := m.Prepare(ctx, viewerActor(r), in, name)
	var res Result
	if err == nil && refusal.Kind == 0 {
		res, refusal, err = prep.Run(ctx)
	}
	if err != nil {
		return err
	}
	if refusal.Kind != 0 {
		return refusalError(refusal)
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditAdd(res.Emoji.Name, sourceLabel(in.Kind))))
	return webapi.WriteJSON(w, http.StatusCreated, Added{Emoji: wireEmoji(res.Emoji)}) //nolint:wrapcheck // names the write
}

// refusalError is a refusal's answer.
func refusalError(r Refusal) error {
	switch r.Kind {
	case Busy:
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeBusy, Msg: r.Msg}
	case Unavailable:
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable, Msg: r.Msg}
	case SourceUnavailable:
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeSourceUnavailable, Msg: r.Msg}
	case SourceOff:
		return &webapi.Error{Status: http.StatusConflict, Code: CodeSourceOff, Msg: r.Msg}
	case Paused:
		return &webapi.Error{
			Status: http.StatusConflict, Code: CodeRefused, Msg: msgRateLimited(),
			Data: RefusedData{PausedUntil: r.Until.UTC().Format(time.RFC3339)},
		}
	default:
		return refusedError(r.Msg)
	}
}

// pausedError is 503 paused, with the pause's end.
func pausedError(until time.Time) error {
	return &webapi.Error{
		Status: http.StatusServiceUnavailable, Code: CodePaused, Msg: msgRateLimited(),
		Data: RefusedData{PausedUntil: until.UTC().Format(time.RFC3339)},
	}
}

// refusedError is 409 refused with msg.
func refusedError(msg core.Msg) error {
	return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msg}
}
