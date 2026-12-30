// Package ownpost is what modules share that post a message staff wrote and keep it: the call to Discord
// and the statement that records it, each under its own timeout, the nonce, and the look for a post whose
// call had no answer. It keeps nothing: which messages there are is each module's own.
package ownpost

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/reply"
)

const (
	// CallTimeout bounds one call to Discord (Call).
	CallTimeout = 10 * time.Second
	// saveTimeout bounds a statement that records what Discord did.
	saveTimeout = 5 * time.Second
	// scan is how many messages Find reads, scanSlack how far before the post's time it starts: the
	// bot's clock and Discord's differ.
	scan      = 100
	scanSlack = 10 * time.Second
)

// reader reads a channel's messages (the client's REST API).
type reader interface {
	GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error)
}

// Call runs one Discord call under its own timeout. The error is fn's.
func Call(ctx context.Context, fn func(opt rest.RequestOpt) error) error {
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	return fn(rest.WithCtx(ctx))
}

// Save runs fn, which records what Discord did, under a deadline of its own: the call may have used up
// ctx's. The error is fn's.
func Save(ctx context.Context, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	return fn(ctx)
}

// Nonce is the message id's: always the same, so Discord drops a second post of it for as long as it
// remembers the first. At most 25 characters, Discord's limit.
func Nonce(id uuid.UUID) string { return base64.RawURLEncoding.EncodeToString(id[:]) }

// Find looks for a post whose call had no answer: the bot's (self) posts in channel that say b, among the
// messages from since on. It gives their IDs, the oldest first; the caller drops those it knows as other
// messages.
// The error is the call's. Without View Channel and Read Message History Discord answers with an empty
// list, as if the post weren't there.
func Find(ctx context.Context, r reader, channel, self snowflake.ID, b reply.Body, since time.Time) ([]snowflake.ID, error) {
	var got []discord.Message
	err := Call(ctx, func(opt rest.RequestOpt) (err error) {
		got, err = r.GetMessages(channel, 0, 0, snowflake.New(since.Add(-scanSlack)), scan, opt)
		return err //nolint:wrapcheck // the caller names the call
	})
	if err != nil {
		return nil, err
	}
	ids := make([]snowflake.ID, 0, len(got))
	for i := range got {
		if says(&got[i], self, b) {
			ids = append(ids, got[i].ID)
		}
	}
	slices.SortFunc(ids, cmp.Compare)
	return ids, nil
}

// says reports whether p is a message of the bot's (self) that says b. A silent one is a sticky's copy.
func says(p *discord.Message, self snowflake.ID, b reply.Body) bool {
	if !reply.IsPost(p, self) || p.Flags.Has(discord.MessageFlagSuppressNotifications) ||
		reply.Match(p.Content, nil) != reply.Match(b.Content, nil) {
		return false
	}
	embeds := b.Embeds()
	if len(embeds) == 0 {
		return true
	}
	want := reply.Match("", embeds)
	// A link in the text may add its preview's embed.
	return slices.ContainsFunc(p.Embeds, func(e discord.Embed) bool { return reply.Match("", []discord.Embed{e}) == want })
}

// Gone reports whether Discord says the message, or its channel, doesn't exist.
func Gone(err error) bool {
	code := discorderr.Classify(err).Code
	return code == rest.JSONErrorCodeUnknownMessage || code == rest.JSONErrorCodeUnknownChannel
}

// Reason is why Discord refused a call, in its own words: its message, else the status's text.
func Reason(err error) string {
	if re, ok := errors.AsType[*rest.Error](err); ok && re != nil && re.Message != "" {
		return re.Message
	}
	return http.StatusText(discorderr.Classify(err).Status)
}
