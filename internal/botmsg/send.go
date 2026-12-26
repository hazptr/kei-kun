package botmsg

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// What a change does in Discord and in its row, one at a time (Module.begin).
//
// Sending: the row goes in without a message, Discord is asked, and the message's ID goes into the row.
// A refusal takes the row out again. Without a clear answer, or after a restart in between, the row stays
// as it is: the message may be there. It is then looked for before it is sent again or deleted.

const (
	// changeTimeout bounds a changing request. It covers waiting for the one before, a look for a
	// message and its post.
	changeTimeout = 25 * time.Second
	// turnTimeout is how much of that goes to waiting for the change before.
	turnTimeout = 12 * time.Second
	// answerIn is what is left of it for the row and the answer once Discord was asked.
	answerIn = 2 * time.Second
	// callTimeout bounds one call to Discord.
	callTimeout = 10 * time.Second
	// saveTimeout bounds a statement that records what Discord did.
	saveTimeout = 5 * time.Second
	// scan is how many messages the look for a message reads, scanSlack how far before its row's time it
	// starts: the bot's clock and Discord's differ.
	scan      = 100
	scanSlack = 10 * time.Second
)

// The refusals of a change that aren't a field's.
var (
	errGone  = errors.New("no such message")
	errStale = errors.New("message changed since the editor loaded it")
	// errNoAnswer: whether Discord did it isn't known.
	errNoAnswer = errors.New("no answer from Discord")
)

// The fields a refusal names, as SendMessage and Input have them on the wire.
const (
	fieldChannel = "channelId"
	fieldContent = "content"
	fieldEmbed   = "embed"
	fieldPing    = "pingRoleId"
)

// clean is in as sent, with every refusal of its fields. ping is the role it pings, whose mention counts to
// the text.
func clean(in *Input, ping snowflake.ID) (reply.Body, webapi.Refusals) {
	var bad webapi.Refusals
	embed, msg := reply.CleanEmbed(in.Embed)
	bad.Add(fieldEmbed, msg)
	b := reply.Body{Content: reply.CleanText(in.Content), Embed: embed}
	if strings.TrimSpace(b.Content) == "" {
		b.Content = ""
	}
	switch {
	case discordfmt.Units(withPing(ping, b.Content)) > MaxContent:
		bad.Add(fieldContent, msgContentLong(MaxContent))
	case b.Content == "" && in.Embed == nil, b.Content == "" && len(bad) == 0 && embed == nil:
		bad.Add(fieldContent, msgNothing())
	case embed != nil && len(b.Embeds()) == 0: // a link CleanEmbed takes can still be one Render drops
		bad.Add(fieldEmbed, msgNothing())
	}
	return b, bad
}

// begin waits for the change before this request's and returns the context of its own: it isn't cut
// when the client goes away, as Discord may have been asked by then. end lets the next one go.
func (m *Module) begin(r *http.Request) (ctx context.Context, end func(), err error) {
	turn, cancel := context.WithTimeout(r.Context(), turnTimeout)
	defer cancel()
	select {
	case m.sending <- struct{}{}:
	case <-turn.Done():
		return nil, nil, fmt.Errorf("wait for the change before: %w", turn.Err())
	}
	by, ok := r.Context().Deadline()
	if !ok {
		by = time.Now().Add(changeTimeout)
	}
	ctx, stop := context.WithDeadline(context.WithoutCancel(r.Context()), by.Add(-answerIn))
	return ctx, func() { stop(); <-m.sending }, nil
}

// save runs fn, which records what Discord did, under a deadline of its own: the call may have used up
// ctx's.
func save(ctx context.Context, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	return fn(ctx)
}

// call runs one Discord call under its own timeout.
func call(ctx context.Context, fn func(opt rest.RequestOpt) error) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return fn(rest.WithCtx(ctx))
}

// nonce is the message id's: always the same, so Discord drops a second post of it for as long as it
// remembers the first. At most 25 characters, Discord's limit.
func nonce(id uuid.UUID) string { return base64.RawURLEncoding.EncodeToString(id[:]) }

