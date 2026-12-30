# Bot messages

Package `internal/botmsg` ([ADR 0041](adr/0041-bot-messages.md)). Staff write a text, an embed or both on the
dashboard, the bot posts it in a channel, and they can edit and delete it there later. There is no command. Off by default.

- **Who**: holders of `botmsg.send` (Staff by default; [access.md](access.md)), and only in channels where they have View
  Channels and Send Messages in Discord themselves.
- **Where**: text and announcement channels (an announcement isn't published). No threads, forums or voice channels.
- **What**: a text of at most 2000 UTF-16 units, an embed with the parts and limits of a [tag's](tags.md), or both.
  Mentions in it show and ping nobody. Placeholders are sent as written.
- **Ping**: one role, if wanted. Its mention stands on a line over the text, counts to the 2000, and is the only one that pings.
  Everyone may ping a mentionable role; any other takes Mention Everyone in that channel, of the sender and of the bot. @everyone
  and @here can't be pinged. **Send** asks `Ping @role in #channel?` first, each time. An edit never pings and can't change the role.
- In an announcement channel a message moves the channel's [sticky](sticky.md), as a member's does. In a text channel it doesn't, and stands under the sticky until members write.

## Dashboard

The Bot messages section, all of it under `botmsg.send`:

- **Sent** (`/m/botmsg/sent`): the messages, newest first, each with its channel, when and by whom it was sent, and the start of what it says.
- **New message** (`/m/botmsg/new`): the channel, the text, the embed, and a preview. What the bot lacks in the channel is named before sending.
- **A message** (`/m/botmsg/<id>`): the same fields, its link, and who sent and last edited it. **Copy** opens a
  new message with the same text and embed, without a ping. **Delete** deletes it in Discord too.

A viewer sees the messages of the channels they may send to. Those of a deleted channel, which may have been private, show
only to who sent them, the owner and Administrators, to be copied or deleted.

A message deleted in Discord leaves the list. One deleted while the bot was away leaves it at the next *Save* or *Delete*.

### Not confirmed

A message is stored before it is sent, so pressing **Send** twice, or again after a lost connection, sends it once. When Discord gives no
answer, or the bot stops in between, the message may or may not be there: it is marked **Not confirmed** and can't be
edited. **Send if missing** looks for it among the first 100 messages after it was sent, and sends it only if it isn't there; with a
ping it asks first, and whoever presses must be able to ping the role.
**Delete** looks for it the same way, and needs Read Message History for that.

After a lost connection the form may have been changed before **Send** is pressed again. If the first try arrived, it says
`Already sent to #rules.` with a link, and keeps the change; pressed once more, that goes out as a message of its own. One Discord refuses is not stored; the form keeps it.

Messages are sent, edited and deleted one at a time.

### API

| Route | What |
|---|---|
| `GET /api/m/botmsg/messages` | The list: `{"items": [row…], "next", "people"}`, with `?before=` (the `next` of the page before) and `?limit=`. A row is `id`, `channelId`, `channel` (its name, `""` when deleted), `title`, `preview` (the first 200 characters on one line), `color`, `confirmed`, `sentAt` and `sentBy`. |
| `POST /api/m/botmsg/messages` | Sends one and answers it: `{"id", "channelId", "message", "pingRoleId"}`, `message` being `content` and `embed`, `pingRoleId` a role or `null`. `id` is a UUID the form makes; the same request again answers that message. |
| `GET /api/m/botmsg/messages/{id}` | The message: `id`, `channelId`, `channel`, `input` (those fields), `ping` (`roleId` and `name`, `""` when deleted; `null` for none), `confirmed`, `url`, `sentAt`, `sentBy`, `editedAt` and `editedBy` (`null` until edited), `updatedAt` and `people`. |
| `PATCH /api/m/botmsg/messages/{id}` | Edits it: `{"message", "baseUpdatedAt"}`, `baseUpdatedAt` the `updatedAt` the editor started from. |
| `DELETE /api/m/botmsg/messages/{id}` | Deletes it: `{"id"}`. |
| `POST /api/m/botmsg/messages/{id}/send` | *Send if missing*; a confirmed one is answered as it is. Names the role the page showed; 409 `conflict` when the message pings another. |
| `GET /api/m/botmsg/channels` | `channels`, those the viewer sees, threads aside, by position, and `targets`, those they may send to, each with what the bot lacks there for a text (`missing`), for an embed (`missingEmbed`) and for a role that isn't mentionable (`missingPing`), and whether they may ping such a role there (`pings`). `roles` are the server's but @everyone, each with `mentionable`. |

Errors: `403` `missing_capability` without `botmsg.send`; `404` `not_found` without a message the viewer may have; `409`
`conflict` when it changed since `baseUpdatedAt` or isn't confirmed, `already_sent` when the `id`
was sent before with another text, channel or ping (`data.id` names that message); `422` `validation` with each refused field in `fields` (Discord's own reason has
none); `502` `discord_no_answer` when it isn't known whether Discord edited or deleted it; `503` `discord_unavailable`
while the server isn't cached and the channel is missing.

Every change is in the [audit trail](dashboard.md#audit-trail), for example `bot message #rules: edit`. A ping is named: `bot message #rules: send, ping @readers`.

## Modes

Off or On (`modules` `botmsg`; [architecture.md](architecture.md#module-modes)). There is no Shadow: nothing is sent but
what someone sends. Off leaves the messages up; what is deleted in Discord meanwhile is noticed at the next *Save* or *Delete*.

## Permissions

In each channel: View Channels and Send Messages, Embed Links for embeds, and Read Message History to look for a message that isn't confirmed.
Mention Everyone only to ping a role that isn't mentionable: the invite doesn't ask for it, give it in the channel where it is wanted.
An edit needs no Send Messages, so a message in a locked channel can be edited.

## Honeypot

Don't send a plain text of the bot into a honeypot channel that never had a [honeypot notice](antispam.md#honeypot-notice): anti-spam may take
it for its notice and edit it.
