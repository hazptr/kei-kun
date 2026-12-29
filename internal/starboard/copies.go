package starboard

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/msgtext"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// Custom emoji the bot can't use itself (ADR 0042 §3): a post shows them by copies among the emoji of the bot's
// application, which it can use anywhere. Discord's list of those is the record: a copy's name says of which emoji it is.

const (
	// copyPrefix and the ID of the emoji it is of are a copy's name.
	copyPrefix = "star_"
	// maxAppEmoji is how many emoji the application may hold before a copy goes for each new one. Discord takes 2,000;
	// the rest is for the emoji module's votes and for what the bot's owner adds.
	maxAppEmoji = 1900
	// maxPostEmoji is how many different emoji of one post get a copy.
	maxPostEmoji = 20
	// maxDead bounds the emoji remembered that can't be copied, and those that failed.
	maxDead = 2000
	// maxFaults is how many failures of its own make an emoji one that can't be copied.
	maxFaults = 3
	// maxEmojiBytes is the largest image Discord takes for an emoji.
	maxEmojiBytes = 256 << 10
	// copyBudget is how long a post waits for its copies, at most until postReserve before its look's deadline.
	copyBudget  = 30 * time.Second
	postReserve = 30 * time.Second
	// emojiPause is the least time without a request for copies after one that failed and may pass.
	emojiPause = 30 * time.Second
)

// emoji is a standard emoji, or with an ID a custom one.
type emoji struct {
	id   snowflake.ID
	name string
}

// is reports whether both are the same emoji: a custom one can be renamed.
func (e emoji) is(other emoji) bool { return e.id == other.id && (e.id != 0 || e.name == other.name) }

// usable is the custom emoji id if the bot can use it itself: one of its server that every role may use.
func (m *Module) usable(id snowflake.ID) (discord.Emoji, bool) {
	e, ok := m.caches.Emoji(m.guild, id)
	return e, ok && e.Available && len(e.Roles) == 0
}

// dress is how the emoji of a post are shown.
type dress struct {
	head   string
	copies map[snowflake.ID]emojiCopy
	// missing has a bit for each emoji that has no copy, by its place among those that need one, from partShift on.
	missing int64
	late    bool // of those a later look may have one
}

// What is stored of a post is content.sum, which is odd, or while a copy is late an even number: that sum with
// dress.missing in place of its last bits. So a later look knows what the post shows, and edits it only for a copy it lacked.
const (
	partShift = 1
	partBits  = 1<<(partShift+maxPostEmoji) - 1
)

// stored is what is recorded of a post that shows by d what has the checksum sum.
func (d *dress) stored(sum int64) int64 {
	if !d.late {
		return sum
	}
	return sum&^partBits | d.missing
}

// mends reports whether d has a copy that a post lacks of which stored is recorded.
func (d *dress) mends(stored int64) bool { return stored&1 == 0 && stored&partBits&^d.missing != 0 }

// showsSum reports whether a post of which stored is recorded shows what has the checksum sum, copies aside. 0 is of
// a post whose looks aren't known.
func showsSum(stored, sum int64) bool {
	return stored == sum || stored&1 == 0 && stored&partBits != 0 && stored&^partBits == sum&^partBits
}

// dressFor gets the copies a post needs that shows head and text. An emoji without one stays as it is, which Discord
// shows as its name; a head without one is ⭐.
func (m *Module) dressFor(ctx context.Context, head emoji, text string) dress {
	var want []emoji
	add := func(e emoji) {
		if e.id == 0 || len(want) == maxPostEmoji || slices.ContainsFunc(want, e.is) {
			return
		}
		if _, ok := m.usable(e.id); !ok {
			want = append(want, e)
		}
	}
	add(head)
	kept, _ := shorten(text)
	msgtext.SwapEmoji(text, func(id snowflake.ID, name string) string {
		if strings.Contains(kept, ":"+id.String()+">") {
			add(emoji{id: id, name: name})
		}
		return ""
	})
	d := dress{head: star}
	if len(want) > 0 {
		var whole bool
		d.copies, whole = m.copies.of(ctx, want)
		d.late = !whole
		for i, e := range want {
			if _, ok := d.copies[e.id]; !ok {
				d.missing |= 1 << (partShift + i)
			}
		}
	}
	if c, ok := d.copies[head.id]; ok {
		d.head = c.mention(head.name)
	} else if own, ok := m.usable(head.id); ok {
		d.head = own.Mention()
	} else if head.id == 0 {
		d.head = head.name
	}
	return d
}

// wear has p show its emoji as d says.
func (p *post) wear(d *dress) {
	p.head = d.head
	p.content.text = msgtext.SwapEmoji(p.content.text, func(id snowflake.ID, name string) string {
		if c, ok := d.copies[id]; ok {
			return c.mention(name)
		}
		return ""
	})
}