// deliver stores msg and sends it. It comes back without its ID in Discord when there was no clear
// answer. One Discord refuses leaves no row.
func (m *Module) deliver(ctx context.Context, msg message) (message, error) {
	if err := insert(ctx, m.pool, m.guild, &msg); err != nil {
		return message{}, err
	}
	out, err := m.post(ctx, msg)
	if err != nil {
		if gone := save(ctx, func(ctx context.Context) error { return remove(ctx, m.pool, msg.id) }); gone != nil {
			m.log.ErrorContext(ctx, "refused bot message kept", slog.Any("err", gone))
		}
	}
	return out, err
}

// again sends msg, which isn't confirmed, unless the look for it finds it. Its row stays whatever comes
// of it: it holds the text.
func (m *Module) again(ctx context.Context, msg message) (message, error) {
	found, err := m.find(ctx, &msg)
	switch {
	case errors.Is(err, errNoAnswer):
		return msg, nil
	case err != nil:
		return message{}, err
	case found != 0:
		m.log.InfoContext(ctx, "bot message found", slog.Uint64("channel", uint64(msg.channel)), slog.Uint64("message", uint64(found)))
		return m.confirmed(ctx, msg, found), nil
	}
	msg.updatedAt = m.now() // where the next look starts, should this post have no answer either
	if err := attempt(ctx, m.pool, msg.id, msg.updatedAt); err != nil {
		return message{}, err
	}
	return m.post(ctx, msg)
}

// create is msg's post. It pings its role and nobody else, whatever its texts mention.
func create(msg *message) discord.MessageCreate {
	mc := msg.posts().Create(nonce(msg.id))
	if msg.ping != 0 {
		mc.AllowedMentions.Roles = []snowflake.ID{msg.ping}
	}
	return mc
}

// post posts msg, which has a row. An error is a refusal: it isn't there. Without a clear answer msg
// comes back as it was.
func (m *Module) post(ctx context.Context, msg message) (message, error) {
	var posted *discord.Message
	err := call(ctx, func(opt rest.RequestOpt) (err error) {
		posted, err = m.rest.CreateMessage(msg.channel, create(&msg), opt)
		return err //nolint:wrapcheck // named by failure
	})
	if err != nil {
		err = m.failure(ctx, "send a bot message", &msg, err)
		if errors.Is(err, errNoAnswer) {
			return msg, nil
		}
		return message{}, err
	}
	m.log.InfoContext(ctx, "bot message sent", slog.Uint64("channel", uint64(msg.channel)), slog.Uint64("message", uint64(posted.ID)))
	return m.confirmed(ctx, msg, posted.ID), nil
}

// confirmed is msg as the message id in Discord. When its row can't take the ID, msg stays as it was: the
// next look finds it.
func (m *Module) confirmed(ctx context.Context, msg message, id snowflake.ID) message {
	at := m.now()
	if err := save(ctx, func(ctx context.Context) error { return confirm(ctx, m.pool, msg.id, id, at) }); err != nil {
		m.log.ErrorContext(ctx, "bot message not confirmed", slog.Any("err", err))
		return msg
	}
	msg.posted, msg.updatedAt = id, at
	return msg
}

// find looks for msg, whose post had no answer, among the messages after its row's time; 0 when it isn't
// there. A sticky's copy is silent and another row's message is that one's, whatever they say.
func (m *Module) find(ctx context.Context, msg *message) (snowflake.ID, error) {
	var got []discord.Message
	err := call(ctx, func(opt rest.RequestOpt) (err error) {
		got, err = m.rest.GetMessages(msg.channel, 0, 0, snowflake.New(msg.updatedAt.Add(-scanSlack)), scan, opt)
		return err //nolint:wrapcheck // named by failure
	})
	if err != nil {
		return 0, m.failure(ctx, "look for a bot message", msg, err)
	}
	got = slices.DeleteFunc(got, func(p discord.Message) bool { return !says(&p, m.self.ID(), msg.posts()) })
	ids := make([]snowflake.ID, len(got))
	for i := range got {
		ids[i] = got[i].ID
	}
	taken, err := known(ctx, m.pool, ids)
	if err != nil {
		return 0, err
	}
	ids = slices.DeleteFunc(ids, func(id snowflake.ID) bool { return taken[id] })
	if len(ids) == 0 {
		return 0, nil
	}
	return slices.MinFunc(ids, cmp.Compare), nil
}

// says reports whether p is a message of the bot's (self) that says b.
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

