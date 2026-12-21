package emoji

import (
	"cmp"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Emoji section (ADR 0022 §7): the server's emoji and slots under dashboard.use;
// resolving pasted text and both adds under emoji.add, through the commands' core with the viewer
// as the actor (Via dashboard). The adds are Raw routes: an add's worst case (addWorst) is past
// the typed routes' 15 s.

// addRouteTimeout bounds an add route: an add at its worst and the answer's margin.
const addRouteTimeout = 90 * time.Second

// maxNamePart is the longest "name" part an upload form may carry, in bytes.
const maxNamePart = 256

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: every staff member may view the section (dashboard.use).
func (*Module) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider: the list under dashboard.use, resolving and adding under
// emoji.add.
func (m *Module) API(r *webapi.Router) {
	all, w := r.Need(webapi.CapUse), r.Need(CapAdd)
	webapi.Get(all, PathEmoji, m.getEmoji)
	webapi.Query(w, PathResolve, m.resolve)
	webapi.Raw(w, http.MethodPost, PathEmoji, http.HandlerFunc(m.postEmoji),
		webapi.RawOpts{Timeout: addRouteTimeout})
	webapi.Raw(w, http.MethodPost, PathUpload, http.HandlerFunc(m.postUpload),
		webapi.RawOpts{BodyLimit: MaxUploadBody, Timeout: addRouteTimeout, Multipart: true})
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
	out := List{
		Emoji:    make([]Emoji, 0, len(list)),
		Static:   SlotCount(s),
		Animated: SlotCount(a),
		CanAdd:   webapi.ViewerOf(r).Can(CapAdd),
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
	out := Emoji{ID: e.ID, Name: e.Name, Animated: e.Animated, Available: e.Available, Managed: e.Managed}
	if e.Creator != nil {
		out.CreatorID, out.CreatorName = e.Creator.ID, e.Creator.Username
	}
	return out
}

// resolve answers POST /emoji/resolve: the candidates of the text, or the parser's refusal (409
// refused). Nothing is fetched.
func (m *Module) resolve(_ *http.Request, req ResolveText) (Resolved, error) {
	if len([]rune(req.Text)) > MaxText {
		return Resolved{}, refusedError(msgTooMany(maxAdd))
	}
	cands, refusal := Parse(req.Text)
	if refusal.ID != "" {
		return Resolved{}, refusedError(refusal)
	}
	out := Resolved{Candidates: make([]ResolvedEmoji, 0, len(cands))}
	for _, c := range cands {
		out.Candidates = append(out.Candidates, ResolvedEmoji{
			Ref: PickValue(c), ID: c.ID, Animated: c.Animated, Name: c.Name, Preview: PreviewURL(c.ID, c.Animated),
		})
	}
	return out, nil
}

// postEmoji answers POST /emoji: one candidate added by its ref, re-read as untrusted input.
func (m *Module) postEmoji(w http.ResponseWriter, r *http.Request) {
	var req AddEmoji
	if err := webapi.Decode(r.Body, &req); err != nil {
		m.writeError(w, r, err)
		return
	}
	c, ok := ParsePick(req.Ref)
	if req.Source != SourceDiscord || !ok {
		m.writeError(w, r, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest})
		return
	}
	m.add(w, r, Input{Candidate: c}, strings.TrimSpace(req.Name))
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