// emojiCopy is an emoji of the bot's application that is a copy.
type emojiCopy struct {
	id       snowflake.ID
	animated bool
	used     time.Time // when a post last got it; after a start when it was made
}

// mention is c in a message, shown under name.
func (c emojiCopy) mention(name string) string {
	return discord.Emoji{ID: c.id, Name: name, Animated: c.animated}.Mention()
}

// emojiREST is what copies does on Discord.
type emojiREST interface {
	GetApplicationEmojis(applicationID snowflake.ID, opts ...rest.RequestOpt) ([]discord.Emoji, error)
	CreateApplicationEmoji(applicationID snowflake.ID, emojiCreate discord.EmojiCreate, opts ...rest.RequestOpt) (*discord.Emoji, error)
	DeleteApplicationEmoji(applicationID, emojiID snowflake.ID, opts ...rest.RequestOpt) error
}

// fetcher downloads an emoji's image (cdnfetch.Fetcher).
type fetcher interface {
	Fetch(ctx context.Context, rawURL string, maxSize int64) ([]byte, error)
}

// copies are those of the bot's application. It is safe for concurrent use.
type copies struct {
	app   snowflake.ID
	self  identity
	rest  emojiREST
	fetch fetcher
	now   func() time.Time
	log   *slog.Logger
	// making is held by the one who makes copies, across its requests: who needs none made doesn't wait for it.
	making chan struct{}

	mu sync.Mutex
	// listed: there and total are what Discord has. Else its list is read before a copy is made.
	listed bool
	there  map[snowflake.ID]*emojiCopy // by the emoji they are of
	total  int                         // of the application's emoji, whoever added them
	dead   map[snowflake.ID]struct{}   // can't be copied
	faults map[snowflake.ID]fault      // of those that failed and may pass
	made   int                         // copies made in this run
	paused time.Time                   // no request before then
	full   bool                        // that there is no room was logged
}

// fault is how often an emoji failed while others didn't.
type fault struct {
	n    int
	made int // copies.made at the last one
}

func newCopies(d *Deps, log *slog.Logger) *copies {
	return &copies{
		app: d.AppID, self: d.Self, rest: d.REST, fetch: d.Fetch, now: d.Now, log: log, making: make(chan struct{}, 1),
		there: map[snowflake.ID]*emojiCopy{}, dead: map[snowflake.ID]struct{}{}, faults: map[snowflake.ID]fault{},
	}
}

// of are the copies of want, made where there are none; whole: none is missing that a later try may make. Those it
// returns stay for itemTimeout, so for as long as the look runs that asks.
func (c *copies) of(ctx context.Context, want []emoji) (out map[snowflake.ID]emojiCopy, whole bool) {
	if out, whole = c.found(want); whole {
		return out, true
	}
	ctx, cancel := copyContext(ctx)
	defer cancel()
	select {
	case c.making <- struct{}{}:
		defer func() { <-c.making }()
	case <-ctx.Done():
		return out, false
	}
	r := round{want: want}
	for _, e := range c.failedLast(want) {
		if !c.settled(e.id) && !c.add(ctx, e, &r) {
			break
		}
	}
	return c.found(want)
}

// failedLast is want with those last that failed before, so that they hold up no others.
func (c *copies) failedLast(want []emoji) []emoji {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := slices.Clone(want)
	slices.SortStableFunc(out, func(a, b emoji) int { return cmp.Compare(c.faults[a.id].n, c.faults[b.id].n) })
	return out
}

// round is the making of the copies one post needs.
type round struct {
	want   []emoji
	reread bool // Discord's list was read again for a name in use
}

// copyContext is ctx for the time copies may take.
func copyContext(ctx context.Context) (context.Context, context.CancelFunc) {
	end, ok := ctx.Deadline()
	ctx, cancel := context.WithTimeout(ctx, copyBudget)
	if !ok {
		return ctx, cancel
	}
	ctx, sooner := context.WithDeadline(ctx, end.Add(-postReserve))
	return ctx, func() { sooner(); cancel() }
}

// found are the copies there are of want, now used; whole: the others can't be made.
func (c *copies) found(want []emoji) (out map[snowflake.ID]emojiCopy, whole bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out, whole = make(map[snowflake.ID]emojiCopy, len(want)), true
	for _, e := range want {
		if have, ok := c.there[e.id]; ok {
			have.used = c.now()
			out[e.id] = *have
		} else if _, dead := c.dead[e.id]; !dead {
			whole = false
		}
	}
	return out, whole
}

// settled reports whether there is a copy of id, or can't be one.
func (c *copies) settled(id snowflake.ID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, dead := c.dead[id]
	return dead || c.there[id] != nil
}

