// Package logpost posts to log channels on behalf of every feature.
//
// Features hand it a Post with Enqueue and return; posting happens later, on logpost's own
// senders, one per channel, so a busy log channel (Discord serialises each channel's bucket)
// never holds up a module. Each channel has a FIFO of up to 1000 posts and 16 MiB (the posts'
// approximate size, files included); consecutive posts that are embeds only are coalesced into
// messages of up to 10 embeds. An edit of a message sent earlier (EnqueueEdit) waits in the same
// queue, so it follows the posts queued before it.
// A message whose send failed for the moment is sent once more; no message is sent while Discord's rate
// limit for the whole bot holds (HoldBy). Failures are logged and counted here, not returned.
//
// A post with First set (a notice of dropped protected work, ADR 0014 G5 and G17) jumps the
// queue: it waits ahead of the channel's other posts, behind the message being sent and earlier
// First posts, is never coalesced, and is admitted past the count and byte bounds, up to
// maxFirst waiting per channel, each text only and at most maxFirstBytes. Only drop-notice
// code sets it (a test holds the list).
//
// The Poster is a module: its job gives the senders their context, and its health shows what is
// queued, sent, failed and dropped. It keeps accepting posts after that job's context ends,
// because modules still post while the host drains them; Close, called after the host has shut
// down, sends what is left.
package logpost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
)

const (
	// maxEmbeds is how many embeds Discord accepts in one message.
	maxEmbeds = 10
	// maxEmbedChars is Discord's limit on the text of all embeds of one message together.
	// Coalescing stays under it; a single post is sent as it is.
	maxEmbedChars = 6000
	// maxQueue is how many posts wait per channel; more are dropped.
	maxQueue = 1000
	// maxFirst is how many First posts wait per channel, past maxQueue and maxQueueBytes; more
	// are dropped ("first lane full").
	maxFirst = 4
	// maxAlone is how many posts may wait in a channel while one that MayShare still gets a message
	// of its own.
	maxAlone = 10
	// maxFirstBytes is the most a First post may hold by its approximate size (Post.size), so
	// the lane past the bounds holds at most maxFirst × maxFirstBytes per channel: room for one
	// message of embeds at Discord's 6000 characters, at up to 4 bytes each.
	maxFirstBytes = 32 << 10
	// maxQueueBytes is how much the posts waiting in one channel may hold together, by their
	// approximate size (Post.size); a post that would go past it is dropped, unless the queue is
	// empty. The message a sender has taken is no longer waiting, so a channel holds at most this
	// plus the one in flight. It bounds the memory of posts with files (bulk-delete transcripts), which the count
	// alone does not.
	maxQueueBytes = 16 << 20
	// postOverhead and embedOverhead stand for a queued post's and embed's own memory (struct,
	// slices, pointers) on top of their text.
	postOverhead  = 256
	embedOverhead = 256
	// unknownFileSize is what a file whose reader doesn't report its length counts as.
	unknownFileSize = 1 << 20
	// sendTimeout bounds each message, including the wait for the channel's rate limit.
	sendTimeout = 30 * time.Second
	// retryAfter is how long a message whose send failed for the moment waits before its second and
	// last try.
	retryAfter = 2 * time.Second
	warnEvery  = time.Minute
	// maxNonce is Discord's limit on a nonce's length.
	maxNonce = 25
	// failingFor is how long a channel whose latest message failed counts as failing: a channel
	// nothing is posted to any more has no later message to end it.
	failingFor = 24 * time.Hour
)

// Post is one log entry. Its embeds are split over as many messages as Discord's limit needs;
// content, files and mentions go with the first.
type Post struct {
	Content string
	Embeds  []discord.Embed
	Files   []*discord.File
	// AllowedMentions nil means the post pings nobody.
	AllowedMentions *discord.AllowedMentions
	// OnPosted, if set, gets the ID of the first message sent for this post.
	OnPosted func(ctx context.Context, messageID snowflake.ID)
	// MayShare lets a post with OnPosted share a message like one without it while more than
	// maxAlone posts wait in the channel, so that it holds up no other; if it does share one, OnPosted isn't called.
	MayShare bool
	// First queues the post ahead of the channel's waiting posts (behind the message being sent
	// and earlier First posts), never coalesced, past the queue's count and byte bounds, up to 4
	// waiting per channel; a fifth is dropped ("first lane full"), as is one with files ("first
	// post with files") or over 32 KiB ("first post too large"). Only for notices of dropped
	// protected work (ADR 0014 G5, G17): a test allows it in their files only.
	First bool

	edit *Edit // set for an edit queued by EnqueueEdit; the fields above are then unused
}

