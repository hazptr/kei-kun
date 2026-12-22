// Command kei-kun-ocr reads the text in images for kei-kun, over HTTP on a Unix socket (ADR 0028).
// It has no network, keeps no file and logs no text.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/hazptr/kei-kun/ocr/internal/engine"
	"github.com/hazptr/kei-kun/ocr/internal/server"
)

// version is set at link time.
var version = "dev"

// stopTimeout bounds the answer still being written when the process is told to stop.
const stopTimeout = 5 * time.Second

func main() {
	// One CPU's worth of work at a time: with more, memory grows from image to image.
	runtime.GOMAXPROCS(1)
	socket := flag.String("socket", "/run/ocr/ocr.sock", "Unix socket to listen on")
	models := flag.String("models", "/models", "directory of the models")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *socket, *models, log)
	stop()
	if err != nil {
		log.Error("stopped", slog.Any("err", err))
		os.Exit(1)
	}
}

// run serves on socket until ctx ends. It listens once the models are loaded, so an answer at all
// means ready.
func run(ctx context.Context, socket, models string, log *slog.Logger) error {
	var e server.Engine
	if hasAVX2() {
		start := time.Now()
		loaded, err := engine.New(ctx, models)
		if err != nil {
			return fmt.Errorf("load models: %w", err)
		}
		e = loaded
		log.InfoContext(ctx, "models loaded", slog.Int64("ms", time.Since(start).Milliseconds()))
	} else {
		log.ErrorContext(ctx, "CPU without AVX2, nothing loaded")
	}
	l, err := listen(ctx, socket)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler: server.New(e, version, time.Now, log), ReadHeaderTimeout: stopTimeout,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(l) }()
	log.InfoContext(ctx, "listening", slog.String("socket", socket), slog.String("version", version))
	select {
	case err := <-failed:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return errors.Join(fmt.Errorf("shut down: %w", err), srv.Close())
	}
	return nil
}

// listen opens socket for its owner alone, removing one a killed process left.
func listen(ctx context.Context, socket string) (net.Listener, error) {
	switch st, err := os.Lstat(socket); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("socket: %w", err)
	case st.Mode().Type() != fs.ModeSocket:
		return nil, fmt.Errorf("socket: %s is not a socket", socket)
	default:
		if err := os.Remove(socket); err != nil {
			return nil, fmt.Errorf("remove old socket: %w", err)
		}
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		return nil, errors.Join(fmt.Errorf("socket mode: %w", err), l.Close())
	}
	return l, nil
}
