package emoji

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// The add core (ADR 0022 §3): one core for the commands, the modals and the dashboard. Prepare
// takes an admission slot, checks the name and the backoff and downloads the image, holding no
// lock; Run takes the module's one-slot lock for the list, the create and the re-list only,
// every one through the no-retry client with its own context.

// The add's budgets (§3): Prepare's reads and downloads share prepareBudget; the wait for the
// lock is lockWait (2 waiters × the hold); the hold is listTimeout + createTimeout +
// relistTimeout. One add takes at most addWorst.
const (
	prepareBudget = 15 * time.Second
	lockWait      = 40 * time.Second
	listTimeout   = 5 * time.Second
	createTimeout = 10 * time.Second
	relistTimeout = 5 * time.Second
	addWorst      = prepareBudget + lockWait + listTimeout + createTimeout + relistTimeout
	// admissions is how many adds run at once, each holding its downloaded image (§3).
	admissions = 3
	// slotsFresh is how old the slot cache may be for Prepare's pre-check (§3).
	slotsFresh = time.Minute
	// The adds' backoff after a 429 (§3).
	minBackoff     = 5 * time.Second
	maxBackoff     = time.Hour
	limiterBackoff = 30 * time.Second
	// maxReason is Discord's audit log reason limit.
	maxReason = 512
	// maxRef cuts a file name in a reason.
	maxRef = 100
)

// Via is the surface an actor adds through.
type Via string

// The surfaces.
const (
	ViaCommand   Via = "command"
	ViaDashboard Via = "dashboard"
)

// Actor is who adds: the gates in front of the core checked emoji.add.
type Actor struct {
	ID   snowflake.ID
	Name string // their username, for the audit log reason
	Via  Via
}

// Input is one add's source: a candidate (Parse, MessageEmoji, ParsePick) or an upload.
type Input struct {
	Candidate
	// Upload is the file of a KindAttachment input, or the stored image of a KindVote one.
	Upload Upload
}

// Upload is a file: a Discord attachment, downloaded by Prepare (URL, refused by Size before
// any download), or the dashboard's request body (Data, never downloaded).
type Upload struct {
	URL      string
	Size     int
	Filename string
	Data     []byte
}

// RefusalKind sorts refusals for the dashboard's status codes.
type RefusalKind int

// The refusal kinds.
const (
	// Refused is the add refused for good (409 refused).
	Refused RefusalKind = iota + 1
	// Busy is no admission slot free, or the lock not reached in time (503 busy).
	Busy
	// Unavailable is Discord failing (503 discord_unavailable).
	Unavailable
	// Paused is the adds' backoff (409 refused, with its end).
	Paused
	// SourceUnavailable is 7TV or BTTV failing, or 7TV's backoff (503 source_unavailable).
	SourceUnavailable
	// SourceOff is a source switched off in the settings (409 source_off).
	SourceOff
	// NotFound is an emoji to change the server doesn't have (404 not_found).
	NotFound
	// Stale is a change whose base the emoji no longer has (409 conflict).
	Stale
)

// Refusal is why an add didn't happen: zero when it did.
type Refusal struct {
	Kind RefusalKind
	Msg  core.Msg
	// Until is the backoff's end, for Paused.
	Until time.Time
}

// refused is a Refused refusal with m.
func refused(m core.Msg) Refusal { return Refusal{Kind: Refused, Msg: m} }

// Result is an added emoji.
type Result struct {
	Emoji discord.Emoji
}

// Prepared is an add that passed Prepare: its admission slot held, its image downloaded. Run it
// once; it releases the slot whatever happens.
type Prepared struct {
	m     *Module
	actor Actor
	loaded
}

// loaded is an input's downloaded image, under the name it gets.
type loaded struct {
	in    Input
	name  string
	image []byte
	sniff Sniffed
}

