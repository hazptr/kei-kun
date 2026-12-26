package emoji

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// member is a member besides actorID.
func member(n int) snowflake.ID { return actorID + 1000 + snowflake.ID(n) }

// suggestEnv is cmdEnv over a database, with a clock and a vote channel.
type suggestEnv struct {
	*cmdEnv
	clk  *clocktest.Clock
	pool *pgxpool.Pool
}

func newSuggestEnv(t *testing.T, o envOpts) *suggestEnv {
	t.Helper()
	clk := newClock()
	if o.pool == nil {
		o.pool = testdb.Pool(t)
	}
	o.now = clk.Now
	e := &suggestEnv{cmdEnv: newCmdEnv(t, o), clk: clk, pool: o.pool}
	e.set.Change(func(s *Settings) { s.VoteChannel = chanA })
	return e
}

// methods are the REST calls but for the job's, which runs beside the test.
func (e *suggestEnv) methods() []string {
	return slices.DeleteFunc(e.cmdEnv.methods(), func(m string) bool { return m == discordtest.MethodGetApplicationEmojis })
}

// command is /suggest-emoji by a member without permissions, a minute after the last one.
func (e *suggestEnv) command(opts ...string) []discordtest.Response {
	e.t.Helper()
	e.clk.Advance(suggestEvery)
	return e.run(2, fmt.Sprintf(`{"type":1,"id":"4","name":"suggest-emoji","options":[%s]%s}`, strings.Join(opts, ","), resolvedAttachment), permsPlain)
}

// by is a suggestion of the emoji id, as the command makes it, and its answer.
func (e *suggestEnv) by(user, id snowflake.ID, name string) discord.MessageUpdate {
	e.t.Helper()
	mu := discord.MessageUpdate{Content: new(string)}
	if err := e.m.suggest(e.t.Context(), user, discordInput(id, false, name), name, i18ntest.Catalog(e.t).Printer(), func(sent discord.MessageUpdate) error {
		mu = sent
		return nil
	}); err != nil {
		e.t.Error(err)
	}
	return mu
}

// waiting are the waiting suggestions as "member name", in the page's order.
func (e *suggestEnv) waiting() []string {
	e.t.Helper()
	list, err := e.m.suggestions.list(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]string, len(list))
	for i := range list {
		out[i] = fmt.Sprintf("%d %s", list[i].user, list[i].name)
	}
	return out
}

// store stores an image of n bytes as user's.
func (e *suggestEnv) store(user snowflake.ID, name string, n int) (stored, error) {
	return e.m.suggestions.add(e.t.Context(), &suggestion{user: user, name: name, image: pngImage(n), at: e.clk.Now()})
}

func (e *suggestEnv) mustStore(user snowflake.ID, name string, n int) {
	e.t.Helper()
	if _, err := e.store(user, name, n); err != nil {
		e.t.Fatal(err)
	}
}

func custom(id snowflake.ID, name string) string {
	return opt(optEmoji, fmt.Sprintf("<:%s:%d>", name, id))
}

const attached = "https://cdn.discordapp.com/ephemeral-attachments/1/7/cat.png"

// TestSuggestAtOnce: what is refused before anything is downloaded, asked or stored, without using up the
// member's try.
func TestSuggestAtOnce(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{})
	for _, c := range []struct {
		name string
		opts []string
		set  func(*Settings)
		want core.Msg
	}{
		{"no vote channel", []string{custom(emojiA, "cat")}, func(s *Settings) { s.VoteChannel = 0 }, msgOff()},
		{"nothing", nil, nil, msgSuggestOneOf()},
		{"both", []string{custom(emojiA, "cat"), fileOpt("7")}, nil, msgSuggestOneOf()},
		{"several", []string{opt(optEmoji, "<:a1:1> <:b2:2>")}, nil, msgSuggestOne()},
		{"no emoji", []string{opt(optEmoji, "https://evil.test/x.png")}, nil, unrec("https://evil.test/x.png")},
		{"a file without a name", []string{fileOpt("7")}, nil, msgNameInvalid()},
		{"a bad name", []string{custom(emojiA, "cat"), opt(optName, "c t")}, nil, msgNameInvalid()},
		{"a large file", []string{fileOpt("8"), opt(optName, "cat")}, nil, msgTooLarge()},
		{"7TV off", []string{opt(optEmoji, "https://7tv.app/emotes/"+catID)}, func(s *Settings) { s.SevenTV = false }, msgOff()},
	} {
		was := e.set.Current()
		if c.set != nil {
			e.set.Change(c.set)
		}
		if got := private(t, e.command(c.opts...)); got != c.want.English() {
			t.Errorf("%s: %q, want %q", c.name, got, c.want.English())
		}
		e.set.Change(func(s *Settings) { *s = was })
	}
	if len(e.http.urls()) != 0 || len(e.methods()) != 0 || len(e.waiting()) != 0 || len(e.m.tries.last) != 0 {
		t.Errorf("downloads %v, calls %v, waiting %v, tries %v", e.http.urls(), e.methods(), e.waiting(), e.m.tries.last)
	}
}

