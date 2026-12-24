package redact_test

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/redact"
)

// TestPayloads: a payload is logged as its size, whatever its kind and wherever it is added; the rest of
// the line stays.
func TestPayloads(t *testing.T) {
	t.Parallel()
	var buf strings.Builder
	log := redact.Payloads(newLogger(&buf, true))
	log.Debug("received", slog.String("data", "canary"), slog.Int("op", 2))
	log.With(slog.String("body", "canary"), slog.String("name", "bot")).Error("bad answer", slog.String("code", "200 OK"))
	log.WithGroup("g").Debug("chunk", slog.Any("payload", struct{ Nick string }{"canary"}))
	out := buf.String()
	if strings.Contains(out, "canary") {
		t.Errorf("payload in the log:\n%s", out)
	}
	for _, want := range []string{`data="6 bytes" op=2`, `body="6 bytes" name=bot code="200 OK"`, "g.payload=[redacted]"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in:\n%s", want, out)
		}
	}
}
