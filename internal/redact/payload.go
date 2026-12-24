package redact

import (
	"context"
	"fmt"
	"log/slog"
)

// Payloads returns log for disgo's client: what disgo logs of a gateway message or a REST body, which
// holds members' messages, file names and names, becomes its size.
func Payloads(log *slog.Logger) *slog.Logger { return slog.New(&payloadHandler{next: log.Handler()}) }

type payloadHandler struct{ next slog.Handler }

// Enabled reports whether the wrapped handler handles level.
func (h *payloadHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle passes rec on without its payloads.
func (h *payloadHandler) Handle(ctx context.Context, rec slog.Record) error {
	out := slog.NewRecord(rec.Time, rec.Level, rec.Message, rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(withoutPayload(a))
		return true
	})
	if err := h.next.Handle(ctx, out); err != nil {
		return fmt.Errorf("payloads: %w", err)
	}
	return nil
}

// WithAttrs passes attrs on without their payloads.
func (h *payloadHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	kept := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		kept[i] = withoutPayload(a)
	}
	return &payloadHandler{next: h.next.WithAttrs(kept)}
}

// WithGroup passes the group on.
func (h *payloadHandler) WithGroup(name string) slog.Handler {
	return &payloadHandler{next: h.next.WithGroup(name)}
}

// withoutPayload is a, or under one of the keys disgo logs payloads with, a text's size and nothing of
// any other value.
func withoutPayload(a slog.Attr) slog.Attr {
	switch a.Key {
	case "body", "data", "payload", "interaction", "vars":
	default:
		return a
	}
	if a.Value.Kind() == slog.KindString {
		return slog.String(a.Key, fmt.Sprintf("%d bytes", len(a.Value.String())))
	}
	return slog.String(a.Key, Mask)
}
