package updates

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/ownpost"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// What brings a post in line with its row, step by step, by a request after its change and by the job.
// Whoever does holds the token (Module.sending).

// step is one thing left to do for a post.
type step string

const (
	stepNone    step = ""
	stepFind    step = "find"    // it isn't confirmed: is it there?
	stepRemove  step = "remove"  // the update has ended
	stepLook    step = "look"    // it may have been deleted unseen
	stepEdit    step = "edit"    // it doesn't say what it should
	stepPublish step = "publish" // it isn't published yet
	// stepSend is staff's alone, kept only for why Discord refused to send one that isn't confirmed.
	stepSend step = "send"
)

// work is a step of an update's post, hold what Discord limits in a channel.
type (
	work struct {
		update uuid.UUID
		step   step
	}
	hold struct {
		channel snowflake.ID
		step    step
	}
)

// try is a step that failed: how often in a row, when it is done again, and why it failed.
type try struct {
	fails int
	again time.Time
	why   core.Msg // zero: nothing to say
}

const (
	// A step without an answer is done again after retryFirst, then after twice as long each time.
	retryFirst = 10 * time.Second
	retryMost  = 10 * time.Minute
	// retryRefused is for one Discord refused, retryMissing for want of permissions, which staff give.
	retryRefused = 10 * time.Minute
	retryMissing = time.Minute
	// holdLeast is for a limit that doesn't say how long, holdNotSent for a call its wait kept from being sent.
	holdLeast   = time.Second
	holdNotSent = ownpost.CallTimeout
	// late is how long after its try a post may still show up.
	late = time.Minute
)

// next is the step to do now for u's post, stepNone when there is none, or none before a later time. An edit
// that has to wait doesn't hold the publishing up.
func (m *Module) next(u *update) step {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range u.steps(m.updated(), m.seen[u.id] != m.session) {
		if !m.when(u, s).After(m.now()) {
			return s
		}
	}
	return stepNone
}

// steps are what is left to do for u's post, whichever can be done first. look: it may have been deleted unseen.
func (u *update) steps(updated string, look bool) []step {
	switch {
	case u.post.channel == 0:
		return nil
	case u.post.message == 0:
		return []step{stepFind}
	case u.state == StateEnded:
		return []step{stepRemove}
	case look:
		return []step{stepLook}
	}
	var out []step
	if u.outdated(updated) {
		out = append(out, stepEdit)
	}
	if u.unpublished() {
		out = append(out, stepPublish)
	}
	return out
}

// outdated reports whether u's post doesn't say what it should, or may not.
func (u *update) outdated(updated string) bool {
	return u.status() == StatusUp && u.post.sent != u.body(updated)
}

// updated is the last line's first word, in the server's language.
func (m *Module) updated() string { return m.locales.ForServer().Text(msgUpdated()) }

// when is the earliest time for s of u's post. The caller holds mu.
func (m *Module) when(u *update, s step) time.Time {
	again, held := m.tries[work{u.id, s}].again, m.holds[hold{u.post.channel, s}]
	if held.After(again) {
		return held
	}
	return again
}

