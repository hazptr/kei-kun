# Reports

Package `internal/reports` ([ADR 0038](adr/0038-reports.md)). Members report a message or a person
to staff in private. Staff get one post in the reports channel, with a copy of the message, who
reported it and a **Done** button. The module is Off by default and has no Shadow mode
([configuration.md](configuration.md#modules)). Nothing is stored in the database: the post is the
record.

## Reporting

| | |
|---|---|
| *Report to staff* (message) | Right-click or long-press a message → Apps. Opens a form with *Reason*, optional, at most 200 characters |
| `/report <member> <reason>` | For what has no message here: a DM, a name, voice. The reason is required. Takes the ID of someone who left |

Both are open to everyone, and [aren't listed](commands.md#commands-that-are-off) while no channel is set. The message is copied when the menu item is picked, so an edit or a delete
while the reason is typed changes nothing. The copy waits in memory for 10 minutes, one a member; after
that, or a restart: `Expired. Report it again.` A report that wasn't sent has used up its copy: pick the
message again.

Answers are private, and the reporter isn't told what staff did:

| Answer | When |
|---|---|
| `Sent to staff.` | The report is in the channel |
| `You already reported this.` | The member is in the post of the message as it is now |
| `Already handled.` | Staff marked the post of the message as it is now done |
| `Too many reports. Try later.` | A [limit](#limits) is reached |
| `Not sent. Try later.` | No channel is set, or everyone can read it, or another was set meanwhile, or the bot lacks a permission there, or Discord gave no answer |
| `They can read the reports. Ask another staff member.` | The reported member can read the reports channel, and would see who reported them. The owner and Administrators always can. By trying, anyone can learn who does |
| `You can't report yourself.`, `You can't report this bot.` | One's own message or name, or the bot's |

Messages of other bots and of webhooks can be reported. Whether they read the channel isn't checked, nor who is behind a message
that a proxy bot sent for a member: if they read the channel, they see the report.

## The post

The first embed has the member, the channel and time of the message, its text (up to 2,800 characters),
up to 5 of its files with their links and the number of the rest, and what else it had (embeds, stickers,
polls); a forwarded message's too. The second lists the reports: the first 5 reporters with their reasons, then
`Reports: 5+`: a later reporter gets the same answer, but their name and reason are shown nowhere. Nothing a member wrote pings, opens or shows a preview.

- **Message** and **Member** lead to the message and to the member's page on the dashboard, where the
  actions are. *Member* needs a dashboard on `https`, and a webhook has none.
- **Done** (`reports.handle`, Staff by default) turns the post grey, adds who pressed it and when, and goes away. Of two
  staff the first counts; the other gets `Already done.` It works too on a post whose embeds staff removed.
- **Another report of the same message** joins its post, without a new ping, while the message's text and files are those the
  post shows. If they were edited since, it gets a new post, whether the old one is open or done. What the post doesn't show isn't
  compared: text past the cut, embeds, and of more than 5 files only the number.
  The bot looks among the last 100 messages of the channel; a post further back isn't found, and the message gets a second one.
  `/report` always makes a post of its own.
- **Files aren't copied**: soon after the message is deleted their links lead nowhere. Logging's
  [attachment copies](logging.md#attachment-copies) keep them where they are on.

## Setting up

1. Make a text channel only staff can read. Whoever can read it sees who reported, and can't be reported
   through it. The bot needs View Channel, Send Messages, Embed Links and Read Message History there.
2. Set it as *Channel* (`reports.channel`, a protected setting), and a *Ping role* (`reports.role`) if a new post
   should ping one, at most once in 5 minutes. A role not everyone may mention also needs Mention Everyone for the bot in
   that channel; the invite doesn't ask for it.
3. Turn Reports on and restart ([modes](dashboard.md#modes-and-the-restart)).

The channel and who can read it are checked when a report is started and again right before it is posted. While @everyone can read
the channel no report is sent; the posts already there can be read by everyone then. `/purge` refuses the channel, as it does the log
channels.

**Health** is Degraded with `No channel`, `Channel deleted`, `Channel is public`, `Missing: <permissions>`,
`Role deleted`, or `Last report not sent` until one gets through.

## Limits

- 5 reports a member in 10 minutes. Opening the form counts, sent or not, and so does every `/report`, whatever the answer:
  refused, not sent and already reported too.
- 20 new posts in 10 minutes for the server, and 20 reports waiting at once.

They are in memory, so a restart clears them. Member IDs and copies are dropped when their 10 minutes are over, at most a minute
later.

**To stop someone from reporting**, switch the member or a role off for `/report` and *Report to staff* under
Server Settings → Integrations → the bot. Unsetting `channel`, or switching the module off, removes the two commands and drops that setting: set it again
after switching reports back on.

## Privacy

- **A message from a private channel** is shown to everyone who can read the reports channel.
- **The reported member** isn't told.
- **Posts stay until staff delete them.** [Delete data](dashboard.md#delete-data) doesn't reach them: search the
  channel for the member's ID and delete by hand.
- The bot's log has channel and message IDs, never the text, the reason or the reporter.