// Prepare checks an add and downloads its image, with no Discord write and no lock (§3).
// name is the name given ("" for the default). A refusal leaves nothing held.
func (m *Module) Prepare(ctx context.Context, a Actor, in Input, name string) (*Prepared, Refusal, error) {
	if !m.admit.TryAcquire(1) {
		return nil, Refusal{Kind: Busy, Msg: msgBusy()}, nil
	}
	p, ref, err := m.prepare(ctx, a, in, name)
	if p == nil {
		m.admit.Release(1)
	}
	return p, ref, err
}

func (m *Module) prepare(ctx context.Context, a Actor, in Input, name string) (*Prepared, Refusal, error) {
	name, ref := m.checkInput(in, name)
	if ref.Kind != 0 {
		return nil, ref, nil
	}
	if until := m.pausedUntil(); !until.IsZero() {
		return nil, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}, nil
	}
	l, ref, err := m.load(ctx, in, name, m.preCheck)
	if err != nil || ref.Kind != 0 {
		return nil, ref, err
	}
	return &Prepared{m: m, actor: a, loaded: l}, Refusal{}, nil
}

// checkInput refuses a source switched off and a bad name, before anything is asked of anyone, and
// returns the name with in's default for "": still "" for a 7TV emote, whose default its read gives.
func (m *Module) checkInput(in Input, name string) (string, Refusal) {
	if set := m.set.Current(); !set.sourceOn(in.Kind) {
		return "", Refusal{Kind: SourceOff, Msg: msgOff()}
	}
	if name == "" && in.Kind != Kind7TV {
		name = CleanName(in.Name)
	}
	if name != "" && !ValidName(name) || name == "" && in.Kind != Kind7TV {
		return "", refused(msgNameInvalid())
	}
	return name, Refusal{}
}

// load downloads in's image within prepareBudget, for an add or a suggestion, name as checkInput
// returned it. check may refuse before the download, once the name and the kind are known.
func (m *Module) load(ctx context.Context, in Input, name string, check func(ctx context.Context, in Input, name string) Refusal) (loaded, Refusal, error) {
	ctx, cancel := context.WithTimeout(ctx, prepareBudget)
	defer cancel()
	var urls []string
	if in.Kind == Kind7TV {
		var ref Refusal
		if name, urls, ref = m.prepare7TV(ctx, &in, name); ref.Kind != 0 {
			return loaded{}, ref, nil
		}
	}
	if ref := check(ctx, in, name); ref.Kind != 0 {
		return loaded{}, ref, nil
	}
	img, ref, err := m.download(ctx, in, urls)
	if err != nil || ref.Kind != 0 {
		return loaded{}, ref, err
	}
	s, ok := Sniff(img)
	if !ok {
		return loaded{}, refused(msgNotImage()), nil
	}
	return loaded{in: in, name: name, image: img, sniff: s}, Refusal{}, nil
}

// prepare7TV reads a 7TV add's emote (§3): the read replaces whatever the client sent
// (the ID, the kind, the default name), the name defaults to the emote's, and the files to
// download are those listed at most 256 KiB.
func (m *Module) prepare7TV(ctx context.Context, in *Input, name string) (string, []string, Refusal) {
	e, ref := m.sevenTVEmote(ctx, in.Ref)
	if ref.Kind != 0 {
		return "", nil, ref
	}
	in.Ref, in.Animated, in.Name = e.ID, e.Flags.Animated, e.DefaultName
	if name == "" {
		name = CleanName(e.DefaultName)
	}
	if !ValidName(name) {
		return "", nil, refused(msgNameInvalid())
	}
	urls := fitting(sevenTVRenditions(&e))
	if len(urls) == 0 {
		return "", nil, refused(msgTooLarge())
	}
	return name, urls, Refusal{}
}

