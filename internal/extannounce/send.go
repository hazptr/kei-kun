package extannounce

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/extindex"
)

// Sending the outbox (ADR 0010 §7, §9, §10).
const (
	sendRows    = 5                // rows sent per run
	sendBudget  = 60 * time.Second // sending per run; what is left waits for the next run
	sendTimeout = 30 * time.Second // one message: its rate-limit wait and the request, which disgo caps at 20 s
	// resendAfter is an ambiguous outcome's second retry, inside Discord's nonce window.
	resendAfter = 30 * time.Second
	minWait     = time.Minute // a channel's backoff
	maxWait     = time.Hour
	noncePrefix = "extannounce-"
	maxNonce    = 25 // Discord's limit; a longer nonce is left out
)

// errBudget is the run's send budget, or the job's context, ending during a send.
var errBudget = errors.New("send budget spent")

// Permissions is what sending posts needs: seeing the channel, sending, the embeds and
// the file of a partial post without a button (ADR 0010 §11).
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionEmbedLinks |
	discord.PermissionAttachFiles

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// poster sends a message (the client's REST API).
type poster interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// channelCache finds a channel in the gateway cache.
type channelCache interface {
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
}

// Reasons a row waits for its channel, as stored in last_error and shown in health.
const (
	reasonNotText            = "not a text or announcement channel"
	reasonUnknownChannel     = "unknown channel"
	reasonMissingAccess      = "missing access"
	reasonMissingPermissions = "missing permissions"
	reasonTimeout            = "timeout"
	reasonConnection         = "connection failed"
)

// channelReason reports whether reason is the channel's own problem (gone, no access, wrong
// type): health is Degraded at once for it.
func channelReason(reason string) bool {
	switch reason {
	case reasonNotText, reasonUnknownChannel, reasonMissingAccess, reasonMissingPermissions:
		return true
	default:
		return false
	}
}

// chanHead is a channel's next row, the lowest id among the heads of its repositories, and
// its number of unsent rows.
type chanHead struct {
	channel snowflake.ID
	head    head
	pending int
}

// channelHeads groups the repositories' heads by channel, in id order of their heads; a head
// whose repository isn't in chans (not present, or without a channel) is left out.
func channelHeads(heads []head, chans map[string]snowflake.ID) []chanHead {
	byChan := map[snowflake.ID]*chanHead{}
	var order []snowflake.ID
	for _, h := range heads {
		ch, ok := chans[h.URL]
		if !ok || ch == 0 {
			continue
		}
		c := byChan[ch]
		if c == nil {
			c = &chanHead{channel: ch, head: h}
			byChan[ch] = c
			order = append(order, ch)
		} else if h.ID < c.head.ID {
			c.head = h
		}
		c.pending += h.Pending
	}
	out := make([]chanHead, len(order))
	for i, ch := range order {
		out[i] = *byChan[ch]
	}
	slices.SortFunc(out, func(a, b chanHead) int { return cmp.Compare(a.head.ID, b.head.ID) })
	return out
}

// nextPost is the row to send next: of the channels whose next row is due, the one with the
// lowest id. A row waiting on its channel holds back that channel's later rows only; a row whose
// last failure was on another channel than the one it now resolves to is due at once, its
// attempts starting over.
func nextPost(heads []head, chans map[string]snowflake.ID, now time.Time) (chanHead, bool) {
	for _, c := range channelHeads(heads, chans) {
		if c.head.WaitChannel != 0 && c.head.WaitChannel != c.channel {
			c.head.NextAt, c.head.Attempts, c.head.LastError = time.Time{}, 0, ""
		}
		if !c.head.NextAt.After(now) {
			return c, true
		}
	}
	return chanHead{}, false
}

