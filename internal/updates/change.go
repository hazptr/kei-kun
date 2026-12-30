package updates

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/ownpost"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// What staff do with an update, from the dashboard and with /update. Each stores its change first, then settles the post as far
// as it can right now; a failure of that isn't one of the change's.

const (
	// changeTimeout bounds a change. It covers waiting for the one before, and its calls to Discord.
	changeTimeout = 25 * time.Second
	// turnTimeout is how much of that goes to waiting for the change before.
	turnTimeout = 12 * time.Second
	// answerIn is what is left of it for the row and the answer once Discord was asked.
	answerIn = 2 * time.Second
)

// The refusals of a change that aren't a field's; those are webapi.Refusals.
var (
	errGone     = errors.New("no such status update")
	errStale    = errors.New("status update changed since it was read")
	errRemoving = errors.New("the post isn't deleted yet")
	errOff      = errors.New("status updates are off")
	// errNotCached: the server isn't cached whole, so whether its channel is there isn't known.
	errNotCached = errors.New("server not cached")
)

// refusal refuses a change for msg, which is no field's.
func refusal(msg core.Msg) webapi.Refusals { return webapi.Refusals{{Msg: msg}} }

// begin waits for the change before and returns the context of this one: it isn't cut when the client goes
// away, as Discord may have been asked by then. end lets the next one go, and the job see what is left.
func (m *Module) begin(ctx context.Context) (own context.Context, end func(), err error) {
	turn, cancel := context.WithTimeout(ctx, turnTimeout)
	defer cancel()
	select {
	case m.sending <- struct{}{}:
	case <-turn.Done():
		return nil, nil, fmt.Errorf("wait for the change before: %w", turn.Err())
	}
	by, ok := ctx.Deadline()
	if !ok {
		by = time.Now().Add(changeTimeout)
	}
	own, stop := context.WithDeadline(context.WithoutCancel(ctx), by.Add(-answerIn))
	return own, func() { stop(); <-m.sending; m.wake.Signal() }, nil
}

// writtenError refuses to write the update id again, with other fields.
type writtenError struct{ id uuid.UUID }

func (*writtenError) Error() string { return "status update already written" }

// write stores in as the draft id, by by. One with that ID that says the same is given as it is: the
// answer to the first request got lost. When it says something else, the error is a *writtenError.
func (m *Module) write(ctx context.Context, id uuid.UUID, by snowflake.ID, in *Input) (u update, isNew bool, err error) {
	ctx, end, err := m.begin(ctx)
	if err != nil {
		return update{}, false, err
	}
	defer end()
	had, err := load(ctx, m.pool, m.guild, id)
	if err != nil && !errors.Is(err, errGone) {
		return update{}, false, err
	}
	f, bad, cleanErr := m.clean(ctx, in, had.names)
	if cleanErr != nil {
		return update{}, false, cleanErr
	}
	if err == nil {
		if !had.equal(&f) {
			return update{}, false, &writtenError{id}
		}
		return had, false, nil
	}
	if err := bad.Err(); err != nil {
		return update{}, false, err
	}
	if err := m.full(ctx, StateDraft, MaxDrafts, msgDraftsFull(MaxDrafts)); err != nil {
		return update{}, false, err
	}
	at := m.now()
	u = update{fields: f, id: id, state: StateDraft, createdBy: by, createdAt: at, updatedAt: at}
	if err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error { return insert(ctx, tx, m.guild, &u) }); err != nil {
		return update{}, false, err
	}
	return u, true, nil
}

// full refuses with msg when most updates are in state.
func (m *Module) full(ctx context.Context, state State, most int64, msg core.Msg) error {
	n, err := count(ctx, m.pool, m.guild, state)
	if err != nil {
		return err
	}
	if n >= most {
		return refusal(msg)
	}
	return nil
}