// TestSuggestAnswers: every answer after the defer, by a member without permissions, on a server
// without a free slot.
func TestSuggestAnswers(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{})
	e.rest.SetEmojis(discordtest.GuildID, slices.Concat(emojis("s", 50, false, 5000), emojis("a", 50, true, 6000)))
	e.http.serve(rendition(emojiA, false, 128), served{body: webpImage(true, 500)})
	e.http.serve(attached, served{body: pngImage(300)})
	if got := e.deferred(e.command(custom(emojiA, "cat"), opt(optName, "_cat_"))); got != `\_cat\_ suggested.` {
		t.Errorf("first %q", got)
	}
	edits := e.rest.Edits()
	if f := edits[len(edits)-1].Files; len(f) != 1 || f[0].Name != "_cat_.webp" {
		t.Errorf("files %+v", f)
	}
	if list, err := e.m.suggestions.list(t.Context()); err != nil || len(list) != 1 || !list[0].animated {
		t.Errorf("stored %+v, %v, want one animated", list, err)
	}
	for _, c := range []struct {
		name   string
		file   served
		as     string
		answer string
	}{
		{"a name in use", served{body: pngImage(300)}, "S7", msgNameInUse("<:s7:5007>").English()},
		{"not an image", served{body: []byte("<html>")}, "page", msgNotImage().English()},
		{"larger than it said", served{body: pngImage(maxImage + 1)}, "huge", msgTooLarge().English()},
		{"one pixel over", served{body: pngSized(16, maxSide+1, 300)}, "big", msgSuggestSide(maxSide).English()},
		{"of no size", served{body: pngSized(0, 0, 300)}, "none", msgNotImage().English()},
		{"too slow", served{err: context.DeadlineExceeded}, "slow", msgDownloadFailed().English()},
		{"gone", served{status: http.StatusNotFound}, "gone", msgNotFound().English()},
		{"as large as it may be", served{body: pngSized(maxSide, maxSide, 300)}, "largest", msgSuggestReplaced("largest").English()},
		{"another", served{body: pngImage(300)}, "dog", msgSuggestReplaced("dog").English()},
		{"the same again", served{body: pngImage(300)}, "dog", msgSuggestKnown().English()},
		{"with another name", served{body: pngImage(300)}, "puppy", msgSuggestReplaced("puppy").English()},
	} {
		e.http.serve(attached, c.file)
		if got := e.deferred(e.command(fileOpt("7"), opt(optName, c.as))); got != c.answer {
			t.Errorf("%s: %q, want %q", c.name, got, c.answer)
		}
	}
	if got, want := e.waiting(), []string{actorID.String() + " puppy"}; !slices.Equal(got, want) {
		t.Errorf("waiting %v, want %v", got, want)
	}
	if slices.Contains(e.methods(), discordtest.MethodCreateEmoji) || len(e.posts.all()) != 0 {
		t.Errorf("calls %v, posts %v", e.methods(), e.posts.all())
	}
	e.http.serve(rendition(emojiB, false, 128), served{body: pngImage(300)})
	if got := *e.by(member(1), emojiB, "mine").Content; got != msgSuggestKnown().English() {
		t.Errorf("someone else's image %q", got)
	}
	if got := *e.by(member(1), emojiB, "mine").Content; got != msgSuggestWait().English() {
		t.Errorf("the next try at once %q", got)
	}
}

// TestSuggestPaused: a rate limit on emoji writes doesn't stop suggestions, which write none, and nothing is
// asked of Discord during it.
func TestSuggestPaused(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{})
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(300)})
	if _, ok := e.m.backoffFrom(t.Context(), tooMany("3600", "")); !ok {
		t.Fatal("no backoff")
	}
	if got := *e.by(member(1), emojiA, "cat").Content; !strings.HasPrefix(got, "Rate limited by Discord until ") {
		t.Errorf("without a list %q", got)
	}
	e.m.setList(emojis("s", 1, false, 5000), 0)
	e.clk.Advance(2 * slotsFresh)
	if got := *e.by(member(1), emojiA, "cat").Content; got != "cat suggested." {
		t.Errorf("with a list %q", got)
	}
	if len(e.methods()) != 0 {
		t.Errorf("calls %v", e.methods())
	}
}

