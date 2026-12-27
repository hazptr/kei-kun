package emoji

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
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// The votes on suggestions (ADR 0022 §14): a Discord poll whose answers show the images as emoji of the bot's
// application. The database is the truth: the rows of a vote and of each image are there before anything is on
// Discord, and tidy settles what a failure or a crash left.

const (
	// votePermissions is what a vote needs in its channel: posting the poll and reading it.
	votePermissions = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionReadMessageHistory | discord.PermissionSendPolls

	// voteBudget bounds a start until its poll is sent, and settleBudget what follows: together less than the
	// route's limit.
	voteBudget   = 60 * time.Second
	settleBudget = 20 * time.Second
	// lookEvery is how often a vote's poll is read at most, and countEvery while Discord counts its votes, which
	// takes it seconds.
	lookEvery, countEvery = 15 * time.Second, 2 * time.Second
	// identityWait is how long the job waits for the bot's own ID, there from READY on.
	identityWait = time.Second
	// lateImage is how long an upload without an answer may still take effect.
	lateImage = time.Hour
	// clockSlack is how far the bot's clock may be from Discord's.
	clockSlack = time.Minute
	// pageOf is how many messages one read returns at most.
	pageOf = 100
)

// startVote starts a vote on the waiting suggestions ids, for length, which does end once it is over.
func (m *Module) startVote(ctx context.Context, ids []int64, length time.Duration, end voteEnd) (vote, Refusal, error) {
	channel := m.set.Current().VoteChannel
	switch {
	case channel == 0:
		return vote{}, refused(msgVoteNoChannel()), nil
	case m.self.ID() == 0: // it couldn't tell its own poll
		return vote{}, Refusal{Kind: Unavailable, Msg: msgDiscordUnavailable()}, nil
	}
	if missing := m.missingIn(channel); len(missing) > 0 {
		return vote{}, refused(core.MsgMissingPermission(strings.Join(missing, ", "))), nil
	}
	if !m.voting.TryAcquire(1) {
		return vote{}, Refusal{Kind: Busy, Msg: msgBusy()}, nil
	}
	defer m.voting.Release(1)
	// The start is done whether or not anyone waits for the answer, and the job settles whatever it leaves.
	defer m.tidied.Signal()
	owed := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(owed, voteBudget)
	defer cancel()
	now := m.now()
	v, err := m.suggestions.begin(ctx, channel, ids, now, now.Add(length), end)
	switch {
	case errors.Is(err, errVoteRuns):
		return vote{}, refused(msgVoteRunning()), nil
	case errors.Is(err, errNotWaiting):
		return vote{}, refused(msgVoteChanged()), nil
	case err != nil:
		if same, ok := errors.AsType[*sameNameError](err); ok {
			return vote{}, refused(msgVoteSameName(same.name)), nil
		}
		return vote{}, Refusal{}, err
	}
	poll, sendErr := m.post(ctx, &v, length)
	ctx, cancelSettle := context.WithTimeout(owed, settleBudget)
	defer cancelSettle()
	if sendErr == nil {
		if err := m.adopt(ctx, &v, poll); err != nil {
			return vote{}, Refusal{}, err
		}
		return v, Refusal{}, nil
	}
	m.log.WarnContext(ctx, "emoji vote not started", slog.Int64("vote", v.id), slog.Any("err", sendErr))
	if started, err := m.unstarted(ctx, &v, sendErr); err != nil {
		m.log.WarnContext(ctx, "emoji vote not settled", slog.Int64("vote", v.id), slog.Any("err", err))
	} else if started {
		return v, Refusal{}, nil
	}
	return vote{}, m.voteRefusal(channel, sendErr), nil
}

// errUnclear is a poll that may be on Discord.
var errUnclear = errors.New("no clear answer to the poll")

// imageError is Discord refusing a candidate's image.
type imageError struct {
	name string
	err  error
}

func (e *imageError) Error() string { return "upload an image: " + e.err.Error() }
func (e *imageError) Unwrap() error { return e.err }