// send sends due outbox rows, oldest first per channel, for at most sendRows messages and
// sendBudget, after dropping the rows past 7 days unsent and resolving each repository with
// unsent rows (resolve). While posts are off it sends nothing and deletes the unsent rows
// instead; in Shadow it renders them, logs each as would announce and deletes it (wouldSend).
// Only the database's errors are returned, and errBudget when the budget ended during a read; a
// row's failure is its state.
func (m *Module) send(ctx context.Context, s *Settings) error {
	if !s.Enabled {
		return m.dropUnsent(ctx)
	}
	if err := m.dropExpired(ctx); err != nil {
		return err
	}
	filter := m.idx.Filter()
	budget, cancel := m.sendBudget(ctx)
	defer cancel()
	repos, chans, err := m.resolve(budget, s)
	if err != nil {
		return m.budgetOr(budget, err)
	}
	if m.inShadow {
		return m.budgetOr(budget, m.wouldSend(ctx, budget, repos, chans, filter))
	}
	for sent := 0; sent < sendRows && budget.Err() == nil; {
		heads, err := unsentHeads(budget, m.pool, m.guild)
		if err != nil {
			return m.budgetOr(budget, err)
		}
		next, ok := nextPost(heads, chans, m.now())
		if !ok {
			return nil
		}
		called, err := m.sendRow(ctx, budget, next, repos[next.head.URL], filter)
		if errors.Is(err, errBudget) {
			return nil
		}
		if err != nil {
			return err
		}
		if called {
			sent++
		}
	}
	return nil
}

// wouldSend is Shadow's send (ADR 0020 §1): each unsent row of a present repository with a
// channel is rendered, logged as would announce with its channel and size, and deleted, within
// budget; a row of a repository without a channel waits, as it does On. Nothing is sent.
func (m *Module) wouldSend(ctx, budget context.Context, repos map[string]extindex.Repo, chans map[string]snowflake.ID,
	filter extindex.Filter,
) error {
	for budget.Err() == nil {
		heads, err := unsentHeads(budget, m.pool, m.guild)
		if err != nil {
			return err
		}
		cs := channelHeads(heads, chans) // no send waits in Shadow: the oldest head is next
		if len(cs) == 0 {
			return nil
		}
		next := cs[0]
		h := next.head
		raw, found, err := readPost(budget, m.pool, m.guild, h.ID)
		if err != nil {
			return err
		}
		if found {
			var would post
			if pub, derr := decodeDiff(raw); derr == nil {
				would, _ = postRenderer(repos[h.URL], filter).render(pub)
			}
			m.wouldAnnounce.Add(1)
			m.log.InfoContext(ctx, "would announce", slog.String("url", h.URL), slog.Int64("post", h.ID),
				slog.Uint64("channel", uint64(next.channel)), slog.Int("embeds", len(would.embeds)),
				slog.Bool("partial", would.partial))
		}
		if err := deletePost(budget, m.pool, m.guild, h.ID); err != nil {
			return err
		}
	}
	return nil
}

// budgetOr is errBudget when the run's budget has ended (so err is the budget's), else err.
func (*Module) budgetOr(budget context.Context, err error) error {
	if err != nil && budget.Err() != nil {
		return errBudget
	}
	return err
}

