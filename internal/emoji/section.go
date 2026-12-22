package emoji

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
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
// (managesection.go). The writes are Raw routes: an add's worst case (addWorst), or a lock wait
// and a hold, is past the typed routes' 15 s.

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
// emoji.add, editing, deleting and the roles an edit may add under emoji.manage.
func (m *Module) API(r *webapi.Router) {
	all, w, mg := r.Need(webapi.CapUse), r.Need(CapAdd), r.Need(CapManage)
	webapi.Get(all, PathEmoji, m.getEmoji)
	webapi.Query(w, PathResolve, m.resolve)
	webapi.Raw(w, http.MethodPost, PathEmoji, http.HandlerFunc(m.postEmoji),
		webapi.RawOpts{Timeout: addRouteTimeout})
	webapi.Raw(w, http.MethodPost, PathUpload, http.HandlerFunc(m.postUpload),
		webapi.RawOpts{BodyLimit: MaxUploadBody, Timeout: addRouteTimeout, Multipart: true})
	webapi.Get(w, PathSearch, m.getSearch)
	webapi.Raw(w, http.MethodGet, PathPreview+"/{source}/{id}", http.HandlerFunc(m.getPreview),
		webapi.RawOpts{Files: true})
	webapi.Raw(mg, http.MethodPatch, PathEmojiID, http.HandlerFunc(m.patchEmoji), webapi.RawOpts{Timeout: addRouteTimeout})
	webapi.Raw(mg, http.MethodPost, PathDelete, http.HandlerFunc(m.postDelete), webapi.RawOpts{Timeout: addRouteTimeout})
	webapi.Get(mg, PathRoles, m.getRoles)
}

