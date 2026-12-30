package imagetext

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// fakeReader answers every image with its own bytes as text, after a while.
type fakeReader struct {
	takes   time.Duration
	err     error
	state   State
	version string
	down    error

	mu    sync.Mutex
	reads []string
}

func (f *fakeReader) Read(ctx context.Context, img []byte) (Text, error) {
	f.mu.Lock()
	f.reads = append(f.reads, string(img))
	f.mu.Unlock()
	if err := pause(ctx, f.takes); err != nil {
		return Text{}, err
	}
	return Text{Lines: []Line{{Text: string(img), Confidence: 1}}}, f.err
}

func (f *fakeReader) Check(context.Context) (State, string, error) { return f.state, f.version, f.down }

func (f *fakeReader) read() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reads...)
}

// fakeCDN serves every URL as an image or a log that says the URL, after a while.
type fakeCDN struct {
	takes, logTakes time.Duration
	err, logErr     error
}

func (f *fakeCDN) FetchPrefix(ctx context.Context, rawURL string, n int64) ([]byte, error) {
	if err := pause(ctx, f.logTakes); err != nil {
		return nil, err
	}
	if n != 16<<10 {
		return nil, errors.New("wrong size")
	}
	return []byte(rawURL), f.logErr
}

func (f *fakeCDN) Fetch(ctx context.Context, rawURL string, maxSize int64) ([]byte, error) {
	if err := pause(ctx, f.takes); err != nil {
		return nil, err
	}
	if f.err != nil {
		return nil, f.err
	}
	if maxSize != 8<<20 {
		return nil, errors.New("wrong size cap")
	}
	return []byte(rawURL), nil
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// running is a service on a running fake reader, its worker started; in a synctest bubble. The
// returned stop ends the worker as the host does.
func running(t *testing.T, r *fakeReader, cdn *fakeCDN) (s *Service, stop func()) {
	t.Helper()
	s = New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
	s.reader, s.fetch, s.state = r, cdn, StateRunning
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := s.work(ctx); err != nil {
			t.Errorf("work: %v", err)
		}
	})
	stop = func() { cancel(); wg.Wait() }
	return s, stop
}

// submit gives s an image of author posted age ago and returns where its text arrives.
func submit(s *Service, author snowflake.ID, url string, age time.Duration) (<-chan Text, bool) {
	c := make(chan Text, 2)
	take := Take{Image: true, Read: func(_ context.Context, _ Source, text Text) bool {
		c <- text
		return true
	}}
	ok := s.submit(&job{image: url, author: author, posted: time.Now().Add(-age), takes: []Take{take}})
	return c, ok
}

// TestSubmitReads: a taker gets the text once; of an image not read it hears nothing, which is counted.
func TestSubmitReads(t *testing.T) {
	t.Parallel()
	broken := errors.New("broken")
	const read, failed, late = "read", "failed", "late"
	tests := []struct {
		name     string
		age      time.Duration
		download time.Duration
		read     time.Duration
		cdnErr   error
		readErr  error
		want     string
		reads    int
	}{
		{name: "read", age: time.Second, read: time.Second, want: read, reads: 1},
		{name: "posted ahead of our clock", age: -time.Hour, want: read, reads: 1},
		{name: "30 s old", age: 30 * time.Second, want: read, reads: 1},
		{name: "over 30 s old", age: 31 * time.Second, want: late},
		{name: "read by 60 s", age: 30 * time.Second, download: 9 * time.Second, read: 20 * time.Second, want: read, reads: 1},
		{name: "read after 60 s", age: 30 * time.Second, download: 9 * time.Second, read: 22 * time.Second, want: late, reads: 1},
		{name: "reader takes over 25 s", read: 26 * time.Second, want: failed, reads: 1},
		{name: "download fails", cdnErr: broken, want: failed},
		{name: "read fails", readErr: broken, want: failed, reads: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := &fakeReader{takes: tt.read, err: tt.readErr}
				s, stop := running(t, r, &fakeCDN{takes: tt.download, err: tt.cdnErr})
				defer stop()
				c, ok := submit(s, 1, "img", tt.age)
				if !ok {
					t.Fatal("not taken")
				}
				time.Sleep(2 * time.Minute)
				synctest.Wait()
				if got := map[string]int64{read: s.stats.read, failed: s.stats.failed, late: s.stats.late}; got[tt.want] != 1 ||
					got[read]+got[failed]+got[late] != 1 {
					t.Errorf("counted %v, want one %s", got, tt.want)
				}
				if n := len(r.read()); n != tt.reads {
					t.Errorf("%d reads, want %d", n, tt.reads)
				}
				if want := btoi(tt.want == read); len(c) != want {
					t.Fatalf("handed over %d times, want %d", len(c), want)
				}
				if want := (Text{Lines: []Line{{Text: "img", Confidence: 1}}}); tt.want == read {
					if got := <-c; !reflect.DeepEqual(got, want) {
						t.Errorf("text %v, want %v", got, want)
					}
				}
			})
		})
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// taker wants every image and log, or none, and records what it is asked and handed.
type taker struct {
	name    string
	wants   bool // images
	logs    bool // logs too
	answers bool
	only    Source // it answers these only; 0: any
	log     *calls
}

