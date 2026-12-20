# Tags

Package `internal/tags` ([ADR 0016](adr/0016-tags.md)). A tag is a stored text a member posts by
name: `!cf` in a message, or `/tag cf`. Tags have aliases, an owner, a uses counter and four
placeholders. Holders of `tags.manage` change them with `/tags` or in the dashboard's Tags section, and a one-time
import reads the old bot's export.

## Using a tag

- **Prefix form**: a message that starts with the prefix (`!` by default) followed at once by a
  tag's name or alias, in any case: `!cf`, `!CF please`. The bot posts the tag in the channel. If
  the message is a reply, the tag replies to the message it replied to and, with `reply_ping` on,
  pings its author (never a bot, a webhook, a system message or the caller themself). The text after the name is
  `{args}`. Messages from bots, webhooks and the system are ignored, as
  are messages anti-spam dropped or another step claimed.
- **`/tag name:<tag>`**, with autocomplete of names and aliases (those starting with what was typed,
  then those containing it, at most 25). The tag is posted in the channel. Members who can't send
  messages there, and anyone while the channel is cooling down, get it ephemerally under
  "Posted privately."

Each posted tag counts one use, ephemeral answers included.

**Placeholders**, filled in one pass (text a placeholder brings in is never read again):

| Placeholder | Becomes |
|---|---|
| `{user}` | The caller's shown name (nickname, global name, username), Markdown escaped |
| `{mention}` | A mention of the caller, which pings them |
| `{channel}` | A mention of the channel |
| `{args}` | The text after the name, as typed (empty for `/tag`) |

Any other text in braces is sent as written; there is no TagScript.

**Mentions**: a tag message pings the caller only when the body uses `{mention}`, and a prefix
call's reply pings the member it answers when `reply_ping` is on. If that member's message is gone,
the tag goes out without the reference and their mention leads the text instead (the whole cut to
2,000 units). `@everyone`, `@here`, role and user mentions in a body or in `{args}` render as
mentions and ping no one.

**Link previews**: when the body uses `{args}` and the arguments hold an `http://` or `https://`
link, the message is sent with embeds suppressed, so a member can't make the bot post a preview
of a page of their choice. Discord suppresses per message, so the body's own links show no
preview in that message either.

**Length**: a body is at most 2,000 UTF-16 units when saved. If the placeholders make the text
longer (a long `{args}`), it is cut to 2,000 with `…`.

**Cooldown**: a channel gets at most one tag per `cooldown` (5 s by default), whatever the tag or
the member. A prefix call during the cooldown is still taken as a tag call (no auto response
answers it) and gets no reply. `/tag` during the cooldown answers ephemerally.

## Managing tags

