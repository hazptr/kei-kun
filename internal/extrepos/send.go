package extrepos

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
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
	noncePrefix = "extrepos-"
	maxNonce    = 25 // Discord's limit; a longer nonce is left out
)

// Permissions is what sending posts needs: seeing the channel, sending, the embeds and the
// summary's file (ADR 0010 §11).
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

// channelOf maps each repository to the channel its posts go to: its own, else the module's.
func channelOf(repos []repo, def snowflake.ID) map[string]snowflake.ID {
	out := make(map[string]snowflake.ID, len(repos))
	for _, r := range repos {
		out[r.url] = r.conf.Channel
		if r.conf.Channel == 0 {
			out[r.url] = def
		}
	}
	return out
}

// chanHead is a channel's next row, the lowest id among the heads of its repositories, and
// its number of unsent rows.
type chanHead struct {
	channel snowflake.ID
	head    head
	pending int
}

// channelHeads groups the repositories' heads by channel, in id order of their heads; a head
// whose repository isn't in chans (gone from the settings) is left out.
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
// sendBudget, after dropping the rows past 7 days unsent. Only the database's errors are
// returned; a row's failure is its state.
func (m *Module) send(ctx context.Context, s *Settings, repos []repo, feeds map[string]*feed) error {
	if err := m.dropExpired(ctx); err != nil {
		return err
	}
	langs, _ := parseLanguages(s.Languages) // Validate keeps it valid; an invalid one lists every language
	filter := Filter{Content: s.Content, Languages: langs}
	conf := make(map[string]repo, len(repos))
	for _, r := range repos {
		conf[r.url] = r
	}
	chans := channelOf(repos, s.Channel)
	budget, cancel := m.sendBudget(ctx)
	defer cancel()
	for sent := 0; sent < sendRows && budget.Err() == nil; {
		heads, err := unsentHeads(budget, m.pool, m.guild)
		if err != nil {
			return m.budgetOr(budget, err)
		}
		next, ok := nextPost(heads, chans, m.now())
		if !ok {
			return nil
		}
		r := conf[next.head.URL]
		var name string
		if f := feeds[r.url]; f != nil {
			name = f.RepoName
		}
		rp := Repo{Name: name, URL: r.url, Link: r.conf.Link, PageURL: r.conf.PageURL}
		called, err := m.sendRow(ctx, budget, next, rp, filter)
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
func (m *Module) sendRow(ctx, budget context.Context, c chanHead, rp Repo, filter Filter) (called bool, err error) {
	h := c.head
	raw, found, err := readPost(budget, m.pool, m.guild, h.ID)
	if err != nil || !found {
		return false, m.budgetOr(budget, err)
	}
	d, err := decodeDiff(raw)
	if err != nil {
		m.log.WarnContext(ctx, "undecodable post dropped", slog.String("url", h.URL), slog.Int64("post", h.ID),
			slog.Any("err", err))
		return false, m.budgetOr(budget, deletePost(budget, m.pool, m.guild, h.ID))
	}
	post, ok := Render(rp, d.Changes, d.Omitted, filter)
	if !ok {
		m.log.InfoContext(ctx, "post filtered out", slog.String("url", h.URL), slog.Int64("post", h.ID))
		return false, m.budgetOr(budget, deletePost(budget, m.pool, m.guild, h.ID))
	}
	if ch, ok := m.chans.Channel(c.channel); ok && !slices.Contains(textChannels(), ch.Type()) {
		return false, m.budgetOr(budget, m.delay(budget, c, sendFailure{reason: reasonNotText}))
	}
	msg, full, err := m.deliver(budget, c.channel, h, post)
	if classifySend(err).invalid {
		minimal, _ := RenderMinimal(rp, d.Changes, d.Omitted, filter) // posts whatever Render posted
		var more int
		msg, more, err = m.deliver(budget, c.channel, h, minimal)
		full += more
		if classifySend(err).invalid {
			m.log.WarnContext(ctx, "post refused", slog.String("url", h.URL), slog.Int64("post", h.ID),
				slog.Int("changes", len(d.Changes)+omittedTotal(d.Omitted)), slog.Any("err", err))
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
	return true, markSent(ctx, m.pool, m.guild, h.ID, m.now(), msg.ID)
}

// deliver sends post as row h's message. An ambiguous outcome of the row's first call, but a
// timeout (which a rate-limit wait can cause too), is retried at once with the same nonce, as
// part of the same attempt. full is the number of calls that failed without the budget cutting
// them.
func (m *Module) deliver(budget context.Context, channel snowflake.ID, h head, post Post) (*discord.Message, int, error) {
	full := 0
	for {
		msg, err := m.create(budget, channel, h.ID, post)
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

// create sends one message: embeds only and the summary's file, pinging nobody, with the
// row's nonce while it fits Discord's limit.
func (m *Module) create(budget context.Context, channel snowflake.ID, id int64, post Post) (*discord.Message, error) {
	ctx, cancel := m.callCtx(budget)
	defer cancel()
	mc := discord.MessageCreate{Embeds: post.Embeds, AllowedMentions: &discord.AllowedMentions{}}
	if nonce := noncePrefix + strconv.FormatInt(id, 10); len(nonce) <= maxNonce {
		mc.Nonce, mc.EnforceNonce = nonce, true
	}
	if post.Attachment != nil {
		mc.Files = []*discord.File{discord.NewFile(AttachmentName, "", bytes.NewReader(post.Attachment))}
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
	var re *rest.Error
	if !errors.As(err, &re) {
		if errors.Is(err, context.DeadlineExceeded) {
			return sendFailure{reason: reasonTimeout, ambiguous: true, timeout: true}
		}
		return sendFailure{reason: reasonConnection, ambiguous: true}
	}
	status := 0
	if re.Response != nil {
		status = re.Response.StatusCode
	}
	switch {
	case re.Code == rest.JSONErrorCodeUnknownChannel:
		return sendFailure{reason: reasonUnknownChannel}
	case re.Code == rest.JSONErrorCodeMissingAccess:
		return sendFailure{reason: reasonMissingAccess}
	case re.Code == rest.JSONErrorCodeLackPermissionsToPerformAction:
		return sendFailure{reason: reasonMissingPermissions}
	case re.Code == rest.JSONErrorCodeInvalidFormBody:
		return sendFailure{reason: "Discord error 50035", invalid: true}
	case status >= http.StatusInternalServerError:
		return sendFailure{reason: "HTTP " + strconv.Itoa(status), ambiguous: true}
	case re.Code != 0:
		return sendFailure{reason: "Discord error " + strconv.Itoa(int(re.Code))}
	default:
		return sendFailure{reason: "HTTP " + strconv.Itoa(status)}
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

func omittedTotal(o map[ChangeKind]int) int {
	n := 0
	for _, c := range o {
		n += c
	}
	return n
}

// dropExpired deletes the rows unsent past 7 days, logged at warn with their change counts;
// health is Degraded for an hour after.
func (m *Module) dropExpired(ctx context.Context) error {
	now := m.now()
	dropped, err := dropUnsentPosts(ctx, m.pool, m.guild, now.Add(-unsentPostTTL))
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
