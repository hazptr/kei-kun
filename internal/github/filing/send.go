package filing

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/secrets"
)

// Sending what members submitted, once (ADR 0026 §9). A filing is committed as sending before its
// request leaves. Whatever keeps the answer from being stored (a crash, a timeout, a broken answer)
// leaves it unclear, and an unclear one is looked for on GitHub before anything is sent again.

const (
	// writeEvery is the least time between two issues.
	writeEvery = 2 * time.Second
	// gateEvery is when what holds the queue is looked at again, unless it names a time.
	gateEvery = 30 * time.Second
	// expireEvery is how often what waited too long is ended.
	expireEvery = 10 * time.Minute
	// discordTimeout bounds reading a filing's member, discordRetry is when that is tried again.
	discordTimeout = 10 * time.Second
	discordRetry   = time.Minute
	// lookApart is the least time between two looks for the same issue.
	lookApart = 15 * time.Second

	draftFor = 48 * time.Hour
	waitFor  = 14 * duration.Day
	bodyFor  = 30 * duration.Day
)

// lookAt is when after its request an unclear filing is looked for. GitHub ends a request after 10
// seconds, so an issue missing at the last look wasn't created.
func lookAt() []time.Duration { return []time.Duration{15 * time.Second, time.Minute, 5 * time.Minute} }

// sender is the send job's own state; losing it to a restart costs nothing but a repeated notice.
type sender struct {
	begun   bool
	write   time.Time // not before
	expired time.Time // when what waited too long was last ended
	// posted is until when the mod log knows of each server limit.
	posted map[time.Duration]time.Time
}

// SendJob files what was submitted and tells members about it. It doesn't run in Shadow.
func (s *Service) SendJob() core.Job { return core.Job{Name: "filing-send", Run: s.runSend} }

func (s *Service) runSend(ctx context.Context) error {
	st := sender{posted: map[time.Duration]time.Time{}}
	for {
		next, err := s.sendStep(ctx, &st)
		if ctx.Err() != nil {
			return nil //nolint:nilerr // the end of the run is no failure
		}
		if err != nil {
			return err // the database's: the host starts the job again, which looks for what was being sent
		}
		t := time.NewTimer(max(next.Sub(s.Now()), 0))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-s.submitted:
			t.Stop()
		case <-t.C:
		}
	}
}

// kickSend wakes the send job.
func (s *Service) kickSend() {
	select {
	case s.submitted <- struct{}{}:
	default: // awake already
	}
}

// sendStep does what is due, at most one look and one issue, and returns when to come back. An error
// is the database's.
func (s *Service) sendStep(ctx context.Context, st *sender) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := s.settleLast(ctx, st); err != nil {
		return time.Time{}, err
	}
	if err := s.expireStep(ctx, st); err != nil {
		return time.Time{}, err
	}
	if err := s.lookStep(ctx); err != nil {
		return time.Time{}, err
	}
	next := s.Now().Add(expireEvery)
	for _, step := range []func() (time.Time, error){
		func() (time.Time, error) { return s.writeStep(ctx, st) },
		func() (time.Time, error) { return s.due(ctx, statusUnclear) }, // after writing, which may leave one
		func() (time.Time, error) { return s.tellStep(ctx) },
	} {
		at, err := step()
		if err != nil {
			return time.Time{}, err
		}
		if !at.IsZero() {
			next = earlier(next, at)
		}
	}
	return next, nil
}

// settleLast has what was being sent when the last run ended looked for.
func (s *Service) settleLast(ctx context.Context, st *sender) error {
	if st.begun {
		return nil
	}
	n, err := interrupted(ctx, s.Pool, s.GuildID)
	if err != nil {
		return err
	}
	if n > 0 {
		s.Log.WarnContext(ctx, "issues were being filed when the last run ended", slog.Int64("filings", n))
	}
	st.begun = true
	return nil
}

// expireStep ends what waited too long.
func (s *Service) expireStep(ctx context.Context, st *sender) error {
	now := s.stamp()
	if now.Before(st.expired.Add(expireEvery)) {
		return nil
	}
	if err := expire(ctx, s.Pool, s.GuildID, now.Add(-waitFor), now); err != nil {
		return err
	}
	st.expired = now
	return nil
}

// due is when the next filing in st is; zero without one.
func (s *Service) due(ctx context.Context, st status) (time.Time, error) {
	at, _, err := nextDue(ctx, s.Pool, s.GuildID, st)
	return at, err
}