// Edit changes a message sent earlier in a log channel, such as a case's post after its reason
// changed.
type Edit struct {
	MessageID snowflake.ID
	// Update builds the change when the edit is sent rather than when it is queued, so when
	// several edits of one message are queued the last one sent shows the latest state,
	// whatever order they were queued in. An error skips the edit, counted as a failed message.
	Update func(ctx context.Context) (discord.MessageUpdate, error)
	// OnGone, if set, runs when Discord says the message no longer exists (deleted by hand).
	// That is logged, not counted as a failure: there is nothing left to edit.
	OnGone func(ctx context.Context)
}

func (p *Post) empty() bool {
	if p.edit != nil {
		return p.edit.MessageID == 0 || p.edit.Update == nil
	}
	return p.Content == "" && len(p.Embeds) == 0 && len(p.Files) == 0
}

// coalescable reports whether p may share a message with its neighbours: embeds only, no more
// than fit in one message, and nothing that needs its own message. busy: more than maxAlone wait.
func (p *Post) coalescable(busy bool) bool {
	return p.edit == nil && !p.First && p.Content == "" && len(p.Files) == 0 && p.AllowedMentions == nil &&
		(p.OnPosted == nil || busy && p.MayShare) &&
		len(p.Embeds) > 0 && len(p.Embeds) <= maxEmbeds
}

// size is the post's approximate size in memory, for the queue's byte budget: its text, its
// files (their readers' unread length), and a fixed overhead per post and per embed. An edit is
// built when it is sent, so it counts as the overhead only. Measured when queued, before any file
// is read.
func (p *Post) size() int {
	n := postOverhead
	if p.edit != nil {
		return n
	}
	n += len(p.Content)
	for i := range p.Embeds {
		n += embedOverhead + embedBytes(&p.Embeds[i])
	}
	for _, f := range p.Files {
		if f == nil {
			continue
		}
		n += len(f.Name) + len(f.Description) + fileBytes(f.Reader)
	}
	return n
}

// embedBytes counts the bytes of an embed's text and URLs.
func embedBytes(e *discord.Embed) int {
	n := len(e.Title) + len(e.Description) + len(e.URL)
	for _, f := range e.Fields {
		n += len(f.Name) + len(f.Value)
	}
	if e.Footer != nil {
		n += len(e.Footer.Text) + len(e.Footer.IconURL)
	}
	if e.Author != nil {
		n += len(e.Author.Name) + len(e.Author.URL) + len(e.Author.IconURL)
	}
	if e.Image != nil {
		n += len(e.Image.URL)
	}
	if e.Thumbnail != nil {
		n += len(e.Thumbnail.URL)
	}
	return n
}

// fileBytes is the unread length of a file's reader (strings and bytes readers, buffers), or
// unknownFileSize for a reader that doesn't say.
func fileBytes(r io.Reader) int {
	switch r := r.(type) {
	case nil:
		return 0
	case interface{ Len() int }:
		return r.Len()
	}
	return unknownFileSize
}