// change edits msg to say b, by by; it pings nobody. One no longer in Discord loses its row.
func (m *Module) change(ctx context.Context, msg message, b reply.Body, by snowflake.ID) (message, error) {
	msg.body = b
	err := call(ctx, func(opt rest.RequestOpt) error {
		_, err := m.rest.UpdateMessage(msg.channel, msg.posted, msg.posts().Update(), opt)
		return err //nolint:wrapcheck // named by failure
	})
	if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage {
		err = save(ctx, func(ctx context.Context) error { return remove(ctx, m.pool, msg.id) })
		if err == nil {
			err = errGone
		}
		return message{}, err
	}
	if err != nil {
		return message{}, m.failure(ctx, "edit a bot message", &msg, err)
	}
	at := m.now()
	ok := false
	if err := save(ctx, func(ctx context.Context) (err error) {
		ok, err = edit(ctx, m.pool, msg.id, b, by, at)
		return err
	}); err != nil {
		return message{}, err
	}
	if !ok { // deleted in Discord meanwhile
		return message{}, errGone
	}
	msg.editedBy, msg.updatedAt = by, at
	return msg, nil
}

// drop deletes msg in Discord, unless its channel is deleted (there false), and then its row.
func (m *Module) drop(ctx context.Context, msg message, there bool) error {
	id := msg.posted
	if there && id == 0 {
		var err error
		if id, err = m.find(ctx, &msg); err != nil {
			return err
		}
	}
	if there && id != 0 {
		err := call(ctx, func(opt rest.RequestOpt) error { return m.rest.DeleteMessage(msg.channel, id, opt) })
		if err != nil && !gone(err) {
			return m.failure(ctx, "delete a bot message", &msg, err)
		}
	}
	return save(ctx, func(ctx context.Context) error { return remove(ctx, m.pool, msg.id) })
}

// gone reports whether Discord says the message, or its channel, doesn't exist.
func gone(err error) bool {
	code := discorderr.Classify(err).Code
	return code == rest.JSONErrorCodeUnknownMessage || code == rest.JSONErrorCodeUnknownChannel
}

// failure is a failed call as the viewer gets it: a refusal with Discord's reason, or errNoAnswer when it
// may have been done. what names the call in the log.
func (m *Module) failure(ctx context.Context, what string, msg *message, err error) error {
	m.log.WarnContext(ctx, "bot message: call failed", slog.String("what", what), slog.Uint64("channel", uint64(msg.channel)), slog.Any("err", err))
	if !discorderr.Classify(err).Definite() {
		return fmt.Errorf("%s: %w", what, errNoAnswer)
	}
	if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownChannel {
		return webapi.Refusals{{Field: fieldChannel, Msg: msgChannelInvalid()}}
	}
	if ch, ok := m.caches.Channel(msg.channel); ok && discorderr.MissingPermissions(err) {
		if missing := m.missing(ch, Permissions); len(missing) > 0 {
			return webapi.Refusals{{Field: fieldChannel, Msg: missingMsg(missing)}}
		}
	}
	reason := http.StatusText(discorderr.Classify(err).Status)
	if re, ok := errors.AsType[*rest.Error](err); ok && re != nil && re.Message != "" {
		reason = re.Message
	}
	return webapi.Refusals{{Msg: msgRefused(reason)}}
}

// toSend is what sending b takes of the bot, looking for it later included.
func toSend(b reply.Body) discord.Permissions {
	if b.Embed == nil {
		return Permissions.Remove(discord.PermissionEmbedLinks)
	}
	return Permissions
}

// toEdit is what an edit to b takes: no Send Messages, so the message of a locked channel can be edited.
func toEdit(b reply.Body) discord.Permissions {
	return toSend(b).Remove(discord.PermissionSendMessages | discord.PermissionReadMessageHistory)
}

// toFind is what the look for a message takes. Without it Discord answers with an empty list, as if the
// message weren't there.
func toFind() discord.Permissions {
	return discord.PermissionViewChannel | discord.PermissionReadMessageHistory
}

// missing are the permissions of want the bot lacks in ch, by their Discord names; none when the caches
// can't tell, as Discord then does.
func (m *Module) missing(ch discord.GuildChannel, want discord.Permissions) []string {
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil {
		return []string{}
	}
	return append([]string{}, core.PermissionNames(want.Remove(m.caches.MemberPermissionsInChannel(ch, me)))...)
}

func missingMsg(names []string) core.Msg { return msgMissing(strings.Join(names, ", ")) }