// lookStep looks for the issue of one unclear filing.
func (s *Service) lookStep(ctx context.Context) error {
	u, ok, err := nextUnclear(ctx, s.Pool, s.GuildID, s.stamp())
	if err != nil || !ok {
		return err
	}
	return s.lookFor(ctx, &u)
}

// lookFor looks for u's issue once and stores what that says. A read that fails says nothing.
func (s *Service) lookFor(ctx context.Context, u *unclear) error {
	found, err := s.search(ctx, u)
	now := s.stamp()
	log := s.Log.With(slog.Int64("filing", u.number))
	if err != nil {
		if !isWaiting(err) {
			return err
		}
		log.WarnContext(ctx, "look for an issue", slog.Any("err", err))
		return looked(ctx, s.Pool, s.GuildID, u.attempt, u.looks, s.retryAt(err, retryEvery))
	}
	if found != nil {
		log.InfoContext(ctx, "issue found", slog.Int("issue", found.number))
		_, err = finishFiled(ctx, s.Pool, s.GuildID, u.attempt, found.number, found.dropped, now)
		return err
	}
	u.looks++
	switch at := lookAt(); {
	case u.looks < len(at):
		next := u.at.Add(at[u.looks])
		if soonest := now.Add(lookApart); next.Before(soonest) {
			next = soonest
		}
		return looked(ctx, s.Pool, s.GuildID, u.attempt, u.looks, next)
	case !u.wasResent:
		log.WarnContext(ctx, "issue wasn't created, filing it again")
		return resend(ctx, s.Pool, s.GuildID, u.attempt, now)
	}
	log.ErrorContext(ctx, "issue wasn't created twice, giving up")
	_, err = finishFailed(ctx, s.Pool, s.GuildID, u.attempt, reasonUnclear, now)
	return err
}

// search reads the issues of u's account since its first request; nil: u's isn't among them.
func (s *Service) search(ctx context.Context, u *unclear) (*madeIssue, error) {
	a, tok, err := s.working(ctx)
	if err != nil {
		return nil, err
	}
	me, err := s.Client.user(ctx, tok)
	if err != nil {
		return nil, s.refusedToken(ctx, &a, err)
	}
	w := sought{repoID: u.repoID, account: u.account, mark: u.mark, labels: u.labels, from: u.from}
	if me.ID == u.account {
		w.login = me.Login
	}
	got, err := s.Client.candidates(ctx, tok, &w)
	if err != nil {
		return nil, s.refusedToken(ctx, &a, err)
	}
	for i := range got {
		taken, err := issueTaken(ctx, s.Pool, s.GuildID, u.repoID, got[i].number)
		if err != nil {
			return nil, err
		}
		if !taken {
			return &got[i], nil
		}
	}
	return nil, nil //nolint:nilnil // not found is an answer
}

// heldError is what keeps the whole queue waiting; until is when to look again. most and window are the
// server limit it is, if any.
type heldError struct {
	why    reason
	until  time.Time
	most   int
	window time.Duration
}

func (e *heldError) Error() string { return "waiting: " + string(e.why) }

// isWaiting reports whether err is a reason to try again later rather than the database's.
func isWaiting(err error) bool {
	_, held := errors.AsType[*heldError](err)
	return held || isGitHub(err)
}

// retryAt is when to try again after err: the time it names, else after wait.
func (s *Service) retryAt(err error, wait time.Duration) time.Time {
	if le, ok := errors.AsType[*limitError](err); ok {
		return le.until
	}
	return s.stamp().Add(wait)
}

// working is the connected account and its token; a *heldError while there is none that works.
func (s *Service) working(ctx context.Context) (account, secrets.Value, error) {
	held := &heldError{why: reasonAccount, until: s.stamp().Add(gateEvery)}
	a, ok, err := readAccount(ctx, s.Pool, s.GuildID)
	if err != nil {
		return account{}, secrets.Value{}, err
	}
	if !ok || a.state != StateOK {
		return account{}, secrets.Value{}, held
	}
	tok, err := s.token(ctx, &a)
	if isUnreadable(err) {
		return account{}, secrets.Value{}, held
	}
	return a, tok, err
}

// refusedToken turns GitHub refusing a's token into what holds the queue, noted in a's state.
func (s *Service) refusedToken(ctx context.Context, a *account, err error) error {
	if !errors.Is(err, errRejected) {
		return err
	}
	if serr := s.reject(ctx, a); serr != nil {
		return serr
	}
	return &heldError{why: reasonAccount, until: s.stamp().Add(gateEvery)}
}

