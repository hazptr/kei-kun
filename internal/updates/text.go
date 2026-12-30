package updates

import (
	"slices"
	"time"
	"uuid"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/reply"
)

// about is an extension or a typed name an update is about.
type about struct {
	pkg     string // "": a typed name
	name    string
	version string // the last one every repository listed; "": none yet
}

// fields are what staff write of an update.
type fields struct {
	title, text, short string
	publish            bool
	names              []about // the extensions, then the typed names
}

// extensions are the first n extensions f is about.
func (f *fields) extensions(n int) []about {
	var out []about
	for _, a := range f.names {
		if a.pkg != "" && len(out) < n {
			out = append(out, a)
		}
	}
	return out
}

// equal reports whether f and g say the same; an extension's name and version aren't staff's.
func (f *fields) equal(g *fields) bool {
	return f.title == g.title && f.text == g.text && f.short == g.short && f.publish == g.publish &&
		slices.EqualFunc(f.names, g.names, func(a, b about) bool { return a.pkg == b.pkg && (a.pkg != "" || a.name == b.name) })
}

// update is one update as stored: what should be, and what is.
type update struct {
	fields
	id    uuid.UUID
	state State
	// createdBy wrote it, editedBy changed it last, endedBy ended it last; 0 for nobody, with a zero time.
	createdBy, editedBy, endedBy           snowflake.ID
	createdAt, editedAt, postedAt, endedAt time.Time
	// updatedAt is when staff last changed anything: the editor's version.
	updatedAt time.Time
	post      post
}

// post is what is in Discord of an update.
type post struct {
	channel snowflake.ID // 0: no post
	message snowflake.ID // 0 with a channel: not confirmed
	sent    string       // the text as last sent; "" of a confirmed one: an edit had no answer
	attempt uuid.UUID    // what its nonce is made of
	triedAt time.Time    // where the look for one that isn't confirmed starts
	// published: nil when it isn't to be published, else whether it was.
	published *bool
}

// status is u's state with what became of its post.
func (u *update) status() Status {
	there := u.post.channel != 0
	switch {
	case u.state == StateDraft:
		return StatusDraft
	case u.state == StateEnded && there:
		return StatusRemoving
	case u.state == StateEnded:
		return StatusEnded
	case !there:
		return StatusGone
	case u.post.message == 0:
		return StatusNotConfirmed
	}
	return StatusUp
}

// unpublished reports whether u's post waits to be published.
func (u *update) unpublished() bool {
	return u.status() == StatusUp && u.post.published != nil && !*u.post.published
}

// published reports whether u's post was sent to following servers.
func (u *update) published() bool { return u.post.published != nil && *u.post.published }

// date is what the last line says: when u was posted, or its texts were changed since.
func (u *update) date() time.Time {
	if u.editedAt.After(u.postedAt) {
		return u.editedAt
	}
	return u.postedAt
}

const (
	// nameRoom and versionRoom are what an extension's name and version take at most in the last line, in
	// UTF-16 code units. The version's are kept free, so that a longer one always fits.
	nameRoom    = 60
	versionRoom = 20
	// wordRoom is kept free for the last line's word, which follows the server's language.
	wordRoom = 24

	heading  = "## "
	lineMark = "\n-# "
	dot      = " · "
)

func shownName(name string) string { return discordfmt.Cut(name, nameRoom, discordfmt.Inline) }

// shown is an extension in the last line; "" while its repositories never agreed on a version.
func shown(name, version string) string {
	if version == "" {
		return ""
	}
	return shownName(name) + " " + discordfmt.Cut(version, versionRoom, discordfmt.Inline)
}

// shownWord is the last line's first word.
func shownWord(word string) string { return discordfmt.Cut(word, wordRoom, discordfmt.Inline) }

// roomOf is what an extension named name takes of a post at most.
func roomOf(name string) int {
	return discordfmt.Units(dot) + discordfmt.Units(shownName(name)) + 1 + versionRoom
}

// frameRoom is what a post has besides its title, its text and the extensions of its last line.
func frameRoom() int {
	return len(heading) + 1 + len(lineMark) + wordRoom + 1 + discordfmt.Units(discordfmt.Date(time.Unix(1e9, 0)))
}

// room is what f takes of a post at most, whatever versions come.
func (f *fields) room() int {
	n := frameRoom() + discordfmt.Units(f.title) + discordfmt.Units(f.text)
	for _, a := range f.extensions(MaxShown) {
		n += roomOf(a.name)
	}
	return n
}

// keepNames gives the extensions of f's last line back the names had has, while the post is too long.
func (f *fields) keepNames(had []about) {
	for i := range f.names[:min(len(f.names), MaxShown)] {
		if f.room() <= MaxPost {
			return
		}
		a := &f.names[i]
		j := slices.IndexFunc(had, func(h about) bool { return h.pkg != "" && h.pkg == a.pkg })
		if j >= 0 && roomOf(had[j].name) < roomOf(a.name) {
			a.name = had[j].name
		}
	}
}

// body is u's post. word is the last line's first word.
func (u *update) body(word string) string {
	head := heading + u.title + "\n" + u.text
	line := lineMark + shownWord(word) + " " + discordfmt.Date(u.date())
	for _, a := range u.extensions(MaxShown) {
		if s := shown(a.name, a.version); s != "" {
			line += dot + s
		}
	}
	return head + line
}

// message is content as a post.
func message(content string) reply.Body { return reply.Body{Content: content} }

// agreed is the version all of listings have; "" when they differ or there are none.
func agreed(listings []extindex.Listing) string {
	if len(listings) == 0 {
		return ""
	}
	v := listings[0].Version
	if slices.ContainsFunc(listings, func(l extindex.Listing) bool { return l.Version != v }) {
		return ""
	}
	return v
}