// settle does what can be done now for u's post, and leaves the rest to the job: everything while the server isn't
// there. The caller holds the token.
func (m *Module) settle(ctx context.Context, u *update) error {
	for !m.off && m.ready() && ctx.Err() == nil {
		var err error
		s := m.next(u)
		switch s {
		case stepNone, stepSend:
			return nil
		case stepFind:
			_, err = m.find(ctx, u)
		case stepRemove:
			err = m.remove(ctx, u)
		case stepLook:
			err = m.look(ctx, u)
		case stepEdit:
			err = m.edit(ctx, u)
		case stepPublish:
			err = m.publish(ctx, u)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// find looks for u's post, which had no answer, among the messages after its try. When the update has ended
// meanwhile, one that isn't there is over; else it stays as it is, and staff can send it again. looked is false
// when Discord didn't say.
func (m *Module) find(ctx context.Context, u *update) (looked bool, err error) {
	if !m.sees(u, stepFind) {
		return false, nil
	}
	deletes := m.deleted()
	ids, err := ownpost.Find(ctx, m.rest, u.post.channel, m.self.ID(), message(u.post.sent), u.post.triedAt)
	switch {
	case ownpost.Gone(err):
		return true, m.over(ctx, u, "channel deleted")
	case err != nil:
		m.failure(ctx, u, stepFind, err)
		return false, nil
	}
	taken, err := known(ctx, m.pool, ids)
	if err != nil {
		return false, err
	}
	// Another update's post is that one's, whatever it says.
	if i := slices.IndexFunc(ids, func(id snowflake.ID) bool { return !taken[id] }); i >= 0 {
		return true, m.confirmed(ctx, u, ids[i], deletes)
	}
	if u.state == StateEnded && m.now().Sub(u.post.triedAt) > late {
		return true, m.over(ctx, u, "not found")
	}
	m.unanswered(u, stepFind, core.Msg{})
	return true, nil
}

// sees reports whether the bot may read u's post, for s, and notes what it lacks: without it Discord answers as if
// the post weren't there.
func (m *Module) sees(u *update, s step) bool {
	ch, ok := m.caches.Channel(u.post.channel)
	if !ok {
		return true // Discord says that it is deleted
	}
	missing := m.missing(ch, discord.PermissionViewChannel|toFind)
	if len(missing) > 0 {
		m.failed(u, s, retryMissing, missingMsg(missing))
	}
	return len(missing) == 0
}

// deleted is how many deletions there were so far.
func (m *Module) deleted() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deletes
}

// confirmed records that u's post is the message id. deletes is deleted from before it was known: when there
// was a deletion since, it may have been this message's, so it is looked for.
func (m *Module) confirmed(ctx context.Context, u *update, id snowflake.ID, deletes int) error {
	there := false
	if err := ownpost.Save(ctx, func(ctx context.Context) (err error) {
		there, err = confirm(ctx, m.pool, u, id)
		return err
	}); err != nil {
		return err
	}
	if !there { // its channel was deleted meanwhile
		u.post = post{}
		return nil
	}
	u.post.message = id
	m.tell(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tries, work{u.id, stepFind})
	delete(m.tries, work{u.id, stepSend})
	if m.deletes == deletes {
		m.seen[u.id] = m.session
	} else {
		delete(m.seen, u.id)
	}
	return nil
}

// unseen has the post of the update id looked for.
func (m *Module) unseen(id uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.seen, id)
}

// over records that u has no post, for why.
func (m *Module) over(ctx context.Context, u *update, why string) error {
	if err := ownpost.Save(ctx, func(ctx context.Context) error { return postOver(ctx, m.pool, u) }); err != nil {
		return err
	}
	m.log.InfoContext(ctx, "status post over", slog.Uint64("channel", uint64(u.post.channel)), slog.Uint64("message", uint64(u.post.message)), slog.String("reason", why))
	u.post = post{}
	m.tell(ctx)
	m.forget(u.id)
	return nil
}

// forget drops what is known of the update id's post and its tries, so what is left to do is done now.
func (m *Module) forget(id uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range []step{stepFind, stepRemove, stepLook, stepEdit, stepPublish, stepSend} {
		delete(m.tries, work{id, s})
	}
}

// done records that s of u's post is done, by a call that says the post is there.
func (m *Module) done(u *update, s step, session int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tries, work{u.id, s})
	m.seen[u.id] = session
}

// current is the session a call is made in.
func (m *Module) current() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.session
}

// remove deletes the post of u, which has ended.
func (m *Module) remove(ctx context.Context, u *update) error {
	err := ownpost.Call(ctx, func(opt rest.RequestOpt) error { return m.rest.DeleteMessage(u.post.channel, u.post.message, opt) })
	if err != nil && !ownpost.Gone(err) {
		m.failure(ctx, u, stepRemove, err)
		return nil
	}
	return m.over(ctx, u, "ended")
}

// look asks Discord whether u's post is still there.
func (m *Module) look(ctx context.Context, u *update) error {
	if !m.sees(u, stepLook) {
		return nil
	}
	session := m.current()
	err := ownpost.Call(ctx, func(opt rest.RequestOpt) error {
		_, err := m.rest.GetMessage(u.post.channel, u.post.message, opt)
		return err //nolint:wrapcheck // read by failure
	})
	switch {
	case ownpost.Gone(err):
		return m.over(ctx, u, "deleted")
	case err != nil:
		m.failure(ctx, u, stepLook, err)
		return nil
	}
	m.done(u, stepLook, session)
	return nil
}

// edit has u's post say what it should.
func (m *Module) edit(ctx context.Context, u *update) error {
	session, want := m.current(), u.body(m.updated())
	err := ownpost.Call(ctx, func(opt rest.RequestOpt) error {
		_, err := m.noRetry.UpdateMessage(u.post.channel, u.post.message, message(want).Update(), opt)
		return err //nolint:wrapcheck // read by failure
	})
	switch {
	case ownpost.Gone(err):
		return m.over(ctx, u, "deleted")
	case err != nil:
		m.failure(ctx, u, stepEdit, err)
		if errors.Is(err, restlimit.ErrNotSent) || discorderr.Classify(err).Definite() {
			return nil
		}
		return m.says(ctx, u, "") // it may say either: edited again, also back to what it said
	}
	if err := m.says(ctx, u, want); err != nil {
		return err
	}
	m.done(u, stepEdit, session)
	return nil
}

// says records that u's post says sent; "" when that isn't known.
func (m *Module) says(ctx context.Context, u *update, sent string) error {
	if err := ownpost.Save(ctx, func(ctx context.Context) error { return edited(ctx, m.pool, u.post.message, sent) }); err != nil {
		return err
	}
	u.post.sent = sent
	return nil
}