// sevenTVEmote reads a 7TV emote for an add (§3): refused Not available. when 7TV
// doesn't serve it (deleted, private, NSFW, unknown), 7TV unavailable. while the backoff runs or
// the read fails.
func (m *Module) sevenTVEmote(ctx context.Context, id string) (gqlEmote, Refusal) {
	if _, ok := ParseSevenTV(id); !ok {
		return gqlEmote{}, refused(msgNotAvailable())
	}
	e, err := m.seven.emote(ctx, id)
	switch {
	case err == nil:
		return e, Refusal{}
	case errors.Is(err, errNotAvailable):
		return gqlEmote{}, refused(msgNotAvailable())
	}
	m.log.WarnContext(ctx, "7tv emote read", slog.Any("err", err))
	return gqlEmote{}, Refusal{Kind: SourceUnavailable, Msg: msgSeventvUnavailable()}
}

// preCheck refuses, from a slot cache under a minute old, a name in use or no free slot of the
// kind the input says (§3; Run decides).
func (m *Module) preCheck(_ context.Context, in Input, name string) Refusal {
	list, at, ok := m.cachedList()
	if !ok || m.now().Sub(at) >= slotsFresh {
		return Refusal{}
	}
	if e, taken := nameInUse(list, name); taken {
		return refused(msgNameInUse(mention(e)))
	}
	if (in.Kind == KindDiscord || in.Kind == Kind7TV) && m.free(list, in.Animated) == 0 {
		return refused(noSlots(in.Animated))
	}
	return Refusal{}
}

// download fetches the input's image within ctx (the add's download budget): the renditions in
// order until one fits (a Discord emoji's from the CDN, sevenTV's urls from the emote's read, a
// BTTV emote's), at most maxRenditions; an attachment as sent (refused by Size first), an upload
// as given (§4).
func (m *Module) download(ctx context.Context, in Input, sevenTVURLs []string) ([]byte, Refusal, error) {
	var urls []string
	unavailable := msgDownloadFailed()
	switch in.Kind {
	case KindAttachment, KindVote:
		return m.downloadUpload(ctx, in.Upload)
	case Kind7TV:
		urls, unavailable = sevenTVURLs, msgSeventvUnavailable()
	case KindBTTV:
		urls, unavailable = bttvRenditions(in.Ref), msgBttvUnavailable()
	default:
		urls = discordRenditions(in.ID, in.Animated)
	}
	urls = urls[:min(len(urls), maxRenditions)]
	for i, u := range urls {
		if in.Kind == Kind7TV && m.seven.down() {
			return nil, Refusal{Kind: SourceUnavailable, Msg: unavailable}, nil
		}
		b, err := m.fetch.image(ctx, u)
		// A rendition over the cap, or one a 7TV or BTTV emote lacks, steps to the next.
		if i < len(urls)-1 && (errors.Is(err, errFetchTooLarge) || in.Kind != KindDiscord && errors.Is(err, errFetchGone)) {
			continue
		}
		return m.downloaded(ctx, in.Kind, b, err, unavailable)
	}
	return nil, refused(msgTooLarge()), nil
}

// downloadUpload is an upload's image: the dashboard's bytes as given, or a Discord attachment
// refused over 256 KiB by its Size before any download, else downloaded as sent.
func (m *Module) downloadUpload(ctx context.Context, u Upload) ([]byte, Refusal, error) {
	switch {
	case len(u.Data) > maxImage, u.Data == nil && u.Size > maxImage:
		return nil, refused(msgTooLarge()), nil
	case u.Data != nil:
		return u.Data, Refusal{}, nil
	}
	b, err := m.fetch.image(ctx, u.URL)
	return m.downloaded(ctx, KindAttachment, b, err, msgDownloadFailed())
}

// downloaded maps a download's outcome to the add's; a source's failure answers unavailable
// (Discord's CDN: Download failed., 7TV's and BTTV's: their own), with no backoff.
func (m *Module) downloaded(ctx context.Context, k Kind, b []byte, err error, unavailable core.Msg) ([]byte, Refusal, error) {
	var se *fetchStatusError
	switch {
	case err == nil:
		return b, Refusal{}, nil
	case errors.Is(err, errFetchTooLarge):
		return nil, refused(msgTooLarge()), nil
	case errors.Is(err, errFetchGone):
		return nil, refused(msgNotFound()), nil
	case errors.Is(err, errFetchURL):
		return nil, refused(msgNoInput()), nil
	case errors.As(err, &se) && se.code < http.StatusInternalServerError && se.code != http.StatusTooManyRequests:
		return nil, refused(msgNotFound()), nil
	}
	m.log.WarnContext(ctx, "emoji download", slog.String("source", string(k)), slog.Any("err", err))
	kind := Unavailable
	if k == Kind7TV || k == KindBTTV {
		kind = SourceUnavailable
	}
	return nil, Refusal{Kind: kind, Msg: unavailable}, nil
}