// TestSuggestAndAdds: a suggestion in work takes no place of the adds, a preview's or the like, nor they its
// own; a second one is refused without using up the member's try.
func TestSuggestAndAdds(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{})
	hold := make(chan struct{})
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(300), hold: hold})
	for i := range admissions {
		e.http.serve(rendition(emojiB+snowflake.ID(i), false, 128), served{body: pngImage(400), hold: hold})
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if got := *e.by(member(1), emojiA, "cat").Content; got != "cat suggested." {
			t.Errorf("suggested %q", got)
		}
	})
	for i := range admissions {
		wg.Go(func() {
			if _, ref := e.add(t.Context(), discordInput(emojiB+snowflake.ID(i), false, fmt.Sprintf("dog%d", i)), ""); ref.Kind != 0 {
				t.Errorf("add %d: %s", i, ref.Msg.English())
			}
		})
	}
	preview := sevenTVPreview(catID)[0]
	e.http.serve(preview, served{body: pngImage(200), hold: hold})
	wg.Go(func() {
		if _, err := e.m.fetch.preview(t.Context(), preview); err != nil {
			t.Errorf("preview: %v", err)
		}
	})
	for i := range admissions + 2 {
		select { // all of them at once
		case <-e.http.started:
		case <-time.After(5 * time.Second): // less than a fetch waits
			t.Errorf("%d requests at once", i)
			close(hold)
			wg.Wait()
			return
		}
	}
	if got := *e.by(member(2), emojiA, "cat").Content; got != msgBusy().English() {
		t.Errorf("the second %q", got)
	}
	close(hold)
	wg.Wait()
	e.http.serve(rendition(emojiB, false, 128), served{body: pngImage(500)})
	if got := *e.by(member(2), emojiB, "fox").Content; got != "fox suggested." {
		t.Errorf("the second's next try %q", got)
	}
}

// TestSuggestSending: the place is taken until the answer is sent, and free after one that wasn't.
func TestSuggestSending(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{})
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(300)})
	failed := errors.New("not sent")
	err := e.m.suggest(t.Context(), member(1), discordInput(emojiA, false, "cat"), "cat", i18ntest.Catalog(t).Printer(), func(discord.MessageUpdate) error {
		if got := *e.by(member(2), emojiA, "cat").Content; got != msgBusy().English() {
			t.Errorf("while the answer is sent %q", got)
		}
		return failed
	})
	if got := *e.by(member(2), emojiA, "cat").Content; !errors.Is(err, failed) || got != msgSuggestKnown().English() {
		t.Errorf("after it %q, %v", got, err)
	}
}

// TestServerEmoji: the list is read again once a minute old, and the older one answers when that fails.
func TestServerEmoji(t *testing.T) {
	t.Parallel()
	clk := newClock()
	e := newEnv(t, envOpts{now: clk.Now})
	for _, c := range []struct {
		name  string
		after time.Duration
		has   string
		fail  error
		want  string
	}{
		{"the first", 0, "a", nil, "a0"},
		{"under a minute old", slotsFresh - time.Second, "b", nil, "a0"},
		{"a minute old", time.Second, "b", nil, "b0"},
		{"Discord fails", slotsFresh, "c", errors.New("down"), "b0"},
	} {
		clk.Advance(c.after)
		e.rest.SetEmojis(discordtest.GuildID, emojis(c.has, 1, false, 5000))
		if c.fail != nil {
			e.rest.Fail(discordtest.MethodGetEmojis, c.fail)
		}
		if list, ref := e.m.serverEmoji(t.Context()); ref.Kind != 0 || len(list) != 1 || list[0].Name != c.want {
			t.Errorf("%s: %+v, %+v, want %s", c.name, list, ref, c.want)
		}
	}
}