// add makes a copy of e; false when no other is to be tried either. The caller holds making.
func (c *copies) add(ctx context.Context, e emoji, r *round) bool {
	if ctx.Err() != nil || c.resting() || !c.list(ctx, r) {
		return false
	}
	if c.settled(e.id) {
		return true
	}
	if !c.room(ctx) {
		return false
	}
	image, err := c.download(ctx, e.id)
	switch {
	case err == nil:
	case finalFetch(err):
		c.log.DebugContext(ctx, "emoji not downloaded", slog.Uint64("emoji", uint64(e.id)), slog.Any("err", err))
		c.bury(e.id)
		return true
	default:
		if s, ok := errors.AsType[*cdnfetch.StatusError](err); !ok || s.Code != http.StatusTooManyRequests {
			c.blame(ctx, e.id)
		}
		c.failed(ctx, "download", err)
		return false
	}
	return c.makeRoom(ctx) && c.create(ctx, e, image, r)
}

func (c *copies) resting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now().Before(c.paused)
}

// blame notes that the emoji id failed, and gives it up after maxFaults. With no copy made since it failed before, that
// may be an outage, which is held against none. Nor is a round whose time was up.
func (c *copies) blame(ctx context.Context, id snowflake.ID) {
	if ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	f, failed := c.faults[id]
	if failed && f.made == c.made {
		return
	}
	if f.n+1 >= maxFaults {
		c.buryLocked(id)
		return
	}
	if len(c.faults) >= maxDead {
		clear(c.faults)
	}
	c.faults[id] = fault{n: f.n + 1, made: c.made}
}

// bury remembers that the emoji id can't be copied, for this run.
func (c *copies) bury(id snowflake.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.buryLocked(id)
}

func (c *copies) buryLocked(id snowflake.ID) {
	delete(c.faults, id)
	if len(c.dead) >= maxDead {
		clear(c.dead)
	}
	c.dead[id] = struct{}{}
}

// unlist has Discord's list read again before the next copy is made: a request may have done what its answer doesn't say.
func (c *copies) unlist() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listed = false
}

