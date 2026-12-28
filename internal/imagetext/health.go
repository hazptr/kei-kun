package imagetext

import (
	"context"
	"errors"
	"log/slog"
	"slices"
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

// String names the state for logs.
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

// stats count what became of the files since the start.
type stats struct {
	read, logs         int64 // images and logs read
	failed, full, late int64
	several            int64
	times              []time.Duration // the reader's, of the last images read
	lates              []bool          // of the last images, whether each was late
}

// add counts a file from from, an image read in took, or failed with err.
func (t *stats) add(from Source, took time.Duration, err error) {
	late := errors.Is(err, ErrLate)
	switch {
	case late:
		t.late++
	case err != nil:
		t.failed++
	case from == FromLog:
		t.logs++
	default:
		t.read++
		t.times = push(t.times, took)
	}
	if from == FromImage {
		t.lates = push(t.lates, late)
	}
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

// Health implements core.Reporter: the reader's state and what became of the files (ADR 0028 §9).
// A reader that isn't running is no loss of this service's: a feature that needs it says so.
func (s *Service) Health(context.Context) core.Health {
	s.mu.Lock()
	defer s.mu.Unlock()
	var h core.Health
	if s.state == StateRunning && s.stats.slow() {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthSlow()})
	}
	h.Headline(msgHealthReader(), s.state.msg())
	h.Headline(msgHealthRead(), core.Count(s.stats.read))
	if s.stats.logs > 0 {
		h.Headline(msgHealthLogs(), core.Count(s.stats.logs))
	}
	if len(s.stats.times) > 0 {
		h.Groups[0].Figures = append(h.Groups[0].Figures, core.Figure{
			Label: msgHealthMedian(), Value: core.Literal(duration.Format(s.stats.median().Round(time.Millisecond))), Technical: true,
		})
	}
	h.Technical(msgHealthLate(), s.stats.late)
	h.Technical(msgHealthSeveral(), s.stats.several)
	if s.version != "" {
		h.Figure(msgHealthVersion(), core.Literal(s.version))
	}
	h.Queues = []core.QueueHealth{{
		Label: msgHealthFiles(), Waiting: len(s.queue), Max: cap(s.queue), Dropped: s.stats.full, Failed: s.stats.failed,
	}}
	return h
}

// msg names the state for people.
func (s State) msg() core.Msg {
	switch s {
	case StateNotRunning:
		return msgHealthNotRunning()
	case StateNoAVX2:
		return msgHealthNoAvx2()
	default: // StateRunning
		return msgHealthRunning()
	}
}
