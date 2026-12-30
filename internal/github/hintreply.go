package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// hintJob is a hint to send: the updates and the issues to show for message by author in channel (a thread
// when thread), admitted at at; pkgs are what its limits counted (hintedPkgs, updateKeys). image: its
// image names the extension, not its text.
type hintJob struct {
	channel, message, author snowflake.ID
	thread, image            bool
	updates                  []hintUpdate
	issues                   []hintIssue
	pkgs                     []hintPkg
	at                       time.Time
}

// hinting reports whether hints run (on or trial) with channels, repositories and a token
// (without one every feature answers as if the index were empty, §3).
func (m *Module) hinting(s *Settings) bool {
	return s.Hints != HintsOff && len(s.HintChannels) > 0 && len(s.Repositories) > 0 && m.token != ""
}

// onHints is the hints' part of the chain step (§9). It never waits on Discord or GitHub (ADR
// 0014 §1): it reads the message, the settings, the caches (a thread's parent and name, the
// author's roles) and the published snapshots (extissues, extstatus), and offers the hint on ctx, which OnMessage bounds
// with db.Bound.
func (m *Module) onHints(ctx context.Context, s *Settings, msg *core.Message) error {
	k := m.known()
	if k.none() {
		return nil
	}
	text, thread, ok := m.hintable(s, msg)
	if !ok {
		return nil
	}
	named := k.namedIn(text)
	if len(named) == 0 || len(named) > maxHintExtensions {
		return nil
	}
	_, err := m.offerHint(ctx, s, k, askedBy(&msg.Event.Message, thread), named, false)
	return err
}

// TakeText implements imagetext.Taker: the image of a message that may get a hint is wanted when its
// text names no extension, one an earlier step answered included (ClaimedText). A text that names some decides
// alone (decides), whatever kept its hint back. No limit
// is checked before the image is read. Logs aren't wanted: the names in them have nothing to do with the
// member's problem (ADR 0028).
func (m *Module) TakeText(msg *core.Message) imagetext.Take {
	s := m.settings.Current()
	k := m.known()
	if msg.ClaimedWhole() || k.none() || m.limits.isPaused(msg.Event.ChannelID, m.now()) {
		return imagetext.Take{}
	}
	text, thread, ok := m.hintable(&s, msg)
	if !ok || k.decides(text) {
		return imagetext.Take{}
	}
	a := askedBy(&msg.Event.Message, thread)
	return imagetext.Take{Image: true, Read: func(ctx context.Context, _ imagetext.Source, text imagetext.Text) bool {
		return m.onImage(ctx, a, text.Lines)
	}}
}

