package clisock

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// socketPath is a socket in a directory Listen creates.
func socketPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "kei-kun", "cli.sock")
}

func listen(t *testing.T, path string) net.Listener {
	t.Helper()
	ln, err := Listen(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

func closeListener(t *testing.T, ln net.Listener) {
	t.Helper()
	if err := ln.Close(); err != nil {
		t.Error(err)
	}
}

// ask sends GET / for host over path.
func ask(ctx context.Context, path, host string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/", http.NoBody)
	if err != nil {
		return "", err
	}
	resp, err := Client(path, 0).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

// TestListenAndAsk: the bot listens in a directory only its user may enter, on a path (not an abstract
// name), and a client reaches it whatever host its URL names. Closing takes the socket away.
func TestListenAndAsk(t *testing.T) {
	t.Parallel()
	path := socketPath(t)
	ln := listen(t, path)
	if a := ln.Addr(); a.Network() != "unix" || a.String() != path {
		t.Errorf("address %s %s", a.Network(), a)
	}
	if info, err := os.Lstat(filepath.Dir(path)); err != nil || info.Mode() != fs.ModeDir|0o700 {
		t.Errorf("directory %v, %v", info, err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "hello")
	})}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	for _, host := range []string{"kei-kun", "example.com"} {
		if got, err := ask(t.Context(), path, host); err != nil || got != "hello" {
			t.Errorf("%s: %q, %v", host, got, err)
		}
	}
	if err := srv.Close(); err != nil {
		t.Error(err)
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		t.Error(err)
	}
	if _, err := ask(t.Context(), path, "kei-kun"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("after close: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket left: %v", err)
	}
}

// TestLeftover: a socket whose process is gone counts as no bot and is replaced; one that answers and
// a file that is no socket stay.
func TestLeftover(t *testing.T) {
	t.Parallel()
	path := socketPath(t)
	ln := listen(t, path)
	if _, err := Listen(t.Context(), path); !errors.Is(err, ErrInUse) {
		t.Errorf("second bot: %v", err)
	}
	conn, err := dial(t.Context(), path)
	if err != nil {
		t.Fatalf("the first bot's socket is gone: %v", err)
	}
	_ = conn.Close()
	unix, ok := ln.(*net.UnixListener)
	if !ok {
		t.Fatalf("%T", ln)
	}
	unix.SetUnlinkOnClose(false) // as a crash leaves it
	closeListener(t, ln)
	if _, askErr := ask(t.Context(), path, "kei-kun"); !errors.Is(askErr, ErrNotRunning) {
		t.Errorf("leftover: %v", askErr)
	}
	closeListener(t, listen(t, path))

	if writeErr := os.WriteFile(path, []byte("x"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, err = Listen(t.Context(), path); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Errorf("on a file: %v", err)
	}
	if b, readErr := os.ReadFile(path); readErr != nil || string(b) != "x" {
		t.Errorf("the file: %q, %v", b, readErr)
	}
}

// TestRefusedPaths: neither end uses an abstract or relative path, nor a directory that is open to
// others or no directory itself, and the bot leaves those as they are.
func TestRefusedPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open, private, link := filepath.Join(dir, "open"), filepath.Join(dir, "private"), filepath.Join(dir, "link")
	for _, d := range []string{open, private} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(open, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, link); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct{ path, want string }{
		"abstract":    {"@kei-kun", "want an absolute path"},
		"NUL":         {"\x00kei-kun", "want an absolute path"},
		"relative":    {"run/cli.sock", "want an absolute path"},
		"others read": {filepath.Join(open, "cli.sock"), "mode 0750, want 0700"},
		"symlink":     {filepath.Join(link, "cli.sock"), "not a directory"},
	} {
		if ln, err := Listen(t.Context(), tt.path); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: Listen = %v, %v", name, ln, err)
		}
		if _, err := ask(t.Context(), tt.path, "kei-kun"); err == nil || errors.Is(err, ErrNotRunning) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: ask = %v", name, err)
		}
	}
	if left, err := filepath.Glob(filepath.Join(dir, "*", "*")); err != nil || len(left) != 0 {
		t.Errorf("made %v, %v", left, err)
	}
	if err := checkDir(private, os.Geteuid()); err != nil {
		t.Errorf("own directory: %v", err)
	}
	if err := checkDir(private, os.Geteuid()+1); err == nil || !strings.Contains(err.Error(), "not owned by this user") {
		t.Errorf("another user's directory: %v", err)
	}
}

// TestNoBot: no directory and no socket are both no bot.
func TestNoBot(t *testing.T) {
	t.Parallel()
	path := socketPath(t)
	if _, err := ask(t.Context(), path, "kei-kun"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("no directory: %v", err)
	}
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ask(t.Context(), path, "kei-kun"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("no socket: %v", err)
	}
}

// TestLimit: a bot that takes the connect and never answers doesn't hold the client.
func TestLimit(t *testing.T) {
	t.Parallel()
	path := socketPath(t)
	ln := listen(t, path) // nobody accepts
	defer closeListener(t, ln)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://kei-kun/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := Client(path, 20*time.Millisecond).Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNotRunning) || ctx.Err() != nil {
		t.Errorf("%v", err)
	}
}