type sender interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	UpdateMessage(channelID, messageID snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// queued is a post waiting in a channel's queue, with its size as counted when it was queued
// and when that was.
type queued struct {
	post Post
	size int
	at   time.Time
}

// channel is one log channel's queue. Its First posts wait at the front, posts[:first].
type channel struct {
	failedAt   time.Time // when its latest message failed; zero: it went out
	posts      []queued
	bytes      int  // the queued posts' sizes together, First ones included
	first      int  // First posts waiting, at the front
	firstBytes int  // their sizes together
	sending    bool // a sender (or Flush) owns the queue
}

// GlobalLimit is Discord's rate limit for the whole bot (restlimit.Limiter).
type GlobalLimit interface {
	// Until is the pending reset, or the zero time once it has passed.
	Until() time.Time
}

// Poster posts log entries.
type Poster struct {
	rest   sender
	now    func() time.Time
	log    *slog.Logger
	global GlobalLimit           // nil: none is waited for
	logs   func() []snowflake.ID // the log channels as set now; nil: every channel posted to is one

	mu       sync.Mutex
	chans    map[snowflake.ID]*channel
	order    []snowflake.ID // channels in the order first used, for Flush
	closed   bool
	sent     int64 // messages
	failed   int64 // messages
	dropped  int64 // posts
	lastDrop time.Time
	dropWhy  string // reason of the latest drop
	// abandoned counts posts taken for sending whose message failed because Close's deadline
	// cancelled the senders; Close reports them with the queued ones it discards.
	abandoned int
	warnedAt  time.Time
	unwarned  int64
	// dispatching is set once the dispatcher runs; stop cancels its context and the senders'.
	dispatching bool
	stop        context.CancelFunc
	wake        chan struct{} // tells the dispatcher to look at the queues again
	senders     sync.WaitGroup
}

var (
	_ core.Worker       = (*Poster)(nil)
	_ core.Reporter     = (*Poster)(nil)
	_ core.Permissioned = (*Poster)(nil)
)

// Permissions is what posting to log channels needs: seeing a channel and its history,
// sending, and a post's embeds and files.
const Permissions = discord.PermissionViewChannel | discord.PermissionReadMessageHistory |
	discord.PermissionSendMessages | discord.PermissionEmbedLinks | discord.PermissionAttachFiles

// New returns a Poster sending through r (the client's REST API); now is the clock.
func New(r sender, now func() time.Time, log *slog.Logger) *Poster {
	return &Poster{
		rest: r, now: now, log: log.With(slog.String("module", "logpost")),
		chans: make(map[snowflake.ID]*channel), wake: make(chan struct{}, 1),
	}
}

// HoldBy makes the senders wait while global's reset is pending, so a wait longer than a message's 30
// seconds costs no post. Call it before the first post.
func (p *Poster) HoldBy(global GlobalLimit) { p.global = global }

// LogChannels makes health report failures in the log channels as set now only: features post elsewhere
// too, and a channel no longer set gets no post that could end its failure. Call it before the first post.
func (p *Poster) LogChannels(now func() []snowflake.ID) { p.logs = now }

// hold waits until no global reset is pending, or ctx ends.
func (p *Poster) hold(ctx context.Context) {
	for p.global != nil {
		until := p.global.Until()
		if until.IsZero() || !sleep(ctx, max(until.Sub(p.now()), time.Millisecond)) {
			return
		}
	}
}

// sleep waits d and reports whether ctx was still going by then.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Name implements core.Module.
func (p *Poster) Name() string { return "logpost" }

// Permissions implements core.Permissioned.
func (*Poster) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker. The one job starts the dispatcher on its context, without the
// cancellation, and holds until shutdown; the dispatcher and senders outlive it, until Close.
func (p *Poster) Jobs() []core.Job {
	return []core.Job{{Name: "send", Run: p.run}}
}

func (p *Poster) run(ctx context.Context) error {
	p.startDispatch(context.WithoutCancel(ctx))
	<-ctx.Done()
	return nil
}

// startDispatch starts the dispatcher on ctx unless it runs already.
func (p *Poster) startDispatch(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dispatching {
		return
	}
	p.dispatching = true
	work, stop := context.WithCancel(ctx)
	p.stop = stop
	p.senders.Go(func() { p.dispatch(work) })
}

// dispatch starts a sender for every channel with posts and none running, each time it is
// woken, until ctx ends or the Poster is closed with nothing left to send.
func (p *Poster) dispatch(ctx context.Context) {
	for {
		p.mu.Lock()
		idle := true
		for _, id := range p.order {
			c := p.chans[id]
			if c.sending {
				idle = false
				continue
			}
			if len(c.posts) > 0 {
				c.sending, idle = true, false
				p.senders.Go(func() {
					p.drain(ctx, id)
					p.signal()
				})
			}
		}
		done := p.closed && idle
		p.mu.Unlock()
		if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		}
	}
}

