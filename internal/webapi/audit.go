package webapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"unicode"
)

// MaxAuditSummary is the longest audit summary kept, in runes; SetAuditSummary cuts the rest.
const MaxAuditSummary = 500

type auditKey struct{}

// auditSlot holds a request's audit summary until the dashboard writes the row.
type auditSlot struct {
	mu      sync.Mutex
	summary string
}

// SetAuditSummary attaches a one-line summary to the request's audit row ("set
// antispam.shadow = false"): unprintable characters (controls, format characters such as
// U+202E and U+200B, line and paragraph separators) become spaces and it is cut to
// MaxAuditSummary runes. Private-use characters stay: they neither break the line nor reorder
// it, and the pseudo-locale marks arguments with them (i18n.ArgStart), which its tests read. A later call replaces an earlier one. On a request that isn't audited
// (Get, Query, a test without the dashboard) it does nothing.
func SetAuditSummary(r *http.Request, s string) {
	slot, ok := r.Context().Value(auditKey{}).(*auditSlot)
	if !ok {
		return
	}
	s = strings.Map(func(c rune) rune {
		// Controls, format characters (bidi overrides, zero-width), line and paragraph
		// separators, and anything else unprintable but private-use would break the row's one line.
		if (!unicode.IsPrint(c) && !unicode.Is(unicode.Co, c)) || unicode.In(c, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return c
	}, s)
	if rs := []rune(s); len(rs) > MaxAuditSummary {
		s = string(rs[:MaxAuditSummary])
	}
	slot.mu.Lock()
	slot.summary = s
	slot.mu.Unlock()
}

// WithAuditSlot returns ctx with an empty audit summary slot, and a function reading what
// SetAuditSummary put there. The dashboard gives one to every audited request.
func WithAuditSlot(ctx context.Context) (context.Context, func() string) {
	slot := &auditSlot{}
	return context.WithValue(ctx, auditKey{}, slot), func() string {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		return slot.summary
	}
}