// post uploads v's images and sends its poll.
func (m *Module) post(ctx context.Context, v *vote, length time.Duration) (*discord.Message, error) {
	answers := make([]discord.PollMedia, len(v.candidates))
	for i := range v.candidates {
		c := &v.candidates[i]
		id, err := m.uploadImage(ctx, v.id, c)
		if err != nil {
			return nil, err
		}
		answers[i] = discord.PollMedia{Text: &c.name, Emoji: &discord.PartialEmoji{ID: &id}}
	}
	poll := discord.NewPollCreate(m.locales.ForServer().Text(msgVoteQuestion()), answers...).
		WithDuration(int(length / time.Hour)).WithAllowMultiselect(true)
	mc := discord.MessageCreate{
		Poll: &poll, AllowedMentions: &discord.AllowedMentions{},
		Nonce: "emojivote-" + strconv.FormatInt(v.id, 10), EnforceNonce: true,
	}
	send := func() (*discord.Message, error) {
		cctx, cancel := context.WithTimeout(ctx, createTimeout)
		defer cancel()
		return m.rest.CreateMessage(v.channel, mc, rest.WithCtx(cctx))
	}
	msg, err := send()
	if err == nil {
		return msg, nil
	}
	if notDone(err) {
		return nil, fmt.Errorf("send the poll: %w", err)
	}
	// It may be there. The nonce makes Discord answer the same poll again with it, not with a second one.
	if msg, again := send(); again == nil {
		return msg, nil
	}
	return nil, fmt.Errorf("%w: %w", errUnclear, err)
}

// notDone reports whether a call that failed with err has done nothing for certain.
func notDone(err error) bool {
	return errors.Is(err, restlimit.ErrNotSent) || discorderr.Classify(err).Definite()
}

// uploadImage makes a candidate's image an emoji of the bot's application and returns its ID.
func (m *Module) uploadImage(ctx context.Context, voteID int64, c *candidate) (snowflake.ID, error) {
	b, ok, err := m.suggestions.image(ctx, c.id, c.hash)
	if err != nil {
		return 0, err
	}
	sn, known := Sniff(b)
	if !ok || !known {
		return 0, fmt.Errorf("the image of suggestion %d is unreadable", c.id)
	}
	now := m.now()
	name := fmt.Sprintf("vote_%d_%d", now.UnixMilli(), c.id)
	if storeErr := m.suggestions.uploading(ctx, voteID, c, name, now); storeErr != nil {
		return 0, storeErr
	}
	cctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	e, err := m.rest.CreateApplicationEmoji(m.app, discord.EmojiCreate{
		Name: name, Image: *discord.NewIconRaw(sn.Format.IconType(), b),
	}, rest.WithCtx(cctx))
	if err != nil {
		if discorderr.Classify(err).Kind == discorderr.Refused {
			return 0, &imageError{name: c.name, err: err}
		}
		return 0, fmt.Errorf("upload the image of suggestion %d: %w", c.id, err)
	}
	return e.ID, m.suggestions.uploaded(ctx, name, e.ID)
}

// adopt stores msg as v's poll.
func (m *Module) adopt(ctx context.Context, v *vote, msg *discord.Message) error {
	if msg.Poll != nil && msg.Poll.Expiry != nil {
		v.ends = *msg.Poll.Expiry
	}
	v.message = msg.ID
	if err := m.suggestions.polled(ctx, v.id, v.message, v.ends); err != nil {
		return err
	}
	m.voted.Signal()
	m.log.InfoContext(ctx, "emoji vote started", slog.Int64("vote", v.id), slog.Uint64("message", uint64(v.message)),
		slog.Int("emoji", len(v.candidates)), slog.Time("until", v.ends))
	return nil
}

// unstarted settles a start that failed with cause: a poll that may be on Discord is looked for, and without
// one the suggestions wait again. It reports whether the vote runs after all.
func (m *Module) unstarted(ctx context.Context, v *vote, cause error) (bool, error) {
	if errors.Is(cause, errUnclear) {
		return m.settleStart(ctx, v)
	}
	_, err := m.suggestions.release(ctx, v.id, time.Time{})
	return false, err
}

// settleStart looks for the poll of a vote whose start had no clear end: found, the vote runs; else its
// suggestions wait again.
func (m *Module) settleStart(ctx context.Context, v *vote) (bool, error) {
	msg, found, err := m.findPoll(ctx, v)
	if err != nil {
		return false, err
	}
	if found {
		return true, m.adopt(ctx, v, &msg)
	}
	_, err = m.suggestions.release(ctx, v.id, time.Time{})
	return false, err
}