// signal wakes the dispatcher without blocking; one pending wake-up is enough.
func (p *Poster) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Enqueue queues post for channelID and returns. A zero channel means that log is off, and an
// empty post is dropped. ctx bounds only the enqueue: a post offered after ctx was cancelled
// (shutdown) is not accepted, but one whose ctx only ran out of time is, so a handler whose call
// timed out (a ban stuck on a rate limit) still gets its alert out. A full queue (1000 posts, or
// 16 MiB with this post, unless it is empty) or a closed Poster drops the post, counted and warned
// about at most once a minute. A First post skips the queue's bounds and goes ahead of its posts
// (Post.First); a fifth waiting one, one with files and one over 32 KiB are dropped instead.
//
// After Close, a post for a channel whose sender is running is still accepted: a post's
// OnPosted may queue a follow-up (a case post's catch-up edit), and the drain sends it.
func (p *Poster) Enqueue(ctx context.Context, channelID snowflake.ID, post Post) {
	p.enqueue(ctx, channelID, post)
}

// EnqueueEdit queues e for channelID, behind the posts queued there before it, and returns. An
// edit of a zero message, or without Update, is dropped; otherwise it is accepted or dropped
// like a post (Enqueue). It is never coalesced, and its message counts as sent or failed; one
// Discord no longer has (Edit.OnGone) counts as neither.
func (p *Poster) EnqueueEdit(ctx context.Context, channelID snowflake.ID, e Edit) {
	p.enqueue(ctx, channelID, Post{edit: &e})
}

func (p *Poster) enqueue(ctx context.Context, channelID snowflake.ID, post Post) {
	if channelID == 0 || post.empty() {
		return
	}
	size := post.size()
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.chans[channelID]
	if c == nil {
		c = &channel{}
		p.chans[channelID] = c
		p.order = append(p.order, channelID)
	}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		p.dropLocked(ctx, "context cancelled")
		return
	case p.closed && !c.sending:
		p.dropLocked(ctx, "closed")
		return
	case post.First:
		switch {
		case len(post.Files) > 0:
			p.dropLocked(ctx, "first post with files")
			return
		case size > maxFirstBytes:
			p.dropLocked(ctx, "first post too large")
			return
		case c.first >= maxFirst:
			p.dropLocked(ctx, "first lane full")
			return
		}
		c.posts = slices.Insert(c.posts, c.first, queued{post: post, size: size, at: p.now()})
		c.first++
		c.bytes += size
		c.firstBytes += size
		p.signal()
		return
	}
	// The bounds are the other posts'; the First lane comes on top.
	waiting, bytes := len(c.posts)-c.first, c.bytes-c.firstBytes
	if waiting >= maxQueue {
		p.dropLocked(ctx, "queue full")
		return
	}
	if waiting > 0 && bytes+size > maxQueueBytes {
		p.dropLocked(ctx, "queue size limit")
		return
	}
	c.posts = append(c.posts, queued{post: post, size: size, at: p.now()})
	c.bytes += size
	p.signal()
}

func (p *Poster) dropLocked(ctx context.Context, why string) {
	now := p.now()
	p.dropped++
	p.unwarned++
	p.lastDrop = now
	p.dropWhy = why
	if now.Sub(p.warnedAt) >= warnEvery {
		p.warnDropsLocked(ctx, now)
	}
}

func (p *Poster) warnDropsLocked(ctx context.Context, now time.Time) {
	if p.unwarned == 0 {
		return
	}
	p.log.WarnContext(ctx, "log posts dropped", slog.Int64("dropped", p.unwarned), slog.String("reason", p.dropWhy))
	p.unwarned = 0
	p.warnedAt = now
}

