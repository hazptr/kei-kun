// Package clisock is the Unix socket between the running bot and the commands run beside it in its
// container (ADR 0043 §1): the bot listens (Listen), a command connects (Client). The socket's
// directory is the guard: mode 0700 and the process's own user's, which both ends check, so no other
// user can connect to the bot or pose as it. A socket on a path isn't in a network namespace, so a
// container that shares only the bot's network can't reach it; an abstract one ("@name") would be,
// and is refused with every other path that isn't absolute.
package clisock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

var (
	// ErrNotRunning means no bot listens on the socket.
	ErrNotRunning = errors.New("bot not running")
	// ErrInUse means another process answers on the socket.
	ErrInUse = errors.New("another bot answers on the socket")
)

// dialTimeout bounds one connect; a listening bot takes it at once.
const dialTimeout = 5 * time.Second

// Listen listens on path, creating its directory (not that one's parents). It removes a socket a
// crashed bot left there, once a connect to it is refused; one that answers is ErrInUse. Closing the
// listener removes the socket.
func Listen(ctx context.Context, path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if filepath.IsAbs(path) {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("socket directory: %w", err)
		}
	}
	conn, err := dial(ctx, path)
	switch {
	case err == nil:
		_ = conn.Close() // nothing was sent
		return nil, fmt.Errorf("%s: %w", path, ErrInUse)
	case !errors.Is(err, ErrNotRunning):
		return nil, err
	}
	if rmErr := removeLeftover(path); rmErr != nil {
		return nil, rmErr
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	return ln, nil
}

// removeLeftover removes the socket at path, if there is one; anything else there is an error.
func removeLeftover(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("socket: %w", err)
	case info.Mode().Type() != fs.ModeSocket:
		return fmt.Errorf("%s: not a socket", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove leftover socket: %w", err)
	}
	return nil
}

// Client is an HTTP client whose every request goes to the bot on path, whatever the URL's host. A
// request fails with ErrNotRunning when no bot listens there. limit bounds a whole request (0: no limit),
// as the kernel also takes connects for a bot that is paused.
func Client(path string, limit time.Duration) *http.Client {
	return &http.Client{Timeout: limit, Transport: &http.Transport{
		// Not DisableKeepAlives: a server told to close does so at once when it refuses an upload half read, and
		// the refusal is lost with the connection.
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, path) },
	}}
}

// dial connects to path in a directory that is this process's alone. ErrNotRunning for no
// directory, no socket or one that refuses; any other failure as it is.
func dial(ctx context.Context, path string) (net.Conn, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("socket %q: want an absolute path", path)
	}
	if err := checkDir(filepath.Dir(path), os.Geteuid()); errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotRunning
	} else if err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "unix", path)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return nil, ErrNotRunning
	case err != nil:
		return nil, fmt.Errorf("connect: %w", err)
	}
	return conn, nil
}

// checkDir refuses dir unless it is a directory itself (no symlink) of user uid that nobody else may
// enter.
func checkDir(dir string, uid int) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("socket directory: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.IsDir():
		return fmt.Errorf("socket directory %s: not a directory", dir)
	case !ok || int64(st.Uid) != int64(uid):
		return fmt.Errorf("socket directory %s: not owned by this user", dir)
	case info.Mode().Perm() != 0o700:
		return fmt.Errorf("socket directory %s: mode %04o, want 0700", dir, info.Mode().Perm())
	}
	return nil
}