// findPoll looks through the channel's messages from v's start for its poll; false without one, also in a
// channel that is gone or closed to the bot.
func (m *Module) findPoll(ctx context.Context, v *vote) (discord.Message, bool, error) {
	images, err := m.suggestions.imagesOf(ctx, v.id)
	if err != nil {
		return discord.Message{}, false, err
	}
	after, until := snowflake.New(v.started.Add(-clockSlack)), v.started.Add(voteBudget+clockSlack)
	for {
		cctx, cancel := context.WithTimeout(ctx, listTimeout)
		list, err := m.rest.GetMessages(v.channel, 0, 0, after, pageOf, rest.WithCtx(cctx))
		cancel()
		if voteChannelClosed(err) {
			return discord.Message{}, false, nil
		}
		if err != nil {
			return discord.Message{}, false, fmt.Errorf("look for the poll of emoji vote %d: %w", v.id, err)
		}
		for i := range list {
			if m.isPollOf(&list[i], images) {
				return list[i], true, nil
			}
			after = max(after, list[i].ID)
		}
		if len(list) < pageOf || after.Time().After(until) {
			return discord.Message{}, false, nil
		}
	}
}

// isPollOf reports whether msg is the bot's poll with a vote's images.
func (m *Module) isPollOf(msg *discord.Message, images map[snowflake.ID]bool) bool {
	if msg.Author.ID != m.self.ID() || msg.Poll == nil {
		return false
	}
	return slices.ContainsFunc(msg.Poll.Answers, func(a discord.PollAnswer) bool {
		e := a.PollMedia.Emoji
		return e != nil && e.ID != nil && images[*e.ID]
	})
}

// voteChannelClosed reports whether err is Discord refusing a channel that is gone or closed to the bot.
func voteChannelClosed(err error) bool {
	return discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownChannel || discorderr.MissingPermissions(err)
}

// pollGone reports whether err says the poll, or its channel, was deleted.
func pollGone(err error) bool {
	c := discorderr.Classify(err).Code
	return c == rest.JSONErrorCodeUnknownMessage || c == rest.JSONErrorCodeUnknownChannel
}

// missingIn names the permissions of a vote the bot lacks in channel; none when the caches can't tell.
func (m *Module) missingIn(channel snowflake.ID) []string {
	ch, ok := m.caches.Channel(channel)
	if !ok {
		return nil
	}
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil {
		return nil
	}
	return core.PermissionNames(votePermissions.Remove(m.caches.MemberPermissionsInChannel(ch, me)))
}

// voteRefusal is why a vote's call failed.
func (m *Module) voteRefusal(channel snowflake.ID, err error) Refusal {
	if ie, ok := errors.AsType[*imageError](err); ok {
		return refused(msgLine(ie.name, msgImageRefused()))
	}
	f := discorderr.Classify(err)
	switch {
	case errors.Is(err, errUnclear):
	case f.Kind == discorderr.RateLimited, errors.Is(err, restlimit.ErrNotSent) && f.Kind == discorderr.Timeout:
		return refused(msgRateLimited())
	case errors.Is(err, restlimit.ErrNotSent):
		return refused(msgOutOfTime())
	case f.Code == rest.JSONErrorCodeUnknownChannel:
		return refused(msgVoteChannelGone())
	case discorderr.MissingPermissions(err):
		if missing := m.missingIn(channel); len(missing) > 0 {
			return refused(core.MsgMissingPermission(strings.Join(missing, ", ")))
		}
		return refused(msgVoteNoAccess())
	case f.Kind == discorderr.Refused:
		return refused(msgVoteRefused())
	}
	return Refusal{Kind: Unavailable, Msg: msgDiscordUnavailable()}
}

