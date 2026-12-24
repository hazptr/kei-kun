package tags

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/reply"
)

// child is c read as a call of two words: its name and the word after it joined with "-" ("!rule 10"
// is rule-10), then the rest. User mentions before that word are passed over and stay in the
// arguments ("!rule @user 10"). ok is false without a word, or with one too long for a name.
func child(c reply.Call) (reply.Call, bool) {
	var mentions, word string
	rest := c.Args
	for {
		word, rest = reply.CutWord(rest)
		if !mentionWord.MatchString(word) {
			break
		}
		mentions += word + " "
	}
	word = norm.NFC.String(word)
	if word == "" || utf8.RuneCountInString(c.Name)+1+utf8.RuneCountInString(word) > MaxName {
		return reply.Call{}, false
	}
	return reply.Call{Name: c.Name + "-" + word, Args: strings.TrimSpace(mentions + rest)}, true
}

// taken reports whether name, as typed, is one of Deps.Taken.
func (m *Module) taken(name string) bool {
	return m.reserved != nil && slices.ContainsFunc(m.reserved(), func(t string) bool { return reply.FoldName(t) == foldKey(name) })
}

// clashes are the names of Deps.Taken that a tag has too, which the prefix form no longer posts.
func (m *Module) clashes(snap *snapshot) []core.Problem {
	if m.reserved == nil {
		return nil
	}
	var out []core.Problem
	for _, name := range m.reserved() {
		if _, ok := snap.lookup(norm.NFC.String(name)); ok {
			out = append(out, core.Problem{State: core.StateDegraded, Text: msgHealthTaken(name), Fix: m.takenFix})
		}
	}
	return out
}

// called is the tag dm calls after one of prefixes, with the call's arguments: the tag its first word
// names or, when that is one and the first two words name another (child), that one. A tag
// dm's author may not use, and one under a name of Deps.Taken, counts as an unknown name, so a
// shorter prefix may still find one. A message that starts with none of the prefixes, or with no tag
// after them, allocates nothing (but for a word in capitals, folded to look it up).
func (m *Module) called(ctx context.Context, dm *discord.Message, prefixes []string) (*entry, string, bool) {
	var u *user
	snap := m.index.get()
	// find is the tag called name if dm's author may use it.
	find := func(name string) (*entry, bool) {
		t, ok := snap.lookup(name)
		if !ok || m.taken(name) {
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
		c, ok := reply.ParseCall(dm.Content, p)
		if !ok {
			continue
		}
		t, ok := find(c.Name)
		if !ok {
			continue
		}
		if two, ok := child(c); ok {
			if sub, ok := find(two.Name); ok {
				return sub, two.Args, true
			}
		}
		return t, c.Args, true
	}
	return nil, "", false
}
