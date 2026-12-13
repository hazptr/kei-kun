package host

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
)

// Shutdown stops the host within ctx's deadline:
//
//  1. it stops intake (OnEvent ignores what comes after) and cancels the jobs' context;
//  2. it waits for the shards to empty their queues, and for interactions and jobs to return;
//  3. if ctx ends first, it cancels the module contexts, discards what is still queued (counted
//     and logged per module) and gives up on the calls still running, naming them in its error.
//     With nothing running or queued (ctx ended before the host had anything to drain) it waits
//     instead;
//  4. either way it then closes each core.DropObserver's drop period and calls its
//     EventsDropped with what the period held and the events discarded in step 3, if either is
//     nonzero (ADR 0014 G17);
//  5. then it calls every core.Drainer's Drain concurrently with ctx (ended, after a
//     missed deadline) and waits for them, so it returns by ctx's deadline when they do. A
//     Drainer still running drainGrace after ctx ended is given up on and named in the error.
//
// It returns the errors of steps 3 and 5 joined. Module contexts are cancelled when Shutdown
// returns, and drops not yet warned about are logged. Shutdown before Start, or a second
// Shutdown (concurrent or later), returns nil at once.
func (h *Host) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	if !h.started || h.stopping {
		h.stopping = true
		h.mu.Unlock()
		return nil
	}
	h.stopping = true
	for _, m := range h.mods {
		m.shards.close()
	}
	if h.chain != nil {
		h.chain.shards.close()
	}
	h.mu.Unlock()
	h.cancelJobs()

	// Ends when the last call returns; after a missed deadline that is once the stuck calls
	// see their cancelled context.
	done := make(chan struct{})
	go func() {
		h.jobs.Wait()
		h.workers.Wait()
		h.interactions.Wait()
		close(done)
	}()
	defer h.flushAllDrops()
	defer h.cancelBase()
	err := h.awaitCalls(ctx, done)
	h.noticeAtShutdown() //nolint:contextcheck // observers get the module context without its cancellation, not Shutdown's (ADR 0014 G17)
	return errors.Join(err, h.drain(ctx))
}

// awaitCalls waits for done, the host's calls having returned, within ctx. When ctx ends first
// with something left, it discards what is queued and returns an error naming what still runs.
func (h *Host) awaitCalls(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
	}
	if h.idle() {
		<-done
		return nil
	}
	h.discardQueued(ctx)
	running := h.running.names()
	if len(running) == 0 {
		running = []string{"none"}
	}
	return fmt.Errorf("shutdown: %w; still running: %s", ctx.Err(), strings.Join(running, ", "))
}

// drain calls every registered Drainer's Drain concurrently with ctx and returns their errors,
// each named by its module, joined. A panic in Drain is logged with its stack and returned as
// one of those errors. drain gives up on a Drainer that hasn't returned drainGrace after ctx
// ended, naming it as still running.
func (h *Host) drain(ctx context.Context) error {
	type result struct {
		m   *module
		err error
	}
	var drainers []*module
	for _, m := range h.mods {
		if _, ok := m.mod.(core.Drainer); ok {
			drainers = append(drainers, m)
		}
	}
	if len(drainers) == 0 {
		return nil
	}
	// Buffered: a Drainer given up on still has somewhere to send when it returns.
	results := make(chan result, len(drainers))
	for _, m := range drainers {
		d, _ := m.mod.(core.Drainer) // checked above
		go func() { results <- result{m: m, err: drainOne(ctx, m, d)} }()
	}
	pending := make(map[*module]bool, len(drainers))
	for _, m := range drainers {
		pending[m] = true
	}
	var (
		errs   []error
		giveUp <-chan time.Time
	)
	grace := time.NewTimer(time.Hour) // reset to drainGrace once ctx ends
	grace.Stop()
	defer grace.Stop()
	ended := ctx.Done()
	for len(pending) > 0 {
		select {
		case r := <-results:
			delete(pending, r.m)
			if r.err != nil {
				errs = append(errs, fmt.Errorf("drain %s: %w", r.m.name, r.err))
			}
		case <-ended:
			ended = nil
			grace.Reset(drainGrace)
			giveUp = grace.C
		case <-giveUp:
			for _, m := range drainers { // registration order
				if pending[m] {
					errs = append(errs, fmt.Errorf("drain %s: still running", m.name))
				}
			}
			return errors.Join(errs...)
		}
	}
	return errors.Join(errs...)
}

// drainOne runs m's Drain, logging a panic with its stack and returning it as an error.
func drainOne(ctx context.Context, m *module, d core.Drainer) (err error) {
	defer func() {
		if p := recover(); p != nil {
			m.c.panics.Add(1)
			m.log.LogAttrs(ctx, slog.LevelError, "drain panicked", slog.Any("panic", p),
				slog.String("stack", string(debug.Stack())))
			err = fmt.Errorf("panicked: %v", p)
		}
	}()
	return d.Drain(ctx) //nolint:wrapcheck // drain names the module
}

// discardQueued stops the shards running what is still queued and logs what each owner lost.
// Shards that come free discard too, so each log counts the change of the owner's counter.
func (h *Host) discardQueued(ctx context.Context) {
	type owner struct {
		s      *shards
		c      *counters
		log    *slog.Logger
		before int64
	}
	var owners []owner
	for _, m := range h.mods {
		owners = append(owners, owner{s: m.shards, c: &m.c, log: m.log})
	}
	if h.chain != nil {
		owners = append(owners, owner{s: h.chain.shards, c: &h.chain.c, log: h.chain.log})
	}
	for i := range owners {
		owners[i].before = owners[i].c.discarded.Load()
	}
	h.discarding.Store(true)
	h.cancelBase()
	for _, o := range owners {
		o.s.discard()
		if n := o.c.discarded.Load() - o.before; n > 0 {
			o.log.WarnContext(ctx, "shutdown discarded queued events", slog.Int64("discarded", n))
		}
	}
}

// idle reports whether nothing is queued, running or left in a job. Intake has stopped and
// the queues are closed, so once they are empty the active count only falls: checking the
// queues first makes the answer exact.
func (h *Host) idle() bool {
	for _, m := range h.mods {
		if m.shards.queued() > 0 {
			return false
		}
	}
	if h.chain != nil && h.chain.shards.queued() > 0 {
		return false
	}
	return h.active.Load() == 0 && len(h.running.names()) == 0
}

func (h *Host) flushAllDrops() {
	now := h.now()
	for _, m := range h.mods {
		flushDrops(&m.c, m.log, now, true)
	}
	if h.chain != nil {
		flushDrops(&h.chain.c, h.chain.log, now, true)
	}
}