// stopVote ends vote id now; one that ended already is left as it is.
func (m *Module) stopVote(ctx context.Context, id int64) (Refusal, error) {
	if !m.voting.TryAcquire(1) {
		return Refusal{Kind: Busy, Msg: msgBusy()}, nil
	}
	defer m.voting.Release(1)
	v, ok, err := m.suggestions.unfinished(ctx)
	if err != nil {
		return Refusal{}, err
	}
	if !ok || v.id != id {
		var last vote
		if last, ok, err = m.suggestions.last(ctx); err != nil || ok && last.id == id {
			return Refusal{}, err
		}
		return Refusal{Kind: NotFound, Msg: msgVotePollDeleted()}, nil
	}
	if v.message == 0 {
		return Refusal{Kind: Busy, Msg: msgBusy()}, nil
	}
	if !m.now().Before(v.ends) {
		return Refusal{}, nil
	}
	return m.expire(ctx, &v)
}

// expire ends v's poll.
func (m *Module) expire(ctx context.Context, v *vote) (Refusal, error) {
	cctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	msg, err := m.rest.ExpirePoll(v.channel, v.message, rest.WithCtx(cctx))
	m.looks.forget()
	defer m.voted.Signal() // its end may have moved
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleBudget)
	defer cancel()
	switch {
	case err == nil:
		m.log.InfoContext(ctx, "emoji vote stopped", slog.Int64("vote", v.id))
		if endErr := m.suggestions.end(sctx, v.id, m.now()); endErr != nil {
			return Refusal{}, endErr
		}
		return Refusal{}, m.read(sctx, v, msg)
	case discorderr.Classify(err).Code == rest.JSONErrorCodePollExpired:
		if endErr := m.suggestions.end(sctx, v.id, m.now()); endErr != nil {
			return Refusal{}, endErr
		}
		_, err = m.look(sctx, v) // why it can't be read the page says
		return Refusal{}, err
	case pollGone(err):
		released, goneErr := m.pollDeleted(sctx, v)
		if goneErr != nil || !released { // it was over: its result was stored meanwhile
			return Refusal{}, goneErr
		}
		return Refusal{Kind: NotFound, Msg: msgVotePollDeleted()}, nil
	}
	m.log.WarnContext(ctx, "stop emoji vote", slog.Int64("vote", v.id), slog.Any("err", err))
	return m.voteRefusal(v.channel, err), nil
}

// looks bounds how often a vote's poll is read, and keeps why that failed.
type looks struct {
	mu      sync.Mutex
	vote    int64
	at      time.Time
	problem core.Msg
}

// due reports whether v's poll is to be read now, by the caller alone.
func (l *looks) due(v *vote, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.vote != v.id {
		l.vote, l.at, l.problem = v.id, time.Time{}, core.Msg{}
	}
	every := lookEvery
	if !now.Before(v.ends) && l.problem.ID == "" {
		every = countEvery
	}
	if now.Sub(l.at) < every {
		return false
	}
	l.at = now
	return true
}

// done keeps how a look ended; the zero message for well.
func (l *looks) done(problem core.Msg) {
	l.mu.Lock()
	l.problem = problem
	l.mu.Unlock()
}

// last is how the last look ended.
func (l *looks) last() core.Msg {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.problem
}

// forget makes the next look due.
func (l *looks) forget() {
	l.mu.Lock()
	l.at = time.Time{}
	l.mu.Unlock()
}

// currentVote is the vote that isn't over, after a look at its poll when one is due, and why its poll can't be
// read; false without one.
func (m *Module) currentVote(ctx context.Context) (vote, core.Msg, bool, error) {
	v, ok, err := m.suggestions.unfinished(ctx)
	if err != nil || !ok || v.message == 0 {
		return v, core.Msg{}, ok, err
	}
	if !m.looks.due(&v, m.now()) {
		return v, m.looks.last(), true, nil
	}
	problem, err := m.look(ctx, &v)
	if err != nil {
		return vote{}, core.Msg{}, false, err
	}
	m.looks.done(problem)
	v, ok, err = m.suggestions.unfinished(ctx)
	return v, problem, ok, err
}

