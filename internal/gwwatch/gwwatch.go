// Package gwwatch gets the bot back when its gateway connection doesn't come back by itself, by
// restarting the process, and keeps the logins (identifies) under what Discord allows in a day,
// across those restarts too.
//
// disgo stops for good after a message it can't read while it connects, or a close code that
// forbids a reconnect, and waits without end for a server that never says hello. In all of them the
// gateway's status stays off Ready, which is all Run looks at.
package gwwatch

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
)

const (
	// grace is how long the gateway may be off Ready before a restart.
	grace = 5 * time.Minute
	// loginEvery spaces the logins past loginBurst: at most 480 a day of the 1,000 after which
	// Discord resets the token. Restarts keep to it: see due.
	loginEvery = 3 * time.Minute
	loginBurst = 5
	// checkEvery is how often the status is read.
	checkEvery = time.Second
	// reachEvery spaces the tries to reach Discord once a restart is due, reachTimeout bounds one.
	reachEvery   = time.Minute
	reachTimeout = 10 * time.Second
)

// statusReader is the client's gateway.
type statusReader interface {
	Status() gateway.Status
}

// restarter restarts the process. Available is false when nothing would start it again.
type restarter interface {
	Available() bool
	Restart() error
}

// Watch is one process's watch over its gateway. The client is built with ConfigOpts; Opener opens
// the gateway and starts the watch.
type Watch struct {
	log   *slog.Logger
	start time.Time
	grace time.Duration // grace but in tests

	mu     sync.Mutex
	logins int       // so far
	next   time.Time // when the login after a burst is due, as if none was spared
	last   error     // why the gateway last closed for good
}

// New returns the watch of a process that starts now.
func New(log *slog.Logger) *Watch {
	return &Watch{log: log, start: time.Now(), grace: grace}
}

// ConfigOpts make the client's gateway log in through w and tell it why it stopped.
func (w *Watch) ConfigOpts() []bot.ConfigOpt {
	return []bot.ConfigOpt{
		bot.WithGatewayConfigOpts(gateway.WithIdentifyRateLimiter(w.Logins())),
		bot.WithGatewayCloseHandler(func(_ gateway.Gateway, err error) { w.closed(err) }),
	}
}

// closed records why disgo gave up. Of two reconnects that raced the second ends as already
// connected: nothing is wrong then.
func (w *Watch) closed(err error) {
	if errors.Is(err, discord.ErrGatewayAlreadyConnected) {
		return
	}
	w.log.Error("gateway closed for good", slog.Any("err", err))
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = err
}

// Logins spaces the gateway's logins. disgo waits for it before every connection that isn't a
// resume, one that then fails to connect included.
func (w *Watch) Logins() gateway.IdentifyRateLimiter {
	return logins{gateway.NewNoopIdentifyRateLimiter(), w}
}

type logins struct {
	gateway.IdentifyRateLimiter
	w *Watch
}

// Wait implements gateway.IdentifyRateLimiter.
func (l logins) Wait(ctx context.Context, _ int) error {
	t := time.NewTimer(l.w.login(time.Now()))
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // disgo reads it
	}
}

// login counts a login at now and returns its wait.
func (w *Watch) login(now time.Time) time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.logins++
	if w.next.Before(now) {
		w.next = now
	}
	wait := w.next.Sub(now) - (loginBurst-1)*loginEvery
	w.next = w.next.Add(loginEvery)
	return max(wait, 0)
}

// due is whether a gateway off Ready since lost calls for a restart at now. The process must have
// run loginEvery for each of its logins, so that a crash loop logs in no more often than one
// process may. One that keeps failing to log in thus stays up and keeps trying.
func (w *Watch) due(lost, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return now.Sub(lost) >= w.grace && now.Sub(w.start) >= time.Duration(w.logins)*loginEvery
}

// Run restarts the process through r once gw hasn't been Ready for five minutes, whatever the
// reason, until ctx ends. It waits while reach fails: Discord can't be reached, and a new process
// wouldn't start either.
func (w *Watch) Run(ctx context.Context, gw statusReader, reach func(ctx context.Context) error, r restarter) {
	t := time.NewTicker(checkEvery)
	defer t.Stop()
	lost := time.Now()
	var retry time.Time
	told := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		status := gw.Status()
		if status == gateway.StatusReady {
			lost, retry, told = now, time.Time{}, false
			w.mu.Lock()
			w.last = nil
			w.mu.Unlock()
			continue
		}
		if told || !w.due(lost, now) || now.Before(retry) {
			continue
		}
		attrs := w.attrs(status, now.Sub(lost))
		if !r.Available() {
			told = true
			w.log.ErrorContext(ctx, "gateway not ready; no restart, the restart policy wouldn't start the bot again", attrs...)
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, reachTimeout)
		err := reach(rctx)
		cancel()
		if err != nil {
			retry = now.Add(reachEvery)
			w.log.WarnContext(ctx, "gateway not ready; no restart while Discord can't be reached", append(attrs, slog.Any("reach_err", err))...)
			continue
		}
		w.log.ErrorContext(ctx, "gateway not ready, restarting", attrs...)
		if err := r.Restart(); err != nil {
			w.log.InfoContext(ctx, "not restarted", slog.Any("err", err)) // shutting down already
		}
		return
	}
}

func (w *Watch) attrs(status gateway.Status, off time.Duration) []any {
	w.mu.Lock()
	defer w.mu.Unlock()
	attrs := []any{
		slog.String("status", status.String()), slog.Duration("not_ready_for", off.Round(time.Second)), slog.Int("logins", w.logins),
	}
	if w.last != nil {
		attrs = append(attrs, slog.Any("err", w.last))
	}
	return attrs
}

// Opener opens c's gateway with the watch beside it, which restarts the process through r. A
// gateway that can't open is logged and left to the watch: the start goes on.
func (w *Watch) Opener(c *bot.Client, r restarter) *Opener {
	return &Opener{w: w, client: c, r: r}
}

// Opener is Watch.Opener's.
type Opener struct {
	w      *Watch
	client *bot.Client
	r      restarter

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// OpenGateway opens the gateway, once.
func (o *Opener) OpenGateway(ctx context.Context) error {
	wctx, cancel := context.WithCancel(ctx)
	o.mu.Lock()
	o.cancel = cancel
	o.mu.Unlock()
	o.wg.Go(func() { o.w.Run(wctx, o.client.Gateway, o.reach, o.r) })
	err := o.client.OpenGateway(ctx)
	if err != nil && ctx.Err() == nil {
		o.w.closed(err)
		return nil
	}
	return err //nolint:wrapcheck // the callers name the step
}

// reach makes the first call of a start.
func (o *Opener) reach(ctx context.Context) error {
	_, err := o.client.Rest.GetGateway(rest.WithCtx(ctx))
	return err //nolint:wrapcheck // Run logs it
}

// Close ends the watch.
func (o *Opener) Close() {
	o.mu.Lock()
	cancel := o.cancel
	o.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	o.wg.Wait()
}