// publish sends u's post to the servers that follow its channel.
func (m *Module) publish(ctx context.Context, u *update) error {
	session := m.current()
	err := ownpost.Call(ctx, func(opt rest.RequestOpt) error {
		_, err := m.noRetry.CrosspostMessage(u.post.channel, u.post.message, opt)
		return err //nolint:wrapcheck // read by failure
	})
	switch {
	case ownpost.Gone(err):
		return m.over(ctx, u, "deleted")
	case err != nil && discorderr.Classify(err).Code != rest.JSONErrorCodeMessageAlreadyCrossposted:
		m.failure(ctx, u, stepPublish, err)
		return nil
	}
	if err := ownpost.Save(ctx, func(ctx context.Context) error { return published(ctx, m.pool, u.post.message) }); err != nil {
		return err
	}
	u.post.published = new(true)
	m.done(u, stepPublish, session)
	return nil
}

// failure notes that Discord didn't do s of u's post, and when it is asked again.
func (m *Module) failure(ctx context.Context, u *update, s step, err error) {
	f := discorderr.Classify(err)
	if f.Kind == discorderr.Cancelled && ctx.Err() != nil {
		return // the bot stops
	}
	m.log.WarnContext(ctx, "status post: call failed", slog.String("step", string(s)), slog.Uint64("channel", uint64(u.post.channel)), slog.Any("err", err))
	switch {
	case f.Kind == discorderr.RateLimited:
		m.held(u, s, max(discorderr.RetryAfter(err), holdLeast))
	case f.Kind == discorderr.Timeout && errors.Is(err, restlimit.ErrNotSent): // a limit's wait past the call's time
		m.held(u, s, holdNotSent)
	case f.Kind == discorderr.Refused:
		after := retryRefused
		if discorderr.MissingPermissions(err) {
			after = retryMissing
		}
		m.failed(u, s, after, m.why(u.post.channel, err))
	default:
		m.unanswered(u, s, msgNoAnswer())
	}
}

// held keeps s from every post in the channel of u's for wait.
func (m *Module) held(u *update, s step, wait time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.holds[hold{u.post.channel, s}] = m.now().Add(wait)
}

// why is why Discord refused a call in channel: the permissions the bot lacks there, or Discord's own words.
func (m *Module) why(channel snowflake.ID, err error) core.Msg {
	if ch, ok := m.caches.Channel(channel); ok && discorderr.MissingPermissions(err) {
		if missing := m.missing(ch, Permissions); len(missing) > 0 {
			return missingMsg(missing)
		}
	}
	return msgRefused(ownpost.Reason(err))
}

func missingMsg(names []string) core.Msg { return msgMissing(strings.Join(names, ", ")) }

// failed notes that s of u's post failed for why, to be tried again after after.
func (m *Module) failed(u *update, s step, after time.Duration, why core.Msg) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := work{u.id, s}
	m.tries[w] = try{fails: m.tries[w].fails + 1, again: m.now().Add(after), why: why}
}

// sendRefused keeps why Discord refused to send the update id's post once more; nothing tries that again.
func (m *Module) sendRefused(id uuid.UUID, why core.Msg) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tries[work{id, stepSend}] = try{why: why}
}

// unanswered is failed for a call without an answer: the wait doubles each time.
func (m *Module) unanswered(u *update, s step, why core.Msg) {
	m.mu.Lock()
	fails := m.tries[work{u.id, s}].fails
	m.mu.Unlock()
	m.failed(u, s, min(retryFirst<<min(fails, 10), retryMost), why)
}

// problem is what keeps u's post from being as it should, with the next try; zero for nothing.
func (m *Module) problem(u *update) try {
	m.mu.Lock()
	defer m.mu.Unlock()
	steps := u.steps(m.updated(), m.seen[u.id] != m.session)
	if slices.Contains(steps, stepFind) {
		steps = append(steps, stepSend)
	}
	for _, s := range steps {
		if t := m.tries[work{u.id, s}]; t.why.ID != "" {
			return t
		}
	}
	return try{}
}

// errNoAnswer: whether Discord made the post isn't known.
var errNoAnswer = errors.New("no answer from Discord")

// create sends u's post as stored: errNoAnswer when it may be there, and a refusal when it isn't.
func (m *Module) create(ctx context.Context, u *update) error {
	deletes := m.deleted()
	var posted *discord.Message
	err := ownpost.Call(ctx, func(opt rest.RequestOpt) (err error) {
		posted, err = m.rest.CreateMessage(u.post.channel, message(u.post.sent).Create(ownpost.Nonce(u.post.attempt)), opt)
		return err //nolint:wrapcheck // read below
	})
	if err == nil {
		m.log.InfoContext(ctx, "status update posted", slog.Uint64("channel", uint64(u.post.channel)), slog.Uint64("message", uint64(posted.ID)))
		return m.confirmed(ctx, u, posted.ID, deletes)
	}
	m.log.WarnContext(ctx, "status update not posted", slog.Uint64("channel", uint64(u.post.channel)), slog.Any("err", err))
	if !discorderr.Classify(err).Definite() {
		m.unanswered(u, stepFind, core.Msg{}) // it may show up a little later
		return errNoAnswer
	}
	if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownChannel {
		return refusal(msgChannelDeleted())
	}
	return refusal(m.why(u.post.channel, err))
}
