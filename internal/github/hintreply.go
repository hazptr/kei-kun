package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// hintJob is a hint to send: the issues to show for message by author in channel (a thread
// when thread), admitted at at; pkgs are the extensions its limits counted (hintedPkgs). image: its
// image names the extension, not its text.
type hintJob struct {
	channel, message, author snowflake.ID
	thread, image            bool
	issues                   []hintIssue
	pkgs                     []hintPkg
	at                       time.Time
}

// hinting reports whether hints run (on or trial) with channels, repositories and a token
// (without one every feature answers as if the index were empty, §3).
func (m *Module) hinting(s *Settings) bool {
	return s.Hints != HintsOff && len(s.HintChannels) > 0 && len(s.Repositories) > 0 && m.token != ""
}

// hintChannel reports whether ch is one of hint_channels or a thread under one, its parent
// from the channel cache only (an uncached thread counts as an unlisted channel, with no REST
// call); for a thread, also its name.
func (m *Module) hintChannel(s *Settings, ch snowflake.ID) (ok, thread bool, name string) {
	if slices.Contains(s.HintChannels, ch) {
		return true, false, ""
	}
	if m.discord.Caches == nil {
		return false, false, ""
	}
	th, cached := m.discord.Caches.GuildThread(ch)
	if !cached || th.ParentID() == nil || !slices.Contains(s.HintChannels, *th.ParentID()) {
		return false, false, ""
	}
	return true, true, th.Name()
}

// onHints is the hints' part of the chain step (§9). It never waits on Discord or GitHub (ADR
// 0014 §1): it reads the message, the settings, the caches (a thread's parent and name, the
// staff rule) and the published snapshot (extissues), and offers the hint on ctx, which OnMessage bounds
// with db.Bound.
func (m *Module) onHints(ctx context.Context, s *Settings, msg *core.Message) error {
	open := m.issues.Current()
	if open.Len() == 0 {
		return nil
	}
	text, thread, ok := m.hintable(s, msg)
	if !ok {
		return nil
	}
	named := open.Find(text)
	if len(named) == 0 || len(named) > maxHintExtensions {
		return nil
	}
	_, err := m.offerHint(ctx, s, open, askedBy(&msg.Event.Message, thread), named, false)
	return err
}

// TakeImage implements imagetext.Taker: the image of a message that may get a hint is wanted when its
// text names no extension. A text that names some decides alone, whatever kept its hint back. No limit
// is checked before the image is read.
func (m *Module) TakeImage(msg *core.Message) func(context.Context, imagetext.Text) bool {
	s := m.settings.Current()
	open := m.issues.Current()
	if msg.Claimed != "" || open.Len() == 0 || m.limits.isPaused(msg.Event.ChannelID, m.now()) {
		return nil
	}
	text, thread, ok := m.hintable(&s, msg)
	if !ok || len(open.Find(text)) > 0 {
		return nil
	}
	a := askedBy(&msg.Event.Message, thread)
	return func(ctx context.Context, text imagetext.Text) bool { return m.onImage(ctx, a, text.Lines) }
}

// onImage offers a hint about the one extension the lines read in a's image name; several get none, as
// a list. The settings, the channel and the snapshot are read again: the image took a while. It reports
// whether a hint was queued.
func (m *Module) onImage(ctx context.Context, a hintAsk, lines []imagetext.Line) (answered bool) {
	s := m.settings.Current()
	if !m.hinting(&s) {
		return false
	}
	listed, thread, _ := m.hintChannel(&s, a.channel)
	if !listed {
		return false
	}
	a.thread = thread
	texts := make([]string, len(lines))
	for i := range lines {
		texts[i] = lines[i].Text
	}
	open := m.issues.Current()
	named := open.Screen(texts)
	if len(named) != 1 {
		return false
	}
	bound, cancel := db.Bound(ctx)
	defer cancel()
	answered, err := m.offerHint(bound, &s, open, a, named, true)
	if err != nil && ctx.Err() == nil { // ctx ends with the bot
		m.log.ErrorContext(ctx, "hint from image", slog.Uint64("channel", uint64(a.channel)), slog.Any("err", err))
	}
	return answered
}

// hintAsk is a member's message that may get a hint.
type hintAsk struct {
	message, channel, author snowflake.ID
	thread                   bool // channel is one
	content                  string
}

func askedBy(msg *discord.Message, thread bool) hintAsk {
	return hintAsk{message: msg.ID, channel: msg.ChannelID, author: msg.Author.ID, thread: thread, content: msg.Content}
}