| Command | Who | What |
|---|---|---|
| `/tags create [name]` | `tags.manage` | Opens a modal for the name and body. |
| `/tags edit <name>` | `tags.manage` | Opens a modal with the current body. |
| `/tags delete <name>` | `tags.manage` | An alias's name removes that alias; a primary name deletes the tag and its aliases. |
| `/tags alias <name> <alias>` | `tags.manage` | Adds an alias, at most 10 per tag. |
| `/tags info <name>` | everyone | Names, owner, uses, created and updated, and whether the body needs review. Ephemeral. |
| `/tags list` | everyone | Every primary name in order, as many as fit, then "and N more". Ephemeral. |
| `/tags export` | `tags.manage` | The tags as `tags.json` in the [import shape](#import), ephemeral. An export imports back unchanged. A file over Discord's 10 MiB attachment limit isn't sent; the answer says so. |

Every answer is ephemeral. The name and alias options autocomplete; under the `tags.manage`
subcommands only for holders (others get no choices). Without the capability a subcommand answers
`Not allowed.`

**Editing**: the edit modal remembers when the body it shows was last changed. If someone else
saved the tag in between, the save is refused ("Tag changed since you opened it") and nothing is
written. The dashboard's edit has no such check yet: a save there overwrites a newer body.

**Names** are trimmed and NFC-normalised, and keep their case. They are compared without case, in
one name space per server: a name or alias can't be another tag's name or alias. A name is 1 to 32
characters with no white space, control or format characters, and not only dots (`.` and `..`
can't be a dashboard address).

**Limits**: 1,000 tags per server, 10 aliases per tag, 2,000 UTF-16 units per body.

**Who manages tags** is the capability `tags.manage` ([access.md](access.md#catalog)): by default
Staff, and by hand members whose server-wide permissions hold Manage Messages. Granting it to
groups or roles with the hand grant off limits it to them. The host checks it before each
command, autocomplete and modal submit, and the dashboard before each change.

## Dashboard

The Tags section, under `dashboard.use`, has three pages:

- **Tags** (`/m/tags`): search names, aliases and bodies. Each row shows the name, its aliases,
  the start of the body, uses and when it was last changed. An imported tag still using template
  syntax shows "Needs review".
- **New tag** (`/m/tags/new`): name and body.
- **Tag** (`/m/tags/<id>`): the whole tag. Holders of `tags.manage` can edit the body, add and remove aliases, and
  delete the tag.

Reading needs `dashboard.use`; every change needs `tags.manage` and goes through the same checks as
the commands.

| Route | What |
|---|---|
| `GET /api/m/tags` | The list by primary name: `{"items": [row…], "next", "people"}`. A row is `id`, `name`, `aliases`, `preview` (the body's first 200 characters on one line, `…` after a cut), `ownerId`, `uses`, `updatedAt` and `review`. Takes `q` (matching a name, an alias or the body; `%` and `_` literal), `before` and `limit`. |
| `POST /api/m/tags` | Creates a tag (`{"name", "content"}`) and answers it in full. |
| `GET /api/m/tags/{id}` | The tag in full: the row's fields plus `content`, `createdAt`, `updatedBy` (`null` until edited) and `people`. `404` `not_found` without one. |
| `PATCH /api/m/tags/{id}` | Sets the body (`{"content"}`). |
| `DELETE /api/m/tags/{id}` | Deletes the tag and its aliases: `{"id", "name"}`. |
| `POST /api/m/tags/{id}/aliases` | Adds an alias (`{"alias"}`). |
| `DELETE /api/m/tags/{id}/aliases/{name}` | Removes an alias. |

Errors on a change:

- `403` `missing_capability`: the viewer doesn't hold `tags.manage`.
- `409` `refused`: the change was refused, with the reason as the message (a name taken or
  invalid, a limit reached, the tag gone).

Every change is in the [audit trail](dashboard.md#audit-trail), for example `tag cf: edit`.

## Modes

The module's mode (`modules` `tags`: Off, Shadow or On, applied at the next start;
[architecture.md](architecture.md#module-modes)):

- **Off**: nothing runs; the Tags page is gone and `/tag` and `/tags` aren't registered.
- **Shadow**: prefix calls are logged as `would answer tag` and get no reply, whatever `shadow`
  says, and pass on (a `github` reference in the same message may still be answered). `/tag` and
  `/tags` aren't registered, so the old bot's stay the live ones. The Tags page and its edits, the
  export and the import work.
- **On**: `/tag` and `/tags` answer; prefix calls follow `shadow`.

## Settings

The `tags` group. Keys, defaults and limits: [configuration.md](configuration.md#tags).

- `shadow` (on), labelled *Prefix: silent*: in a module On, prefix calls get no reply, so this
  bot and the old one never both answer, while `/tag` answers. They are logged as
  `would answer tag`: at Info at most once a minute, with `unlogged` counting the calls since the
  previous Info line, and each call at Debug. No effect in Shadow (prefix calls are silent
  anyway).
- `prefix` (`!`): up to 5 characters with no white space. Empty turns the prefix form off.
- `cooldown` (`5s`): from 0 to 10 minutes.
- `reply_ping` (on), labelled *Ping replied member*: a prefix call sent as a reply pings the author
  of the message it replies to, unless that is a bot, a webhook or the caller.

## Import

`kei-kun tags import [--format carl|kei] [--dry-run] [--replace] [--owner USER_ID] FILE` imports a
tags file for the bound server. It reads `DATABASE_URL`. It doesn't migrate, so the bot must have
started once.

The documented shape (`--format kei`, also what `/tags export` writes):

```json
{"tags": [
  {"name": "cf", "content": "Cloudflare: …", "aliases": ["cloudflare"],
   "owner_id": "123456789012345678", "uses": 12, "created_at": "2024-03-01T10:00:00Z"}
]}
```

Only `name` and `content` are required. Unknown fields are refused.

`--format carl` (the default) reads the old bot's dashboard export through `internal/tags/carl`.
This adapter is **unverified**: no real export has been seen yet, so it reads each field under the
names it most likely has, and warns about entries it can't place.

One transaction, under the same name and length rules as the commands:

| Case | Result |
|---|---|
| The name is free | **created**, with its free aliases |
| Stored under that name with the same body | **unchanged**; missing aliases are added |
| Stored with another body | **conflict**, skipped. With `--replace` the body is **replaced**. |
| The name is another tag's alias | **conflict** |
| Invalid, named twice in the file, no owner (pass `--owner`), or past the tag limit | **skipped** |
| An alias that is invalid (a control character, NUL included, or only dots) | **alias skipped**, the rest imports |

Running the same file twice changes nothing the second time. `--dry-run` runs the whole import and
rolls it back, so the report shows what would happen.

A body with brace blocks other than the four placeholders is TagScript. It is stored as written,
marked `(review: template syntax)` in the report, and flagged "Needs review" until edited.

The command prints a line per tag and alias, then a summary such as `tags import: 58 created, 0
replaced, 0 unchanged, 0 conflicts, 2 skipped, 31 aliases added`. A running bot picks the import up
within 30 s.

## Failure behaviour

- **No database read per message.** Every tag lives in memory. The prefix step compares the prefix,
  looks the name up in that index, checks the cooldown and queues the reply. It never waits on
  Discord or the database.
- **Index**: reloaded after every change made here, once the command has answered (a reload at
  1,000 tags takes about 0.3 s, and a modal's answer must come within 3 s), so a tag can be
  missing from prefix calls for that long after the confirmation. A job checks the stored tag version every 30 s
  and reloads when another process (the import) wrote. Until the first load, prefix calls pass
  unanswered; health loads it if the job hasn't, and is Degraded (`Tags not loaded`) while it
  can't.
- **Reply queue**: 2 workers, 100 replies, 1 MiB. A reply waiting over a minute is dropped, and a
  dropped reply gives the channel's cooldown back. Repeated transient failures pause the queue for
  up to a minute. Its fields appear in health.
- **Reference gone**: if the message a reply answers has been deleted, the tag is sent once more
  without the reference; a member the reply would have pinged is mentioned at its start instead.
- **Missing permissions**: if Discord refuses a reply with `50001` or `50013`, that channel gets no
  prefix replies for 10 minutes, with a warning; health shows `Paused channels`. Any other failure
  is logged and gives the cooldown back.
- **Uses**: counted after the send, in a short bounded write. A failure is logged, and the tag was
  sent.
- **A change racing another**: changes (the import included) take a per-server lock and run one at
  a time. A name taken, a limit reached, or the tag deleted or edited between the check and the
  write gets the same refusal as at the check, and nothing is written.

**Health**: the tag count, `Prefix: off` when the prefix form is off, the paused channels and the
reply queue's fields. On with `shadow` on, the row's silent switches name it (*Prefix: silent*); in
Shadow the row shows the mode instead.

## Permissions

View Channels, Send Messages, Send Messages in Threads, and Read Message History (needed to reply
to a message).