// calls are what takers were called for, in order.
type calls struct {
	mu   sync.Mutex
	list []string
}

func (c *calls) add(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, s)
}

func (c *calls) take() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := strings.Join(c.list, " ")
	c.list = nil
	return out
}

func (k *taker) TakeText(*core.Message) Take {
	k.log.add(k.name + "?")
	return Take{Log: k.logs, Image: k.wants, Read: func(_ context.Context, from Source, text Text) bool {
		k.log.add(k.name + "=" + textOf(text))
		return k.answers && (k.only == 0 || k.only == from)
	}}
}

// posted is author's message with a screenshot whose text is name.
func posted(author snowflake.ID, name string) *core.Message {
	a := attachment(name, func(a *discord.Attachment) { a.URL = name })
	return &core.Message{Event: discordtest.GuildMessage(discordtest.Client(&discordtest.Rest{}), discord.Message{
		Author: discord.User{ID: author}, CreatedAt: time.Now(), Attachments: []discord.Attachment{a},
	})}
}

// postedLog is author's message with a log that says log and, unless "", a screenshot that says image.
func postedLog(author snowflake.ID, log, image string) *core.Message {
	msg := posted(author, image)
	files := &msg.Event.Message.Attachments
	if image == "" {
		*files = nil
	}
	*files = append(*files, logFile("a.txt", func(a *discord.Attachment) { a.URL = log }))
	return msg
}

// TestStepLog: the log of a message is read first, with or without a reader, and its image only when
// nobody answered the log, or it couldn't be read. A taker is handed only what it wants.
func TestStepLog(t *testing.T) {
	t.Parallel()
	broken := errors.New("broken")
	rules := func(only Source) *taker { return &taker{name: "a", wants: true, logs: true, answers: true, only: only} }
	none := func() *taker { return &taker{name: "a", wants: true, logs: true} }
	hints := func() *taker { return &taker{name: "b", wants: true, answers: true} }
	for name, tt := range map[string]struct {
		log, image string
		takers     []*taker
		state      State
		cdn        fakeCDN
		want       string
		logs, read int64
		failed     int64
	}{
		"a log alone":                    {log: "l", takers: []*taker{none(), hints()}, state: StateRunning, want: "a? b? a=l", logs: 1},
		"the log answers":                {log: "l", image: "i", takers: []*taker{rules(0), hints()}, state: StateRunning, want: "a? b? a=l", logs: 1},
		"the image answers":              {log: "l", image: "i", takers: []*taker{rules(FromImage), hints()}, state: StateRunning, want: "a? b? a=l a=i", logs: 1, read: 1},
		"a hint from the image":          {log: "l", image: "i", takers: []*taker{none(), hints()}, state: StateRunning, want: "a? b? a=l a=i b=i", logs: 1, read: 1},
		"only the image wanted":          {log: "l", image: "i", takers: []*taker{hints()}, state: StateRunning, want: "b? b=i", read: 1},
		"a log nobody wants":             {log: "l", takers: []*taker{hints()}, state: StateRunning, want: "b?"},
		"no reader":                      {log: "l", image: "i", takers: []*taker{none(), hints()}, state: StateNotRunning, want: "a? b? a=l", logs: 1},
		"no text in the log":             {log: logMarker, image: "i", takers: []*taker{none()}, state: StateRunning, want: "a? a= a=i", logs: 1, read: 1},
		"a binary file":                  {log: "\x00", image: "i", takers: []*taker{none()}, state: StateRunning, want: "a? a=i", read: 1, failed: 1},
		"the log's download fails":       {log: "l", image: "i", takers: []*taker{rules(0)}, state: StateRunning, cdn: fakeCDN{logErr: broken}, want: "a? a=i", read: 1, failed: 1},
		"the log's download hangs a bit": {log: "l", image: "i", takers: []*taker{none()}, state: StateRunning, cdn: fakeCDN{logTakes: 9 * time.Second}, want: "a? a=l a=i", logs: 1, read: 1},
		"both fail":                      {log: "l", image: "i", takers: []*taker{none()}, state: StateRunning, cdn: fakeCDN{logErr: broken, err: broken}, want: "a?", failed: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s, stop := running(t, &fakeReader{}, &tt.cdn)
				defer stop()
				s.state = tt.state
				log := &calls{}
				takers := make([]Taker, len(tt.takers))
				for i, k := range tt.takers {
					k.log, takers[i] = log, k
				}
				s.SetTakers(takers...)
				if v, err := s.OnMessage(t.Context(), postedLog(1, tt.log, tt.image)); v != core.Pass || err != nil {
					t.Errorf("OnMessage = %v, %v", v, err)
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if got := log.take(); got != tt.want {
					t.Errorf("%q, want %q", got, tt.want)
				}
				if st := &s.stats; st.logs != tt.logs || st.read != tt.read || st.failed != tt.failed || st.late != 0 || len(st.lates) > 1 {
					t.Errorf("counted %+v", st)
				}
			})
		})
	}
}

