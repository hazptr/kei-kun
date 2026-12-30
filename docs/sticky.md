# Sticky messages

Package `internal/sticky` ([ADR 0024](adr/0024-sticky-messages.md)). A sticky is a message the bot
keeps at the bottom of a channel: after new messages it posts a new copy and deletes the old one.
Holders of `sticky.manage` make stickies on the dashboard's Sticky messages section; there is no
command. A channel has at most one.

## A sticky

| Field | |
|---|---|
| Channel | A text or announcement channel (an announcement isn't published). Threads, forums and voice channels are refused. Fixed once created. |
| Type | **Embed** (the default) or **Text**, at most 2000 UTF-16 units. An embed has the parts and limits of a [tag's](tags.md); links must be `http` or `https`. |
| Quiet time | `5s` to `10m`, default `30s`: posted again once no message that counts came for this long. |
| Message count | 1 to 100, default 10: posted again after this many messages that count, without waiting for quiet. |
| Enabled | Off deletes the posted copy and keeps the sticky. |

- Members' messages count, also ones anti-spam, a tag or an auto response took. Discord's
  notices of a member (a join, a boost, a pin) count as that member's.
- In an announcement channel the bot's own messages count too, stickies aside. Editing or publishing one doesn't.
- Messages of other bots and of webhooks never move a sticky, so two sticky bots don't chase each other.
- In a channel that never goes quiet the wait is at most quiet time × message count.
- Two posts in one channel are at least 10 seconds apart.
- A sticky pings and notifies nobody, whatever its text holds. Placeholders are sent as written.

An edited sticky changes in place while it is the channel's last message, else it is posted again.
One deleted in Discord comes back after the quiet time; the wait doubles, up to an hour, for each
further copy in a row deleted within 10 minutes. A copy that stays until the next post resets it. To
remove a sticky, switch it off or delete it on the dashboard.

After a restart or a lost connection the bot reads up to 100 messages after each copy and goes on from
there.

At most 50 stickies per server.

## Dashboard

The Sticky messages section, under `dashboard.use`:

- **Stickies** (`/m/sticky/list`): the stickies by channel position, each with its state, last post,
  the start of what it says and a switch.
- **New sticky** (`/m/sticky/new`) and **a sticky** (`/m/sticky/<channel>`): every field with the
  embed's preview; for a stored one also its state, a link to the message and who made and last
  changed it.

Without `sticky.manage` the fields are read only, and the switches and Delete are left out. A viewer
sees the stickies of the channels they can see in Discord; that of a deleted channel shows to holders
of `sticky.manage`. While the server isn't cached (after a start, in a Discord outage) a missing
channel may be a hidden one: the section answers "Discord unavailable".

| State | |
|---|---|
| Posted | Up as it is |
| Pending | Waiting for its next post |
| Removing | Switched off, its copy still up |
| Retrying | A call failed; tried again within 10 minutes |
| Failed | Discord refuses it, or permissions are missing (named); tried again within 10 minutes, or at once after a change |
| Channel deleted | Nothing is posted; delete the sticky |
| Shadow | The module runs in Shadow |
| Feature off | The module is Off: posted, or its copy removed when switched off, once it runs |
| Off | Switched off |

| Route | What |
|---|---|
| `GET /api/m/sticky/stickies` | The list: `{"items": [row…]}`. A row is `post`, `kind` (`embed`, `text`), `title`, `preview` (the first 200 characters on one line), `color`, `enabled` and `updatedAt`. `post` is `channelId`, `channel` (its name, `""` when deleted), `state` (`off`, `removing`, `pending`, `posted`, `retrying`, `failed`, `no_channel`, `shadow`, `feature_off`), `problem`, `postedAt` and `url`. |
| `POST /api/m/sticky/stickies` | Creates a sticky and answers it: `{"channelId", "sticky"}`, `sticky` being `kind`, `content` or `embed`, `quiet` (`"30s"`), `every` and `enabled`. |
| `GET /api/m/sticky/stickies/{channel}` | The sticky: `post`, `input` (those fields), `createdAt`, `updatedAt`, `createdBy`, `updatedBy` (`null` until changed) and `people`. |
| `PATCH /api/m/sticky/stickies/{channel}` | Replaces every field: `{"sticky", "baseUpdatedAt"}`, `baseUpdatedAt` the `updatedAt` the editor started from. |
| `PATCH /api/m/sticky/stickies/{channel}/enabled` | Switches it: `{"enabled", "baseUpdatedAt"}`. |
| `DELETE /api/m/sticky/stickies/{channel}` | Deletes it: `{"channelId"}`. Its copy is deleted next. |
| `GET /api/m/sticky/channels` | The channels the viewer may see, threads aside, by position. |

Errors: `403` `missing_capability` for a change without `sticky.manage`; `404` `not_found` without a
sticky the viewer may see; `409` `conflict` when it changed since `baseUpdatedAt` (the page keeps
the changes and offers [**Discard and reload**](dashboard.md#changed-elsewhere)); `422` `validation` with each refused field in `fields` (the sticky limit has none);
`503` `discord_unavailable` while the server isn't cached and the channel, or one of the list's, is
missing.

Text on an embed sticky, or an embed on a text one, is refused.

Every change is in the [audit trail](dashboard.md#audit-trail), for example `sticky #rules: edit`.

## Modes

The module's mode (`modules` `sticky`: Off, Shadow or On, Off by default, applied at the next start;
[architecture.md](architecture.md#module-modes)):

- **Shadow** logs `would post sticky` with the channel ID when a post or an edit is due (one line a
  minute, the rest at Debug) and calls Discord for nothing. The section works; its changes are
  stored. Copies posted by an earlier run stay. Each post is in the dashboard's [shadow log](shadowlog.md).
- **Off** leaves the posted copies where they are; the mode control says so. Switch the stickies off
  first to remove them. The section works, so stickies can be prepared: what was changed, switched off
  or deleted meanwhile is posted, edited or removed once the module runs.

## Permissions

View Channels, Send Messages, Embed Links (for embeds) and Read Message History, in each sticky's
channel.

## Health

*Active stickies* (of all), *Posted* (since the start), and the queue *Posts*. Degraded:

- `Stickies not loaded: none posted yet`, `Latest changes not in use yet`: the database; tried again
  every 30 seconds;
- each failing channel, at most 10: `Missing: Send Messages.`, Discord's reason, or `Channel deleted.
  Delete the sticky`;
- the queue's own (a pause, a backlog).