// writeStep files the queued filing whose turn it is.
func (s *Service) writeStep(ctx context.Context, st *sender) (time.Time, error) {
	now := s.stamp()
	if now.Before(st.write) {
		if h := s.heldNow(); h.why != "" { // what was submitted as the hold began doesn't know of it
			return st.write, holdAll(ctx, s.Pool, s.GuildID, h.why)
		}
		return st.write, nil
	}
	f, ok, err := nextQueued(ctx, s.Pool, s.GuildID, now)
	if err != nil {
		return time.Time{}, err
	}
	if !ok {
		return s.due(ctx, statusQueued)
	}
	err = s.file(ctx, st, &f)
	if held, ok := errors.AsType[*heldError](err); ok {
		st.write = held.until
		s.mu.Lock()
		s.held = *held
		s.mu.Unlock()
		if held.most > 0 {
			s.postLimit(ctx, st, held.most, held.window, now)
		}
		return held.until, holdAll(ctx, s.Pool, s.GuildID, held.why)
	}
	if err != nil {
		return time.Time{}, err
	}
	next, err := s.due(ctx, statusQueued)
	if err != nil || next.IsZero() || next.After(st.write) {
		return next, err
	}
	return st.write, nil
}

// heldNow is what keeps the queue waiting, as the job found it; the zero heldError: nothing.
func (s *Service) heldNow() heldError {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Now().Before(s.held.until) {
		return s.held
	}
	return heldError{}
}

// waits is why an issue submitted now for repository repo has to wait; "" when it doesn't.
func (s *Service) waits(ctx context.Context, q db.DBTX, repo int64) (reason, error) {
	if h := s.heldNow(); h.why != "" {
		return h.why, nil
	}
	err := s.gate(ctx, q)
	if held, ok := errors.AsType[*heldError](err); ok {
		return held.why, nil
	}
	if f, silent := s.silence(repo); err == nil && silent && s.Now().Before(f.again) {
		return reasonGitHub, nil
	}
	return "", err
}

// file sends f, unless something changed since it was queued. The connection can't change meanwhile,
// so replacing or revoking a token waits for the request that uses it.
func (s *Service) file(ctx context.Context, st *sender, f *queued) error {
	release, err := hold(ctx, s.changing)
	if err != nil {
		return err
	}
	defer release()
	if gerr := s.gate(ctx, s.Pool); gerr != nil { // before GitHub is asked anything
		return gerr
	}
	a, tok, err := s.working(ctx)
	if err != nil {
		return err
	}
	t, ok, err := s.targetOf(ctx, s.Pool, f.repoID)
	if err != nil {
		return err
	}
	if !ok {
		return s.fail(ctx, f.attempt, reasonTargetGone)
	}
	if t.problem == problemRefused { // only a test on the dashboard tells whether that changed
		return s.holdRepository(ctx, t.id, reasonTarget)
	}
	// Discord before GitHub: an outage there must not use up GitHub's limit.
	m, known := s.sender(ctx, f.user)
	if !known {
		return s.wait(ctx, f.attempt, reasonDiscord, discordRetry)
	}
	got, err := s.inspectOne(ctx, tok, wanted{name: t.name, id: t.id})
	if isRepository(err) {
		s.Log.WarnContext(ctx, "github isn't answering for a repository, its issues wait", slog.String("repository", t.name), slog.Any("err", err))
		s.noteTarget(t.id, err)
		return s.holdRepository(ctx, t.id, reasonGitHub)
	}
	if err != nil {
		return s.heldBy(ctx, &a, err)
	}
	s.noteTarget(t.id, nil)
	if cerr := checkedTarget(ctx, s.Pool, s.GuildID, t.id, got.role, got.problem); cerr != nil {
		return cerr
	}
	if got.problem != "" {
		return s.holdRepository(ctx, t.id, reasonTarget)
	}
	started, err := s.start(ctx, f, &a, m)
	if err != nil || !started {
		return err
	}
	made, err := s.Client.create(ctx, tok, got.name, &f.issue)
	st.write = s.stamp().Add(writeEvery)
	if ctx.Err() != nil {
		return ctx.Err() //nolint:wrapcheck // the end of the run; the next one looks for the issue
	}
	return s.settle(context.WithoutCancel(ctx), f, &a, t.id, made, err)
}