// getEmoji answers GET /emoji: the slot cache when under a minute old, else a fresh list. While
// the rate-limit pause runs nothing is asked of Discord: the cache, however old, or without one
// 503 paused. A refused list with an older cache answers the older list.
func (m *Module) getEmoji(r *http.Request) (List, error) {
	list, at, ok := m.cachedList()
	if until := m.pausedUntil(); !until.IsZero() && !ok {
		return List{}, pausedError(until)
	}
	if !ok || m.now().Sub(at) >= slotsFresh && m.pausedUntil().IsZero() {
		fresh, refusal := m.list(r.Context())
		switch {
		case refusal.Kind == 0:
			list = fresh
		case ok:
		case refusal.Kind == Paused:
			return List{}, pausedError(refusal.Until)
		default:
			return List{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
		}
	}
	s, a := m.slotCounts(list)
	set := m.set.Current()
	out := List{
		Emoji:     make([]Emoji, 0, len(list)),
		Static:    SlotCount(s),
		Animated:  SlotCount(a),
		CanAdd:    webapi.ViewerOf(r).Can(CapAdd),
		CanManage: webapi.ViewerOf(r).Can(CapManage),
		Sources:   Sources(set),
	}
	if st := m.seven.status(); !st.DownUntil.IsZero() {
		out.SevenTVDownUntil = st.DownUntil.UTC().Format(time.RFC3339)
	}
	for _, e := range list {
		out.Emoji = append(out.Emoji, wireEmoji(e))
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
		Roles: append([]snowflake.ID{}, e.Roles...),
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
func (m *Module) postEmoji(w http.ResponseWriter, r *http.Request) {
	var req AddEmoji
	if err := webapi.Decode(r.Body, &req); err != nil {
		m.writeError(w, r, err)
		return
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
		m.writeError(w, r, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest})
		return
	}
	m.add(w, r, Input{Candidate: c}, strings.TrimSpace(req.Name))
}

// getSearch answers GET /emoji/search?q=&page=&period=: a page of SearchPageSize 7TV results,
// from the cache when it holds it; with q empty once folded, the hot list for period (absent:
// DefaultPeriod). 400 for a period with a q or an unknown one, 409 source_off while 7TV is off,
// 503 source_busy while the search budget's reserve holds, 503 source_unavailable while 7TV
// fails.
func (m *Module) getSearch(r *http.Request) (SearchResults, error) {
	q := r.URL.Query()
	page := 1
	if v := q.Get("page"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxSearchPage {
			return SearchResults{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
		}
		page = n
	}
	text := q.Get("q")
	if len([]rune(text)) > MaxQuery {
		return SearchResults{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	}
	period := DefaultPeriod
	if q.Has("period") {
		period = Period(q.Get("period"))
		if _, ok := periodSort(period); !ok || foldQuery(text) != "" {
			return SearchResults{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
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
func (m *Module) getPreview(w http.ResponseWriter, r *http.Request) {
	source, id := r.PathValue("source"), r.PathValue("id")
	urls, err := m.previewURLs(source, id)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	b, format, err := m.fetchPreview(r.Context(), urls)
	if err != nil {
		m.log.WarnContext(r.Context(), "emoji preview", slog.String("source", source), slog.Any("err", err))
		m.writeError(w, r, refusalError(Refusal{Kind: SourceUnavailable, Msg: msgDownloadFailed()}))
		return
	}
	if b == nil {
		m.writeError(w, r, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound})
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/"+string(format))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(b); err != nil {
		m.log.DebugContext(r.Context(), "write emoji preview", slog.Any("err", err))
	}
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
	return nil, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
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
func (m *Module) postUpload(w http.ResponseWriter, r *http.Request) {
	name, file, filename, err := readUpload(r)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	if len(file) > maxImage {
		m.writeError(w, r, refusedError(msgTooLarge()))
		return
	}
	in := Input{
		Candidate: Candidate{Kind: KindAttachment},
		Upload:    Upload{Size: len(file), Filename: filename, Data: file},
	}
	m.add(w, r, in, name)
}

// readUpload reads the upload form: one "name" and one "file" part, other parts refused. The
// file is read to one byte past maxImage, so its size is known without holding more.
func readUpload(r *http.Request) (name string, file []byte, filename string, err error) {
	var bad error = &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	mr, err := r.MultipartReader()
	if err != nil {
		return "", nil, "", bad
	}
	var gotName, gotFile bool
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", nil, "", readError(err, bad)
		}
		switch {
		case part.FormName() == "name" && !gotName:
			gotName = true
			b, rerr := readPart(part, maxNamePart)
			if rerr != nil || len(b) > maxNamePart {
				return "", nil, "", readError(rerr, bad)
			}
			name = strings.TrimSpace(string(b))
		case part.FormName() == "file" && !gotFile:
			gotFile = true
			filename = part.FileName()
			if file, err = readPart(part, maxImage); err != nil {
				return "", nil, "", readError(err, bad)
			}
		default:
			return "", nil, "", bad
		}
	}
	if !gotFile {
		return "", nil, "", bad
	}
	return name, file, filename, nil
}

// readPart reads at most limit+1 bytes of p, so a longer part shows by its length.
func readPart(p *multipart.Part, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(p, limit+1))
	if err != nil {
		return nil, err //nolint:wrapcheck // readError reads it
	}
	return b, nil
}

// readError is the answer to a failed body read: 413 past the body limit, else bad.
func readError(err, bad error) error {
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return &webapi.Error{Status: http.StatusRequestEntityTooLarge, Code: webapi.CodeTooLarge}
	}
	return bad
}

// add runs one add for the viewer and writes its answer: 201 Added, 409 refused, 503 busy or
// discord_unavailable.
func (m *Module) add(w http.ResponseWriter, r *http.Request, in Input, name string) {
	v := webapi.ViewerOf(r)
	a := Actor{ID: v.UserID, Name: v.Name, Via: ViaDashboard}
	ctx := r.Context()
	prep, refusal, err := m.Prepare(ctx, a, in, name)
	if err == nil && refusal.Kind == 0 {
		var res Result
		res, refusal, err = prep.Run(ctx)
		if err == nil && refusal.Kind == 0 {
			webapi.SetAuditSummary(r, "emoji "+res.Emoji.Name+": add ("+string(in.Kind)+")")
			if werr := webapi.WriteJSON(w, http.StatusCreated, Added{Emoji: wireEmoji(res.Emoji)}); werr != nil {
				m.log.DebugContext(ctx, "write emoji answer", slog.Any("err", werr))
			}
			return
		}
	}
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	m.writeError(w, r, refusalError(refusal))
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

// pausedError is GET /emoji's 503 paused, with the pause's end.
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

// writeError writes err's envelope in the viewer's language: an *webapi.Error as it is, anything
// else logged and answered 500 internal.
func (m *Module) writeError(w http.ResponseWriter, r *http.Request, err error) {
	we, ok := errors.AsType[*webapi.Error](err)
	if !ok {
		m.log.ErrorContext(r.Context(), "emoji route", slog.String("path", r.URL.Path), slog.Any("err", err))
		we = &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
	}
	webapi.WriteError(w, m.locales.ForRequest(r), we, "")
}
