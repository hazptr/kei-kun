package filing

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// recheck reads the account and its targets from GitHub and stores what changed; it returns when to
// do so again. An error is the database's.
func (s *Service) recheck(ctx context.Context, a *account) (time.Time, error) {
	c, err := s.look(ctx, a, false)
	now := s.Now()
	switch {
	case errors.Is(err, errNotConnected): // disconnected meanwhile
		a.state = StateNone
		return now, nil
	case err == nil:
		s.note(nil)
		if slices.ContainsFunc(c.targets, func(f found) bool { return f.silent != nil }) {
			return now.Add(retryEvery), nil
		}
		return now.Add(checkEvery), nil
	case isUnreadable(err), errors.Is(err, errRejected):
		s.note(nil)
		return now.Add(checkEvery), nil
	case isGitHub(err):
		s.note(err)
		s.Log.WarnContext(ctx, "check github account", slog.Any("err", err))
		if le, ok := errors.AsType[*limitError](err); ok && le.until.After(now) {
			return le.until, nil
		}
		return now.Add(retryEvery), nil
	}
	return time.Time{}, err
}

// note keeps how the last check went for health.
func (s *Service) note(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.failing, s.failures = nil, 0
		return
	}
	s.failing = err
	s.failures++
}

// look checks the connection as it is now, which it reads into a, and stores the result: a target
// GitHub doesn't answer for stays as it was. ask also asks whether issues can be opened; a target that
// refused them stays refused until GitHub says it no longer does. The connection can't change meanwhile, so nothing found with one token is stored
// for another.
func (s *Service) look(ctx context.Context, a *account, ask bool) (checked, error) {
	release, err := hold(ctx, s.changing)
	if err != nil {
		return checked{}, err
	}
	defer release()
	if *a, err = s.connected(ctx); err != nil {
		return checked{}, err
	}
	tok, err := s.token(ctx, a)
	if err != nil {
		return checked{}, err
	}
	ts, err := listTargets(ctx, s.Pool, s.GuildID)
	if err != nil {
		return checked{}, err
	}
	c := checked{avatar: a.avatar}
	if c.user, err = s.Client.user(ctx, tok); err == nil {
		c.targets, err = s.inspect(ctx, tok, stored(ts), ask)
	}
	if errors.Is(err, errRejected) { // at once or halfway
		if serr := s.reject(ctx, a); serr != nil {
			return checked{}, serr
		}
	}
	if err != nil {
		return checked{}, err
	}
	a.login, a.expires, a.state, a.checkedAt = c.user.Login, c.user.Expires, StateOK, s.stamp()
	for i := range ts {
		s.silent.note(ts[i].id, c.targets[i].silent, s.Now())
		if e := c.targets[i].silent; e != nil {
			s.Log.WarnContext(ctx, "check repository", slog.String("repository", ts[i].name), slog.Any("err", e))
		} else if f := &c.targets[i]; f.problem == "" && ts[i].problem == problemRefused && f.opens != OpensYes {
			f.problem = problemRefused
		}
	}
	return c, s.inTx(ctx, func(q db.DBTX) error { return s.storeLook(ctx, q, a, ts, c.targets) })
}

// storeLook stores what look found of the account and its targets.
func (s *Service) storeLook(ctx context.Context, q db.DBTX, a *account, ts []target, got []found) error {
	if err := checkedAccount(ctx, q, s.GuildID, a); err != nil {
		return err
	}
	for i := range got {
		if got[i].silent != nil {
			continue // it stays as it was
		}
		if err := checkedTarget(ctx, q, s.GuildID, ts[i].id, got[i].role, got[i].problem); err != nil {
			return err
		}
	}
	return nil
}

// noticeDays are the days before the token's end a notice is posted at, the last first.
func noticeDays() []int { return []int{1, 7, 21} }

// noticeAt is the notice due for a token ending at expires, in days; 0 for none.
func noticeAt(expires, now time.Time) int {
	left := expires.Sub(now)
	if expires.IsZero() || left <= 0 {
		return 0
	}
	for _, d := range noticeDays() {
		if left <= time.Duration(d)*duration.Day {
			return d
		}
	}
	return 0
}

// noticeExpiry posts the notice due, once: without a mod log it stays due.
func (s *Service) noticeExpiry(ctx context.Context, a *account) error {
	days := noticeAt(a.expires, s.Now())
	if days == 0 || (a.notice != 0 && a.notice <= days) || s.Shared.Current().Logs.Mod == 0 {
		return nil
	}
	changed, err := setExpiryNotice(ctx, s.Pool, s.GuildID, a.connectedAt, days)
	if err != nil {
		return err
	}
	if changed {
		s.post(ctx, msgPostExpiry(discordfmt.Escape(a.login), discordfmt.Relative(a.expires)))
	}
	return nil
}

// post queues a notice about the account for the mod log.
func (s *Service) post(ctx context.Context, msg core.Msg) {
	s.postTitled(ctx, msgPostTitle(), discordfmt.ColorOrange, msg)
}

func logPost(title, text string, color int, at time.Time) logpost.Post {
	return logpost.Post{Embeds: []discord.Embed{
		discord.NewEmbed().WithTitle(title).WithColor(color).WithDescription(text).WithTimestamp(at),
	}}
}
