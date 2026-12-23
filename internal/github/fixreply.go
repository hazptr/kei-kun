package github

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"maps"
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
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// Telling the channels that wait (ADR 0027 §3).
const (
	// maxTells is the most channels told a run, tellEvery the least time between two messages in one.
	maxTells  = 5
	tellEvery = 10 * time.Minute
	// maxFixLines issues in one message, of at most maxContent units.
	maxFixLines = 10
	maxContent  = 2000
	// maxPings members pinged in one message, who asked within pingWindow.
	maxPings   = 5
	pingWindow = 14 * 24 * time.Hour
	// sendTimeout bounds one channel's read and send, recordTimeout the note of what came of it.
	sendTimeout   = 30 * time.Second
	recordTimeout = 5 * time.Second
	// membersPercent of the server's members cached is enough to take one who isn't for gone; memberWait is
	// how long that is waited for.
	membersPercent = 95
	memberWait     = 10 * time.Minute
	// maxVersion is the runes of a version in a message.
	maxVersion = 30
)

// tell sends what is due, a message per channel, the longest waiting first, channels whose last try
// came to nothing after the others. Each message is chosen from
// what is due at that moment, so an issue reopened meanwhile isn't in it. A channel Discord doesn't answer
// for is tried again on the next run.
func (m *Module) tell(ctx context.Context, repos []matchRepo) error {
	if m.awaitMembers() {
		return nil
	}
	skip, err := recentlyTold(ctx, m.pool, m.guild, m.now().Add(-tellEvery))
	if err != nil {
		return err
	}
	for range maxTells {
		if m.discord.Global != nil && !m.discord.Global.Until().IsZero() {
			return nil
		}
		s := m.settings.Current()
		if !m.fixing(&s) {
			return nil
		}
		due, err := dueMentions(ctx, m.pool, m.guild, repoKeys(repos), m.now().Add(-tellWindow))
		if err != nil {
			return err
		}
		maps.DeleteFunc(m.fixFailed, func(ch snowflake.ID, _ time.Time) bool {
			return !slices.ContainsFunc(due, func(d dueMention) bool { return d.channel == ch })
		})
		due = slices.DeleteFunc(due, func(d dueMention) bool {
			return skip[d.channel] || m.limits.isPaused(d.channel, m.now()) || !watched(repos, d.refKey, d.labels)
		})
		if len(due) == 0 {
			return nil
		}
		ch := slices.MinFunc(due, func(a, b dueMention) int { return m.fixFailed[a.channel].Compare(m.fixFailed[b.channel]) }).channel
		skip[ch] = true
		waiting := slices.DeleteFunc(due, func(d dueMention) bool { return d.channel != ch })
		done, err := m.tellChannel(ctx, &s, ch, waiting)
		if err != nil {
			return err
		}
		if done {
			delete(m.fixFailed, ch)
		} else {
			m.fixFailed[ch] = m.now()
		}
	}
	return nil
}

// awaitMembers reports whether to wait for the member cache to fill, at most memberWait each time.
func (m *Module) awaitMembers() bool {
	if m.membersCached() {
		m.tellFrom = time.Time{}
		return false
	}
	if m.tellFrom.IsZero() {
		m.tellFrom = m.now()
	}
	return m.now().Sub(m.tellFrom) < memberWait
}

// membersCached reports whether the cache holds the server's members, but for a few: they arrive in
// parts after a start or a new session.
func (m *Module) membersCached() bool {
	if m.discord.Caches == nil {
		return true
	}
	g, ok := m.discord.Caches.Guild(m.guild)
	return ok && m.discord.Caches.MembersLen(m.guild)*100 >= g.MemberCount*membersPercent
}

