# Tags

Package `internal/tags` ([ADR 0016](adr/0016-tags.md)). A tag is a stored text a member posts by
name: `!cf` in a message, or `/tag cf`. Tags have aliases, an owner, a uses counter,
[placeholders](#placeholders), an optional [embed](#embeds) and two options: the roles allowed to use it, and
whether a prefix command is deleted. Holders of `tags.manage` change them with `/tags` or in the
dashboard's Tags section, and an [import](#import) reads Carl-bot's tags.

## Using a tag

- **Prefix form**: a message that starts with one of the [prefixes](#settings) (`!` by default) followed at
  once by a tag's name or alias, in any case: `!cf`, `!CF please`. Where two prefixes start the
  message (`!` and `!!`), the longer one is tried first, then the shorter if no tag follows the longer. The bot posts the tag in the channel. If
  the message is a reply, the tag replies to the message it replied to and, with `reply_ping` on,
  pings its author (never a bot, a webhook, a system message or the caller themself). The text after the name is
  `{args}`. Messages from bots, webhooks and the system are ignored, as
  are messages anti-spam dropped or another step claimed.
- **Names of [saved commands](commands.md#saved-commands)** are no tags in a prefix command, whoever types them and whatever
  Moderation's mode: nobody should take a tag's text for a warning, a timeout or a kick. It goes for aliases and two words (`!rule 10` for
  `rule-10`) too; `/tag` still posts the tag. Health names each such tag until one of the two is renamed or removed.
- **Two words**: when the word after a tag's name, joined to it with `-`, is another name or alias, that tag
  answers, with the rest as `{args}`: `!rule 10 please` posts `rule-10` with `please`. Else `rule` answers,
  with `10 please`. The first word must itself be a tag the member may use, a `rule-10` they may not use counts as
  no tag, and only one word is joined. Members mentioned before the word are passed over and stay in `{args}` (`!rule @member 10`). Uses, *Delete command message* and Shadow's log are those of the tag that answered.
- **Mentioning a member** (`!cf @member`), with `reply_ping` on: the tag's message starts with their mention and pings
  them; an embed-only tag gets the mention as its text. The first 3 members mentioned after the name, each once: never the
  caller, a bot, a webhook, someone not in the server (or not loaded yet after a start), a role or everyone. Where the text shows the mention already
  (`{args}`, `{args:text}`), that one pings and none is added; one in code or in a `<…>` link pings nobody, so it doesn't count,
  neither in the text nor in the call. In a reply, the member replied to is pinged as well, nobody twice.
  Where the call is deleted (*Delete command message*) and neither the tag's text nor its embed uses `{user}` or `{mention}`, a small last line
  names who pinged: `Sent by <name>`. A text at the limit is cut to make room for the mentions and this line.
- **`/tag name:<tag>`**, with autocomplete of names and aliases (those starting with what was typed,
  then those containing it, at most 25). The tag is posted in the channel. Members who can't send
  messages there, and anyone while the channel is cooling down, get it ephemerally with
  [*Post here*](commands.md#post-here); a tag with allowed roles comes under "Posted privately." without the button.

Each posted tag counts one use, ephemeral answers included.

## Options

Each tag has two options, set in the create and edit modals or on the dashboard:

- **Allowed roles** (none by default: everyone): only members holding one of these roles may use
  the tag; holders of `tags.manage` may use every tag. Aliases follow their tag. Roles are picked
  directly (not [access](access.md) groups), at most 25, never `@everyone`; a role deleted in
  Discord stays listed and matches no one (a save through the edit modal drops it; until the bot
  has the server's roles loaded, after a start or reconnect, `/tags edit` of a restricted tag
  answers "Server roles not loaded yet" instead of opening the modal, so a save can't drop roles it
  couldn't show). Others get the same as for an unknown name, so the tag's existence isn't given
  away:
  - **Prefix form**: nothing. The message is treated as if the name were unknown: not taken as a
    tag call, so no cooldown starts and a later step (a `github` reference) may still answer it.
  - **`/tag`**: "No tag: `name`." with the name as typed (an alias doesn't name its tag),
    ephemerally, no cooldown, no use counted. The tag and its aliases are left out of their
    autocomplete.
  - **`/tags info`**: the same answer; **`/tags list`** leaves the tag out.
  - **Dashboard**: the Tags list (its search and pages too) leaves the tag out, and its page is
    `404`, for any viewer, staff included, who holds none of its roles and not `tags.manage`.

  Holders of `tags.manage` see every tag in `/tags list`, restricted ones marked "(restricted)",
  and a restricted tag's options in `/tags info` (an open tag's show to everyone). The check reads the member's roles from the gateway event or the
  interaction; whether a member holds `tags.manage` comes from the access service over the caches,
  and a member the cache can't resolve is treated as not holding it (health: *Member roles
  unknown*).
- **Delete command message** (off by default): once the tag's reply was sent, the `!name` message is
  deleted. Never for `/tag`, and never when the call got no reply: in cooldown, in
  Shadow, not allowed, or a failed send. A reply to another message references that message, not
  the call, so it stands once the call is gone. Deleting needs Manage Messages; a refused or failed
  delete is counted (health: *Command messages not deleted*) and logged, the warnings at most one a minute
  (the rest at debug, the next warning saying how many), and the reply stays. Deletes that keep
  failing transiently pause only the deletes: replies go on, and the calls in the meantime are
  left (counted) until a delete gets through again. A call its author deleted first counts
  nothing.

## Placeholders

Filled in one pass (text a placeholder brings in is never read again), the same for a prefix command,
`/tag` and an [auto response](#in-auto-responses):

| Placeholder | Becomes |
|---|---|
| `{user}` | The caller's shown name (nickname, global name, username), Markdown escaped; as it is in an embed's author and footer, which show no Markdown |
| `{mention}` | A mention of the caller, which pings them |
| `{channel}` | A mention of the channel |
| `{args}` | The text after the name, as typed (empty for `/tag` and in an auto response) |
| `{args:text}` | `{args}`, or `text` without arguments |
| `{args_url}`, `{args_url:text}` | The same, encoded for a link: `https://example.org/search?q={args_url}` |
| `{date}` | Today, shown by Discord in each reader's own time zone and language |
| `{date:format}` | Now, in a [format](#dates): `{date:short}`, `{date:YYYY-MM-DD}` |
| `{random:a\|b\|c}` | One of the choices, picked at each use. An empty choice is allowed (a tag left with nothing to send isn't sent). |
| `{avatar}` | A link to the caller's avatar (their server avatar, else their own); for an embed's icons and images |

Any other text in braces is sent as written; there is no TagScript: no conditions, and no
placeholder inside another. A default and the choices are one line without braces, white space
around them dropped; `{random:…}` needs at least two choices.

- **`{args_url}`** encodes everything but ASCII letters, digits, `-` and `.` (`_` and `~` too, which are
  Markdown), so arguments can't leave the link, format text, mention or hide a link. At most 500 encoded
  characters are used, whole characters only.
- **`{args:text}`** shows arguments that hold a link with their `[` and `]` escaped, so `[text](link)`
  can't hide where it leads, also when the body opens or closes the bracket. In an embed's link they
  stay as typed; inside the body's own code the backslashes show. `{args}` shows them as typed
  everywhere, `[text](link)` included.
- **Needs review**: a tag flagged for review reads only `{user}`, `{mention}`, `{channel}`, `{args}` and
  `{avatar}`, and sends the others as written, until someone saves an edit. That keeps the meaning of
  an [import](#import) written for another bot.

### Dates

A format is a name or a pattern. For 23 December 2026, 20:15 UTC:

| Name | In a text (the reader's language decides the form) | In an embed's author and footer |
|---|---|---|
| `{date:short}` | 23/12/2026 | `23/12/2026` |
| `{date}`, `{date:long}` | 23 December 2026 | `23 December 2026` |
| `{date:time}` | 20:15 | `20:15 UTC` |
| `{date:full}` | Wednesday, 23 December 2026 20:15 | `Wednesday, 23 December 2026 20:15 UTC` |

- **Names** are Discord's timestamps, in each reader's own time zone and language. An embed's author and
  footer show no Markdown, so they get plain text in UTC. A link gets the timestamp's code: use a pattern there.
- **Patterns** are plain text everywhere, links included, in UTC with English names:
  `{date:D MMMM YYYY}` is `23 December 2026`, `https://example.org/{date:YYYY/MM}` ends in `2026/12`.

| Part | | Part | |
|---|---|---|---|
| `YYYY`, `YY` | 2026, 26 | `DD`, `D` | 02, 2 |
| `MMMM`, `MMM`, `MM` | December, Dec, 12 | `dddd` | Wednesday |
| `HH` | hour, 00 to 23 | `mm` | minute |

A pattern has at least one part and up to 40 characters; between the parts goes anything but letters and
braces. Any other format (`{date:foo}`, `{date:HH:mm:ss}`) is sent as written.

## In auto responses

An [auto response](autoresp.md#tags) can answer with a tag. It takes the tag's text and embed only; the
[options](#options), the cooldown and the uses are for calls. A tag that rules use can be deleted: those
rules then answer nothing and the Auto responses page shows `Tag missing`. The delete dialog doesn't name them.

## Embeds

A tag may have one embed: title, title link, color, description, up to 25 fields (name, value,
inline), author (name, icon), footer (text, icon), image and thumbnail. With an embed the body may
be empty. Discord's limits apply on save: title and author 256 characters, description 4,096,
field name 256 and value 1,024, footer 2,048, all texts together 6,000. Each link is
`http://`/`https://` or starts with `{avatar}`, `{args}`, `{args:…}` or `{random:…}`. Empty parts are dropped.

The placeholders fill the embed's texts and links as they fill the body. A text the placeholders
make too long is cut to its limit and to what is left of the 6,000 total, filled in the order
title, author, footer, fields, description (fields stop once nothing is left), and a link that
isn't one once filled (`{args}` holding no link, or a malformed address) is left out. An embed's text never previews a
link.

Embeds are made and edited on the dashboard. `/tags create` makes text tags; `/tags edit` keeps
the stored embed, and its body may be emptied when the tag has one.

**Mentions**: a tag message pings the caller only when the body uses `{mention}`, and a prefix
call's reply pings the member it answers and those the call mentions when `reply_ping` is on. If that member's message is gone,
the tag goes out without the reference and their mention leads the text instead (the whole cut to
2,000 units). `@everyone`, `@here`, role and user mentions in a body or in `{args}` render as
mentions and ping no one else.

**Link previews**: when the body uses `{args}` and the arguments hold an `http://` or `https://`
link, the message is sent with embeds suppressed, so a member can't make the bot post a preview
of a page of their choice. Discord suppresses per message, so the body's own links show no
preview in that message either. A tag with an embed would lose it that way, so there the
arguments' links are put in `<…>` instead, which shows no preview. The same goes for a link whose host
the arguments write (`https://{args_url}`). An invite or another Discord address they bring in or
complete (`discord.gg/abc`, `https://discord.gg/{args_url}`) gets zero-width spaces instead, so it
doesn't link: Discord shows an invite's card in either case above. A link that only takes them further on
(`https://example.org/?q={args_url}`) keeps its preview.

**Nothing to send**: a tag that comes out empty (a body of `{args}` alone, called without any) isn't
sent, counts no use and starts no cooldown. `/tag` answers `Nothing to send.` privately, a prefix command
gets no answer.

**Length**: a body is at most 2,000 UTF-16 units when saved. If the placeholders make the text
longer (a long `{args}`), it is cut to 2,000 with `…`.

**Cooldown**: a channel gets at most one tag per `cooldown` (5 s by default), whatever the tag or
the member. A prefix command during the cooldown is still taken as a tag call (no auto response
answers it) and gets no reply. `/tag` during the cooldown answers ephemerally.

## Managing tags

| Command | Who | What |
|---|---|---|
| `/tags create [name]` | `tags.manage` | Opens a modal for the name, text, allowed roles (a role select) and Delete command message (a checkbox). |
| `/tags edit <name>` | `tags.manage` | Opens a modal with the current body and options. The tag's embed is kept; with one, the body may be emptied. |
| `/tags delete <name>` | `tags.manage` | An alias's name removes that alias; a primary name deletes the tag and its aliases. |
| `/tags alias <name> <alias>` | `tags.manage` | Adds an alias, at most 10 per tag. |
| `/tags info <name>` | everyone | Names, owner, uses, created and updated, whether the body needs review, and the options (a restricted tag's for `tags.manage` holders only). A tag the member may not use answers as an unknown name. Ephemeral, with *Post here* for a tag without allowed roles. |
| `/tags list` | everyone | Every primary name the member may use in order, as many as fit, then "and N more"; for `tags.manage` holders every tag, restricted ones marked. Ephemeral; *Post here* posts only the tags everyone may use. |
| `/tags export` | `tags.manage` | The tags as `tags.json` in the [import shape](#import), ephemeral. An export imports back unchanged. A file over Discord's 10 MiB attachment limit isn't sent; the answer says so. |

Every answer is ephemeral. The name and alias options autocomplete; under the `tags.manage`
subcommands only for holders (others get no choices). Without the capability a subcommand answers
`Not allowed.`

**Editing**: the edit modal remembers when the tag it shows was last changed. If someone else
saved the tag in between, the save is refused ("Tag changed since you opened it") and nothing is
written. The dashboard refuses such a save too and
[keeps the edit](dashboard.md#changed-elsewhere).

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

- **Tags** (`/m/tags/list`): search names, aliases, bodies and embed texts. Each row shows the name,
  its aliases, the start of the body (an embed-only tag's title and description), uses and when it
  was last changed. An imported tag still needing review shows "Needs review"; a tag with an embed
  "Embed", a restricted tag its allowed roles, and a tag that deletes its calls "Deletes command".
  *Export* downloads `tags.json`; *Import* (holders of `tags.import`) opens the import.
- **New tag** (`/m/tags/new`): name (with a line on [two words](#using-a-tag), also under a new alias), body, the embed (*Add embed*:
  [the embed editor](dashboard.md#embeds)), a
  preview of the message as Discord shows it, the [placeholders](#placeholders) filled in as for the
  viewer, without arguments: `{random:…}` shows its first choice, and `{channel}` and arguments without
  a default stay as written, allowed roles (the settings pages' role
  picker; none reads Everyone) and Delete command message.
- **Tag** (`/m/tags/<id>`): the whole tag with its embed's preview, the review notes of an
  imported tag, and its options. Holders of `tags.manage` can edit the body, embed and options,
  add and remove aliases, and delete the tag.
- **Import** (`/m/tags/import`, `tags.import`): a file, its format (Detect, the default, Carl-bot or a kei-kun export)
  and *Replace differing tags*. *Preview* shows the report (each tag's action, the Carl idioms
  translated, why a body needs review, the file's warnings and the counts) and writes nothing;
  *Import* then runs the same file and choices. Changing either asks for a new preview.

The preview loads images only from Discord's CDN (the dashboard's content policy); other image
links show as their address.

Reading needs `dashboard.use` and shows only the tags the viewer may use, by the same rule as in
Discord (the session's roles; every tag for `tags.manage` holders); every change needs
`tags.manage` and goes through the same checks as the commands.

| Route | What |
|---|---|
| `GET /api/m/tags` | The list by primary name: `{"items": [row…], "next", "people"}`. A row is `id`, `name`, `aliases`, `preview` (the body's first 200 characters on one line, `…` after a cut; an embed-only tag's title and description), `ownerId`, `uses`, `updatedAt`, `review`, `embed` (whether it has one), `allowedRoles` (role IDs; `[]`: everyone) and `deleteCall`. Takes `q` (matching a name, an alias, the body or an embed text; `%` and `_` literal), `before` and `limit`. Only the tags the viewer may use. |
| `POST /api/m/tags` | Creates a tag (`{"name", "content", "embed", "allowedRoles", "deleteCall"}`; the embed and options optional, the content empty only with an embed) and answers it in full. |
| `GET /api/m/tags/{id}` | The tag in full: the row's fields plus `content`, `embed` (the embed object, `null` without one), `reviewNotes`, `createdAt`, `updatedBy` (`null` until edited) and `people`. `404` `not_found` without one, or for a tag the viewer may not use. |
| `PATCH /api/m/tags/{id}` | Sets the body, embed and options (`{"baseUpdatedAt", "content", "embed", "allowedRoles", "deleteCall"}`, all replaced; no `embed` removes it). `baseUpdatedAt` is the `updatedAt` the editor started from. |
| `DELETE /api/m/tags/{id}` | Deletes the tag and its aliases: `{"id", "name"}`. |
| `POST /api/m/tags/{id}/aliases` | Adds an alias (`{"alias"}`). |
| `DELETE /api/m/tags/{id}/aliases/{name}` | Removes an alias. |
| `GET /api/m/tags/export` | Every tag as `tags.json` in the [import shape](#import), a download. `tags.manage`. |
| `POST /api/m/tags/import` | Multipart: `file` (at most 32 MiB), `format` (`auto`, the default, `carl` or `kei`), `dryRun` and `replace` (`true`/`false`). Answers the report: `{"dryRun", "lines": [{"action", "name", "detail", "translated", "review"}], "warnings", "created", "replaced", "unchanged", "conflicts", "skipped", "aliases", "noAliases"}`, `noAliases` being the aliases skipped. Tags the file names no owner for are the viewer's. `tags.import`. `400` for a missing file or an unknown or repeated part; `409` `refused` for an unknown format, a file too big or one that doesn't read. |
| `GET /api/m/tags/roles` | The roles allowed roles may name: `{"roles": [{"id", "name", "color", "position"}]}`, highest first, without `@everyone`. |

Errors on a change:

- `403` `missing_capability`: the viewer doesn't hold `tags.manage` (`tags.import` for the
  import).
- `409` `conflict`: the tag changed since `baseUpdatedAt`, or an edit came without one. The page keeps
  the edit and offers [**Discard and reload**](dashboard.md#changed-elsewhere).
- `422` `validation`: the change was refused, with the first reason as the message and every one in
  `fields` by its field: `name`, `embed`, `content` and `allowedRoles` of a tag, `alias` of an alias.
  A limit reached, or an alias the tag doesn't have, is the message alone.
- `404` `not_found`: the tag is gone.

Every change is in the [audit trail](dashboard.md#audit-trail) in the server's language, for example
`tag cf: edit`; an import with its summary (`tags import: 3 created, …`, `; preview` for one).

## Modes

The module's mode (`modules` `tags`: Off, Shadow or On, applied at the next start;
[architecture.md](architecture.md#module-modes)):

- **Off**: nothing runs; `/tag` and `/tags` aren't registered. The Tags pages work, import and export
  too, so tags can be prepared. Auto responses that answer with a tag send nothing, and a rule can't
  be given one.
- **Shadow**: prefix commands On would answer (by the cooldown, and with something to send) are logged as `would answer tag`: at Info at most
  once a minute, with `unlogged` counting the calls since the previous Info line, and each call at Debug. They get no reply (nor a deleted
  call), and pass on (a `github` reference in the same message may still be answered). `/tag` and
  `/tags` aren't registered, so the old bot's stay the live ones. The Tags page and its edits, the
  export and the import work. Each would-be answer is in the dashboard's [shadow log](shadowlog.md).
- **On**: `/tag`, `/tags` and prefix commands answer, from the restart on; beside an older bot with the same prefix use Shadow.

## Settings

The `tags` group. Keys, defaults and limits: [configuration.md](configuration.md#tags).

- `prefix` (`!`), labelled *Prefixes*: one or several, separated by spaces (`! ?`): at most 5, of at most
  5 characters each. A save drops extra spaces and repeats. Empty turns the prefix form off. `?`, `??`,
  `? cf` and `?` before a word that is no tag are no calls. They start
  [saved commands](commands.md#saved-commands) too, also while Tags is Off; empty turns those off as well.
- `cooldown` (`5s`): from 0 to 10 minutes.
- `reply_ping` (on), labelled *Ping members*: a prefix command pings the members it [mentions](#using-a-tag), and one sent as a reply the author
  of the message it replies to, unless that is a bot, a webhook or the caller.

## Import

The dashboard's Import page ([above](#dashboard)) and the command

```sh
docker compose exec -T kei-kun /kei-kun tags import [--format carl|kei] [--replace] --dry-run|--yes < tags.json
```

run the same import ([commands of the running bot](configuration.md#commands-of-the-running-bot)). A tag the file names no owner for goes to the
importing member: on the command line the one `--by` names, else the bot. `kei-kun tags export > tags.json` writes the
file `/tags export` does.

The documented shape (`--format kei`, also what `/tags export` writes):

```json
{"version": 2, "tags": [
  {"name": "guide", "content": "Read the guide: …", "aliases": ["howto"],
   "owner_id": "123456789012345678", "uses": 12, "created_at": "2024-03-01T10:00:00Z",
   "allowed_roles": ["234567890123456789"], "delete_call": true,
   "embed": {"title": "Guide", "color": 3833813}, "review_notes": []}
]}
```

`version` 2 says the file knows every [placeholder](#placeholders). Without it (an export from before
them, a file for another bot), only the first five are read: a body with another is flagged "Needs
review" and sends it as written. A file with it says itself what needs review, by `review_notes`. Only `name` and `content` (or `embed`) are required; no `allowed_roles` is everyone, no
`delete_call` keeps calls, `embed` is the [embed](#embeds) under Discord's names, `review_notes`
say why the body needs review. Unknown fields are refused.

### Carl-bot

`--format carl` reads Carl-bot's tags through `internal/tags/carltags` (on the shared reader
`internal/carl`): either a dashboard snapshot, `{"guild", "taken_at", "endpoints": {"tags":
{"status", "body", "body_raw"}}}`, or the tags endpoint's body itself (`{"tags": [...],
"guild_roles": [...], ...}`). The default, `auto` (the dashboard's *Detect*), reads a file with a
top-level `endpoints` or `guild_roles` as Carl's and any other as the kei-kun shape, so an export
imports back as itself. A file read as Carl's that is a kei-kun export (a bare body without
`guild_roles` and `channels`, or a tag with `allowed_roles`, `aliases`, `delete_call` or
`review_notes`) is refused, naming `kei`.

**IDs**: Carl sends user and role IDs as JSON numbers too large for JavaScript, which a browser's
`JSON.parse` rounds. The snapshot's `body_raw` (the server's text) is read first and keeps them
exact; with only the parsed `body`, an owner ID that may have been rounded is a warning and the
tag goes to the import's owner, and an allowed role is matched to the one server role that rounds
the same (none or several: a warning). `owner_id` may be a number or a string. Carl's `uses` and
creation time carry over. Carl's API has no aliases; add them afterwards.

**Translation**: the common TagScript idioms become kei-kun's own features. Each translated tag
lists them in the report (`translated: …`):

| Carl | kei-kun |
|---|---|
| `{delete}`, `{del}` | Delete command message on |
| The reply-target ping (`{if({user(id)}!={target(id)}):<@{target(id)}>}`, or a leading `{target(mention)}`) | dropped: a prefix command sent as a reply pings the replied member already (`reply_ping`) |
| `{require(message):role, …}` | Allowed roles (mentions, IDs or names; a name matched exactly, then without case, then without invisible characters); with `role_wl` or another `{require}`, only the roles in all of them (Carl checks each). None left: kept for review. |
| Carl's dashboard embed, `{embed(title\|description\|url\|color):…}` with a plain value | the tag's [embed](#embeds); the blocks build one when the tag has none |
| `{args}`, `{args(1)}`, `{1}`, `{message}` | `{args}` |
| `{user(name)}`, `{target}`, `{target(name)}` | `{user}` |
| `{user(mention)}` | `{mention}` |
| `{user(avatar)}`, `{user(icon)}`, `{target(avatar)}` | `{avatar}` |
| `{=():}`, `{override}` (without a command block) | dropped |
| `{strf:…}` of `%Y %y %B %b %m %d %-d %A %H %M` | `{date:…}` with the [pattern](#dates): `%Y-%m-%d` becomes `YYYY-MM-DD` |
| `role_wl` | Allowed roles (narrowed by `{require}`) |

Carl's `{target}` means the member mentioned in the call; kei-kun has no such placeholder, so it
becomes the caller (noted in the report). Everything else (conditions, `{random}` even where kei-kun has one, `{range}`,
variables, `{c:…}` commands, any other `{strf}`, a `{require}` naming channels or roles the server lacks, …)
stays as written: the report gives a one-line reason per block, and the tag is flagged "Needs
review" with those reasons as its review notes. kei-kun runs no TagScript.

Carl's `channel_wl`, `channel_bl`, `role_bl`, `nsfw` and `restricted` have no equivalent: each is a
warning in the report, and the tag imports without it.

One transaction, under the same name and length rules as the commands:

| Case | Result |
|---|---|
| The name is free | **created**, with its free aliases |
| Stored under that name with the same body, embed, options and "Needs review" | **unchanged**; missing aliases are added |
| Stored with one of them different | **conflict** (`text differs`, `embed differs`, `options differ`, `review differs`), skipped. With `--replace` the tag is **replaced** (`review differs` says when only the flag was). |
| The name is another tag's alias | **conflict** |
| Invalid (options included), named twice in the file, or past the tag limit | **skipped** |
| An alias that is invalid (a control character, NUL included, or only dots) | **alias skipped**, the rest imports |

Running the same file twice changes nothing the second time. `--dry-run` runs the whole import and
rolls it back, so the report shows what would happen.

In a file without `version`, a body or embed with brace blocks other than the first five placeholders is
TagScript. It is stored as written, marked `(review: …)` in the report with the reasons (or `template syntax`), and flagged
"Needs review" until edited.

The report has a line per tag and alias, and the counts. Imported tags answer at once. The command exits 1 when a conflict, a skipped tag or
alias, or a warning left something out.

## Failure behaviour

- **No database read per message.** Every tag lives in memory. The prefix step compares the prefixes
  (split once per change of the setting), looks the name up in that index, checks the cooldown and queues the reply. It never waits on
  Discord or the database.
- **Index**: reloaded after every change made here, once the command has answered (a reload at
  1,000 tags takes about 0.3 s, and a modal's answer must come within 3 s), so a tag can be
  missing from prefix commands for that long after the confirmation. A job checks the stored tag version every 30 s
  and reloads when another process (the import) wrote. Until the first load, prefix commands pass
  unanswered; health loads it if the job hasn't, and is Degraded (`Tags not loaded: none answered yet`) while it
  can't.
- **Reply queue**: 2 workers, 100 replies, 1 MiB. A reply waiting over a minute is dropped, and a
  dropped reply gives the channel's cooldown back (its call isn't deleted). A tag set to delete its
  calls deletes the call in the same queued action, right after the send, under its own route
  (`delete`), within the action's 15 s. Repeated transient failures pause a route for up to a
  minute: `send` holds the replies; `delete` holds none, its deletions are skipped (counted) until
  the pause ends and the next one tries it. The queue is in health.
- **Reference gone**: if the message a reply answers has been deleted, the tag is sent once more
  without the reference; a member the reply would have pinged is mentioned at its start instead.
- **Missing permissions**: if Discord refuses a reply with `50001` or `50013`, that channel gets no
  prefix replies for 10 minutes, with a warning; health shows *Paused channels*. Any other failure
  is logged and gives the cooldown back.
- **Uses**: counted after the send, in a short bounded write. A failure is logged, and the tag was
  sent.
- **A change racing another**: changes (the import included) take a per-server lock and run one at
  a time, and check names, limits and the tag's last change under it. A refused change writes nothing.

**Health**: *Tags*; *Prefixes* `Off` when the prefix form is off; when above 0 *Command messages not deleted*,
*Paused channels* and *Member roles unknown*; and the queue *Replies*. Degraded while a tag or alias has a saved command's name
(`calm: also a saved command`).

## Permissions

View Channels, Send Messages, Send Messages in Threads, Read Message History (needed to reply to a
message), and Manage Messages (deleting another member's message: the calls of tags set to
delete them). Embed Links and Attach Files for [*Post here*](commands.md#post-here).

## Names in the database

A tag's name and its aliases share one list per server, `tag_names`, so an alias can't take another tag's name. The code
keeps these rules (`TestTagNameRules`):

- A name is trimmed and NFC-normalised before it is stored or compared. Upper and lower case are compared by SQL's
  `lower()` only, never in Go. It follows the database's locale, so `É` and `é` are the same name.
- The schema refuses an empty name, one over 64 characters, spaces at either end, and control characters.
- A tag gets its main name in the transaction that creates it, and always has exactly one.
- Removing an alias deletes with `AND NOT is_primary`, so it can't take the main name. All names go only with the tag.
- Making an alias the main name takes two statements in one transaction: first the old one is demoted, then the alias
  promoted. One `UPDATE` that swaps both can fail, since the index checks row by row.