// TestSuggestTries: a member has a try a minute; past maxTries members nobody has one until some are over.
func TestSuggestTries(t *testing.T) {
	t.Parallel()
	clk := newClock()
	l := tries{last: map[snowflake.ID]time.Time{}}
	for i := range maxTries {
		if ref := l.take(member(i), clk.Now()); ref.Kind != 0 {
			t.Fatalf("%d: %s", i, ref.Msg.English())
		}
	}
	if ref := l.take(member(0), clk.Now()); ref.Msg.ID != msgSuggestWait().ID {
		t.Errorf("the same member: %+v", ref)
	}
	if ref := l.take(member(maxTries), clk.Now()); ref.Kind != Busy {
		t.Errorf("one more member: %+v", ref)
	}
	clk.Advance(suggestEvery)
	if ref := l.take(member(0), clk.Now()); ref.Kind != 0 || len(l.last) != 1 {
		t.Errorf("a minute later: %+v, %d remembered", ref, len(l.last))
	}
}

// TestSuggestTogether: of suggestions at the same moment one per member and one per image stay, and never
// more than maxSuggestions.
func TestSuggestTogether(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{})
	together := func(n int, f func(i int) (stored, error)) map[stored]int {
		var (
			wg  sync.WaitGroup
			mu  sync.Mutex
			got = map[stored]int{}
		)
		for i := range n {
			wg.Go(func() {
				s, err := f(i)
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				defer mu.Unlock()
				got[s]++
			})
		}
		wg.Wait()
		return got
	}
	if got := together(8, func(i int) (stored, error) { return e.store(member(0), "mine", 100+i) }); got[storedNew] != 1 || got[storedReplaced] != 7 {
		t.Errorf("one member: %v", got)
	}
	if got := together(8, func(i int) (stored, error) { return e.store(member(1+i), "same", 50) }); got[storedNew] != 1 || got[storedKnown] != 7 {
		t.Errorf("one image: %v", got)
	}
	for i := len(e.waiting()); i < maxSuggestions-1; i++ {
		e.mustStore(member(100+i), "more", 1000+i)
	}
	if got := together(2, func(i int) (stored, error) { return e.store(member(300+i), "last", 2000+i) }); got[storedNew] != 1 || got[storedFull] != 1 {
		t.Errorf("the 100th and 101st: %v", got)
	}
	if n := len(e.waiting()); n != maxSuggestions {
		t.Errorf("%d waiting", n)
	}
	if s, err := e.store(member(0), "mine", 99); err != nil || s != storedReplaced {
		t.Errorf("one of the 100 replaced: %v, %v", s, err)
	}
	if got := *e.by(member(400), emojiA, "cat").Content; got != msgSuggestFull().English() || len(e.http.urls()) != 0 {
		t.Errorf("over it %q, downloads %v", got, e.http.urls())
	}
}

// TestSuggestionsKept: suggestions outlive a restart and go after 30 days, or with their member's data.
func TestSuggestionsKept(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{})
	e.mustStore(member(1), "old", 100)
	e.clk.Advance(time.Hour)
	e.mustStore(member(2), "new", 101)
	e.mustStore(member(3), "gone", 102)
	if err := DeleteMember(t.Context(), e.pool, member(3)); err != nil {
		t.Fatal(err)
	}
	next := newSuggestEnv(t, envOpts{pool: e.pool})
	sweep := func(at time.Time, want ...string) {
		t.Helper()
		next.clk.Advance(at.Sub(next.clk.Now()))
		if _, err := next.m.suggestions.deleteOld(t.Context(), next.clk.Now().Add(-keepSuggestions)); err != nil {
			t.Fatal(err)
		}
		if got := next.waiting(); !slices.Equal(got, want) {
			t.Errorf("waiting %v, want %v", got, want)
		}
	}
	start := newClock().Now()
	sweep(start.Add(keepSuggestions), member(1).String()+" old", member(2).String()+" new")
	sweep(start.Add(keepSuggestions+time.Second), member(2).String()+" new")
}

// TestSuggestionsJob: the job deletes old ones when it starts, and says so when it can't.
func TestSuggestionsJob(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{pool: testdb.Pool(t)})
	if _, err := e.m.suggestions.add(t.Context(), &suggestion{user: member(1), name: "old", image: pngImage(9), at: time.Now().Add(-31 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	jobs := e.m.Jobs()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- jobs[0].Run(ctx) }()
	for {
		if list, err := e.m.suggestions.list(t.Context()); err != nil {
			t.Fatal(err)
		} else if len(list) == 0 {
			break
		}
	}
	cancel()
	if err := <-done; len(jobs) != 1 || err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("%d jobs, %v", len(jobs), err)
	}
	if err := e.m.suggestions.uploading(t.Context(), 1, &candidate{id: 1}, "vote_1_1", time.Now()); err != nil {
		t.Fatal(err)
	}
	e.rest.Fail(discordtest.MethodGetApplicationEmojis, errDown())
	if err := jobs[0].Run(t.Context()); err == nil {
		t.Error("no error while Discord is down")
	}
}