// TestLogNotTextQuiet: a file that isn't text is the member's, no warning; a failed download is one.
func TestLogNotTextQuiet(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		err  error
		warn bool
	}{{"not text", errNotText, false}, {"download", errors.New("broken"), true}} {
		var out strings.Builder
		s := New(Deps{Now: time.Now, Log: slog.New(slog.NewTextHandler(&out, nil))}) // from info on
		s.finish(t.Context(), &job{}, FromLog, Text{}, 0, tt.err)
		if got := strings.Contains(out.String(), "level=WARN"); got != tt.warn || !tt.warn && out.Len() != 0 {
			t.Errorf("%s: logged %q", tt.name, out.String())
		}
	}
}

// TestLogOnePerAuthor: a message with a log and an image takes one place and one turn of its author, and
// a second file within 15 s isn't read.
func TestLogOnePerAuthor(t *testing.T) {
	t.Parallel()
	log := &calls{}
	s := New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
	s.state = StateRunning
	s.SetTakers(&taker{name: "a", wants: true, logs: true, log: log})
	for _, msg := range []*core.Message{postedLog(1, "l", "i"), postedLog(1, "l", ""), posted(1, "i")} {
		if _, err := s.OnMessage(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.queue) != 1 {
		t.Errorf("%d queued, want 1", len(s.queue))
	}
}

// TestLogLate: a message too old has neither file read, and is counted once.
func TestLogLate(t *testing.T) {
	t.Parallel()
	for _, image := range []string{"", "i"} {
		synctest.Test(t, func(t *testing.T) {
			r, log := &fakeReader{}, &calls{}
			s, stop := running(t, r, &fakeCDN{})
			defer stop()
			s.SetTakers(&taker{name: "a", wants: true, logs: true, log: log})
			msg := postedLog(1, "l", image)
			msg.Event.Message.CreatedAt = time.Now().Add(-31 * time.Second)
			if _, err := s.OnMessage(t.Context(), msg); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := log.take(); got != "a?" || len(r.read()) != 0 || s.stats.late != 1 || len(s.stats.lates) != btoi(image != "") {
				t.Errorf("%q, counted %+v", got, s.stats)
			}
		})
	}
}

// TestLogHoldsNoTurn: the reader is free for others while a log is still downloading.
func TestLogHoldsNoTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s, stop := running(t, &fakeReader{}, &fakeCDN{logTakes: 8 * time.Second})
		defer stop()
		s.SetTakers(&taker{name: "a", wants: true, logs: true, log: &calls{}})
		if _, err := s.OnMessage(t.Context(), postedLog(1, "l", "i")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		start := time.Now()
		if _, err := s.Read(t.Context(), []byte("now")); err != nil || time.Since(start) != 0 {
			t.Errorf("Read: %v after %v, want at once", err, time.Since(start))
		}
	})
}

