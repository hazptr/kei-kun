package antispam

import (
	"fmt"
	"hash/maphash"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/msgtext"
)

// Action is what anti-spam does to a member.
type Action string

// Actions anti-spam can take; ActionNone means it takes none.
const (
	ActionNone    Action = ""
	ActionBan     Action = "ban"
	ActionSoftban Action = "softban"
	ActionTimeout Action = "timeout"
)

// Author describes who sent a message, as far as anti-spam cares.
type Author struct {
	Bot    bool // bot account or webhook
	System bool // Discord system message
	Exempt bool // the owner, an Administrator, or in antispam.exempt (Staff by default)
}

// Skipped reports whether anti-spam must never act on this author.
func (a Author) Skipped() bool { return a.Bot || a.System || a.Exempt }

// HoneypotDecision returns the action for a message in channelID, or ActionNone.
func HoneypotDecision(honeypotChannel, channelID snowflake.ID, author Author, action Action) Action {
	if honeypotChannel == 0 || channelID != honeypotChannel || author.Skipped() {
		return ActionNone
	}
	return action
}

// maxTextRunes is the most normalised runes a text key carries. Normalising stops there, so a
// long text that NFKC expands (U+FDFA becomes 18 runes) costs no more than a short one.
const maxTextRunes = 1024

// normalize folds s so trivially varied copies compare equal: NFKC, lower case, no
// invisible characters, white space and blank-looking characters collapsed. It stops before passing maxTextRunes runes,
// text being the output of the whole normalisation segments up to there, and cut whether it did; rest is where the
// rest of s begins: at the start of the normalisation segment that would have overflowed. That segment
// is in the rest only, its partial output dropped from text, so the key is exact. Trailing
// whitespace and invisible characters past maxTextRunes are dropped as usual and cut nothing.
func normalize(s string) (text string, cut bool, rest string) {
	var (
		it    norm.Iter
		b     strings.Builder
		n     int
		space bool
		start = -1 // where the current segment's input begins
		kept  int  // text's length before the current segment
	)
	b.Grow(min(len(s), 4*maxTextRunes))
	it.InitString(norm.NFKC, s)
	for !it.Done() {
		// One segment's output can come in several pieces (U+FDFA's 18 runes), all at one input
		// position: the segment starts when the position moves.
		if pos := it.Pos(); pos != start {
			start, kept = pos, b.Len()
		}
		for _, r := range string(it.Next()) {
			switch {
			case msgtext.Blank(r): // before the invisible ones: Hangul fillers are among those too
				space = true
				continue
			case unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
				continue // zero-width joiners, directional marks, ...
			}
			sep, need := space && n > 0, 1
			if sep {
				need = 2
			}
			if n+need > maxTextRunes {
				return b.String()[:kept], true, s[start:]
			}
			if sep {
				b.WriteByte(' ')
				n++
			}
			space = false
			b.WriteRune(unicode.ToLower(r))
			n++
		}
	}
	return b.String(), false, ""
}

// oneCharacter matches what counts as one character though it is longer in Discord's code: a channel
// (<#id>) or command (</name:id>) mention, and an emoji: a server's (<:name:id>), a flag, a keycap, or
// a symbol with its variation selectors, skin tones and what zero-width joiners add to it.
var oneCharacter = regexp.MustCompile(`<a?:\w{2,32}:\d{17,20}>|<#\d{17,20}>|` +
	`</` + commandName + `(?: ` + commandName + `){0,2}:\d{17,20}>|` +
	`[\x{1F1E6}-\x{1F1FF}]{2}|[0-9#*]\x{FE0F}?\x{20E3}|` +
	`[\p{S}\x{203C}\x{2049}\x{2139}\x{3030}][\x{FE0F}\x{1F3FB}-\x{1F3FF}]*(?:\x{200D}\p{S}[\x{FE0F}\x{1F3FB}-\x{1F3FF}]*)*`)

// commandName matches a word a command can have as its name: Discord shows any text written as a
// command mention, so another one is a text like any.
const commandName = `[-_'\p{L}\p{N}\p{Devanagari}\p{Thai}]{1,32}`

// longEnough reports whether content is at least minTextLen characters long once normalised, each
// oneCharacter counting as one. A user or role mention keeps its length: it notifies someone.
func longEnough(content string, minTextLen int) bool {
	t, cut, _ := normalize(oneCharacter.ReplaceAllLiteralString(content, "x"))
	return cut || t != "" && utf8.RuneCountInString(t) >= minTextLen
}

