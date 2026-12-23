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

// child is c read as a call of two words: its name and the word after it joined with "-" ("!rule 10"
// is rule-10), then the rest. User mentions before that word are passed over and stay in the
// arguments ("!rule @user 10"). ok is false without a word, or with one too long for a name.
func (c call) child() (call, bool) {
	var mentions, word string
	rest := c.args
	for {
		word, rest = cutWord(rest)
		if !mentionWord.MatchString(word) {
			break
		}
		mentions += word + " "
	}
	word = norm.NFC.String(word)
	if word == "" || utf8.RuneCountInString(c.name)+1+utf8.RuneCountInString(word) > MaxName {
		return call{}, false
	}
	return call{name: c.name + "-" + word, args: strings.TrimSpace(mentions + rest)}, true
}

// cutWord is s's first word and what follows it, trimmed; s starts with no white space.
func cutWord(s string) (word, rest string) {
	end := strings.IndexFunc(s, unicode.IsSpace)
	if end < 0 {
		return s, ""
	}
	return s[:end], strings.TrimSpace(s[end:])
}

// called is the tag dm calls after one of prefixes, with the call's arguments: the tag its first word
// names or, when that is one and the first two words name another (call.child), that one. A tag
// dm's author may not use counts as an unknown name, so a shorter prefix may still find one. A
// message that starts with none of the prefixes, or with no tag after them, allocates nothing (but
// for a word in capitals, folded to look it up).
func (m *Module) called(ctx context.Context, dm *discord.Message, prefixes []string) (*entry, string, bool) {
	var u *user
	snap := m.index.get()
	// find is the tag called name if dm's author may use it.
	find := func(name string) (*entry, bool) {
		t, ok := snap.lookup(name)
		if !ok {
			return nil, false
		}
		if u == nil {
			u = m.userOf(dm.Author.ID, dm.Member)
		}
		if !u.may(t) {
			m.log.DebugContext(ctx, "tag call not allowed", slog.String("tag", t.name),
				slog.Uint64("channel", uint64(dm.ChannelID)), slog.Uint64("user", uint64(dm.Author.ID)))
			return nil, false
		}
		return t, true
	}
	for _, p := range prefixes {
		c, ok := parseCall(dm.Content, p)
		if !ok {
			continue
		}
		t, ok := find(c.name)
		if !ok {
			continue
		}
		if two, ok := c.child(); ok {
			if sub, ok := find(two.name); ok {
				return sub, two.args, true
			}
		}
		return t, c.args, true
	}
	return nil, "", false
}