// TestStepShares: a message's image is read once for all who want it, who get the text in their order
// until one answers.
func TestStepShares(t *testing.T) {
	t.Parallel()
	first := func(wants, answers bool) *taker { return &taker{name: "a", wants: wants, answers: answers} }
	second := func(wants bool) *taker { return &taker{name: "b", wants: wants, answers: true} }
	for name, tt := range map[string]struct {
		takers []*taker
		want   string
		reads  int
	}{
		"the first answers":           {[]*taker{first(true, true), second(true)}, "a? b? a=x", 1},
		"the first doesn't":           {[]*taker{first(true, false), second(true)}, "a? b? a=x b=x", 1},
		"the other order":             {[]*taker{second(true), first(true, true)}, "b? a? b=x", 1},
		"only the second wants it":    {[]*taker{first(false, true), second(true)}, "a? b? b=x", 1},
		"only the first, no answer":   {[]*taker{first(true, false), second(false)}, "a? b? a=x", 1},
		"none wants it":               {[]*taker{first(false, true), second(false)}, "a? b?", 0},
		"no takers":                   {nil, "", 0},
		"one taker, the other is off": {[]*taker{second(true)}, "b? b=x", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r, log := &fakeReader{takes: time.Second}, &calls{}
				s, stop := running(t, r, &fakeCDN{})
				defer stop()
				takers := make([]Taker, len(tt.takers))
				for i, k := range tt.takers {
					k.log, takers[i] = log, k
				}
				s.SetTakers(takers...)
				if v, err := s.OnMessage(t.Context(), posted(1, "x")); v != core.Pass || err != nil {
					t.Errorf("OnMessage = %v, %v", v, err)
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if got := log.take(); got != tt.want || len(r.read()) != tt.reads {
					t.Errorf("%q with %d reads, want %q with %d", got, len(r.read()), tt.want, tt.reads)
				}
			})
		})
	}
}

// TestStepShareRace: messages of many members at once, on concurrent steps while the worker reads: each
// image taken is read once and answered by the first that wants it.
func TestStepShareRace(t *testing.T) {
	t.Parallel()
	log, r := &calls{}, &fakeReader{}
	s, stop := running(t, r, &fakeCDN{})
	s.SetTakers(&taker{name: "a", wants: true, log: log}, &taker{name: "b", wants: true, answers: true, log: log},
		&taker{name: "c", wants: true, answers: true, log: log})
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if v, err := s.OnMessage(t.Context(), posted(snowflake.ID(i+1), strconv.Itoa(i))); v != core.Pass || err != nil {
				t.Errorf("OnMessage = %v, %v", v, err)
			}
		})
	}
	wg.Wait()
	done := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.stats.read+s.stats.full == 40
	}
	for !done() {
		runtime.Gosched()
	}
	stop()
	var gets []string
	for c := range strings.FieldsSeq(log.take()) {
		if strings.Contains(c, "=") {
			gets = append(gets, c)
		}
	}
	read := r.read()
	want := make([]string, 0, 2*len(read))
	for _, img := range read {
		want = append(want, "a="+img, "b="+img)
	}
	if !slices.Equal(gets, want) {
		t.Errorf("handed over %v, want %v", gets, want)
	}
}

// TestStepAsksNobody: nobody is asked about a message without an image to read, one an earlier step
// claimed whole, or while the reader isn't running; and with no job started the step only queues: nothing is
// downloaded or read (ADR 0014 §2).
func TestStepAsksNobody(t *testing.T) {
	t.Parallel()
	log, r := &calls{}, &fakeReader{}
	s := New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
	s.reader, s.fetch, s.state = r, &fakeCDN{err: errors.New("downloaded")}, StateRunning
	s.SetTakers(&taker{name: "a", wants: true, answers: true, log: log})
	step := func(name, want string, msg *core.Message) {
		t.Helper()
		if v, err := s.OnMessage(t.Context(), msg); v != core.Pass || err != nil {
			t.Errorf("%s: OnMessage = %v, %v", name, v, err)
		}
		if got := log.take(); got != want {
			t.Errorf("%s: asked %q, want %q", name, got, want)
		}
	}
	claimed := posted(1, "x")
	claimed.Claimed = "tags"
	step("claimed", "", claimed)
	text := posted(1, "x")
	text.Event.Message.Attachments = nil
	step("no image", "", text)
	for _, st := range []State{StateNotRunning, StateNoAVX2} {
		s.state = st
		step(st.String(), "", posted(1, "x"))
	}
	s.state = StateRunning
	if len(s.queue) != 0 {
		t.Errorf("%d images queued", len(s.queue))
	}
	step("running", "a?", posted(1, "x"))
	if len(s.queue) != 1 || len(r.read()) != 0 || s.stats.failed != 0 {
		t.Errorf("%d images queued, %d read, %d failed; want 1 queued", len(s.queue), len(r.read()), s.stats.failed)
	}
	answered := posted(2, "x")
	answered.Claimed, answered.ClaimedText = "rules", true
	step("only its text claimed", "a?", answered)
	if len(s.queue) != 2 {
		t.Errorf("only its text claimed: %d images queued, want 2", len(s.queue))
	}
}