// Run adds the prepared emoji: the lock, the list, the create, and on an ambiguous create the
// detached re-list (§3). It releases the admission slot.
func (p *Prepared) Run(ctx context.Context) (Result, Refusal, error) {
	m := p.m
	defer m.admit.Release(1)
	lctx, cancel := context.WithTimeout(ctx, lockWait)
	err := m.lock.Acquire(lctx, 1)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, refused(msgOutOfTime()), nil
		}
		return Result{}, Refusal{Kind: Busy, Msg: msgBusy()}, nil
	}
	defer m.lock.Release(1)
	if until := m.pausedUntil(); !until.IsZero() {
		return Result{}, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}, nil
	}
	if !m.botMay(false) {
		return Result{}, refused(msgMissingPermission()), nil
	}
	before, ref := m.list(ctx)
	if ref.Kind != 0 {
		return Result{}, ref, nil
	}
	if e, taken := nameInUse(before, p.name); taken {
		return Result{}, refused(msgNameInUse(mention(e))), nil
	}
	if m.free(before, p.sniff.Animated) == 0 {
		return Result{}, refused(noSlots(p.sniff.Animated)), nil
	}
	e, ref := p.create(ctx, before)
	if ref.Kind != 0 {
		return Result{}, ref, nil
	}
	m.added(ctx, p, e)
	return Result{Emoji: e}, Refusal{}, nil
}

// serverEmoji is the server's emoji as last read when that is under a minute ago, else read now. While
// the rate-limit pause runs nothing is asked of Discord. The older list answers for one that can't be
// read; without one that is the refusal.
func (m *Module) serverEmoji(ctx context.Context) ([]discord.Emoji, Refusal) {
	list, at, ok := m.cachedList()
	until := m.pausedUntil()
	switch {
	case ok && (m.now().Sub(at) < slotsFresh || !until.IsZero()):
		return list, Refusal{}
	case !until.IsZero():
		return nil, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}
	}
	fresh, ref := m.list(ctx)
	if ref.Kind != 0 && ok {
		return list, Refusal{}
	}
	return fresh, ref
}

// list reads the server's emoji through the no-retry client with its own listTimeout and
// refreshes the slot cache. A 429, or the limiter's wait past the deadline with ctx live, sets
// the backoff (Paused); ctx over is out of time; any other failure is Unavailable.
func (m *Module) list(ctx context.Context) ([]discord.Emoji, Refusal) {
	lctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	gen := m.writeGen()
	list, err := m.rest.GetEmojis(m.guild, rest.WithCtx(lctx))
	if err == nil {
		m.setList(list, gen)
		return list, Refusal{}
	}
	if until, ok := m.backoffFrom(ctx, err); ok {
		return nil, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}
	}
	if ctx.Err() != nil {
		return nil, refused(msgOutOfTime())
	}
	m.log.WarnContext(ctx, "list emoji", slog.Any("err", err))
	return nil, Refusal{Kind: Unavailable, Msg: msgDiscordUnavailable()}
}