// look reads v's poll: its final votes are stored, and without it the suggestions wait again. It returns why the
// poll can't be read.
func (m *Module) look(ctx context.Context, v *vote) (core.Msg, error) {
	cctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	msg, err := m.rest.GetMessage(v.channel, v.message, rest.WithCtx(cctx))
	if err == nil {
		return core.Msg{}, m.read(ctx, v, msg)
	}
	if pollGone(err) {
		_, err = m.pollDeleted(ctx, v)
		return core.Msg{}, err
	}
	m.log.WarnContext(ctx, "read the poll of an emoji vote", slog.Int64("vote", v.id), slog.Any("err", err))
	return m.voteRefusal(v.channel, err).Msg, nil
}

// read stores what v's poll says: its end, and its votes once Discord has counted them for good.
func (m *Module) read(ctx context.Context, v *vote, msg *discord.Message) error {
	p := msg.Poll
	if p == nil || p.Results == nil || !p.Results.IsFinalized {
		if p != nil && p.Expiry != nil && p.Expiry.Before(v.ends) {
			return m.suggestions.end(ctx, v.id, *p.Expiry)
		}
		return nil
	}
	if len(p.Answers) != len(v.candidates) {
		return fmt.Errorf("emoji vote %d: a poll of %d answers for %d emoji", v.id, len(p.Answers), len(v.candidates))
	}
	counts := make(map[int]int, len(p.Results.AnswerCounts))
	for _, c := range p.Results.AnswerCounts {
		counts[c.ID] = c.Count
	}
	votes := make([]int32, len(p.Answers))
	for i, a := range p.Answers {
		if a.AnswerID != nil {
			votes[i] = int32(min(counts[*a.AnswerID], 1<<31-1)) //nolint:gosec // bounded
		}
	}
	ended := m.now()
	if p.Expiry != nil && p.Expiry.Before(ended) {
		ended = *p.Expiry
	}
	if err := m.suggestions.finish(ctx, v, votes, ended); err != nil {
		return err
	}
	m.log.InfoContext(ctx, "emoji vote over", slog.Int64("vote", v.id))
	m.voted.Signal()
	return nil
}

// pollDeleted ends a vote whose poll is gone before its final count was stored: its suggestions wait again, as
// new ones. False for one that is over: it keeps its result without the poll.
func (m *Module) pollDeleted(ctx context.Context, v *vote) (bool, error) {
	released, err := m.suggestions.release(ctx, v.id, m.now())
	if err != nil || !released {
		return false, err
	}
	m.log.InfoContext(ctx, "emoji vote ended: the poll was deleted", slog.Int64("vote", v.id))
	m.tidied.Signal()
	return true, nil
}

// addWinner adds suggestion id of a vote that is over to the server, under name.
func (m *Module) addWinner(ctx context.Context, a Actor, id int64, name string) (Result, Refusal, error) {
	if !m.voting.TryAcquire(1) {
		return Result{}, Refusal{Kind: Busy, Msg: msgBusy()}, nil
	}
	defer m.voting.Release(1)
	return m.addStored(ctx, a, id, name)
}

// addStored adds suggestion id of a vote that is over, under name, "" for its own. The caller holds voting.
func (m *Module) addStored(ctx context.Context, a Actor, id int64, name string) (Result, Refusal, error) {
	w, ok, err := m.suggestions.winner(ctx, id)
	switch {
	case err != nil:
		return Result{}, Refusal{}, err
	case !ok:
		return Result{}, Refusal{Kind: NotFound}, nil
	case w.added:
		return Result{}, refused(msgVoteAdded()), nil
	}
	prep, refusal, err := m.Prepare(ctx, a, Input{
		Candidate: Candidate{Kind: KindVote, Name: w.name}, Upload: Upload{Size: len(w.image), Filename: w.name, Data: w.image},
	}, name)
	if err != nil || refusal.Kind != 0 {
		return Result{}, refusal, err
	}
	res, refusal, err := prep.Run(ctx)
	if err != nil || refusal.Kind != 0 {
		return Result{}, refusal, err
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleBudget)
	defer cancel()
	if err := m.suggestions.setAdded(sctx, id); err != nil { // the emoji is there: a second try finds its name in use
		if a.Via == ViaVote { // the job's finds the emoji
			return Result{}, Refusal{}, err
		}
		m.log.ErrorContext(sctx, "emoji of a vote added, not marked", slog.Int64("suggestion", id), slog.Any("err", err))
	}
	return res, Refusal{}, nil
}

