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
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// hintJob is a hint to send: the issues to show for message by author in channel (a thread
// when thread), admitted at at; pkgs are the extensions its limits counted (hintedPkgs).
type hintJob struct {
	channel, message, author snowflake.ID
	thread                   bool
	issues                   []hintIssue
	pkgs                     []string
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
// staff rule) and the published catalog map, applies the in-memory limits, and only in a thread
// whose message they would admit reads the thread's stored limits (one statement, on ctx, which
// OnMessage bounds with db.Bound). Admitted, it takes the limits and queues the hint on the reply
// queue, keyed by channel; in trial (which reads the stored limits but never writes them) it
// logs the would-be hint instead and queues nothing.
func (m *Module) onHints(ctx context.Context, s *Settings, msg *core.Message) error {
	c := m.catalog.Load()
	if c == nil || len(c.pkgs) == 0 {
		return nil
	}
	text, thread, ok := m.hintable(s, msg)
	if !ok {
		return nil
	}
	named := c.matcher.Find(text)
	if len(named) == 0 || len(named) > maxHintExtensions {
		return nil
	}
	e := msg.Event
	author := e.Message.Author.ID
	now := m.now()
	if m.limits.isPaused(e.ChannelID, now) {
		return nil
	}
	pkgs := m.hintLimits.mayAdmit(e.ChannelID, author, named, thread, now)
	if len(pickIssues(c, pkgs)) == 0 {
		return nil
	}
	if thread {
		th, err := readThreadHints(ctx, m.stepDB, m.guild, e.ChannelID)
		if err != nil {
			return fmt.Errorf("hints: %w", err)
		}
		if th.dismissed || th.hints >= maxThreadHints {
			return nil
		}
		pkgs = withoutPkgs(pkgs, th.pkgs)
	}
	issues := pickIssues(c, pkgs)
	hinted, _ := hintedPkgs(issues)
	if len(issues) == 0 || !m.hintLimits.admit(e.ChannelID, author, hinted, thread, now) {
		return nil
	}
	j := &hintJob{
		channel: e.ChannelID, message: e.Message.ID, author: author, thread: thread, issues: issues, pkgs: hinted, at: now,
	}
	if s.Hints == HintsTrial {
		m.trial.add(j)
		m.log.InfoContext(ctx, "would hint", slog.Uint64("channel", uint64(j.channel)),
			slog.Uint64("message", uint64(j.message)), slog.String("issues", issueNames(j.issues)))
		return nil
	}
	m.queueHint(ctx, j)
	return nil
}

// hintable decides whether msg may get a hint at all, before any name is matched: hints run, a
// member's own text in a hint channel or a thread under one, from a member who has none of
// hint_exempt_roles and isn't staff, not pointing at an issue (in its content, or for a forum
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
	// A guild message from a member carries its member, roles included; without one (never
	// expected) the member has no roles to exempt them, and the staff rule below reads it as a
	// member without roles.
	if e.Message.Member != nil && core.HasAnyRole(e.Message.Member.RoleIDs, s.HintExemptRoles) {
		return "", false, false
	}
	if !thread || e.Message.ID != e.ChannelID {
		name = ""
	}
	if !m.notStaff(e.GuildID, e.Message.Author.ID, e.Message.Member) ||
		pointsAtIssue(name+"\n"+e.Message.Content, newRefRepos(configured(s), nil)) {
		return "", false, false
	}
	return hintText(e.Message.Content, name), thread, true
}

// notStaff applies the staff rule to the author from the caches: true only when the rule can be
// applied and finds a member who isn't staff. A guild or role the cache lacks leaves the member
// unknown, and an unknown member isn't hinted (core.MemberFromCache: callers don't act).
func (m *Module) notStaff(guild, user snowflake.ID, member *discord.Member) bool {
	mem, err := core.MemberFromCache(m.discord.Caches, guild, user, member)
	return err == nil && !m.discord.Shared.Current().IsStaff(mem)
}

// issueNames are issues as `owner/name#123`, separated by spaces.
func issueNames(issues []hintIssue) string {
	names := make([]string, len(issues))
	for i := range issues {
		names[i] = issues[i].issue.Repo + "#" + strconv.Itoa(issues[i].issue.Number)
	}
	return strings.Join(names, " ")
}

// queueHint queues j's hint, keyed by its channel, so a thread's hints run one at a time and
// each sees the rows the one before stored. Dropped (the queue full, or abandoned at shutdown),
// it gives back what the limits counted.
func (m *Module) queueHint(ctx context.Context, j *hintJob) {
	m.queue.Enqueue(ctx, actionq.Item{
		Key:  j.channel,
		Name: "hints",
		Run:  func(ctx context.Context) error { return m.hint(ctx, j) },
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

// hint sends j's hint. Hints no longer on, the channel paused, the hint queued for longer than
// replyMaxAge, or in a thread the stored limits refusing it now (dismissed, at maxThreadHints,
// or every extension hinted meanwhile) sends nothing and gives back what the limits counted; so
// does a send that failed. In a thread the hint sent is stored, one row per extension, on the
// queue's bookkeeping context, so a hint that went out is stored though its time ran out.
func (m *Module) hint(ctx context.Context, j *hintJob) error {
	s := m.settings.Current()
	now := m.now()
	if s.Hints != HintsOn || !m.hinting(&s) || m.limits.isPaused(j.channel, now) || now.Sub(j.at) > replyMaxAge {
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
		if th.dismissed || th.hints >= maxThreadHints {
			m.hintUnsent(j)
			return nil
		}
		issues = slices.DeleteFunc(slices.Clone(issues), func(h hintIssue) bool {
			return !slices.ContainsFunc(h.pkgs, func(p string) bool { return !slices.Contains(th.pkgs, p) })
		})
	}
	if len(issues) == 0 {
		m.hintUnsent(j)
		return nil
	}
	shown := make([]extmatch.Issue, len(issues))
	for i := range issues {
		shown[i] = issues[i].issue
	}
	sent, err := m.send(ctx, j.channel, HintReply(j.message, j.author, threadOf(j), shown))
	if err != nil {
		m.hintUnsent(j)
		if errors.Is(err, errPaused) {
			return nil
		}
		return err
	}
	m.hintsSent.Add(1)
	if !j.thread {
		return nil
	}
	pkgs, repos := hintedPkgs(issues)
	bctx, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	return addThreadHints(bctx, m.pool, m.guild, j.channel, sent.ID, j.at, pkgs, repos)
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

// lines are the recorded would-be hints, newest first: `<#channel>: owner/name#1 …`.
func (t *trialLog) lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(t.last))
	for i := len(t.last) - 1; i >= 0; i-- {
		j := t.last[i]
		out = append(out, "<#"+j.channel.String()+">: "+discordfmt.EscapeInline(issueNames(j.issues)))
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