// create sends the emoji through the no-retry client with its own createTimeout, the reason
// naming the actor (§3).
func (p *Prepared) create(ctx context.Context, before []discord.Emoji) (discord.Emoji, Refusal) {
	m := p.m
	cctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	icon := discord.NewIconRaw(p.sniff.Format.IconType(), p.image)
	e, err := m.rest.CreateEmoji(m.guild, discord.EmojiCreate{Name: p.name, Image: *icon},
		rest.WithCtx(cctx), rest.WithReason(p.reason()))
	if err == nil && e != nil {
		return *e, Refusal{}
	}
	if until, ok := m.backoffFrom(ctx, err); ok {
		return discord.Emoji{}, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}
	}
	if errors.Is(err, restlimit.ErrNotSent) {
		return discord.Emoji{}, refused(msgNotAdded()) // never sent: the caller's time ran out
	}
	f := discorderr.Classify(err)
	switch f.Code {
	case rest.JSONErrorCodeMaximumEmojisReached:
		return discord.Emoji{}, refused(noSlots(false))
	case rest.JSONErrorCodeMaximumAnimatedEmojisReached:
		return discord.Emoji{}, refused(noSlots(true))
	case rest.JSONErrorCodeFileUploadedExceedsMaximumSize, rest.JSONErrorCodeFailedToResizeAssetBelowMaximumSize:
		return discord.Emoji{}, refused(msgTooLarge())
	case rest.JSONErrorCodeInvalidFormBody, rest.JSONErrorCodeInvalidFileUploaded:
		return discord.Emoji{}, refused(msgImageRefused())
	case rest.JSONErrorCodeMissingAccess, rest.JSONErrorCodeLackPermissionsToPerformAction:
		return discord.Emoji{}, refused(msgMissingPermission())
	default:
		if f.Kind == discorderr.Refused {
			return discord.Emoji{}, refused(msgImageRefused())
		}
	}
	// Ambiguous (a server error, the network, a timeout, a cancel, nothing readable): the
	// create may have landed. The re-list decides.
	m.log.WarnContext(ctx, "emoji create ambiguous", slog.String("name", p.name), slog.Any("err", err))
	return p.relist(ctx, before)
}

// relist looks for the emoji an ambiguous create may have made: the name, created by the bot,
// not in the list before. It runs on ctx without its cancel, with its own relistTimeout, so a
// caller's cut deadline doesn't skip it (§3).
func (p *Prepared) relist(ctx context.Context, before []discord.Emoji) (discord.Emoji, Refusal) {
	m := p.m
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), relistTimeout)
	defer cancel()
	gen := m.writeGen()
	list, err := m.rest.GetEmojis(m.guild, rest.WithCtx(rctx))
	if err != nil {
		m.backoffFrom(rctx, err)
		m.log.WarnContext(rctx, "emoji create unconfirmed", slog.String("name", p.name), slog.Any("err", err))
		return discord.Emoji{}, Refusal{Kind: Unavailable, Msg: msgDiscordUnavailable()} // it may be there
	}
	m.setList(list, gen)
	known := map[snowflake.ID]bool{}
	for _, e := range before {
		known[e.ID] = true
	}
	self := m.self.ID()
	for _, e := range list {
		if e.Name == p.name && !known[e.ID] && e.Creator != nil && e.Creator.ID == self {
			return e, Refusal{}
		}
	}
	return discord.Emoji{}, refused(msgNotAdded())
}

// added records an emoji the bot created: the slot cache, the log line, the mod-log post
// (§3).
func (m *Module) added(ctx context.Context, p *Prepared, e discord.Emoji) {
	m.mu.Lock()
	if !slices.ContainsFunc(m.slots.list, func(x discord.Emoji) bool { return x.ID == e.ID }) {
		m.slots.list = append(slices.Clone(m.slots.list), e)
	}
	m.slots.writes++
	m.mu.Unlock()
	m.log.InfoContext(ctx, "emoji added", slog.String("name", e.Name), slog.Uint64("emoji", uint64(e.ID)),
		slog.String("source", string(p.in.Kind)), slog.Uint64("by", uint64(p.actor.ID)), slog.String("via", string(p.actor.Via)))
	ch := m.shared.Current().Logs.Mod
	if ch == 0 {
		return
	}
	pr := m.locales.ForServer()
	line := pr.Text(msgLogAdded(mention(e), discordfmt.EscapeInline(e.Name), sourceLabel(p.in.Kind),
		p.actor.ID.String(), string(p.actor.Via)))
	m.posts.Enqueue(context.WithoutCancel(ctx), ch, logpost.Post{Content: line})
}

