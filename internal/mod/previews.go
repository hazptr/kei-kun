package mod

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/answer"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// The previews waiting for their button (ADR 0025 §5, §8): a purge's Delete, a lockdown's Lock.
const (
	maxPreviews = 50 // of each kind; the oldest makes room. A purge's has at most MaxPurge IDs, some 200 KB together
	previewAge  = 10 * time.Minute
)

// preview is a plan its moderator was shown, in channel.
type preview[T any] struct {
	token   string
	member  snowflake.ID
	channel snowflake.ID
	plan    T
	until   time.Time
}

// previewStore holds the previews. It lives in memory: after a restart a preview is expired.
type previewStore[T any] struct {
	mu   sync.Mutex
	list []preview[T] // oldest first
}

// put keeps plan for member in channel and returns the token that takes it.
func (s *previewStore[T]) put(member, channel snowflake.ID, plan T, now time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	token := hex.EncodeToString(b[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = slices.DeleteFunc(s.list, func(p preview[T]) bool { return !now.Before(p.until) })
	if len(s.list) == maxPreviews {
		s.list = slices.Delete(s.list, 0, 1)
	}
	s.list = append(s.list, preview[T]{token: token, member: member, channel: channel, plan: plan, until: now.Add(previewAge)})
	return token
}

// take gives token's plan once, to the member it was shown and in its channel; another's try leaves
// it there.
func (s *previewStore[T]) take(token string, member, channel snowflake.ID, now time.Time) (plan T, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.list, func(p preview[T]) bool {
		return p.token == token && p.member == member && p.channel == channel && now.Before(p.until)
	})
	if i < 0 {
		return plan, false
	}
	plan = s.list[i].plan
	s.list = slices.Delete(s.list, i, i+1)
	return plan, true
}

// pressPreview is a press of a preview's button: it takes the preview from s, once, for the member it was
// shown and in its channel, and edits the message to what act did. The button goes first, so the result isn't
// lost to a second press, which says Expired. in a message of its own. An error of act's leaves the answer to
// the host; what names the button in the others.
func pressPreview[T any](m *Module, e *handler.ComponentEvent, s *previewStore[T], what string,
	act func(p *i18n.Printer, a Actor, plan T) (discord.MessageUpdate, error),
) error {
	a, err := m.memberActor(e.Member())
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	p := m.locales.ForInteraction(e.ComponentInteraction)
	plan, ok := s.take(e.Vars["token"], a.Member.UserID, e.Channel().ID(), m.now())
	if !ok {
		return answer.Text(e.CreateMessage, p.Text(msgExpired()), "answer "+what)
	}
	if err = e.UpdateMessage(discord.NewMessageUpdate().ClearComponents()); err != nil {
		return fmt.Errorf("answer %s: %w", what, err)
	}
	mu, err := act(p, a, plan)
	if err != nil {
		return err
	}
	// act may have spent the interaction's deadline; the answer has its own.
	ctx, cancel := bookkeeping(e.Ctx)
	defer cancel()
	return answer.Edit(e.UpdateInteractionResponse, mu, "answer "+what, rest.WithCtx(ctx))
}