// tellChannel tells ch about waiting, or as many of them as fit one message; false when it has to be
// tried again. Only a database error is returned.
func (m *Module) tellChannel(ctx context.Context, s *Settings, ch snowflake.ID, waiting []dueMention) (bool, error) {
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	result, err := m.place(sctx, s, ch)
	if err != nil {
		m.log.WarnContext(ctx, "fixed reply waits: channel not read", slog.Uint64("channel", uint64(ch)), slog.Any("err", err))
		return false, nil
	}
	if result != "" {
		return true, m.recordTold(ctx, ch, waiting, result, nil)
	}
	batch, nonce := nextMessage(waiting)
	if batch, err = m.stillOut(ctx, batch); err != nil || len(batch) == 0 {
		return true, err
	}
	batch, done, err := m.stillAsked(sctx, ctx, s, ch, batch)
	if err != nil || len(batch) == 0 {
		return done, err
	}
	mc, batch, pinged := m.fixedMessage(s, batch)
	if m.trialFixed(s) {
		m.wouldFix.Add(1)
		m.log.InfoContext(ctx, "would reply fixed", slog.Uint64("channel", uint64(ch)), slog.String("issues", refNames(refsOf(batch))))
		m.would.Record(ctx, wouldFix(ch, batch, pinged))
		return true, m.recordTold(ctx, ch, batch, toldTrial, nil)
	}
	if nonce == "" {
		nonce = messageNonce(ch, batch)
	}
	mc.Nonce, mc.EnforceNonce = nonce, true
	err = markSending(ctx, m.pool, m.guild, ch, nonce, batch)
	if err != nil {
		return false, err
	}
	_, err = m.discord.REST.CreateMessage(ch, mc, rest.WithCtx(sctx))
	result = m.sendResult(ctx, ch, err)
	if result == "" {
		return false, nil // it may have been sent: the same nonce finds out on the next run
	}
	if result == toldSent {
		m.fixedSent.Add(1)
	} else {
		pinged = nil
	}
	return true, m.recordTold(ctx, ch, batch, result, pinged)
}

// wouldFix is the shadow log's entry of a message in ch about ms, pinging pinged.
func wouldFix(ch snowflake.ID, ms []dueMention, pinged []snowflake.ID) shadowlog.Entry {
	e := shadowlog.Entry{Kind: shadowlog.KindFixed, Channel: ch, Users: pinged}
	if len(ms) == 1 { // it replies to the message that named the issue
		e.Message = ms[0].message
	}
	for i := range ms {
		e.Detail.Links = append(e.Detail.Links, issueLink(ms[i].repoName, ms[i].number))
	}
	return e
}

// recordTold stores what came of telling ch about ms, though ctx has ended: a message sent and not
// recorded would be sent again.
func (m *Module) recordTold(ctx context.Context, ch snowflake.ID, ms []dueMention, result tellResult, pinged []snowflake.ID) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	return tellMentions(ctx, m.pool, m.guild, ch, ms, result, pinged, m.now())
}

// place is why ch can't be told, "" when it can: it is under fixed_channels and not a locked thread. An
// uncached one, as an archived thread is, is read from Discord. An error is one to try again.
func (m *Module) place(ctx context.Context, s *Settings, ch snowflake.ID) (tellResult, error) {
	th, ok := m.fixedChannel(s, ch)
	if ok && th == nil {
		return "", nil
	}
	if th == nil && m.discord.Caches != nil {
		if _, cached := m.discord.Caches.Channel(ch); cached {
			return toldGone, nil // moved, or no longer listed
		}
	}
	if th == nil {
		c, err := m.discord.REST.GetChannel(ch, rest.WithCtx(ctx))
		if err != nil {
			return m.readResult(ctx, ch, err)
		}
		switch t := c.(type) {
		case discord.GuildThread:
			th = &t
		case *discord.GuildThread:
			th = t
		}
	}
	switch {
	case th == nil || th.ParentID() == nil || !slices.Contains(s.FixedChannels, *th.ParentID()):
		return toldGone, nil
	case th.ThreadMetadata.Locked:
		return toldLocked, nil
	}
	return "", nil
}

// readResult is what a failed read of ch means.
func (m *Module) readResult(ctx context.Context, ch snowflake.ID, err error) (tellResult, error) {
	f := discorderr.Classify(err)
	switch {
	case f.Code == rest.JSONErrorCodeUnknownChannel:
		return toldGone, nil
	case discorderr.MissingPermissions(err):
		m.pauseFixed(ctx, ch, f)
		return toldNoPermission, nil
	}
	return "", fmt.Errorf("read channel %d: %w", ch, err)
}