// heldBy is a read before the request that failed: nothing was sent, and the whole queue waits.
func (s *Service) heldBy(ctx context.Context, a *account, err error) error {
	err = s.refusedToken(ctx, a, err)
	if !isGitHub(err) {
		return err
	}
	s.Log.WarnContext(ctx, "github isn't answering, issues wait", slog.Any("err", err))
	return &heldError{why: reasonGitHub, until: s.retryAt(err, limitWait)}
}

// sender is user as a member of the server, asked of Discord: the caches may be behind. nil: they left or
// were removed. known is false when Discord doesn't say.
func (s *Service) sender(ctx context.Context, user snowflake.ID) (m *core.Member, known bool) {
	ctx, cancel := context.WithTimeout(ctx, discordTimeout)
	defer cancel()
	got, err := s.REST.GetMember(s.GuildID, user, rest.WithCtx(ctx))
	if discorderr.UnknownMember(err) || discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownUser { // deleted accounts too
		return nil, true
	}
	var mem core.Member
	if err == nil {
		mem, err = core.MemberFromCache(s.Caches, s.GuildID, user, got)
	}
	if err != nil {
		s.Log.WarnContext(ctx, "read the member of an issue, it waits", slog.Any("err", err))
		return nil, false
	}
	return &mem, true
}

// rejects is why user, m in the server (nil: not there), may not file any more; "" while they may.
func (s *Service) rejects(ctx context.Context, q db.DBTX, user snowflake.ID, m *core.Member) (reason, error) {
	blocked, err := isBlocked(ctx, q, s.GuildID, user, s.stamp())
	switch {
	case err != nil:
		return "", err
	case blocked:
		return reasonBlocked, nil
	case m == nil:
		return reasonLeft, nil
	case s.outside(m):
		return reasonNotAllowed, nil
	}
	return "", nil
}

// start commits that f's request is about to be made, checking again in the same transaction what
// allows it, among that m, its member, may still file. false: f isn't to be sent now, which is stored.
func (s *Service) start(ctx context.Context, f *queued, a *account, m *core.Member) (bool, error) {
	var fail, wait reason
	var started bool
	err := s.inTx(ctx, func(q db.DBTX) error {
		if err := lockFilings(ctx, q, s.GuildID); err != nil {
			return err
		}
		if err := s.gate(ctx, q); err != nil {
			return err
		}
		if why, err := s.rejects(ctx, q, f.user, m); err != nil || why != "" {
			return errors.Join(err, s.rejectAs(ctx, q, f.attempt, why))
		}
		t, ok, err := s.targetOf(ctx, q, f.repoID)
		if err != nil {
			return err
		}
		switch {
		case !ok:
			fail = reasonTargetGone
		case f.account != a.id:
			fail = reasonOtherAccount
		case !s.switchedOn(t.name, f.file):
			fail = reasonFormOff
		case s.mode() == ModeTrusted && !s.Access.In(*m, ScopeTrusted):
			wait = reasonNotIn
		default:
			now := s.stamp()
			from := s.Client.clock().Add(-lookBack)
			started, err = startSending(ctx, q, s.GuildID, f.attempt, now, from)
		}
		return err
	})
	switch {
	case err != nil:
		return false, err
	case fail != "":
		return false, s.fail(ctx, f.attempt, fail)
	case wait != "":
		return false, s.wait(ctx, f.attempt, wait, retryEvery)
	}
	return started, nil
}

// lookBack is how long before a request, by GitHub's clock, its issue is looked for.
const lookBack = 5 * time.Minute

// settle stores what became of f's request. Only an answer that rules an issue out queues or ends f;
// whatever else happened, the issue may exist.
func (s *Service) settle(ctx context.Context, f *queued, a *account, target int64, made madeIssue, err error) error {
	sent := attempt{number: f.number, status: statusSending, n: f.n + 1}
	log := s.Log.With(slog.Int64("filing", f.number))
	if err == nil {
		log.InfoContext(ctx, "issue filed", slog.Int("issue", made.number))
		_, err = finishFiled(ctx, s.Pool, s.GuildID, sent, made.number, made.dropped, s.stamp())
		return err
	}
	log.WarnContext(ctx, "file issue", slog.Any("err", err))
	again := func(why reason, next time.Time) error {
		_, qerr := requeue(ctx, s.Pool, s.GuildID, sent, why, next)
		return qerr
	}
	_, limited := errors.AsType[*limitError](err)
	se, answered := errors.AsType[*statusError](err)
	switch {
	case limited:
		return again(reasonGitHub, s.retryAt(err, limitWait))
	case errors.Is(err, errRejected):
		return errors.Join(s.reject(ctx, a), again(reasonAccount, s.stamp().Add(gateEvery)))
	case answered && se.code >= http.StatusMultipleChoices && se.code < http.StatusBadRequest:
		return errors.Join(s.unavailable(ctx, target, problemMoved), again(reasonTarget, s.stamp().Add(retryEvery)))
	case isStatus(err, http.StatusForbidden, http.StatusNotFound, http.StatusGone):
		return errors.Join(s.unavailable(ctx, target, problemRefused), again(reasonTarget, s.stamp().Add(retryEvery)))
	case answered && se.code >= http.StatusBadRequest && se.code < http.StatusInternalServerError && se.code != http.StatusRequestTimeout:
		return s.fail(ctx, sent, reasonRefused)
	}
	_, err = markUnclear(ctx, s.Pool, s.GuildID, sent, s.stamp().Add(lookAt()[0]))
	return err
}

