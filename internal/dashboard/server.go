package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// http.Server limits (ADR 0006 §11) and the shutdown budget (§13).
const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
	maxHeaderBytes    = 16 << 10
	shutdownTimeout   = 5 * time.Second
)

// newServer is an http.Server for h on ctx: the limits of ADR 0006 §11, its error
// log bridged to slog, and request contexts that keep ctx's values but not its cancellation.
func (d *Dashboard) newServer(ctx context.Context, h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(d.log.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return context.WithoutCancel(ctx) },
	}
}

// serve is the serve job: listen on the web server's address and serve until ctx ends (serveOn). A
// listen or serve failure is returned, and the host restarts the job with its backoff.
func (d *Dashboard) serve(ctx context.Context) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", d.cfg.Listen)
	if err != nil {
		d.setServing(nil)
		return fmt.Errorf("listen: %w", err)
	}
	d.setServing(ln.Addr())
	defer d.setServing(nil)
	d.log.InfoContext(ctx, "serving", slog.String("addr", ln.Addr().String()), slog.String("base_url", d.cfg.BaseURL))
	return d.serveOn(ctx, ln, d.handler)
}

// serveOn serves h on ln until ctx ends, then shuts down within shutdownTimeout and closes what is
// left. Request contexts derive from ctx without its cancellation, so requests in flight finish within
// that budget. A serve failure is returned.
func (d *Dashboard) serveOn(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := d.newServer(ctx, h)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }() // ends when srv is shut down or closed below; waited for
	select {
	case err := <-done:
		if closeErr := srv.Close(); closeErr != nil { // connections Serve accepted before failing
			d.log.WarnContext(ctx, "close server", slog.Any("err", closeErr))
		}
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), d.shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		d.log.WarnContext(ctx, "requests still running at shutdown; closing them", slog.Any("err", err))
		if err := srv.Close(); err != nil {
			d.log.WarnContext(ctx, "close server", slog.Any("err", err))
		}
	}
	if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
		d.log.WarnContext(ctx, "serve", slog.Any("err", err))
	}
	return nil
}