// sendResult is what Discord's answer to a send in ch means; "" when the message may have been sent, or
// can still be.
func (m *Module) sendResult(ctx context.Context, ch snowflake.ID, err error) tellResult {
	if err == nil {
		return toldSent
	}
	f := discorderr.Classify(err)
	switch {
	case f.Code == rest.JSONErrorCodeUnknownChannel:
		return toldGone
	case discorderr.UnknownReference(err):
		return "" // deleted since it was read: the next run replies to the one before it, if any
	case f.Code == rest.JSONErrorCodeThreadLocked, f.Code == rest.JSONErrorCodeOperationOnArchivedThread:
		return toldLocked
	case discorderr.MissingPermissions(err):
		m.pauseFixed(ctx, ch, f)
		return toldNoPermission
	case f.Kind == discorderr.Refused:
		m.log.WarnContext(ctx, "fixed reply refused", slog.Uint64("channel", uint64(ch)), slog.Any("err", err))
		return toldFailed
	}
	m.log.WarnContext(ctx, "fixed reply waits: send failed", slog.Uint64("channel", uint64(ch)), slog.Any("err", err))
	return ""
}

// pauseFixed pauses ch, where Discord refused the bot for permissions, as for references.
func (m *Module) pauseFixed(ctx context.Context, ch snowflake.ID, f discorderr.Failure) {
	m.limits.pause(ch, m.now())
	m.log.WarnContext(ctx, "replies paused: missing permissions", slog.Uint64("channel", uint64(ch)), slog.Int("code", int(f.Code)))
}

// nextMessage are the mentions of one channel for its next message, at most maxFixLines, and the nonce
// it already has: the ones a message was being sent for before anything else, on their own, since it may
// have been sent.
func nextMessage(waiting []dueMention) (batch []dueMention, nonce string) {
	if i := slices.IndexFunc(waiting, func(d dueMention) bool { return d.nonce != "" }); i >= 0 {
		nonce = waiting[i].nonce
		for i := range waiting {
			if waiting[i].nonce == nonce {
				batch = append(batch, waiting[i])
			}
		}
		return batch, nonce
	}
	return slices.Clone(waiting[:min(len(waiting), maxFixLines)]), ""
}

// messageNonce names the message about ms in ch: the same closings give the same nonce, so Discord drops
// a repeat. At most 25 characters, Discord's limit.
func messageNonce(ch snowflake.ID, ms []dueMention) string {
	keys := make([]string, len(ms))
	for i := range ms {
		keys[i] = ms[i].repo + "#" + strconv.Itoa(ms[i].number) + "@" + strconv.FormatInt(ms[i].closed.UnixMicro(), 10)
	}
	slices.Sort(keys)
	sum := sha256.Sum256([]byte(ch.String() + " " + strings.Join(keys, " ")))
	return base64.RawURLEncoding.EncodeToString(sum[:18])
}

// stillOut are ms with the packages that are still as their fix says; a fix with none left is withdrawn,
// and waits for a newer version.
func (m *Module) stillOut(ctx context.Context, ms []dueMention) ([]dueMention, error) {
	var pkgs []string
	for i := range ms {
		for j := range ms[i].packages {
			pkgs = append(pkgs, ms[i].packages[j].Pkg)
		}
	}
	listed, err := m.catalogSrc.Listed(ctx, m.pool, pkgs)
	if err != nil {
		return nil, fmt.Errorf("fixes: %w", err)
	}
	out := make([]dueMention, 0, len(ms))
	for i := range ms {
		d := ms[i]
		left := stillThere(&d.fix, listed)
		if len(left) > 0 {
			d.packages = left
			out = append(out, d)
			continue
		}
		f := d.fix
		f.state, f.reason, f.decided = fixWaiting, reasonWithdrawn, m.now()
		if slices.ContainsFunc(f.packages, func(p fixPackage) bool { return len(listed[p.Pkg]) > 1 }) {
			f.reason = reasonSeveral
		}
		if err := updateFix(ctx, m.pool, m.guild, &f); err != nil {
			return nil, err
		}
		m.log.InfoContext(ctx, "fix withdrawn", slog.String("issue", refNames([]refKey{f.refKey})),
			slog.String("packages", packageNames(f.packages)), slog.String("reason", string(f.reason)))
	}
	return out, nil
}

// fixedMessage is the message about as many of ms as fit it, which of them those are, and whom it pings.
func (m *Module) fixedMessage(s *Settings, ms []dueMention) (discord.MessageCreate, []dueMention, []snowflake.ID) {
	for {
		pings := m.pings(s, ms)
		mc := FixedReply(fixLines(ms), pings)
		if len(ms) == 1 {
			mc.MessageReference = &discord.MessageReference{MessageID: &ms[0].message}
		}
		if len(ms) == 1 || discordfmt.Units(mc.Content) <= maxContent {
			return mc, ms, pings
		}
		ms = ms[:len(ms)-1]
	}
}