// unavailable stores that target id has problem p.
func (s *Service) unavailable(ctx context.Context, id int64, p problem) error {
	t, ok, err := s.targetOf(ctx, s.Pool, id)
	if err != nil || !ok {
		return err
	}
	return checkedTarget(ctx, s.Pool, s.GuildID, id, t.role, p)
}

func (s *Service) fail(ctx context.Context, a attempt, why reason) error {
	_, err := finishFailed(ctx, s.Pool, s.GuildID, a, why, s.stamp())
	return err
}

// rejectAs ends the queued a for why; "" doesn't.
func (s *Service) rejectAs(ctx context.Context, q db.DBTX, a attempt, why reason) error {
	if why == "" {
		return nil
	}
	return reject(ctx, q, s.GuildID, a, why, s.stamp())
}

// wait keeps the filing queued for a reason of its own, and tries it again after some time.
func (s *Service) wait(ctx context.Context, a attempt, why reason, after time.Duration) error {
	_, err := requeue(ctx, s.Pool, s.GuildID, a, why, s.stamp().Add(after))
	return err
}

// holdRepository keeps everything queued for repository id waiting; the others' go on.
func (s *Service) holdRepository(ctx context.Context, id int64, why reason) error {
	return holdRepository(ctx, s.Pool, s.GuildID, id, why, s.stamp().Add(retryEvery))
}

// targetOf is the stored target of repository id.
func (s *Service) targetOf(ctx context.Context, q db.DBTX, id int64) (target, bool, error) {
	ts, err := listTargets(ctx, q, s.GuildID)
	if err != nil {
		return target{}, false, err
	}
	i := slices.IndexFunc(ts, func(t target) bool { return t.id == id })
	if i < 0 {
		return target{}, false, nil
	}
	return ts[i], true, nil
}

// gate is what keeps every filing waiting, as a *heldError: filing is off, the account doesn't work,
// GitHub asked to wait, or a server limit is reached.
func (s *Service) gate(ctx context.Context, q db.DBTX) error {
	now := s.stamp()
	if s.mode() == ModeOff {
		return &heldError{why: reasonOff, until: now.Add(gateEvery)}
	}
	a, ok, err := readAccount(ctx, q, s.GuildID)
	if err != nil {
		return err
	}
	if !ok || a.state != StateOK {
		return &heldError{why: reasonAccount, until: now.Add(gateEvery)}
	}
	if le, ok := errors.AsType[*limitError](s.Client.allowed()); ok {
		return &heldError{why: reasonGitHub, until: le.until}
	}
	set := s.Settings.Current()
	times, err := publishedSince(ctx, q, s.GuildID, now.Add(-duration.Day), int32(max(set.ServerDaily, set.ServerHourly))) //nolint:gosec // bounded by the settings
	if err != nil {
		return err
	}
	for _, l := range []struct {
		most   int
		window time.Duration
	}{{set.ServerHourly, time.Hour}, {set.ServerDaily, duration.Day}} {
		if until, reached := limited(times, l.most, l.window, now); reached {
			return &heldError{why: reasonLimit, until: earlier(until, now.Add(gateEvery)), most: l.most, window: l.window}
		}
	}
	return nil
}

// limited reports whether most of times, newest first, are within window, and until when.
func limited(times []time.Time, most int, window time.Duration, now time.Time) (until time.Time, reached bool) {
	if len(times) < most {
		return time.Time{}, false
	}
	until = times[most-1].Add(window)
	return until, now.Before(until)
}
