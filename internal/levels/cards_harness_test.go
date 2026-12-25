package levels

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/levels/internal/card"
	"github.com/hazptr/kei-kun/internal/people"
)

// fakeDrawer records the cards it is given and draws none, reading a custom background as the
// renderer would.
type fakeDrawer struct {
	mu     sync.Mutex
	ranks  []card.Rank
	boards []card.Board
	themes []card.Theme
	err    error
	hold   chan struct{} // when set, each card waits for one value
}

func (f *fakeDrawer) record(ctx context.Context, t card.Theme, add func()) ([]byte, error) {
	if t.Background == card.BackgroundCustom {
		if _, err := t.Custom(ctx); err != nil {
			return nil, err
		}
	}
	if f.hold != nil {
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.themes = append(f.themes, t)
	add()
	return []byte("png"), nil
}

func (f *fakeDrawer) Rank(ctx context.Context, t card.Theme, v *card.Rank) ([]byte, error) {
	return f.record(ctx, t, func() { f.ranks = append(f.ranks, *v) })
}

func (f *fakeDrawer) Board(ctx context.Context, t card.Theme, v *card.Board) ([]byte, error) {
	return f.record(ctx, t, func() { f.boards = append(f.boards, *v) })
}

func (f *fakeDrawer) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// take returns the cards drawn since the last call.
func (f *fakeDrawer) take() (ranks []card.Rank, boards []card.Board, themes []card.Theme) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ranks, boards, themes = f.ranks, f.boards, f.themes
	f.ranks, f.boards, f.themes = nil, nil, nil
	return ranks, boards, themes
}

// fakeCards is cardsDB in memory.
type fakeCards struct {
	mu  sync.Mutex
	l   cardLook
	img []byte
}

func newFakeCards() *fakeCards { return &fakeCards{l: defaultLook()} }

func (f *fakeCards) look(context.Context) (cardLook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.l, nil
}

func (f *fakeCards) image(context.Context) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.img == nil {
		return nil, errNoCardImage
	}
	return f.img, nil
}

func (f *fakeCards) saveLook(_ context.Context, base int64, accent int, bg card.Background) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if base != f.l.version {
		return errStaleLook
	}
	if bg == card.BackgroundCustom && f.img == nil {
		return errNoCardImage
	}
	f.l.accent, f.l.background = accent, bg
	f.l.version++
	return nil
}

func (f *fakeCards) saveImage(_ context.Context, b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.img, f.l.hasImage = b, true
	f.l.imageRev++
	return nil
}

func (f *fakeCards) removeImage(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.img == nil {
		return false, nil
	}
	f.img, f.l.hasImage = nil, false
	f.l.imageRev++
	if f.l.background == card.BackgroundCustom {
		f.l.background = defaultBackground
	}
	return true, nil
}

// fakePeople names the people the test gives it, everyone else unknown.
type fakePeople struct {
	mu    sync.Mutex
	known map[snowflake.ID]people.Person
}

func (f *fakePeople) set(p people.Person) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.known[p.ID] = p
}

func (f *fakePeople) Resolve(_ context.Context, ids []snowflake.ID, _ map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[snowflake.ID]people.Person{}
	for _, id := range ids {
		p, ok := f.known[id]
		if !ok {
			p = people.Person{ID: id, Left: true}
		}
		out[id] = p
	}
	return out
}

func (f *fakePeople) MatchIDs(q string) []snowflake.ID {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []snowflake.ID
	for id, p := range f.known {
		if !p.Left && strings.Contains(strings.ToLower(p.Name), strings.ToLower(q)) {
			out = append(out, id)
		}
	}
	return out
}

// fakeCDN answers avatar requests: with serve when set, else a plain avatar.
type fakeCDN struct {
	mu    sync.Mutex
	urls  []string
	serve func(r *http.Request) (*http.Response, error)
}

func (f *fakeCDN) Do(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.urls = append(f.urls, r.URL.String())
	serve := f.serve
	f.mu.Unlock()
	if serve != nil {
		return serve(r)
	}
	return pngAnswer(plainPNG(64)), nil
}

// asked returns the URLs asked for since the last call.
func (f *fakeCDN) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.urls
	f.urls = nil
	return out
}

func pngAnswer(b []byte) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b)), ContentLength: int64(len(b))}
}

// plainPNG is a one-colour square of side px.
func plainPNG(px int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, px, px))
	for i := range px * px {
		img.Set(i%px, i/px, color.RGBA{R: 200, G: 80, B: 40, A: 255})
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img) // into memory
	return b.Bytes()
}

// answered is what a command or a press showed in the end: its text, and the card drawn for it
// with the image's description. mentioned is the one member its request lets Discord mention, 0
// for none.
type answered struct {
	content   string
	ephemeral bool
	alt       string
	mentioned snowflake.ID
	comps     []discord.LayoutComponent
	rank      *card.Rank
	board     *card.Board
}

// answerSince reads the answer an interaction gave: resp its first response, edits the edits of
// the deferred one since. Everything pings nobody: a mention is allowed only in an ephemeral
// answer, of the one member its text names.
func (e *rankEnv) answerSince(resp discordtest.Response, edits []discord.MessageUpdate) answered {
	e.t.Helper()
	ranks, boards, _ := e.h.draw.take()
	var a answered
	if mc, ok := resp.Data.(discord.MessageCreate); ok {
		a.content, a.ephemeral, a.comps = mc.Content, mc.Flags.Has(discord.MessageFlagEphemeral), mc.Components
	}
	switch resp.Type {
	case discord.InteractionResponseTypeDeferredCreateMessage, discord.InteractionResponseTypeDeferredUpdateMessage:
	default:
		return a
	}
	if len(edits) == 0 { // the deferral failed
		return a
	}
	if len(edits) == 1 && edits[0].Attachments == nil && len(edits[0].Files) == 0 { // the host's error
		a.content = *edits[0].Content
		return a
	}
	if len(edits) != 1 || edits[0].Content == nil || edits[0].Attachments == nil || len(*edits[0].Attachments) != 0 {
		e.t.Fatalf("edits %+v, want one, its content set and earlier attachments cleared", edits)
	}
	mu := edits[0]
	a.content = *mu.Content
	if am := mu.AllowedMentions; am != nil && a.ephemeral && len(am.Users) == 1 && a.content == discord.UserMention(am.Users[0]) {
		a.mentioned = am.Users[0]
		noMentions(e.t, &discord.AllowedMentions{Parse: am.Parse, Roles: am.Roles, RepliedUser: am.RepliedUser})
	} else {
		noMentions(e.t, am)
	}
	if mu.Components != nil {
		a.comps = *mu.Components
	}
	if len(mu.Files) != len(ranks)+len(boards) || len(mu.Files) > 1 {
		e.t.Fatalf("%d files, %d rank cards and %d leaderboards drawn", len(mu.Files), len(ranks), len(boards))
	}
	if len(mu.Files) == 1 {
		a.alt = mu.Files[0].Description
		if n := len([]rune(a.alt)); n == 0 || n > maxAlt || !strings.HasSuffix(mu.Files[0].Name, ".png") {
			e.t.Errorf("file %q described in %d characters", mu.Files[0].Name, n)
		}
	}
	if len(ranks) == 1 {
		a.rank = &ranks[0]
	}
	if len(boards) == 1 {
		a.board = &boards[0]
	}
	return a
}

// rankOf is a's rank card.
func rankOf(t *testing.T, a answered) *card.Rank {
	t.Helper()
	if a.rank == nil {
		t.Fatalf("answer %+v, want a rank card", a)
	}
	return a.rank
}
