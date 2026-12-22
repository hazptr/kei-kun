package imagetext

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
)

// State is whether the reader can be asked.
type State int

const (
	// StateNotRunning is no answer on the socket, or no socket.
	StateNotRunning State = iota
	// StateRunning is a reader ready to read.
	StateRunning
	// StateNoAVX2 is a reader on a CPU it can't run on.
	StateNoAVX2
)

// String names the state as the dashboard shows it.
func (s State) String() string {
	switch s {
	case StateNotRunning:
		return "not running"
	case StateRunning:
		return "running"
	case StateNoAVX2:
		return "CPU without AVX2"
	default:
		return "unknown"
	}
}

// State is the reader's state at the last check.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// check asks the reader for its state, once a minute. A reader that isn't there is no error: it is
// optional.
func (s *Service) check(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, checkBudget)
	defer cancel()
	state, version, err := s.reader.Check(cctx)
	if ctx.Err() != nil {
		return nil // stopping
	}
	s.mu.Lock()
	was := s.state
	s.state, s.version = state, version
	s.mu.Unlock()
	switch state {
	case was:
	case StateRunning:
		s.log.InfoContext(ctx, "image reader running", slog.String("version", version))
	default:
		s.log.WarnContext(ctx, "image reader stopped", slog.String("state", state.String()), slog.Any("err", err))
	}
	return nil
}

// recent is how many images the median time and the late share are taken over.
const recent = 50

// stats count what became of the images since the start.
type stats struct {
	read, failed, full, late, several int64
	times                             []time.Duration // the reader's, of the last images read
	lates                             []bool          // of the last images, whether each was late
}

// add counts an image read in took, or failed with err.
func (t *stats) add(took time.Duration, err error) {
	late := errors.Is(err, ErrLate)
	switch {
	case late:
		t.late++
	case err != nil:
		t.failed++
	default:
		t.read++
		t.times = push(t.times, took)
	}
	t.lates = push(t.lates, late)
}

// push appends v to list, keeping the last ones.
func push[T any](list []T, v T) []T {
	if len(list) == recent {
		list = slices.Delete(list, 0, 1)
	}
	return append(list, v)
}

// slow reports whether over a tenth of the last 50 images were late.
func (t *stats) slow() bool {
	n := 0
	for _, late := range t.lates {
		if late {
			n++
		}
	}
	return n > recent/10
}

func (t *stats) median() time.Duration {
	if len(t.times) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(t.times))
	return sorted[len(sorted)/2]
}

// Health implements core.Reporter. The detail is always the reader's state (ADR 0028 §9). A reader
// that isn't running is no loss of this service's: a feature that needs it says so.
func (s *Service) Health(context.Context) core.Health {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := core.Health{Detail: "Image reader: " + s.state.String()}
	if s.state == StateRunning && s.stats.slow() {
		h.State, h.Detail = core.StateDegraded, "Image reader: slow"
	}
	count := func(name string, n int64) {
		h.Fields = append(h.Fields, core.Field{Name: name, Value: strconv.FormatInt(n, 10)})
	}
	count("Images read", s.stats.read)
	if len(s.stats.times) > 0 {
		h.Fields = append(h.Fields, core.Field{Name: "Median time", Value: duration.Format(s.stats.median().Round(time.Millisecond))})
	}
	count("Waiting", int64(len(s.queue)))
	count("Skipped: full", s.stats.full)
	count("Skipped: late", s.stats.late)
	count("Failed", s.stats.failed)
	count("Several images", s.stats.several)
	if s.version != "" {
		h.Fields = append(h.Fields, core.Field{Name: "Reader version", Value: s.version})
	}
	return h
}
