# Auto responses

Package `internal/autoresp` ([ADR 0023](adr/0023-auto-responses.md)). A rule answers a member's
message whose text matches it, and if it is set to, one whose image or crash log does
([Images and logs](#images-and-logs)). Holders of `autoresp.manage` make rules on the dashboard's Auto
responses section, with a test box that runs the bot's own matcher; there is no command.

## Matching

Only messages by members are read, text first: bots, webhooks and system messages are ignored, and so are
messages an earlier step took (anti-spam, a tag call).

At most one rule answers a message: the first one that is enabled, allowed in the channel and for
the member's roles, and matches. Rules are tried by match type, the oldest first within one type:

| Match type | Matches |
|---|---|
| Exact | the whole message, surrounding white space aside |
| Starts with | the message's start |
| Word | the text anywhere, surrounding white space aside, with no letter, digit or `_` of any script next to it |
| Contains | the text anywhere |
| Regex | an [RE2](https://github.com/google/re2/wiki/Syntax) pattern, anywhere (`^` and `$` tie it to the message's ends) |

- **Ignore case** compares by Unicode simple folding: `É` is `é`, but `ß` isn't `ss`.
- A message and a text pattern are compared in NFC, so a character typed composed or as a letter
  with a combining mark is the same. A regex is taken as written. It reads the first
  4,000 characters of the message so normalised, which can be up to three times as long as typed.
- A vowel sign of scripts that write them as marks (Devanagari, Thai) counts as no letter, so Word
  can match inside such a word.

**Channels**: *Only in* limits a rule to its channels, *Not in* keeps it out of its channels and
wins over *Only in*. A thread counts as its parent channel. A rule with a
*Not in* list doesn't answer in a channel the bot's cache doesn't know, which may be a thread of one
of them.

**Roles**: a member holding one of a rule's *Not for roles* is passed over by that rule only, as in
a channel it isn't allowed in; a later rule may still answer. The roles are picked directly, as
tags' allowed roles are, and never `@everyone`. A role deleted in Discord stays on the rule as
*Deleted role* until it is removed.

**Members** in the scope `autoresp.exempt` ([access.md](access.md)) get no responses from any rule.
No group is in it by default.

### Regexes

RE2 has no lookaheads, lookbehinds or backreferences; in return a pattern's time grows only with the
message's length and the pattern's size. A pattern is refused when it:

- doesn't compile, with the engine's reason (`invalid or unsupported Perl syntax: (?=`);
- matches the empty text, since it would answer every message;
- compiles to more than 1,000 instructions (`a{1000}` does), or takes the enabled rules past 10,000
  together;
- names a group `user`, `mention` or `channel`, or by digits only (`(?P<1>…)`).

## Images and logs

Two switches of a rule, both off by default, have it look for its pattern in the files members post too
([ADR 0028](adr/0028-text-in-images.md)), in the channels it answers in:

- **Read images**: the text the [image reader](imagetext.md) finds in an image. The reader is optional: without it, rules
  answer text as before.
- **Read logs**: the [start of a log](imagetext.md#logs), a `.txt` such as an app's crash log. It needs no reader.

How a file is answered:

- Typed text is answered at once. Rules read the files only when none matches the text.
- The image of a message whose text a rule answered can still get a [support hint](github.md#from-images), also in the rule's
  cooldown. Not with *Delete message*.
- With a log and an image in one message, the log is read first, the image only if no rule matches the log. One rule
  answers.
- A rule that matches an image goes before a [support hint](github.md#from-images), also in its cooldown. In Shadow
  it doesn't. Hints don't read logs. A hint about an extension named in the typed text can still stand beside a rule's
  answer to the file.
- *Only in*, *Not in*, *Not for roles*, the exempt scope and the cooldown apply as for text. The rules in use once the
  file has been read decide.
- A rule with *Read images* and an empty *Only in* has the images of every channel read. The reader takes one at a time;
  no more than 20 messages wait, and one per member in 15 seconds is taken ([imagetext.md](imagetext.md#limits)), so
  some go unread in a busy server.
- Which files are read: [imagetext.md](imagetext.md#what-is-read).

**Matching.** A reader drops spaces and accents and breaks a phrase over two lines, so patterns are
compared differently from text:

| Match type | In an image or a log |
|---|---|
| Word, Contains | Letters and digits only, any case, accents aside, across lines: `No pages found` is in `Nopages` + `found`. A pattern ending in a digit doesn't match inside a longer number. It needs 8 letters and digits. |
| Regex | The lines joined by line breaks, their first 4,000 characters, always ignoring case. There is no least length. |
| Exact, Starts with | Can't read images or logs: they always hold other text. |

No wrong letter is forgiven. For a regex that reads files:

- `\s*` between words, as spaces go missing and lines wrap: `no\s*pages\s*found`.
- `\b` after a number, so `HTTP\s*(error\s*)?403\b` leaves 4031 alone. A number alone (`40\d`) also
  matches `Chapter 403`.
- `['’]?` for an apostrophe: `couldn['’]?t`.
- The first letter of a pop-up's text can be lost at its rounded corner. Leaving it out of the
  pattern helps: `nable\s*to\s*connect`.

**In a log** the lines at the top (`App version: 1.4.0`) are matched too, so a rule can be about an old version. A plain
phrase such as `App version` then matches every log: the pattern should name the error. What stands only in the device's
own log below the error is never matched.

The dashboard's [Test](#dashboard) shows what the bot reads in an image or a log.

**The answer** always replies to the file, and ends in a small line, `From the image` or `From the log`. The
message is never deleted, whatever *Delete message* says, since text can be misread. If it is gone
before the answer, nothing is sent. A capture is cut to its first line and 100 characters, and shown
without links, invites or Markdown: no AutoMod has seen that text.

## Show extension

With **Show extension**, a line under the response names the extension the message or image is about (an answer to a log has none: names in it are obfuscated or unrelated),
with its version, the open issue updated last and how many more there are:

> **Example Scans** 1.6.12 · [#123](https://github.com/example/extensions/issues/123) No pages found · 2 more

The names come from the [extension index](extensions.md) and its open issues from `github`
([github.md](github.md#catalog)), which must be On or in Shadow, with a token; otherwise there is no line.

- **Typed text** names an extension as it does for a support hint. In an **image** a whole line, or a
  whole part of one between `•` or `·`, must be the name, a bracket or a version after it aside
  (`Ongoing • Example Scans (EN)`), with at least 4 letters or digits. A name in capitals alone on its line doesn't
  count, unless the extension writes it so: it is mostly lettering or a credit.
- Exactly one extension, or no line. None either for one the server's display filters hide or that was
  removed. The version is left out when repositories list different ones.
- The line never says there are no issues; it then ends after the version.
- Its link shows no preview, and names and titles are shown without links, invites or Markdown.

A text a rule answered gets no support hint, whether or not it has this line. Its [image](#images-and-logs) can.

## Status updates

When the message or image is about one extension with a [status update](updates.md) that is up, the response ends with it,
with or without *Show extension*:

> Check the site in WebView first.\
> **Status update: Example Scans**\
> The login changed: sign in again.\
> [Full update](updates.md) · December 13, 2026

- **Which extension**: as above, so none until `github` has read the extensions, and also the names only an update has ([github.md](github.md#status-updates)). Exactly one, or no update. An answer
  to a log has none.
- It is read again when the response is sent: an update that ended meanwhile isn't linked.
- A message with a link to the status channel gets none.
- **Told once**: a member told of the update in the last 6 hours, here or by a support hint, isn't told again.
- The response is never cut for the update: without room for it, it is left out.
- **In its cooldown** a rule leaves such a message or image to the support hint, unless the member was told lately. It keeps all others.
- *Test* shows it below the response.

## Responses

A rule answers with a text or with a [tag](#tags), never both. A text has at most 2000 UTF-16 units. **Placeholders** are filled in one pass (text a
placeholder brings in is never read again):

| Placeholder | Becomes |
|---|---|
| `{user}` | The author's shown name (nickname, global name, username), Markdown escaped |
| `{mention}` | A mention of the author, which pings them |
| `{channel}` | A mention of the channel |
| `{0}` to `{9}` | Regex: the whole match, and the groups by number |
| `{name}` | Regex: the group `(?P<name>…)` |

A group that took no part in the match is empty. Any other text in braces is sent as written. A
response longer than Discord allows once filled in is cut, ending in `…`; one that comes out blank
isn't sent.

**Mentions**: only `{mention}` pings, and only the author. `@everyone`, roles and other members ping
no one, wherever the text came from. A response with a member's text in it (`{user}` or a capture)
that holds a link the rule's own text doesn't is sent without embeds, however the link was put
together.

### Tags

With *Answer* set to **Tag**, the rule sends what the [tag](tags.md) shows the message's author when
called without arguments: its text, its embed and its own [placeholders](tags.md#placeholders),
`{args}` empty or its default. A regex's captures aren't filled in. The rule keeps the tag by its ID, so it follows a
rename, and an edit of the tag counts from the next answer.

- Everything else is the rule's: its channels, roles, cooldown, reply and *Delete message*. The tag's
  allowed roles, cooldown and *Delete command message* play no part, and its uses don't count.
- *Show extension* and `From the image` or `From the log` go under the tag's text, above its embed. The text is cut to
  make room for them, the embed never.
- Pings are as for a text. A link in the author's name shows no preview.
- **Deleted tag, or the `tags` module Off**: the rule still takes the message, sends nothing, deletes
  nothing and starts no cooldown. The list and health say `Tag missing` or `Tags off`. Pick another tag,
  or switch the rule off to let later rules answer. Tags in Shadow still
  answer here.
- An editor can pick the tags they may use on the Tags page: those without allowed roles or with one of
  theirs, and all with `tags.manage`. A rule keeps the tag it has, whoever edits it, and shows its name
  to everyone who can read the rules.

### Options

Each rule also has:

- **Send as reply**: the response replies to the message, without a ping.
- **Read images**, **Read logs** and **Show extension**: [Images and logs](#images-and-logs), [Show extension](#show-extension).
- **Delete message**: the message is deleted once the response was sent, never without one. A delete
  Discord refuses leaves both and is counted.
- **Cooldown** (`0s` to `1d`, default `10s`, whole seconds): the rule's quiet time per channel. A
  message matched during it is taken and gets no answer; a later rule doesn't step in. Changing a
  rule's cooldown ends the ones running.

A message a rule matches is claimed: later steps (a `github` reference) leave it alone, but for its
[image](#images-and-logs). It still
earns XP.

## Limits

200 rules, names of 64 characters (one rule per name, in any case), patterns of 500, 25 channels in
each list, 25 roles.

A test with a file takes one of at most 8 MiB, 4 at a time.

## Dashboard

The Auto responses section, under `dashboard.use`:

- **Rules** (`/m/autoresp/rules`): the rules in the order they are tried, with their match type,
  pattern, the response's start or its tag (red when it can't answer), the roles they are not for, uses, a mark each on those that read images and logs
  and a switch. The search looks in
  names, patterns, responses and the tags' names.
- **New rule** (`/m/autoresp/new`) and **a rule** (`/m/autoresp/<id>`): every field, and **Test**,
  which checks a sample message against the fields as they are, saved or not: whether it matches,
  what each placeholder of a regex captured and the response, a tag's embed included, as if you had
  written the message. A browser's regexes differ from RE2,
  so the page always asks the bot. With **Image or log** it tests a file instead, and also shows each line
  the bot read, in an image with how sure it was. The file isn't kept. Without a running reader the page says so,
  the test takes logs only, and *Read images* can only be switched off. The test looks at the
  text only, not at channels, roles, the
  scope, the cooldown or other rules. A rule's page also shows its uses and who made and last
  changed it.
- **Settings** (`/m/autoresp/settings`, `settings.view`): who gets no answers (`autoresp.exempt`), changed
  with `access.manage`. The list is stored in the `access` group, so the tab has no history of its own.
- **Import** (`/m/autoresp/import`, `autoresp.import`): a file with Carl-bot's triggers and *Replace
  differing rules*. *Preview* shows the report without writing; *Import* then runs the same file and
  choice. See [Import](#import).

Without `autoresp.manage` the fields are read only, and the switches, Test and Delete are left out.
A rule with *Delete message* is saved, switched on or imported only by someone who has Manage Messages themselves
(server-wide); others may switch it off or delete it.

| Route | What |
|---|---|
| `GET /api/m/autoresp/rules` | The list in match order: `{"items": [row…], "next"}`. A row is `id`, `name`, `matchType` (`exact`, `starts_with`, `word`, `contains`, `regex`), `pattern`, `preview` (the response's first 200 characters on one line, ending in `…` when cut; `""` with a tag), `tag` (`null`, or `{"id", "name", "state"}` with `state` `ready`, `loading`, `off` or `missing`), `notForRoles`, `readImages`, `readLogs`, `uses`, `enabled` and `updatedAt`. Takes `q` (`%` and `_` literal), `before` and `limit`. |
| `POST /api/m/autoresp/rules` | Creates a rule and answers it in full. The body: `name`, `matchType`, `pattern`, `ignoreCase`, `response` (`""` with a tag), `tagId` (`null` with a text), `onlyIn` and `notIn` (channel IDs), `notForRoles` (role IDs), `reply`, `deleteMessage`, `cooldown` (`"30s"`, `"1h30m"`), `enabled`, `readImages`, `readLogs` and `showExtension`. |
| `GET /api/m/autoresp/rules/{id}` | The rule in full: those fields, `tag` (as a row's), `id`, `uses`, `createdAt`, `updatedAt`, `createdBy`, `updatedBy` (`null` until changed) and `people`. |
| `PATCH /api/m/autoresp/rules/{id}` | Replaces every field: `{"rule", "baseUpdatedAt"}`, `baseUpdatedAt` the `updatedAt` the editor started from. |
| `PATCH /api/m/autoresp/rules/{id}/enabled` | Switches the rule: `{"enabled", "baseUpdatedAt"}`. |
| `DELETE /api/m/autoresp/rules/{id}` | Deletes the rule: `{"id", "name"}`. |
| `POST /api/m/autoresp/test` | Tests an unsaved rule, changing nothing: `{"matchType", "pattern", "ignoreCase", "response", "tagId", "showExtension", "message"}`, answered `{"matches", "captures": [{"keys", "value", "took"}], "response", "embed", "extension", "update", "lines"}`: `embed` is the tag's, filled in (`null` for none), `extension` is the line under the response (`""` for none), `update` what it tells of a status update (`""` for none), `lines` is empty. |
| `POST /api/m/autoresp/test-image` | The same on a file: an image by its bytes, anything else a log. Multipart: `rule` (the test's JSON, `message` unused) and `file` (at most 8 MiB). Answers as `test`, with `lines` the text read: `[{"text", "confidence"}]`, `confidence` `null` in a log. `autoresp.manage`. |
| `GET /api/m/autoresp/image-reader` | `{"state"}`: `running`, `not_running` or `no_avx2`. |
| `GET /api/m/autoresp/channels` | The channels the lists may name: those the viewer may see, threads aside, by position. |
| `GET /api/m/autoresp/roles` | The roles a rule may be kept from: `{"roles": [{"id", "name", "color", "position"}]}`, highest first, without `@everyone`. |
| `GET /api/m/autoresp/tags` | The tags the viewer may pick, by name: `{"state", "tags": [{"id", "name"}]}`, `state` as a row's. |
| `POST /api/m/autoresp/import` | Multipart: `file` (at most 32 MiB), `dryRun` and `replace` (`true`/`false`). Answers the report: `{"dryRun", "lines": [{"action", "name", "detail", "translated", "off"}], "warnings", "created", "replaced", "unchanged", "conflicts", "skipped", "off"}`. `autoresp.import`. |

Errors:

- `400` `bad_request`: an import without a file, or with an unknown or repeated part.
- `403` `missing_capability`: a change or a test without `autoresp.manage`, an import without
  `autoresp.import`.
- `404` `not_found`: no such rule.
- `409` `conflict`: the rule changed since `baseUpdatedAt`. The page keeps the changes and offers
  [**Discard and reload**](dashboard.md#changed-elsewhere).
- `409` `refused`: an import file that can't be read, with the reason, or over 32 MiB; a file that
  can't be tested: it can't be read or is over 8 MiB, or it is an image and the reader isn't running or is busy.
- `413` `too_large`: a request past the import's body limit.
- `422` `validation`: a field was refused, each reason in `fields`; the rule limit has no field. `deleteMessage` without Manage Messages is
  one, for switching a rule on and an import too.

Every change is in the [audit trail](dashboard.md#audit-trail), for example `auto response help: edit`.
An import is one entry with its counts (`auto responses import: 12 created, …`, `; preview` for one).

## Import

The Import page and `kei-kun autoresp import` ([commands of the running bot](cli.md)) read Carl-bot's triggers, through `internal/carl`: a dashboard snapshot
(`{"endpoints": {"triggers": {"status", "body"}}}`) or the triggers endpoint's body
(`{"triggers": [...], "guild_roles": [...], "channels": [...]}`). TagScript is not run.

**Match types**

| Carl-bot | Rule |
|---|---|
| Contains (1) | Contains |
| Strict (2) | Word |
| Channel (3) | Contains, only in its channel; the trigger's channel lists and the server's ignored channels don't apply to it, as [Carl-bot documents](https://docs.carl.gg/#/tagstriggers); the report says when its channel is an ignored one |
| Exact (4) | Exact |
| Starts with (5) | Starts with |
| Ends with (6) | Regex: the text, quoted, at the message's end; white space may follow |
| Regex (7) | Regex, as written |
| Role (8), any other | skipped |

Every rule ignores case. Carl-bot doesn't document whether its regexes do; the report says so on each.
Its regexes are Python's: one RE2 refuses is skipped with the reason, and in RE2 `\w`, `\d`, `\s` and
`\b` know ASCII only.

**What becomes a field**

| Carl-bot | Rule |
|---|---|
| Channel allow-list, deny list | Only in, Not in |
| The server's ignored channels | Not in |
| Role deny list, `{blacklist:role, …}` | Not for roles (`{blacklist}` by mention, ID or name, whatever its case and invisible characters; every role and channel that fits, so a name that is both is denied as both; but a role's name to the letter isn't a channel's in another case. The report says either). Its message is dropped. |
| `{blacklist:channel, …}` | Not in |
| `{delete}`, `{del}` | Delete message |
| The reply-target ping (`{if({user(id)}!={target(id)}):<@{target(id)}>}`, or a leading `{target(mention)}`) | Send as reply; off without it, as Carl-bot posts plain messages |
| `{user}`, `{user(name)}` | `{user}` |
| `{mention}`, `{user(mention)}` | `{mention}` |
| `{channel}`, `{channel(mention)}` | `{channel}` |
| `{=():}`, `{override}` | dropped |

*Read images*, *Read logs* and *Show extension* stay off, and the answer is always a text.

A category in a channel list becomes the channels it had in the export.

White space around a removed block is tidied. The cooldown is the default, `10s`. The name is the
trigger's text on one line, cut to 64 characters, with a number when an earlier trigger of the file
has it.

**Switched off**: a rule that would answer more members or channels than its trigger did is imported
switched off, with the reason:

- a role allow-list or `{require}`: a rule has no equivalent;
- a role or channel of a deny list, or an ignored member or channel, the export doesn't list, or a
  bare ID in `{blacklist}` when it lists none at all;
- a deny list with `@everyone`, or over a rule's 25 roles or channels: cut to 25;
- a channel allow-list with no known channel, a channel trigger without its channel, a category
  without channels, or an answer in another channel.

An allow-list only loses channels: unknown ones beside known ones, and those past 25, are left out, the
rule stays on and the report says so.

**Skipped**: a trigger that can't work as a rule, with the reason: an embed, an empty response or one
over 2000 units, any other TagScript (conditions, `{random}`, arguments, `{silent}`, `{react}`, …), a
pattern a rule can't have. A response over 25,000 characters isn't read, nor are entries past the
first 1,000 of a file.

One transaction and one reload, under the checks and limits of a save:

| Case | Result |
|---|---|
| The name is free | **created** |
| A rule of that name (in any case) with the same fields | **unchanged** |
| A rule of that name with other fields, or answering with a tag | **conflict**, naming them. With *Replace differing rules* they are **replaced**; its uses stay. |
| Refused by a check, past 200 rules, or past the enabled regexes' instructions | **skipped** |

Importing the same file twice changes nothing the second time. A rule edited or switched on since is a
conflict; *Replace differing rules* would undo that. One renamed or deleted
since is created again.

Rules are tried by match type and only one answers a message ([Matching](#matching)), which may differ
from the order Carl-bot answered in.

## Modes

The module's mode (`modules` `autoresp`: Off, Shadow or On, Off by default, applied at the next
start; [architecture.md](architecture.md#module-modes)):

- **Off**: nothing runs. The pages, the test and the import work, so rules can be prepared.
- **Shadow**: a message On would answer (not in the rule's cooldown, nor with an empty response) is logged as `would answer`, with the rule, channel and
  member (one line a minute, the rest at debug and counted), and passes on. Images and logs are read too, logged
  with `source=image` or `source=log`; a rule that matched the log is the only one logged, as On answers once. `extension` names the extension of a rule with *Show extension*, `update` the status update it would end with. The pages and changes
  work, so rules can be written and tried first. Each answer is in the dashboard's [shadow log](shadowlog.md).
- **On**: rules answer.

## Failure behaviour

- **No database read per message.** The compiled rules live in memory and are swapped whole. A change
  is live before the dashboard's answer. If the reload after it fails, the change is saved, the older
  rules stay in use, health is Degraded (`Latest changes not in use yet`) and a job retries every
  30 s. It also loads the rules at start; until then messages pass, and health tries the load itself and
  says `Rules not loaded: none answered yet` while it fails.
- **A stored pattern that no longer compiles** (a new Go version could refuse one) skips its rule:
  Degraded, `Pattern not valid: skipped`, once per rule.
- **A rule's tag is deleted or the `tags` module is Off**: an enabled rule makes health Degraded (`Tag
  missing`, `Tags off`), by name ([Tags](#tags)). Until the tags are loaded after a start, such rules answer
  nothing.
- **Response queue**: 2 workers, 100 responses, 1 MiB; 15 s for the send, its retry and the delete. A
  response waiting over a minute is dropped. A dropped or failed one gives its cooldown back and
  leaves the message. Repeated transient failures pause a route for up to a minute: `send` holds the
  responses, `delete` skips its deletions (counted).
- **The message is gone**: a response set to reply is sent once more without the reference.
- **The image reader isn't running**: images get no answers, text and logs do. While an enabled rule has *Read images* on,
  health is Degraded (`Images not read: the image reader isn't running`). *Read logs* alone never is.
- **An image or log not read** (too many waiting, too late, a failed download) gets no answer and is counted
  by [`imagetext`](imagetext.md#health).
- **The extension can't be read** from the database: the response goes out without its line, with a
  warning.
- **Missing permissions**: if Discord refuses a response with `50001` or `50013`, that channel gets
  none for 10 minutes, with a warning; matching messages are still claimed.
- **Uses** are counted after the send, in a short bounded write.
- **Changes racing each other** run one at a time, so the limits hold.

**Health**: *Active rules* (enabled and valid, of all), and when above 0 *Messages not deleted*,
*Paused channels* and, under *Technical*, *Member roles unknown* (an exemption the caches couldn't tell, read as not
exempt) and *Rules reading images* and *Rules reading logs* (enabled ones), then the queue *Replies*.

**Cost per message**, 200 rules of every type, 40 of them regexes, on a Ryzen 7 5800XT
(`BenchmarkStep`): about 0.1 ms for a 70-character message and 6 ms for one of 4,000. The worst
patterns the instruction limit lets through took 0.24 s on 4,000 characters, and no longer on ones
NFC triples.

## Permissions

View Channels, Send Messages, Send Messages in Threads, Embed Links (a tag's embed), Read Message History
(needed to reply), and Manage Messages (deleting the messages of rules set to delete them).