// reason is the create's audit log reason, in the server's language, cut to Discord's 512.
func (p *Prepared) reason() string {
	ref := p.in.ID.String()
	switch p.in.Kind {
	case KindAttachment, KindVote:
		ref = p.in.Upload.Filename
	case Kind7TV, KindBTTV:
		ref = p.in.Ref
	case KindDiscord:
	}
	if r := []rune(ref); len(r) > maxRef {
		ref = string(r[:maxRef])
	}
	s := p.m.locales.ForServer().Text(msgReason(p.actor.Name, p.actor.ID.String(), string(p.actor.Via),
		sourceLabel(p.in.Kind), ref))
	if r := []rune(s); len(r) > maxReason {
		s = string(r[:maxReason])
	}
	return s
}

// sourceLabel names a source in the log line and the reason.
func sourceLabel(k Kind) core.Msg {
	switch k {
	case KindAttachment:
		return msgSourceUpload()
	case Kind7TV:
		return msgSource7tv()
	case KindBTTV:
		return msgSourceBttv()
	case KindVote:
		return msgSourceVote()
	case KindDiscord:
	}
	return msgSourceDiscord()
}

// backoffFrom sets the emoji writes' backoff (adds, edits, deletes) from err when it is a 429 (Retry-After, else the body's
// retry_after; within [minBackoff, maxBackoff]) or the limiter's wait past the call's deadline
// while ctx, the caller's, is live (limiterBackoff); false for any other error.
func (m *Module) backoffFrom(ctx context.Context, err error) (time.Time, bool) {
	var wait time.Duration
	var re *rest.Error
	switch {
	case errors.As(err, &re) && re != nil && re.Response != nil && re.Response.StatusCode == http.StatusTooManyRequests:
		wait = retryAfter(re)
	case errors.Is(err, restlimit.ErrNotSent) && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		wait = limiterBackoff
	default:
		return time.Time{}, false
	}
	until := m.now().Add(wait)
	m.mu.Lock()
	if until.After(m.paused) {
		m.paused = until
	}
	until = m.paused
	m.mu.Unlock()
	m.log.WarnContext(ctx, "emoji writes paused", slog.Duration("wait", wait), slog.Time("until", until))
	return until, true
}

// retryAfter is a 429's wait: Retry-After in seconds, else the body's retry_after, within
// [minBackoff, maxBackoff].
func retryAfter(re *rest.Error) time.Duration {
	secs, ok := seconds(re.Response.Header.Get("Retry-After"))
	if !ok {
		secs, ok = bodyRetryAfter(re.RsBody)
	}
	if !ok {
		return minBackoff
	}
	d := time.Duration(math.Min(secs, maxBackoff.Seconds()) * float64(time.Second))
	return min(max(d, minBackoff), maxBackoff)
}

// seconds reads a non-negative number of seconds.
func seconds(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, false
	}
	return f, true
}