// offerHint gives a a hint about the extensions named, which its image names when image, unless the
// channel is paused or a limit holds it back: the in-memory ones, and only in a thread whose message
// they would admit the thread's stored ones (one statement, on ctx, which the caller bounds with
// db.Bound). Admitted, it takes the limits and queues the hint on the reply queue, keyed by channel; in
// trial and in Shadow (which read the stored limits but never write them) it logs the would-be hint
// instead and queues nothing. It reports whether one was queued.
func (m *Module) offerHint(ctx context.Context, s *Settings, open *extissues.Snapshot, a hintAsk, named []string, image bool,
) (queued bool, err error) {
	now := m.now()
	if m.limits.isPaused(a.channel, now) {
		return false, nil
	}
	waits := m.hintWaits(s)
	pkgs := m.hintLimits.mayAdmit(a.channel, a.author, aboutPkgs(open, named), a.thread, waits, now)
	if len(pkgs) == 0 {
		return false, nil
	}
	if a.thread {
		th, err := readThreadHints(ctx, m.stepDB, m.guild, a.channel)
		if err != nil {
			return false, fmt.Errorf("hints: %w", err)
		}
		pkgs = th.free(pkgs)
	}
	issues := pickIssues(open, pkgNames(pkgs))
	hinted, _ := hintedPkgs(issues)
	if len(issues) == 0 || !m.hintLimits.admit(a.channel, a.author, hinted, a.thread, waits, now) {
		return false, nil
	}
	j := &hintJob{
		channel: a.channel, message: a.message, author: a.author, thread: a.thread, image: image, issues: issues, pkgs: hinted, at: now,
	}
	if m.trialHints(s) {
		m.wouldHint(ctx, j, a.content)
		return false, nil
	}
	m.queueHint(ctx, j)
	return true, nil
}

// wouldHint logs and keeps j, a would-be hint to a message of content.
func (m *Module) wouldHint(ctx context.Context, j *hintJob, content string) {
	m.trial.add(j)
	attrs := []slog.Attr{
		slog.Uint64("channel", uint64(j.channel)), slog.Uint64("message", uint64(j.message)), slog.String("issues", issueNames(j.issues)),
	}
	if j.image {
		attrs = append(attrs, slog.String("source", "image"))
	}
	m.log.LogAttrs(ctx, slog.LevelInfo, "would hint", attrs...)
	m.would.Record(ctx, shadowlog.Entry{
		Kind: shadowlog.KindHint, Channel: j.channel, Message: j.message, Content: content, Users: []snowflake.ID{j.author},
		Detail: shadowlog.Detail{Links: hintLinks(j.issues), Image: j.image},
	})
}

// hintable decides whether msg may get a hint at all, before any name is matched: hints run, a
// member's own text in a hint channel or a thread under one, from a member not in
// github.hint_exempt, not pointing at an issue (in its content, or for a forum
// post's starter in the post's name too). It returns the text to match (hintText: a forum post's
// starter with the thread's name, its ID being the thread's) and whether the channel is a thread.
func (m *Module) hintable(s *Settings, msg *core.Message) (text string, thread, ok bool) {
	e := msg.Event
	if !m.hinting(s) || !memberText(&e.Message) {
		return "", false, false
	}
	listed, thread, name := m.hintChannel(s, e.ChannelID)
	if !listed {
		return "", false, false
	}
	if !thread || e.Message.ID != e.ChannelID {
		name = ""
	}
	if m.hintExempt(e.GuildID, e.Message.Author.ID, e.Message.Member) ||
		pointsAtIssue(name+"\n"+e.Message.Content, newRefRepos(configured(s), nil)) {
		return "", false, false
	}
	return hintText(e.Message.Content, name), thread, true
}

// hintExempt reports whether the author is in github.hint_exempt, from the caches. A guild or
// role the cache lacks reads as in no scope (ADR 0018 §9: an exemption is never granted to a
// member the rule can't be applied to), so the hint is sent; the miss is counted.
func (m *Module) hintExempt(guild, user snowflake.ID, member *discord.Member) bool {
	return m.inScope(guild, user, member, ScopeHintExempt)
}

// hintLinks are issues for the shadow log.
func hintLinks(issues []hintIssue) []shadowlog.Link {
	out := make([]shadowlog.Link, len(issues))
	for i := range issues {
		out[i] = issueLink(issues[i].issue.Repo, issues[i].issue.Number)
		out[i].Text = issueName(&issues[i])
	}
	return out
}

// issueNames are issues (issueName), separated by spaces.
func issueNames(issues []hintIssue) string {
	names := make([]string, len(issues))
	for i := range issues {
		names[i] = issueName(&issues[i])
	}
	return strings.Join(names, " ")
}