// drain sends the channel's posts until its queue is empty or ctx ends, then gives the queue
// up. Posts left when ctx ends stay queued for Close to count.
func (p *Poster) drain(ctx context.Context, id snowflake.ID) {
	for {
		p.hold(ctx)
		p.mu.Lock()
		c := p.chans[id]
		if ctx.Err() != nil || len(c.posts) == 0 {
			c.sending = false
			p.mu.Unlock()
			return
		}
		next, n := coalesce(c.posts)
		for i := range c.posts[:n] {
			q := &c.posts[i]
			c.bytes -= q.size
			if q.post.First {
				c.first--
				c.firstBytes -= q.size
			}
		}
		c.posts = slices.Delete(c.posts, 0, n)
		p.mu.Unlock()
		if !p.send(ctx, id, next) && ctx.Err() != nil {
			p.mu.Lock()
			p.abandoned += n
			p.mu.Unlock()
		}
	}
}

// coalesce returns the next post to send from the front of the queue and how many queued posts
// it stands for: consecutive coalescable posts merged while they fit in one message.
func coalesce(posts []queued) (Post, int) {
	first, busy := posts[0].post, len(posts) > maxAlone
	if !first.coalescable(busy) {
		return first, 1
	}
	merged := Post{Embeds: slices.Clone(first.Embeds)}
	chars := embedChars(first.Embeds)
	n := 1
	for ; n < len(posts); n++ {
		next := &posts[n].post
		c := embedChars(next.Embeds)
		if !next.coalescable(busy) || len(merged.Embeds)+len(next.Embeds) > maxEmbeds || chars+c > maxEmbedChars {
			break
		}
		merged.Embeds = append(merged.Embeds, next.Embeds...)
		chars += c
	}
	if n == 1 {
		return first, 1 // with its OnPosted
	}
	return merged, n
}

// embedChars counts the embed text Discord's 6000-character limit covers.
func embedChars(embeds []discord.Embed) int {
	n := 0
	for i := range embeds {
		e := &embeds[i]
		n += utf8.RuneCountInString(e.Title) + utf8.RuneCountInString(e.Description)
		for _, f := range e.Fields {
			n += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
		}
		if e.Footer != nil {
			n += utf8.RuneCountInString(e.Footer.Text)
		}
		if e.Author != nil {
			n += utf8.RuneCountInString(e.Author.Name)
		}
	}
	return n
}

// send posts one Post, split into messages of 10 embeds. A failed message is logged and the
// rest of the post still goes out. It reports whether every message went out.
func (p *Poster) send(ctx context.Context, channelID snowflake.ID, post Post) bool {
	if post.edit != nil {
		return p.sendEdit(ctx, channelID, *post.edit)
	}
	mentions := post.AllowedMentions
	if mentions == nil {
		mentions = &discord.AllowedMentions{}
	}
	chunks := slices.Collect(slices.Chunk(post.Embeds, maxEmbeds))
	if len(chunks) == 0 {
		chunks = [][]discord.Embed{nil}
	}
	ok := true
	for i, embeds := range chunks {
		mc := discord.MessageCreate{Embeds: embeds, AllowedMentions: mentions}
		var onPosted func(context.Context, snowflake.ID)
		if i == 0 {
			mc.Content, mc.Files, onPosted = post.Content, post.Files, post.OnPosted
		}
		if !p.sendMessage(ctx, channelID, mc, onPosted) {
			ok = false
		}
	}
	return ok
}

// sendMessage sends one message and runs its OnPosted. A panic (in the REST client or
// OnPosted) counts as a failed message and is logged with its stack; the sender carries on.
func (p *Poster) sendMessage(ctx context.Context, channelID snowflake.ID, mc discord.MessageCreate,
	onPosted func(context.Context, snowflake.ID),
) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			p.record(channelID, false)
			p.log.ErrorContext(ctx, "post log panicked", slog.Uint64("channel", uint64(channelID)),
				slog.Any("panic", r), slog.String("stack", string(debug.Stack())))
			ok = false
		}
	}()
	mc.Nonce, mc.EnforceNonce = rand.Text()[:maxNonce], true
	err := p.try(ctx, channelID, mc.Files, func(ctx context.Context) error {
		msg, err := p.rest.CreateMessage(channelID, mc, rest.WithCtx(ctx))
		if err == nil && onPosted != nil {
			onPosted(ctx, msg.ID)
		}
		return err
	})
	if err != nil {
		p.record(channelID, false)
		p.log.ErrorContext(ctx, "post log", slog.Uint64("channel", uint64(channelID)), slog.Any("err", err))
		return false
	}
	p.record(channelID, true)
	return true
}