// textKey returns the text key of content, if it is longEnough: its normalised text, or, for a
// text cut at maxTextRunes, the normalised prefix and a hash of the raw rest. Past the cut,
// copies match only if byte-identical.
func textKey(content string, minTextLen int) (string, bool) {
	if !longEnough(content, minTextLen) {
		return "", false
	}
	t, cut, rest := normalize(content)
	if cut {
		return "text:" + t + ":" + strconv.FormatUint(fnv64a(rest), 16), true
	}
	return "text:" + t, true
}

// fnv64a is the 64-bit FNV-1a hash of s. It needs no seed, so a text's key is the same in every
// detector; a crafted collision would only merge one member's own texts, which helps no one.
func fnv64a(s string) uint64 {
	const (
		offset = 14695981039346656037
		prime  = 1099511628211
	)
	h := uint64(offset)
	for i := range len(s) {
		h ^= uint64(s[i])
		h *= prime
	}
	return h
}

// AttachmentInfo is what identifies an uploaded file without downloading it.
type AttachmentInfo struct {
	Size        int
	Width       int
	Height      int
	ContentType string
	Filename    string
	// Placeholder is Discord's thumbhash of an image; identical uploads share it.
	Placeholder string
}

// Key returns a fingerprint shared by byte-identical uploads.
func (a AttachmentInfo) Key() string {
	if a.Placeholder != "" {
		return fmt.Sprintf("img:%d:%dx%d:%s", a.Size, a.Width, a.Height, a.Placeholder)
	}
	return fmt.Sprintf("file:%d:%s:%s", a.Size, a.ContentType, strings.ToLower(a.Filename))
}