// issueName is h as `owner/name#123`, a fixed one with ` (fixed: Example Scans 1.6.33)` after it, in
// English as every text kept of what Shadow would have sent.
func issueName(h *hintIssue) string {
	name := h.issue.Repo + "#" + strconv.Itoa(h.issue.Number)
	if !h.fixed() {
		return name
	}
	exts := make([]string, len(h.names))
	for i := range h.names {
		exts[i] = shownName(h.names[i]) + " " + discordfmt.Truncate(discordfmt.Plain(h.versions[i]), maxVersion)
	}
	return msgWouldFixed(name, strings.Join(exts, ", ")).English()
}

// queueHint queues j's hint, keyed by its channel, so a thread's hints run one at a time and
// each sees the rows the one before stored. Dropped (the queue full, or abandoned at shutdown) or
// expired (queued over replyMaxAge), it gives back what the limits counted.
func (m *Module) queueHint(ctx context.Context, j *hintJob) {
	m.queue.Enqueue(ctx, actionq.Item{
		Key:    j.channel,
		Name:   "hints",
		Low:    true, // at most half the queue, the rest is the references'
		Routes: sendRoutes,
		Run:    func(ctx context.Context) error { return m.hint(ctx, j) },
		Drop: func() int {
			m.hintUnsent(j)
			return 1
		},
		Size: m.size(j),
	})
}

// hintUnsent gives back what the limits counted for j, whose hint went out to no one.
func (m *Module) hintUnsent(j *hintJob) {
	m.hintLimits.unsent(j.channel, j.author, j.pkgs, j.thread, j.at)
}

// hint sends j's hint. Hints no longer on, the channel paused, or in a thread the stored limits
// refusing it now (dismissed, at maxThreadHints, or every extension hinted meanwhile) sends
// nothing and gives back what the limits counted; so does a send that failed, and one to an image whose
// message is gone, which is no failure. In a thread the
// hint sent is stored, one row per extension, on the queue's bookkeeping context, so a hint that
// went out is stored though its time ran out.
func (m *Module) hint(ctx context.Context, j *hintJob) error {
	s := m.settings.Current()
	now := m.now()
	if s.Hints != HintsOn || !m.hinting(&s) || m.limits.isPaused(j.channel, now) {
		m.hintUnsent(j)
		return nil
	}
	issues := j.issues
	if j.thread {
		th, err := readThreadHints(ctx, m.pool, m.guild, j.channel)
		if err != nil {
			m.hintUnsent(j)
			return err
		}
		free := pkgNames(th.free(j.pkgs))
		issues = slices.DeleteFunc(slices.Clone(issues), func(h hintIssue) bool {
			return !slices.ContainsFunc(h.pkgs, func(p string) bool { return slices.Contains(free, p) })
		})
	}
	if len(issues) == 0 {
		m.hintUnsent(j)
		return nil
	}
	shown := make([]HintIssue, len(issues))
	for i := range issues {
		shown[i] = HintIssue{Issue: issues[i].issue, Extensions: issues[i].names, Versions: issues[i].versions}
	}
	sent, err := m.send(ctx, j.channel, HintReply(j.message, j.author, threadOf(j), shown, j.image))
	if err != nil {
		m.hintUnsent(j)
		switch {
		case errors.Is(err, errPaused):
			return nil
		case errors.Is(err, errGone):
			m.log.DebugContext(ctx, "image gone before its hint", slog.Uint64("channel", uint64(j.channel)))
			return nil
		}
		return err
	}
	m.hintsSent.Add(1)
	if j.image {
		m.hintsFromImages.Add(1)
	}
	if !j.thread {
		return nil
	}
	pkgs, repos := hintedPkgs(issues)
	bctx, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	return errors.Join(
		addThreadHints(bctx, m.pool, m.guild, j.channel, sent.ID, j.at, pkgs, repos),
		m.hintedMentions(bctx, &s, j, sent.ID, issues),
	)
}

// trialLog keeps the last would-be hints of trial for health (§2).
type trialLog struct {
	mu   sync.Mutex
	last []*hintJob // oldest first, at most maxTrialShown
}

// add records j as the latest would-be hint.
func (t *trialLog) add(j *hintJob) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.last) == maxTrialShown {
		t.last = slices.Delete(t.last, 0, 1)
	}
	t.last = append(t.last, j)
}

// values are the recorded would-be hints, newest first: the issues each would have named, linked to
// its channel.
func (t *trialLog) values(guild snowflake.ID) core.List {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(core.List, 0, len(t.last))
	for i := len(t.last) - 1; i >= 0; i-- {
		j := t.last[i]
		out = append(out, core.Link{
			Text: core.Literal(issueNames(j.issues)), URL: fmt.Sprintf("https://discord.com/channels/%s/%s", guild, j.channel),
		})
	}
	return out
}

// threadOf is j's thread for the Dismiss button: its channel in a thread, 0 outside one.
func threadOf(j *hintJob) snowflake.ID {
	if j.thread {
		return j.channel
	}
	return 0
}