// try makes one message's call within sendTimeout, and once more, later, if it failed for the moment (a 5xx, the
// network, a rate limit, out of time). The first may have landed all the same: a new message has a nonce, by which
// Discord then answers with the one it has.
func (p *Poster) try(ctx context.Context, channelID snowflake.ID, files []*discord.File, call func(ctx context.Context) error) error {
	once := func() error {
		cctx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()
		return call(cctx)
	}
	err := once()
	if err == nil || !discorderr.Classify(err).Transient() || !rewind(files) || !sleep(ctx, retryAfter) {
		return err
	}
	p.hold(ctx)
	if ctx.Err() != nil {
		return err
	}
	p.log.WarnContext(ctx, "log post tried again", slog.Uint64("channel", uint64(channelID)), slog.Any("err", err))
	return once()
}

// rewind sets files' readers back to their start, for another try; no if one can't be.
func rewind(files []*discord.File) bool {
	for _, f := range files {
		s, ok := f.Reader.(io.Seeker)
		if !ok {
			return false
		}
		if _, err := s.Seek(0, io.SeekStart); err != nil {
			return false
		}
	}
	return true
}

// sendEdit builds and sends one edit. A failure to build or send it is logged and counted like
// a failed message, as is a panic.
func (p *Poster) sendEdit(ctx context.Context, channelID snowflake.ID, e Edit) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			p.record(channelID, false)
			p.log.ErrorContext(ctx, "edit log panicked", slog.Uint64("channel", uint64(channelID)),
				slog.Uint64("message", uint64(e.MessageID)), slog.Any("panic", r), slog.String("stack", string(debug.Stack())))
			ok = false
		}
	}()
	var mu discord.MessageUpdate
	built := false
	err := p.try(ctx, channelID, nil, func(ctx context.Context) (err error) {
		built = false
		if mu, err = e.Update(ctx); err != nil {
			return err
		}
		built = true
		if mu.AllowedMentions == nil {
			mu.AllowedMentions = &discord.AllowedMentions{}
		}
		_, err = p.rest.UpdateMessage(channelID, e.MessageID, mu, rest.WithCtx(ctx))
		return err
	})
	if err != nil && !built {
		p.record(channelID, false)
		p.log.ErrorContext(ctx, "build log edit", slog.Uint64("channel", uint64(channelID)),
			slog.Uint64("message", uint64(e.MessageID)), slog.Any("err", err))
		return false
	}
	var re *rest.Error
	if errors.As(err, &re) && re.Code == rest.JSONErrorCodeUnknownMessage {
		p.log.WarnContext(ctx, "edit log: message gone", slog.Uint64("channel", uint64(channelID)),
			slog.Uint64("message", uint64(e.MessageID)))
		if e.OnGone != nil {
			e.OnGone(ctx)
		}
		return true
	}
	if err != nil {
		p.record(channelID, false)
		p.log.ErrorContext(ctx, "edit log", slog.Uint64("channel", uint64(channelID)),
			slog.Uint64("message", uint64(e.MessageID)), slog.Any("err", err))
		return false
	}
	p.record(channelID, true)
	return true
}

// EditNow changes a message sent earlier at once, on the caller's goroutine: for an edit that takes long,
// such as one that uploads files, which would hold up the channel's posts in their queue. The message
// stays as it is when it fails, so that is the caller's to log and counts as no failed post.
func (p *Poster) EditNow(ctx context.Context, channelID, messageID snowflake.ID, mu discord.MessageUpdate) error {
	if mu.AllowedMentions == nil {
		mu.AllowedMentions = &discord.AllowedMentions{}
	}
	if _, err := p.rest.UpdateMessage(channelID, messageID, mu, rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("edit log post %d: %w", messageID, err)
	}
	return nil
}