// MessageKeys returns the duplicate-detection keys of a message: its normalised text (when
// longEnough) and one key per attachment.
func MessageKeys(content string, attachments []AttachmentInfo, minTextLen int) []string {
	var keys []string
	if k, ok := textKey(content, minTextLen); ok {
		keys = append(keys, k)
	}
	for _, a := range attachments {
		k := a.Key()
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// DupConfig tunes the duplicate detector: a run triggers at Channels or at Copies, whichever
// comes first.
type DupConfig struct {
	Channels int           // distinct channels needed to trigger
	Copies   int           // messages needed to trigger, in any channels; not for cards
	Window   time.Duration // how far back copies count
}

// Post is one observed message.
type Post struct {
	UserID    snowflake.ID
	ChannelID snowflake.ID
	MessageID snowflake.ID
	Keys      []string
	At        time.Time
	Joined    *time.Time // when the user joined; nil if unknown
}

// MessageRef points at a message to delete.
type MessageRef struct {
	ChannelID snowflake.ID
	MessageID snowflake.ID
}

// Verdict is the answer for one post: the detector's, or recent's Ban.
type Verdict struct {
	Ban       *honeypotBan // the ban that was to delete the post; nil for none
	Triggered bool
	Key       string
	Channels  []snowflake.ID
	Messages  []MessageRef
}

// dupMaxPosts is the most posts a Detector holds. At ~1.2 posts a second (100 000 messages a
// day) that is a day's worth; under a raid of 3000 posts a second it still spans ~33 s.
const dupMaxPosts = 100_000

// Detector finds the same content posted by one user in several channels, or several times in any,
// within a window.
// It holds at most dupMaxPosts posts, each key as a 64-bit hash; past that it forgets the
// oldest post whoever sent it, counting those still inside the window (takeEvicted).
// It is safe for concurrent use; time comes from the posts, so tests are deterministic.
type Detector struct {
	cfg  DupConfig
	hash func(string) uint64 // maphash with the detector's seed; tests stub it

	mu      sync.Mutex
	recent  map[snowflake.ID][]post // per user, in arrival order
	order   ring[postSlot]          // every post in arrival order; the only removal path
	seq     uint64
	posts   int           // in recent
	evicted int           // posts forgotten inside the window since the last takeEvicted
	kept    time.Duration // the age of the oldest post kept, at the last eviction
}

// post is one observed message as the detector holds it.
type post struct {
	seq     uint64
	at      int64 // Unix nanoseconds
	channel snowflake.ID
	message snowflake.ID
	keys    []uint64 // none for a message that can't be a copy, held for a honeypot ban (messages)
}

// postSlot is a post's place in arrival order: its user and seq. A slot whose post is gone
// (cleared by a trigger) is skipped when it reaches the head.
type postSlot struct {
	user snowflake.ID
	seq  uint64
}

// NewDetector returns a Detector.
func NewDetector(cfg DupConfig) *Detector {
	seed := maphash.MakeSeed()
	return &Detector{
		cfg:    cfg,
		hash:   func(s string) uint64 { return maphash.String(seed, s) },
		recent: map[snowflake.ID][]post{},
		order:  newRing[postSlot](dupMaxPosts),
	}
}

// Observe records p and reports whether it completes a duplicate run. On a trigger the user's
// history is cleared so the same run doesn't trigger again.
func (d *Detector) Observe(p Post) Verdict {
	if d.cfg.Channels < 1 || d.cfg.Copies < 1 {
		return Verdict{}
	}
	hashes := make([]uint64, len(p.Keys))
	for i, k := range p.Keys {
		hashes[i] = d.hash(k)
	}
	at := p.At.UnixNano()
	cutoff := at - int64(d.cfg.Window)

	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire(cutoff)
	if d.order.full() {
		d.evict(at)
	}
	d.seq++
	posts := d.recent[p.UserID]
	posts = append(posts, post{
		seq: d.seq, at: at, channel: p.ChannelID, message: p.MessageID, keys: hashes,
	})
	d.recent[p.UserID] = posts
	d.order.push(postSlot{user: p.UserID, seq: d.seq})
	d.posts++

	for i, h := range hashes {
		channels, msgs := copiesOf(posts, h, cutoff)
		// A card's words are its app's: a game answering the same again and again in one channel isn't spam.
		byCopies := !strings.HasPrefix(p.Keys[i], cardPrefix) && len(msgs) >= d.cfg.Copies
		if len(channels) >= d.cfg.Channels || byCopies {
			delete(d.recent, p.UserID)
			d.posts -= len(posts)
			return Verdict{Triggered: true, Key: p.Keys[i], Channels: channels, Messages: msgs}
		}
	}
	return Verdict{}
}

// head returns the post at the head of the arrival order, false if it is gone. d.mu must be
// held and the order not empty. A user's posts are in arrival order and every one has a slot,
// so the head's post, if still held, is its user's first.
func (d *Detector) head() (post, bool) {
	s := d.order.front()
	if posts := d.recent[s.user]; len(posts) > 0 && posts[0].seq == s.seq {
		return posts[0], true
	}
	return post{}, false
}

// popHead removes the head slot and its post if still held, deleting the user's entry when
// that empties it. d.mu must be held and the order not empty.
func (d *Detector) popHead() {
	s := d.order.front()
	d.order.pop()
	posts := d.recent[s.user]
	if len(posts) == 0 || posts[0].seq != s.seq {
		return
	}
	d.posts--
	if len(posts) == 1 {
		delete(d.recent, s.user)
		return
	}
	posts[0] = post{}
	d.recent[s.user] = posts[1:]
}

// expire pops head slots whose post is gone or older than cutoff. A post that arrived out of
// order and is older than the window waits behind a younger head; copiesOf ignores it.
func (d *Detector) expire(cutoff int64) {
	for d.order.len() > 0 {
		if q, ok := d.head(); ok && q.at >= cutoff {
			return
		}
		d.popHead()
	}
}

// evict makes room for one post at the bound: it pops the head, the oldest post whoever sent
// it, then skips gone slots so the head is the oldest post kept. Called right after expire, so
// the head is a post inside the window: it counts.
func (d *Detector) evict(at int64) {
	d.popHead()
	d.evicted++
	for d.order.len() > 0 {
		if q, ok := d.head(); ok {
			d.kept = time.Duration(max(at-q.at, 0)) // out-of-order stamps can make it negative
			return
		}
		d.popHead()
	}
	d.kept = 0
}

// takeEvicted returns the posts forgotten inside the window since the last call, and the age of
// the oldest post kept at the last one.
func (d *Detector) takeEvicted() (n int, kept time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n, d.evicted = d.evicted, 0
	return n, d.kept
}

// messages returns the posts d holds of user, in arrival order.
func (d *Detector) messages(user snowflake.ID) []MessageRef {
	d.mu.Lock()
	defer d.mu.Unlock()
	posts := d.recent[user]
	out := make([]MessageRef, len(posts))
	for i := range posts {
		out[i] = MessageRef{ChannelID: posts[i].channel, MessageID: posts[i].message}
	}
	return out
}

// tracked returns how many posts d holds.
func (d *Detector) tracked() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.posts
}

// copiesOf returns the distinct channels and messages among posts at or after cutoff that
// carry key, in order.
func copiesOf(posts []post, key uint64, cutoff int64) ([]snowflake.ID, []MessageRef) {
	var (
		channels []snowflake.ID
		msgs     []MessageRef
	)
	for i := range posts {
		q := &posts[i]
		if q.at < cutoff || !slices.Contains(q.keys, key) {
			continue
		}
		if !slices.Contains(channels, q.channel) {
			channels = append(channels, q.channel)
		}
		ref := MessageRef{ChannelID: q.channel, MessageID: q.message}
		if !slices.Contains(msgs, ref) {
			msgs = append(msgs, ref)
		}
	}
	return channels, msgs
}
