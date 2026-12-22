package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/ocr/internal/engine"
	"github.com/hazptr/kei-kun/ocr/internal/hostile"
	"github.com/hazptr/kei-kun/ocr/internal/server"
)

func TestListen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	socket := filepath.Join(dir, "ocr.sock")
	left, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	left.(*net.UnixListener).SetUnlinkOnClose(false) //nolint:errcheck // it is one
	if err = left.Close(); err != nil {              // as a killed process leaves it
		t.Fatal(err)
	}
	l, err := listen(t.Context(), socket)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(socket)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("socket: %v, %v; want mode 0600", st, err)
	}
	if err := l.Close(); err != nil {
		t.Error(err)
	}
	file := filepath.Join(dir, "notes")
	if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listen(t.Context(), file); err == nil {
		t.Error("took a file's place")
	}
}

// memoryRun is the variable that makes TestWorstCaseMemory's own process the one measured.
const memoryRun = "KEIKUN_OCR_MEMORY_RUN"

// maxMemory is what the worst case may take, in MiB: compose's mem_limit (640) less a fifth, for
// the kernel's own share and other CPUs.
const maxMemory = 512

// TestWorstCaseMemory reads the most expensive images the reader accepts, over and over, in a
// process of its own under compose's settings, and holds its peak memory to maxMemory.
func TestWorstCaseMemory(t *testing.T) {
	t.Parallel()
	if os.Getenv(memoryRun) != "" {
		worstCase(t)
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWorstCaseMemory$", "-test.v")
	cmd.Env = append(os.Environ(), memoryRun+"=1", "GOMEMLIMIT=128MiB", "GOGC=50", "GOMAXPROCS=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("%s", out)
	_, peak, ok := strings.Cut(string(out), "peak MiB: ")
	peak, _, _ = strings.Cut(peak, "\n")
	if n, err := strconv.Atoi(peak); !ok || err != nil || n > maxMemory {
		t.Errorf("peak %q MiB, want at most %d", peak, maxMemory)
	}
}

func worstCase(t *testing.T) {
	t.Helper()
	e, err := engine.New(t.Context(), "models")
	if err != nil {
		t.Fatalf("%v (make ocr-models)", err)
	}
	h := server.New(e, "test", time.Now, slog.New(slog.DiscardHandler))
	interlaced, err := hostile.PNG(4000, 4000, 8)
	if err != nil {
		t.Fatal(err)
	}
	files := []struct {
		name string
		file []byte
	}{
		{"jpeg", hostile.JPEG(4000, 4000, 20)},
		{"tall jpeg", hostile.JPEG(2700, 5920, 1)},
		{"interlaced png", interlaced},
		{"text", tiled(t, 4000, 4000)},
	}
	for round := range 5 {
		for _, f := range files {
			start := time.Now()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/read", bytes.NewReader(f.file)))
			var got struct{ Lines []engine.Line }
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
				t.Fatalf("%s: %d %v", f.name, w.Code, err)
			}
			t.Logf("round %d, %s: %d lines, %v, peak MiB so far: %d", round, f.name, len(got.Lines), time.Since(start), peakMemory(t))
		}
	}
	fmt.Printf("\npeak MiB: %d\n", peakMemory(t)) //nolint:forbidigo // to the parent test
}

// tiled is a PNG of w by h covered in a test screen's text.
func tiled(tb testing.TB, w, h int) []byte {
	tb.Helper()
	f, err := os.Open("internal/engine/testdata/7.png")
	if err != nil {
		tb.Fatal(err)
	}
	defer func() { _ = f.Close() }() // read-only
	screen, err := png.Decode(f)
	if err != nil {
		tb.Fatal(err)
	}
	const top, height = 280, 260 // the block of small text
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.Set(x, y, screen.At(x%screen.Bounds().Dx(), top+y%height))
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		tb.Fatal(err)
	}
	return b.Bytes()
}

// peakMemory is the most this process has held, in MiB.
func peakMemory(tb testing.TB) int {
	tb.Helper()
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		tb.Fatal(err)
	}
	_, v, _ := strings.Cut(string(status), "VmHWM:")
	v, _, _ = strings.Cut(v, "kB")
	kib, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		tb.Fatal(err)
	}
	return kib / 1024
}