// list reads the application's emoji, unless what is known of them holds. The copies r wants are used from here on: none
// goes for another of them.
func (c *copies) list(ctx context.Context, r *round) bool {
	c.mu.Lock()
	listed := c.listed
	c.mu.Unlock()
	if listed {
		return true
	}
	all, err := emojiCall(ctx, func(opt rest.RequestOpt) ([]discord.Emoji, error) { return c.rest.GetApplicationEmojis(c.app, opt) })
	if err != nil {
		c.failed(ctx, "list", err)
		return false
	}
	there := map[snowflake.ID]*emojiCopy{}
	for i := range all {
		source, ok := c.sourceOf(&all[i])
		if was := there[source]; ok && (was == nil || was.id < all[i].ID) {
			there[source] = &emojiCopy{id: all[i].ID, animated: all[i].Animated, used: all[i].ID.Time()}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for source, e := range there {
		if was := c.there[source]; was != nil && was.id == e.id {
			e.used = was.used
		}
		delete(c.dead, source)
		delete(c.faults, source)
	}
	for _, e := range r.want {
		if have, ok := there[e.id]; ok {
			have.used = c.now()
		}
	}
	c.there, c.total, c.listed = there, len(all), true
	return true
}

// sourceOf is the emoji e is a copy of; false for one that isn't the bot's own copy.
func (c *copies) sourceOf(e *discord.Emoji) (snowflake.ID, bool) {
	digits, ok := strings.CutPrefix(e.Name, copyPrefix)
	if !ok || e.Creator == nil || e.Creator.ID != c.self.ID() {
		return 0, false
	}
	id, err := snowflake.Parse(digits)
	return id, err == nil && id != 0 && id.String() == digits
}

// download is the image of the emoji id, the largest of its sizes Discord takes for an emoji. It is asked for as an
// animation whatever a message says of it: a still one comes as it is.
func (c *copies) download(ctx context.Context, id snowflake.ID) (image []byte, err error) {
	for _, size := range []int{128, 96, 64} {
		url := "https://cdn.discordapp.com/emojis/" + id.String() + ".webp?size=" + strconv.Itoa(size) + "&animated=true"
		if image, err = c.fetch.Fetch(ctx, url, maxEmojiBytes); !errors.Is(err, cdnfetch.ErrTooLarge) {
			break
		}
	}
	return image, err //nolint:wrapcheck // only logged and told apart, by add
}

// finalFetch reports whether a download that failed with err fails again.
func finalFetch(err error) bool {
	if s, ok := errors.AsType[*cdnfetch.StatusError](err); ok {
		return s.Code >= 400 && s.Code < 500 && s.Code != http.StatusTooManyRequests
	}
	return errors.Is(err, cdnfetch.ErrGone) || errors.Is(err, cdnfetch.ErrTooLarge)
}

// room reports whether a copy can be made, if another goes for it. That there is none is logged once.
func (c *copies) room(ctx context.Context) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.total < maxAppEmoji || c.oldest() != 0 {
		return true
	}
	if !c.full {
		c.full = true
		c.log.WarnContext(ctx, "no room for copies of emoji", slog.Int("emoji", c.total))
	}
	return false
}

// oldest is the emoji whose copy was used longest ago; 0 when a look that runs may show any of them. The caller holds mu.
func (c *copies) oldest() snowflake.ID {
	var out snowflake.ID
	for id, e := range c.there {
		if c.now().Sub(e.used) < itemTimeout {
			continue
		}
		if out == 0 || cmp.Or(e.used.Compare(c.there[out].used), cmp.Compare(e.id, c.there[out].id)) < 0 {
			out = id
		}
	}
	return out
}

// makeRoom deletes the copy used longest ago where the application holds enough emoji.
func (c *copies) makeRoom(ctx context.Context) bool {
	c.mu.Lock()
	if c.total < maxAppEmoji {
		c.mu.Unlock()
		return true
	}
	source := c.oldest()
	old := c.there[source]
	delete(c.there, source) // first: no post gets it from here on
	c.mu.Unlock()
	if old == nil {
		return false
	}
	_, err := emojiCall(ctx, func(opt rest.RequestOpt) (struct{}, error) {
		return struct{}{}, c.rest.DeleteApplicationEmoji(c.app, old.id, opt)
	})
	c.mu.Lock()
	switch {
	case err == nil, hasCode(err, rest.JSONErrorCodeUnknownEmoji):
		c.total--
		c.mu.Unlock()
		return true
	case undone(err):
		c.there[source] = old
	default:
		c.listed = false
	}
	c.mu.Unlock()
	c.failed(ctx, "delete", err)
	return false
}

// create uploads image as the copy of e; false when no other is to be tried.
func (c *copies) create(ctx context.Context, e emoji, image []byte, r *round) bool {
	made, err := emojiCall(ctx, func(opt rest.RequestOpt) (*discord.Emoji, error) {
		return c.rest.CreateApplicationEmoji(c.app, discord.EmojiCreate{
			Name: copyPrefix + e.id.String(), Image: *discord.NewIconRaw(discord.IconTypeWEBP, image),
		}, opt)
	})
	taken := discorderr.EmojiNameTaken(err)
	f := discorderr.Classify(err)
	switch {
	case err == nil:
		c.mu.Lock()
		defer c.mu.Unlock()
		c.there[e.id] = &emojiCopy{id: made.ID, animated: made.Animated, used: c.now()}
		c.total++
		c.made++
		delete(c.faults, e.id)
		return true
	case taken && !r.reread: // by a request whose answer was lost
		r.reread = true
		c.unlist()
		if !c.list(ctx, r) {
			return false
		}
		if !c.settled(e.id) { // by somebody else, or not in the list yet
			c.blame(ctx, e.id)
		}
		return true
	case taken, f.Code == rest.JSONErrorCodeMaximumEmojisReached:
		c.unlist()
	case !undone(err):
		c.unlist()
		c.blame(ctx, e.id)
	case f.Status == http.StatusBadRequest:
		c.log.DebugContext(ctx, "emoji refused", slog.Uint64("emoji", uint64(e.id)), slog.Any("err", err))
		c.bury(e.id)
		return true
	}
	c.failed(ctx, "create", err)
	return false
}

// failed logs that a request for copies failed, and pauses them: posts go on without, and none waits for the next one.
// A round whose time ended, or was too short for the client's own limiter, says nothing of the next.
func (c *copies) failed(ctx context.Context, what string, err error) {
	if ctx.Err() != nil || errors.Is(err, restlimit.ErrNotSent) {
		return
	}
	c.mu.Lock()
	c.paused = c.now().Add(max(discorderr.RetryAfter(err), emojiPause))
	c.mu.Unlock()
	c.log.WarnContext(ctx, "copies of emoji: request failed", slog.String("request", what), slog.Any("err", err))
}

// undone reports whether a request that failed with err has done nothing for certain.
func undone(err error) bool {
	return errors.Is(err, restlimit.ErrNotSent) || discorderr.Classify(err).Definite()
}

// emojiCall runs one request for copies under its own timeout. It isn't observed for the queue's route: posts go on
// without copies.
func emojiCall[T any](ctx context.Context, fn func(opt rest.RequestOpt) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return fn(rest.WithCtx(ctx))
}
