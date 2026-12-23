package filing

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/i18n"
)

const (
	// cardFor is how long an interaction's answer can be edited, less a margin.
	cardFor = 14 * time.Minute
	// cardReady is how long the answer may take to reach Discord before the card counts as lost.
	cardReady = 10 * time.Second
	// tellAgain is when a DM that had to wait or failed is tried again: twice as long after each
	// failure, up to maxTellAgain, until maxTells have failed.
	tellAgain    = time.Minute
	maxTellAgain = time.Hour
	maxTells     = 10
	// tellTimeout bounds one message.
	tellTimeout = 10 * time.Second
	// maxUntold bounds one round of telling.
	maxUntold = 50
)

// card is a member's message about a filing: its interaction, whose answer is edited. It is in
// memory only; after a restart the member gets a DM instead.
type card struct {
	app   snowflake.ID
	token string
	pr    *i18n.Printer
	since time.Time
	ready bool   // Discord has the answer, so it can be edited
	shown reason // why it says the filing waits
}

// addCard registers the message about filing number before anything can happen to it.
func (s *Service) addCard(number int64, i discord.Interaction, pr *i18n.Printer, shown reason) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cards[number] = &card{app: i.ApplicationID(), token: i.Token(), pr: pr, since: s.Now(), shown: shown}
}

// readyCard notes that Discord has the message; dropCard that it doesn't, or isn't needed.
func (s *Service) readyCard(number int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.cards[number]; c != nil {
		c.ready = true
	}
}

func (s *Service) dropCard(number int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cards, number)
}

// cardOf is the message about filing number; pending: Discord may not have it yet.
func (s *Service) cardOf(number int64) (c card, ok, pending bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	have := s.cards[number]
	if have == nil {
		return card{}, false, false
	}
	age := s.Now().Sub(have.since)
	return *have, have.ready && age < cardFor, !have.ready && age < cardReady
}

// tellStep tells members and the mod log what became of filings, each once, and members whose card
// can still be edited why theirs waits.
func (s *Service) tellStep(ctx context.Context) (time.Time, error) {
	rows, err := listUntold(ctx, s.Pool, s.GuildID, s.stamp(), maxUntold)
	if err != nil {
		return time.Time{}, err
	}
	for i := range rows {
		f := &rows[i]
		if !f.logged {
			if f.status == statusFiled {
				s.postFiled(ctx, &f.filing)
			}
			if err := setLogged(ctx, s.Pool, s.GuildID, f); err != nil {
				return time.Time{}, err
			}
		}
		how, again := s.tell(ctx, f)
		if how == toldNot {
			if err := tellLater(ctx, s.Pool, s.GuildID, f, again); err != nil {
				return time.Time{}, err
			}
			continue
		}
		s.dropCard(f.number)
		if err := setTold(ctx, s.Pool, s.GuildID, f, how); err != nil {
			return time.Time{}, err
		}
	}
	if werr := s.tellWaiting(ctx); werr != nil {
		return time.Time{}, werr
	}
	return nextTell(ctx, s.Pool, s.GuildID)
}

// tell tells f's member what became of it, on the card while that can be edited, else in a DM; toldNot:
// try again then. It counts in f the DMs that failed.
func (s *Service) tell(ctx context.Context, f *untold) (how told, again time.Time) {
	c, ok, pending := s.cardOf(f.number)
	if pending {
		return toldNot, s.stamp().Add(time.Second)
	}
	if ok {
		if s.editCard(ctx, &c, resultView(c.pr, &f.filing)) {
			return toldCard, time.Time{}
		}
		s.dropCard(f.number)
	}
	ctx, cancel := context.WithTimeout(ctx, tellTimeout)
	defer cancel()
	pr := s.Locales.ForServer()
	dm, refused := s.DMs.TryDM(ctx, f.user, cases.DMAutomatic, resultEmbed(pr, &f.filing), nonceOf(f))
	switch {
	case dm == cases.DMSent:
		return toldDM, time.Time{}
	case dm == cases.DMSkipped:
		return toldNot, s.stamp().Add(tellAgain)
	case refused:
		return toldClosed, time.Time{}
	}
	f.tells++
	if f.tells >= maxTells {
		return toldFailed, time.Time{}
	}
	return toldNot, s.stamp().Add(min(tellAgain<<(f.tells-1), maxTellAgain))
}

// nonceOf names the DM about how f ended: the same for every try, another one once a retry ended anew.
func nonceOf(f *untold) string {
	return "f" + strconv.FormatInt(f.number, 36) + "-" + strconv.FormatInt(f.finished.UnixMilli(), 36)
}

// tellWaiting shows on the cards why their filings wait, and forgets those too old to edit.
func (s *Service) tellWaiting(ctx context.Context) error {
	s.mu.Lock()
	maps.DeleteFunc(s.cards, func(_ int64, c *card) bool { return s.Now().Sub(c.since) >= cardFor })
	numbers := slices.Sorted(maps.Keys(s.cards))
	s.mu.Unlock()
	if len(numbers) == 0 {
		return nil
	}
	why, err := waiting(ctx, s.Pool, s.GuildID, numbers)
	if err != nil {
		return err
	}
	for _, n := range numbers {
		r, waits := why[n]
		c, ok, _ := s.cardOf(n)
		if !waits || !ok || c.shown == r {
			continue
		}
		s.editCard(ctx, &c, waitingView(c.pr, r))
		s.mu.Lock()
		if have := s.cards[n]; have != nil {
			have.shown = r // also after a failure: the outcome is what matters
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *Service) editCard(ctx context.Context, c *card, v view) bool {
	ctx, cancel := context.WithTimeout(ctx, tellTimeout)
	defer cancel()
	if _, err := s.REST.UpdateInteractionResponse(c.app, c.token, v.update(), rest.WithCtx(ctx)); err != nil {
		s.Log.InfoContext(ctx, "edit filing card", slog.Any("err", err))
		return false
	}
	return true
}

// postFiled posts a filed issue to the mod log.
func (s *Service) postFiled(ctx context.Context, f *filing) {
	s.postTitled(ctx, msgPostFiledTitle(), discordfmt.ColorGreen,
		msgPostFiled("<@"+f.user.String()+">", issueLink(f.repo, f.issue), discordfmt.Inline(f.title), filingName(f.number)))
}

// postLimit posts once per server limit and window that it is reached.
func (s *Service) postLimit(ctx context.Context, st *sender, most int, window time.Duration, now time.Time) {
	if now.Before(st.posted[window]) {
		return
	}
	st.posted[window] = now.Add(window)
	s.Log.WarnContext(ctx, "server limit for issues reached", slog.Int("limit", most), slog.Duration("window", window))
	msg := msgPostLimitHour(most)
	if window == duration.Day {
		msg = msgPostLimitDay(most)
	}
	s.postTitled(ctx, msgPostFiledTitle(), discordfmt.ColorOrange, msg)
}

// postTitled queues a post for the mod log.
func (s *Service) postTitled(ctx context.Context, title core.Msg, color int, msg core.Msg) {
	channel := s.Shared.Current().Logs.Mod
	if channel == 0 {
		return
	}
	pr := s.Locales.ForServer()
	s.Posts.Enqueue(ctx, channel, logPost(pr.Text(title), pr.Text(msg), color, s.Now()))
}
