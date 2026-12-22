package imagetext

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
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

// fakeCDN serves every URL as an image that says the URL, after a while.
type fakeCDN struct {
	takes time.Duration
	err   error
}

func (f *fakeCDN) Fetch(ctx context.Context, rawURL string, maxSize int64, dst cdnfetch.Sink) error {
	if err := pause(ctx, f.takes); err != nil {
		return err
	}
	if f.err != nil {
		return f.err
	}
	if maxSize != 8<<20 {
		return errors.New("wrong size cap")
	}
	_, err := dst.Write([]byte(rawURL))
	return err
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// result is what a done was called with.
type result struct {
	text Text
	err  error
	at   time.Time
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

// submit gives s an image of author posted age ago and returns where its result arrives.
func submit(s *Service, author snowflake.ID, url string, age time.Duration) (<-chan result, bool) {
	c := make(chan result, 2)
	ok := s.Submit(Image{URL: url, Author: author, Posted: time.Now().Add(-age)}, func(_ context.Context, text Text, err error) {
		c <- result{text, err, time.Now()}
	})
	return c, ok
}

func TestSubmitReads(t *testing.T) {
	t.Parallel()
	broken := errors.New("broken")
	tests := []struct {
		name     string
		age      time.Duration
		download time.Duration
		read     time.Duration
		cdnErr   error
		readErr  error
		want     error
		reads    int
	}{
		{name: "read", age: time.Second, read: time.Second, reads: 1},
		{name: "posted ahead of our clock", age: -time.Hour, reads: 1},
		{name: "30 s old", age: 30 * time.Second, reads: 1},
		{name: "over 30 s old", age: 31 * time.Second, want: ErrLate},
		{name: "read by 60 s", age: 30 * time.Second, download: 9 * time.Second, read: 20 * time.Second, reads: 1},
		{name: "read after 60 s", age: 30 * time.Second, download: 9 * time.Second, read: 22 * time.Second, want: ErrLate, reads: 1},
		{name: "reader takes over 25 s", read: 26 * time.Second, want: context.DeadlineExceeded, reads: 1},
		{name: "download fails", cdnErr: broken, want: broken},
		{name: "read fails", readErr: broken, want: broken, reads: 1},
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
				got := <-c
				want := Text{Lines: []Line{{Text: "img", Confidence: 1}}}
				if tt.want != nil {
					want = Text{}
				}
				if !errors.Is(got.err, tt.want) || !reflect.DeepEqual(got.text, want) {
					t.Errorf("done(%v, %v), want %v, %v", got.text, got.err, want, tt.want)
				}
				if n := len(r.read()); n != tt.reads {
					t.Errorf("%d reads, want %d", n, tt.reads)
				}
				synctest.Wait()
				if len(c) != 0 {
					t.Error("done called twice")
				}
			})
		})
	}
}

func TestSubmitRefuses(t *testing.T) {
	t.Parallel()
	for _, state := range []State{StateNotRunning, StateNoAVX2} {
		s := New(Deps{Now: time.Now, Log: slog.New(slog.DiscardHandler)})
		s.state = state
		if _, ok := submit(s, 1, "img", 0); ok {
			t.Errorf("taken while %v", state)
		}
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

// TestStop: with one image being read and one waiting, neither done is called.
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
		{StateNotRunning, "", "Image reader: not running"},
		{StateRunning, "1.2.3", "Image reader: running"},
		{StateNoAVX2, "", "Image reader: CPU without AVX2"},
	} {
		r.state, r.version = tt.state, tt.version
		if err := s.check(t.Context()); err != nil {
			t.Fatal(err)
		}
		h := s.Health(t.Context())
		if s.State() != tt.state || h.State != core.StateOK || h.Detail != tt.detail {
			t.Errorf("state %v, health %v %q; want %v, ok, %q", s.State(), h.State, h.Detail, tt.state, tt.detail)
		}
		if last := h.Fields[len(h.Fields)-1]; (last == core.Field{Name: "Reader version", Value: "1.2.3"}) != (tt.version != "") {
			t.Errorf("%v: last field %+v", tt.state, last)
		}
	}
}

func TestJobs(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	if n := len(New(Deps{Now: time.Now, Log: log}).Jobs()); n != 0 {
		t.Errorf("%d jobs without a socket", n)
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
		s.stats.add(time.Duration(i)*10*time.Millisecond, nil)
	}
	s.stats.add(0, errors.New("broken"))
	for range 5 {
		s.stats.add(0, ErrLate)
	}
	s.stats.full, s.stats.several = 3, 2
	want := core.Health{Detail: "Image reader: running", Fields: []core.Field{
		{Name: "Images read", Value: "45"},
		{Name: "Median time", Value: "220ms"},
		{Name: "Waiting", Value: "0"},
		{Name: "Skipped: full", Value: "3"},
		{Name: "Skipped: late", Value: "5"},
		{Name: "Failed", Value: "1"},
		{Name: "Several images", Value: "2"},
	}}
	if h := s.Health(t.Context()); !reflect.DeepEqual(h, want) {
		t.Errorf("health %+v, want %+v", h, want)
	}
	s.stats.add(0, ErrLate) // the sixth of the last 50
	if h := s.Health(t.Context()); h.State != core.StateDegraded || h.Detail != "Image reader: slow" {
		t.Errorf("health %v %q, want degraded, slow", h.State, h.Detail)
	}
	for range recent {
		s.stats.add(time.Second, nil)
	}
	if h := s.Health(t.Context()); h.State != core.StateOK || len(s.stats.times) != recent || len(s.stats.lates) != recent {
		t.Errorf("health %v with %d times and %d lates kept, want ok and the last %d", h.State, len(s.stats.times), len(s.stats.lates), recent)
	}
}
