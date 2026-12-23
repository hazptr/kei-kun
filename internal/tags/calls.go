package tags

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/unicode/norm"
)

// prefixes are the prefixes of one value of the setting, split once per value: the step reads them
// for every message. Safe for concurrent use.
type prefixes struct{ cur atomic.Pointer[prefixSplit] }

// prefixSplit is a value of the prefix setting and its prefixes, the longest first, so of two that
// both start a message ("!" and "!!") the longer is tried first.
type prefixSplit struct {
	setting string
	list    []string
}

// of returns setting's prefixes, the longest first; none for "" (the prefix form off).
func (p *prefixes) of(setting string) []string {
	if cur := p.cur.Load(); cur != nil && cur.setting == setting {
		return cur.list
	}
	next := &prefixSplit{setting: setting, list: strings.Fields(setting)}
	slices.SortStableFunc(next.list, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	p.cur.Store(next)
	return next.list
}

// call is a tag call parsed from a message: the name as typed (cleaned) and the text after it.
type call struct {
	name, args string
}

// parseCall reads a tag call from a message's content: the prefix, then at once the name up to
// the first white space, then the arguments, trimmed. ok is false for a message that isn't one.
func parseCall(content, prefix string) (call, bool) {
	if !strings.HasPrefix(content, prefix) {
		return call{}, false
	}
	rest := content[len(prefix):]
	end := strings.IndexFunc(rest, unicode.IsSpace)
	if end == 0 || rest == "" {
		return call{}, false
	}
	name, args := rest, ""
	if end > 0 {
		name, args = rest[:end], strings.TrimSpace(rest[end:])
	}
	name = norm.NFC.String(name)
	if utf8.RuneCountInString(name) > MaxName {
		return call{}, false
	}
	return call{name: name, args: args}, true
}

// called is the tag dm calls after one of prefixes, with the call's arguments. A tag dm's author may
// not use counts as an unknown name, so a shorter prefix may still find one. A message that starts
// with none of the prefixes allocates nothing.
func (m *Module) called(ctx context.Context, dm *discord.Message, prefixes []string) (*entry, string, bool) {
	var u *user
	for _, p := range prefixes {
		c, ok := parseCall(dm.Content, p)
		if !ok {
			continue
		}
		t, ok := m.index.get().lookup(c.name)
		if !ok {
			continue
		}
		if u == nil {
			u = m.userOf(dm.Author.ID, dm.Member)
		}
		if u.may(t) {
			return t, c.args, true
		}
		m.log.DebugContext(ctx, "tag call not allowed", slog.String("tag", t.name),
			slog.Uint64("channel", uint64(dm.ChannelID)), slog.Uint64("user", uint64(dm.Author.ID)))
	}
	return nil, "", false
}
