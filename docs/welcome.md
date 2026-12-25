# Welcome

Package `internal/welcome` ([ADR 0037](adr/0037-welcome.md)). For each new member the bot posts one of the server's
[tags](tags.md) in a channel. The tag is the message: its text, embed and placeholders are edited and previewed on the
Tags page, by the holders of `tags.manage`.

## Set it up

1. Make the tag. `{user}`, `{mention}` and `{avatar}` are the new member, `{channel}` the channel of welcomes. `{mention}` in the
   text pings them; one in the embed doesn't. The tag answers members too; *Allowed roles* closes it to them and doesn't
   change the welcome.
2. Set the channel and the tag's name on the feature's page, or with the CLI: `kei-kun settings set welcome channel <id>` and
   `kei-kun settings set welcome tag <name>` ([configuration.md](configuration.md#welcome)). An alias works too, in any case.
3. Turn Welcome on. Tags has to run as well, in Shadow or On.

`/tag <name>` in a staff channel posts the same message for whoever calls it.

## Who is welcomed

| A member who | |
|---|---|
| joins a server without rules screening | at the join |
| has to accept the server's rules first | once they accepted them |
| is a bot | never |
| comes back within 10 minutes | not again, while they are among the last 10 |
| comes back later | again |
| left before the post is sent | no |

- At most **10 in 10 minutes**, so a raid pings ten members and not all. The others are skipped and counted, not welcomed later.
- A welcome stays when its member leaves or is banned.
- Members who join or accept the rules while the bot is offline or Discord has an outage are not made up for. A failed post isn't tried again.
- When the bot doesn't know a member's state before an update, it welcomes nobody for it.

A welcome can ping the new member and nobody else, whatever their name or the tag says. A link or an invite in a name doesn't
link.

## Modes

The module's mode (`modules` `welcome`: Off, Shadow or On, Off by default, applied at the next start;
[architecture.md](architecture.md#module-modes)). **Shadow** keeps the same rules and limit and sends nothing: each welcome is an
entry of the [shadow log](shadowlog.md) with the channel, the member and the tag's name, and `would welcome` in the bot's log.

## Permissions

View Channels, Send Messages and, for a tag with an embed, Embed Links, in the channel of welcomes.

## Health

*Posted* and *Skipped* since the start, and the queue. Degraded, with nothing posted: No channel, Channel deleted, the permissions
missing in the channel, No tag, Tag empty (its text is `{args}` alone), and Tags off when the tags module isn't running. *Last post refused* goes with the next
welcome that is posted.

## Data

No table. The last 10 members and their times are in memory, for 10 minutes. The bot's log has channel IDs, and no member.
