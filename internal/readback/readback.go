// Package readback settles a ban, a timeout or their end that Discord didn't clearly answer (ADR 0025 §1): the
// features that act on members read once what it would have changed, and go on as if answered when it did.
package readback

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/discorderr"
)

// Wait is how long an action has before it is read: Discord may finish one after its 5xx.
const Wait = 2 * time.Second

// Landed reports whether an action that failed with err was carried out all the same: false for a definite
// failure, else what read finds once wait has passed. An error means that isn't known.
func Landed(ctx context.Context, wait time.Duration, err error, read func(ctx context.Context) (bool, error)) (bool, error) {
	if err == nil || discorderr.Classify(err).Definite() {
		return false, nil
	}
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false, fmt.Errorf("read back: %w", ctx.Err())
		case <-t.C:
		}
	}
	return read(ctx)
}

// Ban reports whether GetBan's answer, b or err, is the ban made with reason. The caller holds the user's ban
// lock and has reason to know they weren't banned before, so no other is taken for it.
func Ban(b *discord.Ban, err error, reason string) (bool, error) {
	banned, err := Banned(err)
	if !banned {
		return false, err
	}
	return b.Reason != nil && slices.Equal(strings.Fields(*b.Reason), strings.Fields(reason)), nil
}

// Banned reports whether the user is banned by GetBan's err: no for Discord's Unknown Ban.
func Banned(err error) (bool, error) {
	switch {
	case err == nil:
		return true, nil
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownBan:
		return false, nil
	}
	return false, fmt.Errorf("read ban: %w", err)
}

// Unbanned is Banned the other way round, for a ban's end.
func Unbanned(err error) (bool, error) {
	banned, err := Banned(err)
	return err == nil && !banned, err
}

// Timeout reports whether mem's timeout is the one that ends at until, which Discord may round.
func Timeout(mem *discord.Member, until time.Time) bool {
	now := mem.CommunicationDisabledUntil
	return now != nil && now.Sub(until).Abs() < time.Second
}