// rewrite changes the update id, as it was read at base, to say in, by by; changed is false when it says that
// already. The post of one that is up follows.
func (m *Module) rewrite(ctx context.Context, id uuid.UUID, by snowflake.ID, base time.Time, in *Input) (u update, changed bool, err error) {
	ctx, end, err := m.begin(ctx)
	if err != nil {
		return update{}, false, err
	}
	defer end()
	u, err = load(ctx, m.pool, m.guild, id)
	switch {
	case err != nil:
		return update{}, false, err
	case m.off && u.state != StateDraft:
		return update{}, false, errOff
	case !u.updatedAt.Equal(base):
		return update{}, false, errStale
	}
	f, bad, err := m.clean(ctx, in, u.names)
	if err != nil {
		return update{}, false, err
	}
	if err := bad.Err(); err != nil {
		return update{}, false, err
	}
	if u.published() {
		f.publish = true // Discord can't take it back
	}
	if u.equal(&f) {
		return u, false, nil
	}
	published, notNow := m.republish(&u, f.publish)
	if notNow != nil {
		return update{}, false, notNow
	}
	u.post.published = published
	u.fields = f
	u.editedBy, u.editedAt = by, m.now()
	u.updatedAt = u.editedAt
	if err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error { return change(ctx, tx, &u) }); err != nil {
		return update{}, false, err
	}
	m.tell(ctx)
	m.settleNow(ctx, &u)
	return u, true, nil
}

// republish is whether u's post is to be published once its Publish is publish. One that is turned on needs the
// server's channels.
func (m *Module) republish(u *update, publish bool) (*bool, error) {
	p := u.post.published
	switch {
	case u.post.channel == 0 || u.published():
		return p, nil
	case !publish:
		return nil, nil //nolint:nilnil // not to be published
	case p != nil:
		return p, nil
	case !u.publish && !m.ready():
		return nil, errNotCached
	case m.isNews(u.post.channel):
		return new(false), nil
	}
	return nil, nil //nolint:nilnil // not to be published
}

func (m *Module) isNews(channel snowflake.ID) bool {
	ch, ok := m.caches.Channel(channel)
	return ok && ch.Type() == discord.ChannelTypeGuildNews
}

// settleNow does what is left for u's post at once, whatever failed before. What fails now is the job's to do: the
// change stands.
func (m *Module) settleNow(ctx context.Context, u *update) {
	m.forget(u.id)
	if err := m.settle(ctx, u); err != nil {
		m.log.ErrorContext(ctx, "status post not settled", slog.Any("err", err))
	}
}

// target is the channel new updates are posted in, or why none can be.
func (m *Module) target() (discord.GuildChannel, error) {
	id := m.settings.Current().Channel
	if id == 0 {
		return nil, refusal(msgChannelNone())
	}
	if !m.ready() {
		return nil, errNotCached
	}
	ch, ok := m.caches.Channel(id)
	if !ok || !slices.Contains(channelTypes(), ch.Type()) {
		return nil, refusal(msgChannelDeleted())
	}
	if missing := m.missing(ch, Permissions); len(missing) > 0 {
		return nil, refusal(missingMsg(missing))
	}
	return ch, nil
}

// put posts the update id as it was read at base: a draft, one that has ended, or one whose post is gone. One
// that is up is given as it is; posted is false then. After a refusal it is what it was before.
func (m *Module) put(ctx context.Context, id uuid.UUID, base time.Time) (u update, posted bool, err error) {
	ctx, end, err := m.begin(ctx)
	if err != nil {
		return update{}, false, err
	}
	defer end()
	if m.off {
		return update{}, false, errOff
	}
	before, err := load(ctx, m.pool, m.guild, id)
	switch {
	case err != nil:
		return update{}, false, err
	case before.state == StateUp && before.post.channel != 0: // pressed twice
		return before, false, nil
	case before.post.channel != 0:
		return update{}, false, errRemoving
	case !before.updatedAt.Equal(base):
		return update{}, false, errStale
	}
	ch, err := m.target()
	if err != nil {
		return update{}, false, err
	}
	if before.state != StateUp {
		if err := m.full(ctx, StateUp, MaxUp, msgUpFull(MaxUp)); err != nil {
			return update{}, false, err
		}
	}
	u = before
	if err := m.start(ctx, &u, ch); err != nil {
		return update{}, false, err
	}
	unposted := m.create(ctx, &u)
	if bad, ok := errors.AsType[webapi.Refusals](unposted); ok {
		if saved := ownpost.Save(ctx, func(ctx context.Context) error { return refused(ctx, m.pool, &u, &before) }); saved != nil {
			m.log.ErrorContext(ctx, "refused status post kept", slog.Any("err", saved))
		}
		return update{}, false, bad
	}
	return m.sent(ctx, &u, unposted)
}

