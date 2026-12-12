// Package redact keeps secrets out of logs: a slog.Handler that replaces the configured secret
// values, and anything shaped like a credential, in every record before the next handler sees it.
package redact

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
)

// Mask replaces each secret in the output.
const Mask = "[redacted]"

// MinSecret is the shortest configured secret replaced by value; shorter ones would mask
// ordinary text and are left to the pattern rules.
const MinSecret = 8

// redactor replaces secrets in text.
type redactor struct {
	secrets *strings.Replacer // nil without secrets
	rules   []rule
}

// newRedactor returns a redactor for secrets: each one of at least MinSecret bytes, as it is,
// percent-encoded and JSON-escaped.
func newRedactor(secrets ...string) *redactor {
	var forms []string
	for _, s := range secrets {
		if len(s) < MinSecret {
			continue
		}
		forms = append(forms, s, url.QueryEscape(s), url.PathEscape(s), jsonEscaped(s, true), jsonEscaped(s, false))
	}
	// Longest first, so a form is never cut short by a shorter one it starts with.
	slices.SortFunc(forms, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	forms = slices.Compact(forms)
	r := &redactor{rules: rules()}
	if len(forms) > 0 {
		pairs := make([]string, 0, 2*len(forms))
		for _, f := range forms {
			pairs = append(pairs, f, Mask)
		}
		r.secrets = strings.NewReplacer(pairs...)
	}
	return r
}

// jsonEscaped is s as it appears inside a JSON string, with or without HTML escaping
// (encoding/json escapes <, > and & by default).
func jsonEscaped(s string, html bool) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(html)
	_ = enc.Encode(s) // a string always encodes
	j := strings.TrimSuffix(b.String(), "\n")
	return j[1 : len(j)-1]
}

// replace returns s with every secret replaced by Mask.
func (r *redactor) replace(s string) string {
	if r.secrets != nil {
		s = r.secrets.Replace(s)
	}
	for _, ru := range r.rules {
		s = ru.apply(s)
	}
	return s
}

// Handler is a slog.Handler that redacts the message and every attribute, groups included,
// before passing the record on.
type Handler struct {
	next slog.Handler
	r    *redactor
}

// NewHandler wraps next so no record it handles carries one of secrets (as it is,
// percent-encoded or JSON-escaped) or a credential-shaped value. Secrets shorter than
// MinSecret bytes are not replaced by value.
func NewHandler(next slog.Handler, secrets ...string) *Handler {
	return &Handler{next: next, r: newRedactor(secrets...)}
}

// Enabled reports whether the wrapped handler handles level.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle redacts rec and passes it on.
func (h *Handler) Handle(ctx context.Context, rec slog.Record) error {
	out := slog.NewRecord(rec.Time, rec.Level, h.r.replace(rec.Message), rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.attr(a))
		return true
	})
	if err := h.next.Handle(ctx, out); err != nil {
		return fmt.Errorf("redact: %w", err)
	}
	return nil
}

// WithAttrs redacts attrs once and passes them on.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	red := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		red[i] = h.attr(a)
	}
	return &Handler{next: h.next.WithAttrs(red), r: h.r}
}

// WithGroup passes the group on.
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{next: h.next.WithGroup(name), r: h.r}
}

// attr redacts one attribute.
func (h *Handler) attr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, h.r.replace(v.String()))
	case slog.KindGroup:
		g := v.Group()
		red := make([]any, len(g))
		for i, ga := range g {
			red[i] = h.attr(ga)
		}
		return slog.Group(a.Key, red...)
	case slog.KindAny:
		if s, ok := h.anyValue(v.Any()); ok {
			return slog.String(a.Key, s)
		}
		return slog.Attr{Key: a.Key, Value: v}
	default:
		return slog.Attr{Key: a.Key, Value: v}
	}
}

// anyValue checks the forms a handler may print v in: the JSON handler marshals it (an error
// as its text), the text handler formats it with %+v. If either holds a secret, it returns
// that form redacted and true.
func (h *Handler) anyValue(v any) (string, bool) {
	switch x := v.(type) {
	case error:
		s := x.Error()
		red := h.r.replace(s)
		return red, red != s
	case []byte:
		s := string(x)
		red := h.r.replace(s)
		return red, red != s
	}
	if j, err := json.Marshal(v); err == nil {
		if red := h.r.replace(string(j)); red != string(j) {
			return red, true
		}
	}
	s := fmt.Sprintf("%+v", v)
	red := h.r.replace(s)
	return red, red != s
}