// decline is DELETE /suggestions/{id}, and its audit summary.
func (e *suggestEnv) decline(id int64) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	r := httptest.NewRequestWithContext(e.t.Context(), http.MethodDelete, "/api/m/emoji/suggestions/x", http.NoBody)
	r.SetPathValue("id", fmt.Sprint(id))
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: actorID, Caps: []core.CapID{CapAdd}}))
	r = r.WithContext(ctx)
	rec := httptest.NewRecorder()
	if err := e.endpoint(http.MethodDelete, PathSuggestion).Serve(rec, r); err != nil {
		var we *webapi.Error
		if !errors.As(err, &we) {
			e.t.Fatal(err)
		}
		webapi.WriteError(rec, i18ntest.Catalog(e.t).Printer(), we, "")
	}
	return rec, summary()
}

// imagePath is s's PathSuggestionImage.
func imagePath(s Suggestion) string {
	return strings.NewReplacer("{id}", fmt.Sprint(s.ID), "{hash}", s.Hash).Replace(PathSuggestionImage)
}

// TestSuggestionsPage: the list with its members, one who left too, each image as what it is, and
// Decline, which never takes a member's newer suggestion.
func TestSuggestionsPage(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{})
	if got := decode[Suggestions](t, e.get(PathSuggestions, CapAdd), http.StatusOK); got.Items == nil || len(got.Items) != 0 || !got.Open {
		t.Errorf("empty %+v", got)
	}
	e.mustStore(member(1), "cat", 100)
	if _, err := e.m.suggestions.add(t.Context(), &suggestion{user: member(2), name: "dance", animated: true, image: gifImage(100), at: e.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	// A server emoji of the name, added meanwhile, changes nothing here.
	e.m.setList([]discord.Emoji{{ID: 9, Name: "cat"}}, 0)
	e.set.Change(func(s *Settings) { s.VoteChannel = 0 })
	got := decode[Suggestions](t, e.get(PathSuggestions, CapAdd), http.StatusOK)
	if len(got.Items) != 2 || got.Open || got.Items[0].Name != "cat" || got.Items[0].Animated || got.Items[0].UserID != member(1) ||
		!got.Items[0].At.Equal(e.clk.Now()) || !got.Items[1].Animated || got.People[member(2)].Name == "" {
		t.Fatalf("list %+v", got)
	}
	cat, dance := got.Items[0].ID, got.Items[1].ID
	catImage, danceImage := imagePath(got.Items[0]), imagePath(got.Items[1])
	rec := e.get(danceImage, CapAdd)
	if h := rec.Header(); rec.Code != http.StatusOK || h.Get("Content-Type") != "image/gif" || h.Get("X-Content-Type-Options") != "nosniff" ||
		!bytes.Equal(rec.Body.Bytes(), gifImage(100)) {
		t.Errorf("image %d %v", rec.Code, h)
	}

	e.mustStore(member(1), "kitten", 200) // while the page shows the first
	gone := func(id int64) {
		t.Helper()
		answered, summary := e.decline(id)
		errorOf(t, answered, http.StatusNotFound, webapi.CodeNotFound)
		if summary != "" {
			t.Errorf("audit %q", summary)
		}
	}
	gone(cat)
	// Neither the first's address, nor one of an ID with another image's hash or none.
	for _, path := range []string{catImage, strings.Replace(danceImage, got.Items[1].Hash, got.Items[0].Hash, 1), strings.Replace(danceImage, got.Items[1].Hash, "x", 1)} {
		errorOf(t, e.get(path, CapAdd), http.StatusNotFound, webapi.CodeNotFound)
	}
	rec, summary := e.decline(dance)
	if d := decode[Declined](t, rec, http.StatusOK); d.ID != dance || summary != msgAuditDecline("dance").English() {
		t.Errorf("declined %+v, audit %q", d, summary)
	}
	gone(dance)
	if got, want := e.waiting(), []string{member(1).String() + " kitten"}; !slices.Equal(got, want) {
		t.Errorf("waiting %v, want %v", got, want)
	}
}

// TestSuggestPseudo: the answers in en-XA come from the catalog.
func TestSuggestPseudo(t *testing.T) {
	t.Parallel()
	e := newSuggestEnv(t, envOpts{printer: i18ntest.Pseudo(t)})
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(300)})
	i18ntest.NoEnglish(t, private(t, e.command()), e.deferred(e.command(custom(emojiA, "cat"))))
}