// pings are the members the message about ms pings, at most maxPings: who asked lately, wasn't pinged for
// this closing elsewhere, and is still neither a bot nor in github.fixed_no_ping.
func (m *Module) pings(s *Settings, ms []dueMention) []snowflake.ID {
	if !s.FixedPing {
		return nil
	}
	var out []snowflake.ID
	since := m.now().Add(-pingWindow)
	for i := range ms {
		d := &ms[i]
		if d.asker == 0 || slices.Contains(d.pinged, d.asker) || d.askedAt.Before(since) || slices.Contains(out, d.asker) || !m.mayPing(m.guild, d.asker, nil) {
			continue
		}
		if out = append(out, d.asker); len(out) == maxPings {
			break
		}
	}
	return out
}

// inServer reports whether the cache, which holds every member, holds user.
func (m *Module) inServer(user snowflake.ID) bool {
	if m.discord.Caches == nil {
		return false
	}
	_, ok := m.discord.Caches.Member(m.guild, user)
	return ok
}

// FixedLine is an issue a fixed reply is about: Extensions are its extensions that are out, or with
// Removed those that were removed.
type FixedLine struct {
	Repo       string // as linked
	Number     int
	Title      string
	Removed    bool
	Extensions []FixedExtension
}

// FixedExtension is an extension of a FixedLine; New is one there is nothing to update for.
type FixedExtension struct {
	Name, Version string
	New           bool
}

// fixLines are ms as a message shows them.
func fixLines(ms []dueMention) []FixedLine {
	out := make([]FixedLine, len(ms))
	for i := range ms {
		d := &ms[i]
		out[i] = FixedLine{Repo: d.repoName, Number: d.number, Title: d.title, Removed: d.reason == reasonRemoved}
		for _, p := range d.packages {
			out[i].Extensions = append(out[i].Extensions, FixedExtension{
				Name: p.Name, Version: p.Version, New: p.Kind == extindex.Added || p.Kind == extindex.Readded,
			})
		}
	}
	return out
}

// FixedReply is the message telling a channel that issues it asked about are out (ADR 0027 §3): a line per
// issue, removals last, pinging pings and nobody else, without link previews.
func FixedReply(lines []FixedLine, pings []snowflake.ID) discord.MessageCreate {
	r := newRenderer(core.Msg.English)
	var out, gone []string
	updates := map[string]bool{}
	for i := range lines {
		l := &lines[i]
		if l.Removed {
			gone = append(gone, r.fixedLine(l, len(lines) == 1))
			continue
		}
		out = append(out, r.fixedLine(l, len(lines) == 1))
		for _, e := range l.Extensions {
			if !e.New {
				updates[e.Name] = true
			}
		}
	}
	if len(updates) > 0 {
		out = append(out, r.text(msgFixedUpdate(len(updates))))
	}
	if len(lines) > 1 && len(gone) < len(lines) {
		out = slices.Insert(out, 0, r.text(msgFixedMany()))
	}
	text := strings.Join(append(out, gone...), "\n")
	if len(pings) > 0 {
		names := make([]string, len(pings))
		for i, id := range pings {
			names[i] = discord.UserMention(id)
		}
		text = r.text(msgFixedPing(strings.Join(names, " "), text))
	}
	return discord.MessageCreate{
		Content: text, AllowedMentions: &discord.AllowedMentions{Users: pings}, Flags: discord.MessageFlagSuppressEmbeds,
	}
}

// fixedLine is l's line, alone when it is the whole message.
func (r *renderer) fixedLine(l *FixedLine, alone bool) string {
	names := make([]string, len(l.Extensions))
	for i := range l.Extensions {
		e := &l.Extensions[i]
		if name := short(e.Name, maxHintName); l.Removed {
			names[i] = r.text(msgFixedName(name))
		} else {
			names[i] = r.text(msgFixedExtension(name, short(e.Version, maxVersion)))
		}
	}
	exts := strings.Join(names, r.text(msgFixedSep()))
	issue := r.text(msgTitle(r.linked(r.text(msgNumber(l.Number)), itemURL(l.Repo, l.Number, false)), short(l.Title, maxHintTitle)))
	switch {
	case l.Removed:
		return r.text(msgFixedRemoved(len(names), exts, issue))
	case alone:
		return r.text(msgFixedOne(exts, issue))
	}
	return r.text(msgFixedLine(exts, issue))
}