// record counts a message to channelID, sent or failed.
func (p *Poster) record(channelID snowflake.ID, sent bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.chans[channelID]
	if sent {
		p.sent++
		c.failedAt = time.Time{}
	} else {
		p.failed++
		c.failedAt = p.now()
	}
}

// Flush sends everything queued now on the caller's goroutine, channel by channel in the order
// they were first used, and returns once those queues are empty. It is for tests, which run
// without the send job; a channel whose sender is running is left to it.
func (p *Poster) Flush(ctx context.Context) {
	p.mu.Lock()
	var ids []snowflake.ID
	for _, id := range p.order {
		if c := p.chans[id]; !c.sending && len(c.posts) > 0 {
			c.sending = true
			ids = append(ids, id)
		}
	}
	p.mu.Unlock()
	for _, id := range ids {
		p.drain(ctx, id)
	}
}

// Close drains the queues within ctx and stops: Enqueue drops from then on. Call it after the
// host has shut down, so no module posts any more; without the job having run, the queues are
// sent on ctx. If ctx ends first it cancels the sends, discards what is still queued (counted
// and logged) and returns an error.
func (p *Poster) Close(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	p.startDispatch(ctx)
	p.signal()

	done := make(chan struct{})
	go func() {
		p.senders.Wait()
		close(done)
	}()
	p.mu.Lock()
	stop := p.stop
	p.mu.Unlock()
	var err error
	select {
	case <-done:
	case <-ctx.Done():
		stop()
		<-done
		if n := p.discard(); n > 0 { // queued, plus taken by a sender whose message the deadline cut
			p.log.WarnContext(ctx, "shutdown discarded log posts", slog.Int("discarded", n))
			err = fmt.Errorf("close: %w; %d log posts discarded", ctx.Err(), n)
		}
	}
	stop()
	p.mu.Lock()
	p.warnDropsLocked(ctx, p.now())
	p.mu.Unlock()
	return err
}

// discard empties every queue and returns how many posts it threw away.
func (p *Poster) discard() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.abandoned
	p.abandoned = 0
	for _, c := range p.chans {
		n += len(c.posts)
		c.posts, c.bytes, c.first, c.firstBytes = nil, 0, 0, 0
	}
	return n
}

// Health implements core.Reporter: messages sent, and the queues of all channels as one, each of
// which has bounds of its own (a post can take several messages, several coalesced posts one; an
// edit counts as one, and waiting and dropped edits count as posts). Degraded while posts were
// dropped in the last minute, and for each log channel (LogChannels) whose latest message failed; the log
// says why.
func (p *Poster) Health(ctx context.Context) core.Health {
	var logs []snowflake.ID
	if p.logs != nil {
		logs = p.logs()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if now.Sub(p.warnedAt) >= warnEvery {
		p.warnDropsLocked(ctx, now)
	}
	q := core.QueueHealth{Label: msgHealthPosts(), Dropped: p.dropped, Failed: p.failed}
	for _, c := range p.chans {
		q.Waiting += len(c.posts)
		q.Bytes += core.Size(c.bytes)
		for i := range c.posts {
			if at := c.posts[i].at; q.OldestAt.IsZero() || at.Before(q.OldestAt) {
				q.OldestAt = at
			}
		}
	}
	h := core.Health{Queues: []core.QueueHealth{q}}
	h.Headline(msgHealthSent(), core.Count(p.sent))
	if !p.lastDrop.IsZero() && now.Sub(p.lastDrop) < warnEvery {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthDropping()})
	}
	for _, id := range p.order {
		if p.logs != nil && !slices.Contains(logs, id) {
			continue
		}
		if at := p.chans[id].failedAt; !at.IsZero() && now.Sub(at) < failingFor {
			h.Add(core.Problem{State: core.StateDegraded, Subject: core.ChannelID(id), Text: msgHealthLastFailed()})
		}
	}
	return h
}