// bodyRetryAfter reads retry_after from a 429's JSON body.
func bodyRetryAfter(body []byte) (float64, bool) {
	var v struct {
		RetryAfter *float64 `json:"retry_after"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.RetryAfter == nil {
		return 0, false
	}
	return seconds(strconv.FormatFloat(*v.RetryAfter, 'f', -1, 64))
}

// pausedUntil is the emoji writes' backoff end, zero once passed.
func (m *Module) pausedUntil() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.paused.After(m.now()) {
		return time.Time{}
	}
	return m.paused
}

// botMay reports whether the bot holds Create Expressions (an add), or Manage Expressions
// (manage: a rename, a roles change, a delete), by the cache; a member the cache can't resolve
// passes (Discord decides: 50013).
func (m *Module) botMay(manage bool) bool {
	perms, err := core.EffectivePermissions(m.caches, m.guild, m.self.ID())
	if err != nil {
		return true
	}
	perm := discord.PermissionCreateGuildExpressions
	if manage {
		perm = discord.PermissionManageGuildExpressions
	}
	return perms.Has(perm) || perms.Has(discord.PermissionAdministrator)
}

// writeGen is the slot cache's write count, read before a list read for setList.
func (m *Module) writeGen() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.slots.writes
}

// setList replaces the slot cache with a list read that started at write count gen; a write
// recorded since makes the list older than the cache, and it is dropped.
func (m *Module) setList(list []discord.Emoji, gen uint64) {
	m.mu.Lock()
	if m.slots.writes == gen {
		m.slots = slotCache{list: list, at: m.now(), writes: gen}
	}
	m.mu.Unlock()
}

// cachedList is the slot cache's list and when it was read; false before the first list.
func (m *Module) cachedList() ([]discord.Emoji, time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.slots.list, m.slots.at, !m.slots.at.IsZero()
}

// nameInUse finds an emoji of list named name, compared case-insensitively.
func nameInUse(list []discord.Emoji, name string) (discord.Emoji, bool) {
	for _, e := range list {
		if strings.EqualFold(e.Name, name) {
			return e, true
		}
	}
	return discord.Emoji{}, false
}

// Slots are a kind's slots: used (non-managed emoji of the kind) and the maximum.
type Slots struct {
	Used, Max int
}

// slotCounts counts list's non-managed emoji by kind against the server's maximum.
func (m *Module) slotCounts(list []discord.Emoji) (static, animated Slots) {
	limit := m.slotLimit()
	static.Max, animated.Max = limit, limit
	for _, e := range list {
		switch {
		case e.Managed:
		case e.Animated:
			animated.Used++
		default:
			static.Used++
		}
	}
	return static, animated
}

// free is how many slots of the kind are free by list.
func (m *Module) free(list []discord.Emoji, animated bool) int {
	s, a := m.slotCounts(list)
	if animated {
		return max(a.Max-a.Used, 0)
	}
	return max(s.Max-s.Used, 0)
}

// slotLimit is each kind's maximum: 50, 100, 150, 250 by boost level, MORE_EMOJI raising the
// base to 200. An estimate: Discord's 30008 and 30018 are the final word.
func (m *Module) slotLimit() int {
	g, ok := m.caches.Guild(m.guild)
	if !ok {
		return SlotLimit(discord.PremiumTierNone, nil)
	}
	return SlotLimit(g.PremiumTier, g.Features)
}

// SlotLimit is the slots of each kind a server has at tier with features.
func SlotLimit(tier discord.PremiumTier, features []discord.GuildFeature) int {
	limits := []int{50, 100, 150, 250}
	n := limits[min(max(int(tier), 0), len(limits)-1)]
	if slices.Contains(features, discord.GuildFeature("MORE_EMOJI")) {
		n = max(n, 200)
	}
	return n
}

// noSlots is the refusal for a full kind.
func noSlots(animated bool) core.Msg {
	if animated {
		return msgNoAnimatedSlots()
	}
	return msgNoStaticSlots()
}

// mention is e as Discord writes it in a message.
func mention(e discord.Emoji) string {
	return "<" + animFlagTag(e.Animated) + ":" + e.Name + ":" + e.ID.String() + ">"
}

func animFlagTag(animated bool) string {
	if animated {
		return "a"
	}
	return ""
}

// discordTime is t as Discord shows a time in the reader's zone: <t:unix:T>.
func discordTime(t time.Time) string { return "<t:" + strconv.FormatInt(t.Unix(), 10) + ":T>" }

// errNoGuild is an interaction outside a server: the gate let only members through.
var errNoGuild = errors.New("not in a server")

// guildOf checks an interaction's server is the bound one.
func (m *Module) guildOf(id *snowflake.ID) error {
	if id == nil || *id != m.guild {
		return fmt.Errorf("interaction: %w", errNoGuild)
	}
	return nil
}