// onImage offers a hint about the one extension the lines read in a's image name; several get none, as
// a list. The settings, the channel and the snapshot are read again: the image took a while. It reports
// whether a hint was queued.
func (m *Module) onImage(ctx context.Context, a hintAsk, lines []imagetext.Line) (answered bool) {
	s := m.settings.Current()
	if !m.hinting(&s) {
		return false
	}
	th, listed := m.under(s.HintChannels, a.channel)
	if !listed {
		return false
	}
	a.thread = th != nil
	texts := make([]string, len(lines))
	for i := range lines {
		texts[i] = lines[i].Text
	}
	k := m.known()
	named := k.screenedIn(texts)
	if len(named) != 1 {
		return false
	}
	bound, cancel := db.Bound(ctx)
	defer cancel()
	answered, err := m.offerHint(bound, &s, k, a, named, true)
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

// offerHint gives a a hint about the extensions named in k, which its image names when image, unless the
// channel is paused or a limit holds it back: the in-memory ones, and only in a thread whose message
// they would admit the thread's stored ones (one statement, on ctx, which the caller bounds with
// db.Bound). Admitted, it takes the limits and queues the hint on the reply queue, keyed by channel; in
// trial and in Shadow (which read the stored limits but never write them) it logs the would-be hint
// instead and queues nothing. A message that links to the status channel is told of no update. It reports
// whether one was queued.
func (m *Module) offerHint(ctx context.Context, s *Settings, k known, a hintAsk, named []extstatus.Named, image bool,
) (queued bool, err error) {
	now := m.now()
	if m.limits.isPaused(a.channel, now) {
		return false, nil
	}
	waits := m.hintWaits(s)
	var updates []hintUpdate
	if !k.updates.PointedAt(a.content) {
		updates = slices.DeleteFunc(updatesOf(named), func(u hintUpdate) bool {
			return m.updates.Told(a.author, u.id, waits.memberPkg, now) // by an auto response
		})
	}
	pkgs := m.hintLimits.mayAdmit(a.channel, a.author, append(aboutPkgs(k.issues, packages(named)), updateKeys(updates)...), a.thread, waits, now)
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
	updates = keepUpdates(updates, pkgs)
	issues := pickIssues(k.issues, pkgNames(pkgs)) // no issue is listed under an update's key
	hinted, _ := hintedPkgs(issues)
	hinted = append(hinted, updateKeys(updates)...)
	if len(hinted) == 0 || !m.hintLimits.admit(a.channel, a.author, hinted, a.thread, waits, now) {
		return false, nil
	}
	j := &hintJob{
		channel: a.channel, message: a.message, author: a.author, thread: a.thread, image: image, updates: updates, issues: issues, pkgs: hinted, at: now,
	}
	if m.trialHints(s) {
		m.wouldHint(ctx, j, k.updates, a.content)
		return false, nil
	}
	for i := range updates {
		m.updates.Tell(a.author, updates[i].id, now)
	}
	m.queueHint(ctx, j)
	return true, nil
}

// wouldHint logs and counts j, a would-be hint to a message of content; updates holds its updates.
func (m *Module) wouldHint(ctx context.Context, j *hintJob, updates *extstatus.Snapshot, content string) {
	m.wouldHints.Add(1)
	attrs := []slog.Attr{
		slog.Uint64("channel", uint64(j.channel)), slog.Uint64("message", uint64(j.message)), slog.String("issues", issueNames(j.issues)),
	}
	links := make([]shadowlog.Link, 0, len(j.updates)+len(j.issues))
	if len(j.updates) > 0 {
		ids := make([]string, len(j.updates))
		for i := range j.updates {
			u := &j.updates[i]
			ids[i] = u.id
			if up, ok := updates.Get(u.id); ok {
				links = append(links, shadowlog.Link{Text: extstatus.Title(shownNames(u.names)).English(), URL: up.URL})
			}
		}
		attrs = append(attrs, slog.String("updates", strings.Join(ids, " ")))
	}
	if j.image {
		attrs = append(attrs, slog.String("source", "image"))
	}
	m.log.LogAttrs(ctx, slog.LevelInfo, "would hint", attrs...)
	m.would.Record(ctx, shadowlog.Entry{
		Kind: shadowlog.KindHint, Channel: j.channel, Message: j.message, Content: content, Users: []snowflake.ID{j.author},
		Detail: shadowlog.Detail{Links: append(links, hintLinks(j.issues)...), Image: j.image},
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
	th, listed := m.under(s.HintChannels, e.ChannelID)
	if !listed {
		return "", false, false
	}
	name := ""
	if th != nil && e.Message.ID == e.ChannelID {
		name = th.Name()
	}
	if m.inScope(e.GuildID, e.Message.Author.ID, e.Message.Member, ScopeHintExempt) ||
		pointsAtIssue(name+"\n"+e.Message.Content, newRefRepos(s.Repositories, nil)) {
		return "", false, false
	}
	return hintText(e.Message.Content, name), th != nil, true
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

// shownNames are names as the shadow log has them, each once.
func shownNames(names []string) string {
	out := distinctNames(names)
	for i := range out {
		out[i] = shownName(out[i])
	}
	return strings.Join(out, ", ")
}

// issueNames are issues (issueName), separated by spaces.
func issueNames(issues []hintIssue) string {
	names := make([]string, len(issues))
	for i := range issues {
		names[i] = issueName(&issues[i])
	}
	return strings.Join(names, " ")
}

// issueName is h as `owner/name#123`, a fixed one with ` (fixed: Example Scans 1.6.33)` after it, one of a
// removed extension with ` (removed: Example Scans)` and another site problem with ` (site problem)`, in
// English as every text kept of what Shadow would have sent.
func issueName(h *hintIssue) string {
	name := h.issue.Repo + "#" + strconv.Itoa(h.issue.Number)
	exts := make([]string, len(h.names))
	for i := range h.names {
		exts[i] = shownName(h.names[i])
		if h.versions != nil {
			exts[i] += " " + discordfmt.Truncate(discordfmt.Plain(h.versions[i]), maxVersion)
		}
	}
	switch all := strings.Join(exts, ", "); {
	case h.versions != nil:
		return msgWouldFixed(name, all).English()
	case h.removed != nil:
		return msgWouldRemoved(name, all).English()
	case h.issue.Site:
		return msgWouldSite(name).English()
	}
	return name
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
	m.untell(j, j.updates)
}

// untell takes back that j's author was told of updates.
func (m *Module) untell(j *hintJob, updates []hintUpdate) {
	for i := range updates {
		m.updates.Untell(j.author, updates[i].id, j.at)
	}
}

// hint sends j's hint. Hints no longer on, the channel paused, or in a thread the stored limits
// refusing it now (at maxThreadHints, or everything in it hinted meanwhile) sends
// nothing, nor does one of updates alone that ended meanwhile, and gives back what the limits counted; so does a send that failed, and one to an image whose
// message is gone, which is no failure. In a thread the
// hint sent is stored, one row per extension and per update, on the queue's bookkeeping context, so a hint that
// went out is stored though its time ran out.
func (m *Module) hint(ctx context.Context, j *hintJob) error {
	s := m.settings.Current()
	now := m.now()
	if s.Hints != HintsOn || !m.hinting(&s) || m.limits.isPaused(j.channel, now) {
		m.hintUnsent(j)
		return nil
	}
	issues, updates := j.issues, j.updates
	if j.thread {
		th, err := readThreadHints(ctx, m.pool, m.guild, j.channel)
		if err != nil {
			m.hintUnsent(j)
			return err
		}
		keys := th.free(j.pkgs)
		free := pkgNames(keys)
		updates = keepUpdates(updates, keys)
		issues = slices.DeleteFunc(slices.Clone(issues), func(h hintIssue) bool {
			return !slices.ContainsFunc(h.pkgs, func(p string) bool { return slices.Contains(free, p) })
		})
	}
	updates, told := m.stillUp(updates)
	if len(issues)+len(updates) == 0 {
		m.hintUnsent(j)
		return nil
	}
	shown := make([]HintIssue, len(issues))
	for i := range issues {
		shown[i] = HintIssue{Issue: issues[i].issue, Extensions: issues[i].names, Versions: issues[i].versions, Removed: issues[i].removed}
	}
	sent, err := m.send(ctx, j.channel, HintReply(j.message, shown, j.image, told...))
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
	left := slices.DeleteFunc(slices.Clone(j.updates), func(u hintUpdate) bool {
		return slices.ContainsFunc(updates, func(o hintUpdate) bool { return o.id == u.id })
	})
	m.hintLimits.untold(j.channel, j.author, updateKeys(left), j.thread, j.at)
	m.untell(j, left)
	if !j.thread {
		return nil
	}
	pkgs, repos := hintedPkgs(issues)
	pkgs = append(pkgs, updateKeys(updates)...)
	repos = append(repos, make([]string, len(updates))...)
	bctx, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	return errors.Join(
		addThreadHints(bctx, m.pool, m.guild, j.channel, sent.ID, j.at, pkgs, repos),
		m.hintedMentions(bctx, &s, j, sent.ID, issues),
	)
}

// stillUp are those of updates that are up now, and as a hint tells of them.
func (m *Module) stillUp(updates []hintUpdate) (still []hintUpdate, told []HintUpdate) {
	now := m.updates.Current()
	for _, u := range updates {
		if up, ok := now.Get(u.id); ok {
			still, told = append(still, u), append(told, HintUpdate{Update: up, Extensions: u.names})
		}
	}
	return still, told
}