// start stores u as up, with the post that is about to be sent in ch.
func (m *Module) start(ctx context.Context, u *update, ch discord.GuildChannel) error {
	listed, err := m.index.Listed(ctx, m.pool, u.shown())
	if err != nil {
		return fmt.Errorf("read versions: %w", err)
	}
	if err := m.refresh(ctx, u, listed); err != nil {
		return err
	}
	at := m.now()
	u.state, u.postedAt, u.updatedAt = StateUp, at, at
	u.post = post{channel: ch.ID(), attempt: uuid.New(), triedAt: at}
	if u.publish && ch.Type() == discord.ChannelTypeGuildNews {
		u.post.published = new(false)
	}
	u.post.sent = u.body(m.updated())
	m.forget(u.id)
	return startPost(ctx, m.pool, u)
}

// sent is what a request that sent u's post answers, err being create's. One without an answer stays as it is, not
// confirmed.
func (m *Module) sent(ctx context.Context, u *update, err error) (update, bool, error) {
	if errors.Is(err, errNoAnswer) {
		return *u, true, nil
	}
	if err != nil {
		return update{}, false, err
	}
	m.settleNow(ctx, u) // published, and changed since it was first sent
	return *u, true, nil
}

// again sends the post of the update id, which isn't confirmed, unless it is there after all; sent is false for
// one that is confirmed, or has no post, which is given as it is. A refused one stays as it is, with the reason: the
// first may still arrive.
func (m *Module) again(ctx context.Context, id uuid.UUID) (u update, sent bool, err error) {
	ctx, end, err := m.begin(ctx)
	if err != nil {
		return update{}, false, err
	}
	defer end()
	if m.off {
		return update{}, false, errOff
	}
	u, err = load(ctx, m.pool, m.guild, id)
	if err != nil || u.status() != StatusNotConfirmed {
		return u, false, err
	}
	if !m.ready() {
		return update{}, false, errNotCached
	}
	m.forget(id)
	looked, err := m.find(ctx, &u)
	switch {
	case err != nil:
		return update{}, false, err
	case u.status() != StatusNotConfirmed:
		m.settleNow(ctx, &u)
		return u, true, nil
	case !looked:
		why := m.problem(&u).why
		if why.ID == "" {
			why = msgNoAnswer()
		}
		return update{}, false, refusal(why)
	}
	u.post.triedAt = m.now() // where the next look starts, should this one have no answer either
	if err := tryAgain(ctx, m.pool, &u); err != nil {
		return update{}, false, err
	}
	m.forget(id)
	unposted := m.create(ctx, &u)
	if bad, ok := errors.AsType[webapi.Refusals](unposted); ok {
		m.sendRefused(id, bad[0].Msg)
		return update{}, false, bad
	}
	m.unseen(id) // while Discord remembers the nonce it answers with the first message, deleted or not
	return m.sent(ctx, &u, unposted)
}

// finish ends the update id, by by, and deletes its post; ended is false for one that has ended already. base is as
// it was read, zero for whatever it says.
func (m *Module) finish(ctx context.Context, id uuid.UUID, by snowflake.ID, base time.Time) (u update, ended bool, err error) {
	ctx, done, err := m.begin(ctx)
	if err != nil {
		return update{}, false, err
	}
	defer done()
	if m.off {
		return update{}, false, errOff
	}
	u, err = load(ctx, m.pool, m.guild, id)
	switch {
	case err != nil || u.state == StateEnded:
		return u, false, err
	case u.state == StateDraft || changedSince(&u, base):
		return update{}, false, errStale
	}
	at := m.now()
	if err := end(ctx, m.pool, id, by, at); err != nil {
		return update{}, false, err
	}
	u.state, u.endedBy, u.endedAt, u.updatedAt = StateEnded, by, at, at
	m.tell(ctx) // before its post is deleted
	m.settleNow(ctx, &u)
	return u, true, nil
}

// changedSince reports whether u changed since it was read at base; never for a zero base.
func changedSince(u *update, base time.Time) bool { return !base.IsZero() && !u.updatedAt.Equal(base) }

// drop discards the draft id, and gives its title. base is as finish has it.
func (m *Module) drop(ctx context.Context, id uuid.UUID, base time.Time) (title string, err error) {
	ctx, end, err := m.begin(ctx)
	if err != nil {
		return "", err
	}
	defer end()
	u, err := load(ctx, m.pool, m.guild, id)
	if err != nil {
		return "", err
	}
	if changedSince(&u, base) {
		return "", errStale
	}
	ok, err := discard(ctx, m.pool, m.guild, id)
	if err == nil && !ok { // no longer a draft
		err = errStale
	}
	return u.title, err
}