// tidy deletes the uses before the last UseDays days and what else is older than keepSuggestions, settles a start
// a crash cut off, and deletes the images no vote needs.
func (m *Module) tidy(ctx context.Context) error {
	now := m.now()
	days, err := m.useStore.deleteOld(ctx, now)
	if err != nil {
		return err
	}
	if days > 0 {
		m.log.InfoContext(ctx, "old emoji uses deleted", slog.Int64("rows", days))
	}
	old := now.Add(-keepSuggestions)
	n, err := m.suggestions.deleteOld(ctx, old)
	if err != nil {
		return err
	}
	votes, err := m.suggestions.deleteOldVotes(ctx, old)
	if err != nil {
		return err
	}
	if n > 0 || votes > 0 {
		m.log.InfoContext(ctx, "old emoji suggestions deleted", slog.Int64("suggestions", n), slog.Int64("votes", votes))
	}
	if err = m.voting.Acquire(ctx, 1); err != nil {
		return fmt.Errorf("wait for the votes: %w", err)
	}
	defer m.voting.Release(1)
	v, ok, err := m.suggestions.unfinished(ctx)
	if err != nil {
		return err
	}
	if ok && v.message == 0 {
		started, err := m.settleStart(ctx, &v)
		if err != nil {
			return err
		}
		m.log.InfoContext(ctx, "emoji vote cut off at its start", slog.Int64("vote", v.id), slog.Bool("runs", started))
	}
	return m.deleteImages(ctx)
}

// deleteImages deletes the images no vote has any more from the bot's application. The caller holds voting.
func (m *Module) deleteImages(ctx context.Context) error {
	list, err := m.suggestions.unused(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(i voteImage) bool { return i.emoji == 0 }) {
		if err := m.findImages(ctx, list); err != nil {
			return err
		}
	}
	for _, i := range list {
		if i.emoji == 0 && m.now().Sub(i.made) < lateImage {
			continue
		}
		if i.emoji != 0 {
			cctx, cancel := context.WithTimeout(ctx, listTimeout)
			err := m.rest.DeleteApplicationEmoji(m.app, i.emoji, rest.WithCtx(cctx))
			cancel()
			if err != nil && discorderr.Classify(err).Code != rest.JSONErrorCodeUnknownEmoji {
				return fmt.Errorf("delete the application's emoji %d: %w", i.emoji, err)
			}
		}
		if err := m.suggestions.forgetImage(ctx, i.name); err != nil {
			return err
		}
	}
	return nil
}

// findImages sets the emoji of those in list whose upload had no answer, by their names among the bot's own
// uploads.
func (m *Module) findImages(ctx context.Context, list []voteImage) error {
	cctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	there, err := m.rest.GetApplicationEmojis(m.app, rest.WithCtx(cctx))
	if err != nil {
		return fmt.Errorf("list the application's emoji: %w", err)
	}
	own := make(map[string]snowflake.ID, len(there))
	for i := range there {
		if by := there[i].Creator; by != nil && by.ID == m.self.ID() {
			own[there[i].Name] = there[i].ID
		}
	}
	for i := range list {
		if list[i].emoji == 0 {
			list[i].emoji = own[list[i].name]
		}
	}
	return nil
}

// tidyStep is one round of the job. It starts before the gateway: without the bot's own ID a poll of its own
// can't be told from others.
func (m *Module) tidyStep(ctx context.Context) (time.Duration, error) {
	if m.self.ID() == 0 {
		return identityWait, nil
	}
	return tidyEvery, m.tidy(ctx)
}

// Jobs implements core.Worker: the one that tidies the uses, the suggestions and the votes, at the start, every
// tidyEvery, after each start of a vote and when a poll was deleted; the one that saves the uses; and the one that
// ends the votes (voteend.go).
func (m *Module) Jobs() []core.Job {
	return []core.Job{
		{Name: "suggestions", Run: func(ctx context.Context) error { return core.Loop(ctx, m.tidied, m.tidyStep) }},
		{Name: "votes", Run: func(ctx context.Context) error { return core.Loop(ctx, m.voted, m.endStep) }},
		{Name: "uses", Run: func(ctx context.Context) error { return core.Loop(ctx, nil, m.saveStep) }},
	}
}
