// Package gwext adjusts disgo's gateway handlers.
//
// disgo turns MESSAGE_DELETE_BULK into one MessageDelete event per message, so a purge of
// 100 messages would read as 100 single deletes. Handlers swaps in a handler that dispatches
// one GuildMessageDeleteBulk event instead.
//
// disgo's guild cache also outlives a removal it didn't see: READY after a new IDENTIFY leaves
// cached the guilds it no longer lists (the bot was removed while it had no session), and a
// GUILD_DELETE for a removal leaves the unavailable and unready marks an earlier outage or
// READY set. Handlers reconciles the cache on both, so a cached, unready or unavailable guild
// is one the bot is in.
//
// disgo ends a member request after as many parts as it should have, without looking at which they
// were. Handlers dispatches a GuildMembersChunk for each, so the requester can.
//
// GUILD_CREATE replaces the server's cached roles and channels in one step (CacheOpts).
package gwext

import (
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/bot/handlers"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
)

// GuildMessageDeleteBulk is one bulk delete in a guild channel.
type GuildMessageDeleteBulk struct {
	*events.GenericEvent
	MessageIDs []snowflake.ID
	ChannelID  snowflake.ID
	GuildID    snowflake.ID
}

// GuildMembersChunk is one part of a member request's answer, dispatched before disgo caches its
// members and hands them to the requester.
type GuildMembersChunk struct {
	*events.GenericEvent
	GuildID snowflake.ID
	Nonce   string // the request's
	// Index is the part's, from 0 to Count - 1.
	Index, Count int
}

// Handlers returns disgo's default gateway handlers with MESSAGE_DELETE_BULK replaced, READY and
// GUILD_DELETE reconciling the guild cache, GUILD_CREATE refilling CacheOpts' caches, and
// GUILD_MEMBERS_CHUNK dispatched.
func Handlers() map[gateway.EventType]bot.GatewayEventHandler {
	h := handlers.GetGatewayHandlers()
	h[gateway.EventTypeMessageDeleteBulk] = bot.NewGatewayEventHandler(gateway.EventTypeMessageDeleteBulk, handleBulk)
	ready, del := h[gateway.EventTypeReady], h[gateway.EventTypeGuildDelete]
	h[gateway.EventTypeGuildDelete] = bot.NewGatewayEventHandler(gateway.EventTypeGuildDelete,
		func(client *bot.Client, seq, shardID int, e gateway.EventGuildDelete) {
			if !e.Unavailable {
				client.Caches.SetGuildUnavailable(e.ID, false)
				client.Caches.SetGuildUnready(e.ID, false)
			}
			del.HandleGatewayEvent(client, seq, shardID, e)
		})
	h[gateway.EventTypeReady] = bot.NewGatewayEventHandler(gateway.EventTypeReady,
		func(client *bot.Client, seq, shardID int, e gateway.EventReady) {
			reconcile(client, seq, shardID, e, h[gateway.EventTypeGuildDelete])
			ready.HandleGatewayEvent(client, seq, shardID, e)
		})
	create := h[gateway.EventTypeGuildCreate]
	h[gateway.EventTypeGuildCreate] = bot.NewGatewayEventHandler(gateway.EventTypeGuildCreate,
		func(client *bot.Client, seq, shardID int, e gateway.EventGuildCreate) {
			refill(client, e)
			create.HandleGatewayEvent(client, seq, shardID, e)
		})
	chunk := h[gateway.EventTypeGuildMembersChunk]
	h[gateway.EventTypeGuildMembersChunk] = bot.NewGatewayEventHandler(gateway.EventTypeGuildMembersChunk,
		func(client *bot.Client, seq, shardID int, e gateway.EventGuildMembersChunk) {
			client.EventManager.DispatchEvent(&GuildMembersChunk{
				GenericEvent: events.NewGenericEvent(client, seq, shardID),
				GuildID:      e.GuildID, Nonce: e.Nonce, Index: e.ChunkIndex, Count: e.ChunkCount,
			})
			chunk.HandleGatewayEvent(client, seq, shardID, e)
		})
	return h
}

// reconcile drops what the cache holds of the guilds READY doesn't list: each cached one goes
// as a GUILD_DELETE would take it (the cache cleared, GuildLeave dispatched), and the
// unavailable and unready marks of the others are cleared.
func reconcile(client *bot.Client, seq, shardID int, e gateway.EventReady, del bot.GatewayEventHandler) {
	listed := make(map[snowflake.ID]bool, len(e.Guilds))
	for _, g := range e.Guilds {
		listed[g.ID] = true
	}
	var gone []snowflake.ID
	for g := range client.Caches.Guilds() {
		if !listed[g.ID] {
			gone = append(gone, g.ID)
		}
	}
	for _, id := range gone {
		del.HandleGatewayEvent(client, seq, shardID, gateway.EventGuildDelete{UnavailableGuild: discord.UnavailableGuild{ID: id}})
	}
	for _, id := range client.Caches.UnavailableGuildIDs() {
		if !listed[id] {
			client.Caches.SetGuildUnavailable(id, false)
		}
	}
	for _, id := range client.Caches.UnreadyGuildIDs() {
		if !listed[id] {
			client.Caches.SetGuildUnready(id, false)
		}
	}
}

func handleBulk(client *bot.Client, seq, shardID int, e gateway.EventMessageDeleteBulk) {
	for _, id := range e.IDs {
		client.Caches.RemoveMessage(e.ChannelID, id)
	}
	if e.GuildID == nil {
		return
	}
	client.EventManager.DispatchEvent(&GuildMessageDeleteBulk{
		GenericEvent: events.NewGenericEvent(client, seq, shardID),
		MessageIDs:   e.IDs,
		ChannelID:    e.ChannelID,
		GuildID:      *e.GuildID,
	})
}