func TestReadNotRunning(t *testing.T) {
	t.Parallel()
	for _, state := range []State{StateNotRunning, StateNoAVX2} {
		s := New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
		s.state = state
		if _, err := s.Read(t.Context(), []byte("img")); !errors.Is(err, ErrNotRunning) {
			t.Errorf("Read while %v: %v, want ErrNotRunning", state, err)
		}
	}
}

func TestSubmitOnePerAuthor(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s, stop := running(t, &fakeReader{}, &fakeCDN{})
		defer stop()
		for _, step := range []struct {
			author snowflake.ID
			wait   time.Duration
			ok     bool
		}{{1, 0, true}, {1, 0, false}, {2, 0, true}, {1, 15*time.Second - 1, false}, {1, 1, true}} {
			time.Sleep(step.wait)
			if _, ok := submit(s, step.author, "img", 0); ok != step.ok {
				t.Errorf("author %d after %v: taken %v, want %v", step.author, step.wait, ok, step.ok)
			}
		}
		if s.stats.full != 0 {
			t.Errorf("%d counted as full", s.stats.full)
		}
	})
}

// TestSubmitFull: one image being read and 20 waiting; the next isn't taken, and its author may try
// again.
func TestSubmitFull(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s, stop := running(t, &fakeReader{takes: time.Second}, &fakeCDN{})
		defer stop()
		for i := range 21 {
			if _, ok := submit(s, snowflake.ID(i+1), "img", 0); !ok {
				t.Fatalf("image %d not taken", i+1)
			}
			synctest.Wait() // the worker takes the first
		}
		if _, ok := submit(s, 99, "img", 0); ok || s.stats.full != 1 {
			t.Errorf("taken %v with a full queue, counted %d", ok, s.stats.full)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if _, ok := submit(s, 99, "img", 0); !ok {
			t.Error("not taken once there was room")
		}
	})
}

func TestSubmitAuthorsBounded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s, stop := running(t, &fakeReader{}, &fakeCDN{})
		defer stop()
		for i := range maxAuthors {
			if _, ok := submit(s, snowflake.ID(i+1), "img", 0); !ok {
				t.Fatalf("author %d not taken", i+1)
			}
			synctest.Wait()
		}
		if _, ok := submit(s, maxAuthors+1, "img", 0); ok || len(s.authors) != maxAuthors || s.stats.full != 1 {
			t.Errorf("taken %v, %d authors kept, %d counted", ok, len(s.authors), s.stats.full)
		}
		time.Sleep(authorEvery)
		if _, ok := submit(s, maxAuthors+1, "img", 0); !ok || len(s.authors) != 1 {
			t.Errorf("taken %v with %d authors kept, want the expired ones forgotten", ok, len(s.authors))
		}
	})
}

// TestStop: with one image being read and one waiting, no text is handed over.
func TestStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s, stop := running(t, &fakeReader{takes: 5 * time.Second}, &fakeCDN{})
		first, _ := submit(s, 1, "a", 0)
		second, _ := submit(s, 2, "b", 0)
		time.Sleep(time.Second)
		start := time.Now()
		stop()
		if time.Since(start) != 0 || len(first)+len(second) != 0 {
			t.Errorf("stopped after %v with %d results, want at once with none", time.Since(start), len(first)+len(second))
		}
	})
}

