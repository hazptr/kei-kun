package shadowlog

import (
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Kind is what an entry's feature would have done: a stable code, stored.
type Kind string

// The kinds.
const (
	KindTag          Kind = "tag"
	KindAutoResponse Kind = "auto_response"
	KindSticky       Kind = "sticky"
	KindWelcome      Kind = "welcome"
	KindAnnouncement Kind = "announcement"
	KindLevelUp      Kind = "level_up"
	KindRoles        Kind = "roles"
	KindReference    Kind = "reference"
	KindHint         Kind = "hint"
	KindFixed        Kind = "fixed"
	KindBan          Kind = "ban"
	KindSoftban      Kind = "softban"
	KindTimeout      Kind = "timeout"
	KindDelete       Kind = "delete"
	KindNoticePost   Kind = "notice_post"
	KindNoticeEdit   Kind = "notice_edit"
	KindNoticeDelete Kind = "notice_delete"
	KindStarboard    Kind = "starboard"
)

// kindLabels are the kinds' names.
func kindLabels() map[Kind]core.Msg {
	return map[Kind]core.Msg{
		KindTag:          msgKindTag(),
		KindAutoResponse: msgKindAutoResponse(),
		KindSticky:       msgKindSticky(),
		KindWelcome:      msgKindWelcome(),
		KindAnnouncement: msgKindAnnouncement(),
		KindLevelUp:      msgKindLevelUp(),
		KindRoles:        msgKindRoles(),
		KindReference:    msgKindReference(),
		KindHint:         msgKindHint(),
		KindFixed:        msgKindFixed(),
		KindBan:          msgKindBan(),
		KindSoftban:      msgKindSoftban(),
		KindTimeout:      msgKindTimeout(),
		KindDelete:       msgKindDelete(),
		KindNoticePost:   msgKindNoticePost(),
		KindNoticeEdit:   msgKindNoticeEdit(),
		KindNoticeDelete: msgKindNoticeDelete(),
		KindStarboard:    msgKindStarboard(),
	}
}

// label is k's name; one this build doesn't know reads as its code.
func (k Kind) label() core.Msg {
	if m, ok := kindLabels()[k]; ok {
		return m
	}
	return core.Literal(string(k))
}

// What an entry keeps at most: the runes of each text, and of each list the first few.
const (
	maxText = 300
	maxName = 100
	maxList = 25
	maxURL  = 300
)

// Entry is what a feature would have done.
type Entry struct {
	Kind Kind
	// Channel is where; 0 for something about no channel.
	Channel snowflake.ID
	// Message is the member's message that led to it, Content its text; 0 and "" for none.
	Message snowflake.ID
	Content string
	// Users are that message's author, or whom the action is about.
	Users  []snowflake.ID
	Detail Detail
}

// row is an entry as it waits and is stored.
type row struct {
	N             int       `json:"n"`
	Module        string    `json:"module"`
	Kind          Kind      `json:"kind"`
	At            time.Time `json:"at"`
	Channel       *int64    `json:"channel_id"`
	Place         *int64    `json:"place_id"`
	PrivateThread bool      `json:"private_thread"`
	Message       *int64    `json:"message_id"`
	Users         []int64   `json:"user_ids"`
	Content       string    `json:"content"`
	Detail        Detail    `json:"detail"`
}

// clean is s as Postgres takes it, cut to n runes.
func clean(s string, n int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
	return strings.TrimSpace(discordfmt.Truncate(s, n))
}

// first is a copy of the first maxList of s.
func first[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return append([]T(nil), s[:min(len(s), maxList)]...)
}

// bounded is d within what an entry keeps. private leaves the texts out: they are the member's
// message, or an answer that may repeat it.
func (d Detail) bounded(private bool) Detail {
	d.Name, d.Text, d.Duration = clean(d.Name, maxName), clean(d.Text, maxText), clean(d.Duration, maxName)
	d.Links, d.Add, d.Remove, d.Levels = first(d.Links), first(d.Add), first(d.Remove), first(d.Levels)
	for i := range d.Links {
		l := &d.Links[i]
		l.Text = clean(l.Text, maxName)
		if len(l.URL) > maxURL {
			l.URL = ""
		}
	}
	d.Private = private
	if private {
		d.Text = ""
	}
	return d
}