// sendRow sends one row to its channel. called reports whether Discord was called. errBudget
// is the run's budget (or the job's context) ending: a call it cut leaves the row as it was
// unless the row has already had a full call, when it counts as a failed attempt.
func (m *Module) sendRow(ctx, budget context.Context, c chanHead, rp extindex.Repo, filter extindex.Filter) (called bool, err error) {
	h := c.head
	raw, found, err := readPost(budget, m.pool, m.guild, h.ID)
	if err != nil || !found {
		return false, m.budgetOr(budget, err)
	}
	pub, err := decodeDiff(raw)
	if err != nil {
		m.log.WarnContext(ctx, "undecodable post dropped", slog.String("url", h.URL), slog.Int64("post", h.ID),
			slog.Any("err", err))
		return false, m.budgetOr(budget, deletePost(budget, m.pool, m.guild, h.ID))
	}
	r := postRenderer(rp, filter)
	p, ok := r.render(pub)
	if !ok {
		m.log.InfoContext(ctx, "post filtered out", slog.String("url", h.URL), slog.Int64("post", h.ID))
		return false, m.budgetOr(budget, deletePost(budget, m.pool, m.guild, h.ID))
	}
	ch, cached := m.chans.Channel(c.channel)
	if cached && !slices.Contains(textChannels(), ch.Type()) {
		return false, m.budgetOr(budget, m.delay(budget, c, sendFailure{reason: reasonNotText}))
	}
	mc, file := r.message(h.ID, pub, p, ch, cached)
	msg, full, err := m.deliver(budget, c.channel, h, mc, file)
	if classifySend(err).invalid {
		minimal, _ := r.renderMinimal(pub) // posts whatever render posted
		var more int
		msg, more, err = m.deliver(budget, c.channel, h, discord.MessageCreate{Embeds: minimal.embeds}, nil)
		full += more
		if classifySend(err).invalid {
			m.log.WarnContext(ctx, "post refused", slog.String("url", h.URL), slog.Int64("post", h.ID),
				slog.Int("changes", pub.total()), slog.Any("err", err))
			return true, m.budgetOr(budget, deletePost(budget, m.pool, m.guild, h.ID))
		}
	}
	switch {
	case err != nil && budget.Err() != nil:
		if h.Attempts > 0 || full > 0 {
			// The cut call may have reached Discord: the row's next try keeps to the nonce window.
			if derr := m.delay(ctx, c, sendFailure{reason: reasonTimeout, ambiguous: true, timeout: true}); derr != nil {
				return true, derr
			}
		}
		return true, errBudget
	case err != nil:
		return true, m.delay(ctx, c, classifySend(err))
	}
	return true, markSent(ctx, m.pool, m.guild, h.ID, m.now(), msg.ID, hasButton(msg, openID(h.ID)))
}

// message is post p of row id and its changes.md. A partial post has the button to the rest in a
// text channel, else the file: an announcement channel's posts are copied to other servers, where
// a press would reach the bot as another server's and be dropped, and an uncached channel may be
// one.
func (r *renderer) message(id int64, pub *publish, p post, ch discord.GuildChannel, cached bool) (discord.MessageCreate, []byte) {
	mc := discord.MessageCreate{Embeds: p.embeds}
	switch {
	case !p.partial:
		return mc, nil
	case cached && ch.Type() == discord.ChannelTypeGuildText:
		mc.Components = []discord.LayoutComponent{r.openButton(id)}
		return mc, nil
	default:
		return mc, r.file(pub)
	}
}

// hasButton reports whether msg holds the button customID. The message Discord returned decides:
// it may be an earlier attempt's, returned for its nonce.
func hasButton(msg *discord.Message, customID string) bool {
	for c := range msg.AllComponents() {
		if b, ok := c.(discord.ButtonComponent); ok && b.CustomID == customID {
			return true
		}
	}
	return false
}

// deliver sends mc, with changes.md holding file unless it is nil, as row h's message. An
// ambiguous outcome of the row's first call, but a timeout (which a rate-limit wait can cause
// too), is retried at once with the same nonce, as part of the same attempt. full is the number of
// calls that failed without the budget cutting them.
func (m *Module) deliver(budget context.Context, channel snowflake.ID, h head, mc discord.MessageCreate, file []byte,
) (*discord.Message, int, error) {
	full := 0
	for {
		msg, err := m.create(budget, channel, h.ID, mc, file)
		if err == nil {
			return msg, full, nil
		}
		if budget.Err() != nil {
			return nil, full, err
		}
		full++
		if f := classifySend(err); !f.ambiguous || f.timeout || h.Attempts > 0 || full > 1 {
			return nil, full, err
		}
	}
}