// TestRead shares the reader with the worker: it waits for its turn up to 10 s.
func TestRead(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		takes time.Duration
		want  error
	}{{"waits", 9 * time.Second, nil}, {"busy", 11 * time.Second, ErrBusy}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s, stop := running(t, &fakeReader{takes: tt.takes}, &fakeCDN{})
				defer stop()
				if _, ok := submit(s, 1, "queued", 0); !ok {
					t.Fatal("not taken")
				}
				synctest.Wait()
				text, err := s.Read(t.Context(), []byte("now"))
				if !errors.Is(err, tt.want) || (err == nil) != (len(text.Lines) == 1) {
					t.Errorf("Read = %v, %v; want %v", text, err, tt.want)
				}
			})
		})
	}
}

// TestDownloadHoldsNoTurn: the reader is free for others while an image is still downloading.
func TestDownloadHoldsNoTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s, stop := running(t, &fakeReader{}, &fakeCDN{takes: 8 * time.Second})
		defer stop()
		if _, ok := submit(s, 1, "queued", 0); !ok {
			t.Fatal("not taken")
		}
		synctest.Wait()
		start := time.Now()
		if _, err := s.Read(t.Context(), []byte("now")); err != nil || time.Since(start) != 0 {
			t.Errorf("Read: %v after %v, want at once", err, time.Since(start))
		}
	})
}

func TestReadCanceled(t *testing.T) {
	t.Parallel()
	s := New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
	s.reader, s.state = &fakeReader{}, StateRunning
	s.turn <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Read(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("Read = %v, want the cancel", err)
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()
	r := &fakeReader{state: StateNotRunning, down: errors.New("no socket")}
	s := New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
	s.reader = r
	for _, tt := range []struct {
		state   State
		version string
		detail  string
	}{
		{StateNotRunning, "", "Not running"},
		{StateRunning, "1.2.3", "Running"},
		{StateNoAVX2, "", "CPU without AVX2"},
	} {
		r.state, r.version = tt.state, tt.version
		if err := s.check(t.Context()); err != nil {
			t.Fatal(err)
		}
		h := s.Health(t.Context())
		if s.State() != tt.state || h.Worst() != core.StateOK || healthtest.Figure(&h, "Reader") != tt.detail {
			t.Errorf("state %v, health %s; want %v, ok, %q", s.State(), healthtest.Text(&h), tt.state, tt.detail)
		}
		if v := healthtest.Figure(&h, "Reader version"); v != tt.version {
			t.Errorf("%v: version %q", tt.state, v)
		}
	}
}

func TestJobs(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	if n := len(New(Deps{Now: time.Now, Log: log}).Jobs()); n != 1 {
		t.Errorf("%d jobs without a socket, want 1", n)
	}
	if n := len(New(Deps{Socket: "/run/ocr/ocr.sock", Now: time.Now, Log: log}).Jobs()); n != 2 {
		t.Errorf("%d jobs with a socket, want 2", n)
	}
}

func TestHealth(t *testing.T) {
	t.Parallel()
	s := New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
	s.state = StateRunning
	for i := range recent - 5 {
		s.stats.add(FromImage, time.Duration(i)*10*time.Millisecond, nil)
	}
	s.stats.add(FromImage, 0, errors.New("broken"))
	for range 5 {
		s.stats.add(FromImage, 0, ErrLate)
	}
	s.stats.add(FromLog, 0, nil)
	for range recent {
		s.stats.add(FromLog, 0, ErrLate) // no sign of a slow reader
	}
	s.stats.full, s.stats.several = 3, 2
	some := s.Health(t.Context())
	if len(some.Problems) != 0 {
		t.Errorf("health %s, want OK", healthtest.Text(&some))
	}
	s.stats.add(FromImage, 0, ErrLate) // the sixth of the last 50
	slow := s.Health(t.Context())
	if slow.Worst() != core.StateDegraded {
		t.Errorf("health %s, want slow", healthtest.Text(&slow))
	}
	healthtest.Golden(t, []healthtest.Case{
		{Name: "never ran", Health: New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)}).Health(t.Context())},
		{Name: "some read", Health: some},
		{Name: "slow", Health: slow},
	})
	for range recent {
		s.stats.add(FromImage, time.Second, nil)
	}
	if h := s.Health(t.Context()); h.Worst() != core.StateOK || len(s.stats.times) != recent || len(s.stats.lates) != recent {
		t.Errorf("health %v with %d times and %d lates kept, want ok and the last %d", h.Worst(), len(s.stats.times), len(s.stats.lates), recent)
	}
}
