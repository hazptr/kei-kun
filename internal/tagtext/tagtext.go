// Package tagtext is how other features answer with the server's tags (ADR 0023, amendment
// autoresp-tag): the tags module implements Source on its index in memory, cmd/kei-kun hands it to
// the features that read it, and Off in its place while the tags module isn't built. No table, no
// settings, no feature imported.
package tagtext

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// State is whether tags can be read.
type State int

// The states of a Source.
const (
	StateOff     State = iota // the tags module isn't built: it is Off, or its settings are invalid
	StateLoading              // no tag read from the database yet
	StateReady
)

// Tag is a tag as other features show it.
type Tag struct {
	ID   int64
	Name string // the primary name
}

// Caller is the member a tag answers, as its placeholders show them.
type Caller struct {
	Name    string // {user}, not escaped
	Mention string // {mention}
	Channel string // {channel}
	Avatar  string // {avatar}, a link
}

// Answer is what a tag shows a caller who gave no arguments.
type Answer struct {
	Content string // at most Discord's 2000 UTF-16 units; "" for an embed alone
	Embed   *discord.Embed
	// Mentions is set when the content holds the caller's mention through {mention}.
	Mentions bool
	// Template is the content with every placeholder filled but {user}: a link in Content that it
	// lacks came with the caller's name.
	Template string
}

// Source reads the tags. Every method answers from memory and is safe for concurrent use; without
// StateReady there is no tag.
type Source interface {
	State() State
	// Tag is tag id; false without one.
	Tag(id int64) (Tag, bool)
	// Named is the tag with name or alias name, whatever its case; false without one.
	Named(name string) (Tag, bool)
	// Tags is every tag by name.
	Tags() []Tag
	// Answer is what tag id shows c, whoever may call it; false without one. It counts no use.
	Answer(id int64, c Caller) (Answer, bool)
	// MayUse reports whether the dashboard's viewer v may use tag id, and so see it; false without
	// one.
	MayUse(v webapi.Viewer, id int64) bool
}

// Off is the Source without a tags module.
type Off struct{}

var _ Source = Off{}

// State implements Source.
func (Off) State() State { return StateOff }

// Tag implements Source.
func (Off) Tag(int64) (Tag, bool) { return Tag{}, false }

// Named implements Source.
func (Off) Named(string) (Tag, bool) { return Tag{}, false }

// Tags implements Source.
func (Off) Tags() []Tag { return nil }

// Answer implements Source.
func (Off) Answer(int64, Caller) (Answer, bool) { return Answer{}, false }

// MayUse implements Source.
func (Off) MayUse(webapi.Viewer, int64) bool { return false }
