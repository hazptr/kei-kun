package host

import (
	"reflect"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/gwext"
)

// class is what a supported event may take of a shard's queue (ADR 0014 G9).
type class int

const (
	// protected events (deletes, member events, audit entries, guild events) are small and
	// their loss is the worst for moderation: they may use every slot and byte of a shard.
	protected class = iota
	// content events are the large ones (message creates and edits) and the many (reactions): for
	// an owner subscribed to both classes they stop at three quarters of a shard, keeping the rest
	// for protected events.
	content
)

// eventInfo is what the host knows about a supported gateway event.
type eventInfo struct {
	name   string
	intent gateway.Intents
	class  class
	// max is the corpus's worst estimate for the event plus a margin
	// (TestEventMaxCoversTheCorpus), not a hard bound: messages at Discord's limits (long embed
	// URLs, several media galleries) can be larger. Register refuses an owner whose empty shard
	// can't admit it; admission still uses each event's own estimate.
	max   int64
	guild func(bot.Event) snowflake.ID
}

// supportedEvents is the table of events modules may subscribe to: type, guild accessor, the
// intent that delivers it, its class and its largest estimate. A new event is a new row, with
// its worst instance in the corpus.
func supportedEvents() map[reflect.Type]eventInfo {
	t := make(map[reflect.Type]eventInfo)
	add(t, "GuildMessageCreate", gateway.IntentGuildMessages, content, 600<<10,
		func(e *events.GuildMessageCreate) snowflake.ID { return e.GuildID })
	add(t, "GuildMessageUpdate", gateway.IntentGuildMessages, content, 600<<10,
		func(e *events.GuildMessageUpdate) snowflake.ID { return e.GuildID })
	add(t, "GuildMessageDelete", gateway.IntentGuildMessages, protected, 4<<10,
		func(e *events.GuildMessageDelete) snowflake.ID { return e.GuildID })
	add(t, "GuildMessageDeleteBulk", gateway.IntentGuildMessages, protected, 128<<10,
		func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.GuildID })
	// The largest reaction is an add: it carries the member, up to 250 roles.
	add(t, "GuildMessageReactionAdd", gateway.IntentGuildMessageReactions, content, 8<<10,
		func(e *events.GuildMessageReactionAdd) snowflake.ID { return e.GuildID })
	add(t, "GuildMessageReactionRemove", gateway.IntentGuildMessageReactions, content, 4<<10,
		func(e *events.GuildMessageReactionRemove) snowflake.ID { return e.GuildID })
	add(t, "GuildMessageReactionRemoveEmoji", gateway.IntentGuildMessageReactions, content, 4<<10,
		func(e *events.GuildMessageReactionRemoveEmoji) snowflake.ID { return e.GuildID })
	add(t, "GuildMessageReactionRemoveAll", gateway.IntentGuildMessageReactions, content, 4<<10,
		func(e *events.GuildMessageReactionRemoveAll) snowflake.ID { return e.GuildID })
	add(t, "ThreadDelete", gateway.IntentGuilds, protected, 8<<10,
		func(e *events.ThreadDelete) snowflake.ID { return e.GuildID })
	add(t, "GuildChannelDelete", gateway.IntentGuilds, protected, 128<<10,
		func(e *events.GuildChannelDelete) snowflake.ID { return e.GuildID })
	add(t, "GuildMemberJoin", gateway.IntentGuildMembers, protected, 8<<10,
		func(e *events.GuildMemberJoin) snowflake.ID { return e.GuildID })
	add(t, "GuildMemberLeave", gateway.IntentGuildMembers, protected, 8<<10,
		func(e *events.GuildMemberLeave) snowflake.ID { return e.GuildID })
	add(t, "GuildMemberUpdate", gateway.IntentGuildMembers, protected, 8<<10,
		func(e *events.GuildMemberUpdate) snowflake.ID { return e.GuildID })
	add(t, "GuildAuditLogEntryCreate", gateway.IntentGuildModeration, protected, 96<<10,
		func(e *events.GuildAuditLogEntryCreate) snowflake.ID { return e.GuildID })
	// GUILD_CREATE: GuildJoin for a guild the bot was added to while connected, GuildReady for one
	// in READY's list, GuildAvailable at the end of an outage; GUILD_DELETE for a guild the bot was removed from: GuildLeave.
	add(t, "GuildJoin", gateway.IntentGuilds, protected, 8<<10,
		func(e *events.GuildJoin) snowflake.ID { return e.GuildID })
	add(t, "GuildReady", gateway.IntentGuilds, protected, 8<<10,
		func(e *events.GuildReady) snowflake.ID { return e.GuildID })
	add(t, "GuildAvailable", gateway.IntentGuilds, protected, 8<<10,
		func(e *events.GuildAvailable) snowflake.ID { return e.GuildID })
	add(t, "GuildLeave", gateway.IntentGuilds, protected, 8<<10,
		func(e *events.GuildLeave) snowflake.ID { return e.GuildID })
	return t
}

func add[E bot.Event](t map[reflect.Type]eventInfo, name string, intent gateway.Intents, c class, maxSize int64,
	guild func(E) snowflake.ID,
) {
	t[reflect.TypeFor[E]()] = eventInfo{name: name, intent: intent, class: c, max: maxSize, guild: func(e bot.Event) snowflake.ID {
		ev, ok := e.(E)
		if !ok {
			return 0
		}
		return guild(ev)
	}}
}