// create sends one message, mc with its file, pinging nobody, with the row's nonce while it
// fits Discord's limit.
func (m *Module) create(budget context.Context, channel snowflake.ID, id int64, mc discord.MessageCreate, file []byte,
) (*discord.Message, error) {
	ctx, cancel := m.callCtx(budget)
	defer cancel()
	mc.AllowedMentions = &discord.AllowedMentions{}
	if nonce := noncePrefix + strconv.FormatInt(id, 10); len(nonce) <= maxNonce {
		mc.Nonce, mc.EnforceNonce = nonce, true
	}
	if file != nil {
		mc.Files = []*discord.File{discord.NewFile(attachmentName, "", bytes.NewReader(file))}
	}
	msg, err := m.rest.CreateMessage(channel, mc, rest.WithCtx(ctx))
	if err != nil {
		return nil, fmt.Errorf("send post %d: %w", id, err)
	}
	return msg, nil
}

// sendFailure is a failed send, classified.
type sendFailure struct {
	reason    string
	ambiguous bool // the message may have been created: a timeout, a dropped connection, a 5xx
	timeout   bool // the call's time ran out, maybe waiting on its rate limit
	invalid   bool // Discord refused the message itself (50035)
}

// classifySend reads a send's error; the zero value for nil.
func classifySend(err error) sendFailure {
	if err == nil {
		return sendFailure{}
	}
	if !errors.As(err, new(*rest.Error)) {
		if errors.Is(err, context.DeadlineExceeded) {
			return sendFailure{reason: reasonTimeout, ambiguous: true, timeout: true}
		}
		return sendFailure{reason: reasonConnection, ambiguous: true}
	}
	f := discorderr.Classify(err)
	switch {
	case f.Code == rest.JSONErrorCodeUnknownChannel:
		return sendFailure{reason: reasonUnknownChannel}
	case f.Code == rest.JSONErrorCodeMissingAccess:
		return sendFailure{reason: reasonMissingAccess}
	case f.Code == rest.JSONErrorCodeLackPermissionsToPerformAction:
		return sendFailure{reason: reasonMissingPermissions}
	case f.Code == rest.JSONErrorCodeInvalidFormBody:
		return sendFailure{reason: "Discord error 50035", invalid: true}
	case f.Kind == discorderr.ServerError:
		return sendFailure{reason: "HTTP " + strconv.Itoa(f.Status), ambiguous: true}
	case f.Code != 0:
		return sendFailure{reason: "Discord error " + strconv.Itoa(int(f.Code))}
	default:
		return sendFailure{reason: "HTTP " + strconv.Itoa(f.Status)}
	}
}

// delay records a failed attempt of c's row to c's channel, its attempts plus one: an
// ambiguous outcome on the first attempt is tried again after resendAfter, inside the nonce
// window; anything else waits on the channel's backoff. Logged at warn on the row's first
// failure and when the kind of failure changes.
func (m *Module) delay(ctx context.Context, c chanHead, fail sendFailure) error {
	h := c.head
	attempts := h.Attempts + 1
	if h.Attempts == 0 || failureKind(fail.reason) != failureKind(h.LastError) {
		m.log.WarnContext(ctx, "post waiting", slog.String("url", h.URL), slog.Int64("post", h.ID),
			slog.Uint64("channel", uint64(c.channel)), slog.String("err", fail.reason), slog.Int("attempts", attempts))
	}
	wait := chanWait(attempts)
	if fail.ambiguous && attempts == 1 {
		wait = resendAfter
	}
	return delayPost(ctx, m.pool, m.guild, h.ID, attempts, fail.reason, m.now().Add(wait), c.channel)
}

// chanWait is a channel's wait after a row's n-th failed attempt: a minute × 2^(n−1), capped
// at an hour.
func chanWait(n int) time.Duration {
	d := minWait
	for i := 1; i < n && d < maxWait; i++ {
		d *= 2
	}
	return min(d, maxWait)
}

