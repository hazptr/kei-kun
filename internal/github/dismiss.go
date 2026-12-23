package github

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// Components implements core.Interactive: the hint's Dismiss button, custom ID
// "/github/dismiss/<author>/<thread>" (dismissID), Post here (ADR 0033) and
// filing's components.
func (m *Module) Components(r handler.Router) {
	r.ButtonComponent("/dismiss/{author}/{thread}", m.dismiss)
	m.postHere.Mount(r)
	if m.filing != nil {
		m.filing.Components(r)
	}
}

// ComponentCaps implements core.Interactive: Dismiss is public at the gate; the handler lets
// the hint's author press it and asks github.dismiss of anyone else (mayDismiss). So are
// filing's.
func (m *Module) ComponentCaps() map[string]core.CapID {
	caps := map[string]core.CapID{"/dismiss/{author}/{thread}": core.Public}
	m.postHere.Caps(caps)
	if m.filing != nil {
		maps.Copy(caps, m.filing.ComponentCaps())
	}
	return caps
}

// dismiss answers a press of a hint's Dismiss button (§9). A custom ID the pressed message
// doesn't carry is an error (Discord shouldn't send one). The author named in the custom ID or
// a holder of github.dismiss (from the caches; a member the cache can't resolve is an error the
// host answers, never let through) may press it; anyone else gets Not allowed.
// ephemerally. In a thread the press first stores the thread as dismissed (one bounded write,
// before any answer), so no more hints come there for any extension; outside a thread it only
// deletes the hint. Then it defers (the delete is a Discord call, ADR 0003) and deletes the
// hint message; one already deleted answers Done. ephemerally.
func (m *Module) dismiss(data discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	author, thread, err := parseDismiss(e.Vars["author"], e.Vars["thread"])
	if err != nil {
		return fmt.Errorf("dismiss: %w", err)
	}
	msg := e.Message
	if !hasButton(&msg, data.CustomID()) {
		return fmt.Errorf("dismiss: %q is no button of message %d", data.CustomID(), msg.ID)
	}
	ok, err := m.mayDismiss(e, author)
	switch {
	case err != nil:
		return fmt.Errorf("dismiss: %w", err)
	case !ok:
		return answerComponent(e, ephemeralText(msgNotAllowed()), "refuse dismiss")
	}
	if thread != 0 {
		if thread != msg.ChannelID {
			return fmt.Errorf("dismiss: custom ID thread %d, message in %d", thread, msg.ChannelID)
		}
		ctx, cancel := db.Bound(e.Ctx)
		err = addDismissal(ctx, m.stepDB, m.guild, thread, e.User().ID, m.now())
		cancel()
		if err != nil {
			return fmt.Errorf("dismiss: %w", err)
		}
	}
	if err = m.forgetHint(e.Ctx, msg.ID); err != nil {
		return fmt.Errorf("dismiss: %w", err)
	}
	if err = e.DeferUpdateMessage(); err != nil {
		return fmt.Errorf("defer dismiss: %w", err)
	}
	return m.deleteHint(e, &msg)
}

// forgetHint deletes what hint made its thread wait for (ADR 0027 §2).
func (m *Module) forgetHint(ctx context.Context, hint snowflake.ID) error {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	return deleteHintMentions(ctx, m.stepDB, m.guild, hint)
}

// hasButton reports whether msg holds a button with customID: the press is of a button the
// message carries, the hint's own.
func hasButton(msg *discord.Message, customID string) bool {
	for c := range msg.AllComponents() {
		if b, ok := c.(discord.ButtonComponent); ok && b.CustomID == customID {
			return true
		}
	}
	return false
}

// mayDismiss reports whether the presser is author or holds github.dismiss: the one check
// conditional on data (ADR 0018 §1).
func (m *Module) mayDismiss(e *handler.ComponentEvent, author snowflake.ID) (bool, error) {
	if e.User().ID == author {
		return true, nil
	}
	guild, member := e.GuildID(), e.Member()
	if guild == nil || member == nil {
		return false, nil
	}
	mem, err := core.MemberFromCache(m.discord.Caches, *guild, member.User.ID, &member.Member)
	if err != nil {
		return false, fmt.Errorf("dismiss check: %w", err)
	}
	return m.discord.Access.Can(mem, CapDismiss), nil
}

// deleteHint deletes the hint msg, counting it; one already deleted answers Done. as an
// ephemeral follow-up, the interaction being deferred.
func (m *Module) deleteHint(e *handler.ComponentEvent, msg *discord.Message) error {
	err := m.discord.REST.DeleteMessage(msg.ChannelID, msg.ID, rest.WithCtx(e.Ctx))
	switch {
	case err == nil:
		m.hintsDismissed.Add(1)
		return nil
	case !unknownMessage(err):
		return fmt.Errorf("delete hint %d in %d: %w", msg.ID, msg.ChannelID, err)
	}
	if _, err = e.CreateFollowupMessage(ephemeralText(msgDone())); err != nil {
		return fmt.Errorf("answer dismiss: %w", err)
	}
	return nil
}

// parseDismiss reads a Dismiss custom ID's author and thread: decimal snowflakes, the author
// never 0, the thread 0 outside a thread.
func parseDismiss(a, t string) (author, thread snowflake.ID, err error) {
	au, err := strconv.ParseUint(a, 10, 64)
	if err != nil || au == 0 {
		return 0, 0, fmt.Errorf("author %q is not a snowflake", a)
	}
	th, err := strconv.ParseUint(t, 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("thread %q is not a snowflake", t)
	}
	return snowflake.ID(au), snowflake.ID(th), nil
}

// unknownMessage reports whether Discord refused a call because the message is gone (10008).
func unknownMessage(err error) bool {
	var re *rest.Error
	return errors.As(err, &re) && re.Code == rest.JSONErrorCodeUnknownMessage
}

// answerComponent answers a component interaction with mc.
func answerComponent(e *handler.ComponentEvent, mc discord.MessageCreate, what string) error {
	if err := e.CreateMessage(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