// dropExpired deletes the rows unsent past 7 days, logged at warn with their change counts;
// health is Degraded for an hour after.
func (m *Module) dropExpired(ctx context.Context) error {
	now := m.now()
	dropped, err := dropUnsentPosts(ctx, m.pool, m.guild, unsentPostTTL)
	if err != nil {
		return err
	}
	for _, d := range dropped {
		m.log.WarnContext(ctx, "unsent post dropped", slog.String("url", d.URL), slog.Int("changes", d.Changes))
	}
	if len(dropped) > 0 {
		n := len(dropped)
		if prev := m.dropped.Load(); prev != nil && now.Sub(prev.at) < droppedFor {
			n += prev.posts
		}
		m.dropped.Store(&dropMark{at: now, posts: n})
	}
	return nil
}

// resolve reads each repository with unsent rows from the index (ADR 0017 §5): present, its rows
// from before its feed's seed (an earlier feed of the URL) are deleted unsent and the rest go to
// its route's channel, else the default; removed, its rows are deleted unsent; unknown, they are
// held. It returns the present repositories and their channels (0 left out: the rows wait).
func (m *Module) resolve(ctx context.Context, s *Settings) (map[string]extindex.Repo, map[string]snowflake.ID, error) {
	heads, err := unsentHeads(ctx, m.pool, m.guild)
	if err != nil {
		return nil, nil, err
	}
	routes := s.routes()
	repos := map[string]extindex.Repo{}
	chans := map[string]snowflake.ID{}
	for _, h := range heads {
		r, seededAt, state, err := m.idx.Repository(ctx, m.pool, h.URL)
		if err != nil {
			return nil, nil, fmt.Errorf("read repository %s: %w", h.URL, err)
		}
		switch state {
		case extindex.RepoPresent:
			n, err := deleteOlderUnsent(ctx, m.pool, m.guild, h.URL, seededAt)
			if err != nil {
				return nil, nil, err
			}
			if n > 0 {
				m.log.InfoContext(ctx, "repository re-added", slog.String("url", h.URL), slog.Int64("posts", n))
			}
			repos[h.URL] = r
			if ch := s.channelFor(routes, h.URL); ch != 0 {
				chans[h.URL] = ch
			}
		case extindex.RepoRemoved:
			n, err := deleteUnsentOf(ctx, m.pool, m.guild, h.URL)
			if err != nil {
				return nil, nil, err
			}
			m.log.InfoContext(ctx, "repository removed", slog.String("url", h.URL), slog.Int64("posts", n))
		case extindex.RepoUnknown:
		}
	}
	return repos, chans, nil
}

// failureKind is a failure reason without its details: the text before the first colon.
func failureKind(reason string) string {
	kind, _, _ := strings.Cut(reason, ":")
	return kind
}

// channelFields are the fields of the channels whose next post waits after a failed attempt;
// waiting counts those that degrade the module.
func channelFields(chans []chanHead, now time.Time) (fields []core.Field, waiting int) {
	for _, c := range chans {
		if c.head.Attempts == 0 {
			continue
		}
		value, bad := channelProblem(c, now)
		if bad {
			waiting++
		}
		ch := c.channel
		if c.head.WaitChannel != 0 {
			ch = c.head.WaitChannel // the channel that failed, when the repository has moved since
		}
		fields = append(fields, core.Field{Name: discord.ChannelMention(ch), Value: fieldValue(value)})
	}
	return fields, waiting
}

// channelProblem is a waiting channel's health value: its unsent posts, the reason and the next
// try; degraded reports whether it degrades the module: the channel's own problem at once,
// other failures from the third attempt.
func channelProblem(c chanHead, now time.Time) (value string, degraded bool) {
	next := "due"
	switch d := c.head.NextAt.Sub(now); {
	case d >= time.Minute:
		next = "next " + duration.Format(d.Round(time.Minute))
	case d >= time.Second:
		next = "next " + duration.Format(d.Round(time.Second))
	}
	reason := discordfmt.Escape(c.head.LastError)
	if c.head.Attempts > 1 {
		reason += " (" + strconv.Itoa(c.head.Attempts) + "×)"
	}
	value = strconv.Itoa(c.pending) + " pending, " + reason + ", " + next
	return value, channelReason(c.head.LastError) || c.head.Attempts >= degradedAfter
}
