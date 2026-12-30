# 0023. Auto responses

- Status: Accepted (2026-12-22)
- Date: 2026-12-22
- Deciders: the maintainer

## Context

The bot answers messages whose text matches a stored rule: an exact text, a word, a part of the
message or a regular expression. Migration `00005` created `autoresponses` and nothing uses it.
ADR 0003 and ADR 0016 place the module as a chain step after `tags` that skips claimed messages.

Scale to design for: 50,000 members, 100,000 messages a day (peaks of ~20 a second), every one
checked against every enabled rule. A server keeps tens of rules, at most 200.

## Options

1. **Regex engine**: Go's `regexp` (RE2: time linear in the text, no lookaround or
   backreferences), or a backtracking engine (both features, but one pattern can hang a worker).
   RE2.
2. **Which rule answers**: every match, or **one per message**. One: several bot messages for one
   member message is noise.
3. **Order**: a position staff maintain, or **a fixed order**, the more specific match type first.
   Fixed: nothing to maintain, and a broad regex can't hide an exact rule.
4. **Management**: slash commands with a modal, or **the dashboard only** (ADR 0019 §1). A pattern
   needs a form with a test box, which a modal can't give. A command can be added on request.

## Decision

### Module

`internal/autoresp`, module `autoresp`, Off by default, with Shadow (ADR 0020): `Trigger`, `Worker`
(jobs `rules` and `actions`), `Drainer`, `Reporter`, `Permissioned`, `Capable`, `Shadowable`,
`webapi.Provider`. It owns `autoresponses` and imports no feature. The chain is `antispam, tags,
autoresp, github, levels` (ADR 0011 §6: references come after every step that answers messages).

What `tags` has and this module needs too (cooldowns and channel pauses, the throttled log line,
the member-text check, the shown name, the link check) moves to a shared non-feature package,
`internal/reply`, without a change in behaviour; `tags` uses it from there.

### A rule

| Field | |
|---|---|
| name | 1 to 64 characters, unique without case |
| match type | `exact`, `starts_with`, `word`, `contains`, `regex` |
| pattern | 1 to 500 characters |
| ignore case | default on |
| response | text, at most 2,000 UTF-16 units, or a tag (amendment `autoresp-tag`) |
| only in / not in channels | at most 25 each; a thread counts as its parent; not-in wins |
| not for roles | at most 25, never `@everyone` |
| reply | answer as a reply to the message (default on), without pinging its author |
| delete message | default off: delete the matched message once the response was sent |
| cooldown | per rule and channel, default 10 s, 0 to 24 h |
| enabled | default on |

- Text and literal patterns are compared in NFC. `exact` ignores surrounding white space. `word` is
  the pattern, trimmed, with no letter, digit or `_` of any script next to it (RE2's `\b` knows
  ASCII only).
- **Regex** is RE2 syntax, matched anywhere in the message; ignore case adds `(?i)`. Refused when
  saved: a pattern that doesn't compile (with the engine's reason), one that matches the empty
  text (it would answer every message), one over 1,000 compiled instructions, and one that takes
  the enabled rules over 10,000 in total. A regex reads the first 4,000 characters of the normalised
  text, which NFC can make three times as long as the message.
- **Not for roles**: a member holding one of them is passed over by that rule only, as in a channel
  it isn't allowed in, and a later rule may answer. A server's real triggers differ in the roles
  they leave out, which the module-wide scope can't say. The roles are Discord's, picked on the
  rule: **the same deliberate exception to [ADR 0018](0018-access-control.md) §5 as tags' allowed
  roles** ([ADR 0016](0016-tags.md) §4), as a group per rule would fill the
  custom groups with sets nobody reads as people, and the choice belongs to who edits the rule.
  Checked against the event's member, no REST; `autoresp/step.go:OnMessage` joins the documented
  role reads. A role deleted in Discord stays on the rule until someone removes it.
- **Placeholders**: `{user}`, `{mention}`, `{channel}` as in tags; for `regex` also `{0}` (the
  match), `{1}` to `{9}` and `{name}` for a named group. A group that took no part is empty. A group
  named `user`, `mention` or `channel`, or by digits only, is refused. Filled in one pass; other
  braces are sent as written.

### The step

Skipped: claimed messages, everything but a member's default message or reply, and members in the
scope `autoresp.exempt` (ADR 0018; no group by default). A cache miss there reads as not exempt.
Edits don't trigger.

Rules are tried by match type in the table's order, then oldest first; the first that is allowed in
the channel and for the member's roles, and matches, decides. It queues the response and claims the text, or the whole
message when it deletes it (amendment `hint-image`). In
its cooldown, or in a paused channel, it claims and sends nothing: a later rule doesn't step in. In its cooldown it
leaves a message about an extension with a status update to the support hint, unless its member was told lately (amendment `updates-hints`).
Shadow logs `would answer` (throttled) and passes.

Responses go through an `actionq` keyed by channel, configured as the tag replies are, with the
same handling of a gone reference (sent without it), missing permissions (the channel pauses 10
minutes), a drop (the cooldown is given back) and the delete route. The use is counted after the
send. Changing a rule's cooldown ends its running ones.

### Hard cases

- **No database or Discord call per message.** The compiled rules are in memory behind an atomic
  pointer, swapped whole. Every write goes through this process, one at a time, and reloads after
  commit; the job retries a failed reload every 30 s. Health is Degraded until the first load. A
  stored rule that no longer compiles is skipped and named in health.
- **CPU**: the text is normalised once per message. Measured on a 4,000-character message, the
  worst pattern of ~1,000 instructions takes ~24 ms and an ordinary one ~0.1 ms, so the total cap
  bounds a message at about 0.25 s, on its author's shard only. That holds for text NFC makes
  longer, as a regex reads 4,000 characters of it.
- **Pings and previews**: mentions are allowed for the author only, and only with `{mention}`. If
  the response uses `{user}` or a capture and holds, once filled in, a link its template doesn't,
  the message is sent with embeds suppressed.
- **Loops**: bots and webhooks never trigger a rule.
- **An empty result** (a response of only empty captures) sends nothing.

### Dashboard

Capability `autoresp.manage`: Staff, and by hand Manage Messages. Section *Auto responses* under
`dashboard.use`: the list (name, match type, pattern, response start, uses, enabled switch, search)
and a create and edit page with every field above. The page has a **Test** box: a sample message is
checked against the unsaved rule (its text only: not channels, roles or cooldown) by
`POST /api/m/autoresp/test` (`autoresp.manage`), which runs the module's own matcher and answers whether
it matches, the captures and the response. Browser regexes differ from RE2, so the page never
matches by itself. An edit carries `baseUpdatedAt`; a rule changed since is `409`. Changes are in
the audit trail.

### Permissions

View Channels, Send Messages, Send Messages in Threads, Read Message History, Manage Messages.

## Consequences

- Migration `00035` (owner `autoresp`) drops `response_embed`, makes `response_text` required and
  adds `updated_by`. `ignored_role_ids` from `00005` holds the roles a rule is not for.
- New rows in `architecture.md`, `configuration.md`, `access.md`; new page `docs/autoresp.md`.
- Follow-ups if wanted: a Discord command, embeds, reactions as a response, the old bot's import
  (needs a real export; done, see Amendments).

## Amendments

- 2026-12-22, `autoresp-import` (the maintainer): **Carl-bot's triggers import on the dashboard**,
  `POST /api/m/autoresp/import` (multipart; dry run and replace) under a new **dangerous** capability
  `autoresp.import` (owner and Administrators, as `tags.import`). No CLI and no other format. The
  rules are in [autoresp.md](../autoresp.md#import); the choices behind them:
  - **Never wider.** A trigger with a restriction a rule can't express (a role allow-list,
    `{require}`, an unknown role or channel) is imported switched off with the reason, not left out
    and not imported open: the text is worth keeping, and a person decides whom it answers.
  - **Skipped, not flagged.** TagScript without an equivalent skips the trigger. Tags keep such a
    body for review, since a tag is only sent when asked for; a rule would answer members with it.
  - **Names from the file alone.** A rule's name is its trigger's text, numbered within the file, so a
    second import finds every rule and changes nothing.
  - **One write**: the module's own (`write`), so an import can't race a save past the limits, and the
    step gets the rules in one reload.
  - The triggers are read in `autoresp/carl.go` on `internal/carl`, which gains `Server.Matches`
    (every role and channel an entry may name, since a deny list that misses one is wider),
    `Server.ChannelID` and `Server.Expand` (a category's channels). `Server.Roles`, which the tags
    import uses, matches a role name also without invisible characters (U+200E and the like).
- 2026-12-23, `autoresp-tag` (the maintainer: the server's wording for common problems already exists as
  tags with embeds, and a copy drifts apart): **a rule answers with text or with a tag**, exactly one,
  checked by the server and by the table.
  - **The tag by its ID** (`response_tag_id`, migration `00048`; `response_text` is null then), so a rename
    changes nothing. No foreign key: `autoresp` doesn't write `tags`' tables or depend on them. A tag ID is
    never used twice.
  - **Read through a shared package**, `internal/tagtext`: the types and the interface `Source` (is there a
    tags module, a tag's name, its answer, who may see it). `tags` implements it on its index in memory, `main`
    hands it to `autoresp`, and `tagtext.Off` while `tags` isn't built. Neither feature imports the other.
    Read at every answer, so an edit, a rename or a delete counts at once and nothing is copied. A tag's
    text has one renderer, `tags`' own.
  - **The answer** is what the tag shows the rule's member when called without arguments: `{args}` is
    empty, `{avatar}` theirs, and a regex's captures are not placeholders. The tag's allowed roles, *Delete
    prefix call*, cooldown and uses are the call's and play no part.
  - **No tag, no answer**: `tags` Off, or the tag deleted: the rule claims and sends nothing, as with an
    empty result, and starts no cooldown. The list and health (Degraded, by rule) say `Tags off` or `Tag
    missing`. A tag may be deleted while rules use it. `tags` in Shadow, or silent (`tags.shadow`, gone since 2026-12-24),
    still lends its texts: whether a rule answers is `autoresp`'s mode.
  - **Lines go in the content**, above the embed, and take their room from the content only. A link that
    the member's name brings into the content goes in `<…>` when there is an embed, which
    `SUPPRESS_EMBEDS` would hide; without one the message is sent with embeds suppressed, as for text.
  - **Who may pick a tag**: whoever may use it (its allowed roles, or `tags.manage`), as on the Tags page:
    the picker, a save and *Test* know no other. A rule keeps the tag it has whoever edits it, and shows its
    name to all staff, as it posts the text anyway.
  - The module also needs Embed Links.
- 2026-12-30, `updates-hints` ([ADR 0044](0044-status-updates.md) §4): **a response ends with the status update** of the one
  extension its message or image names, its short answer and link, whether or not the rule has *Show extension*. Rules run
  before the hints and keep what they match, so the general answer would hide the one about the extension.
  - **In its cooldown the rule passes** such a message on, so that the hint tells it, unless its member was told lately. In a paused channel it doesn't: the bot
    can't write there.
  - A log's names are never read, and a message that links to the status channel gets no update.
  - The updates are read from the shared `extstatus`, again just before the send.
- 2026-12-30, `hint-image` ([ADR 0028](0028-text-in-images.md)): **a rule claims the text of a message, not its image**, which
  support hints may still read; in its cooldown, in a paused channel and with nothing to send too. A rule with *Delete message*
  claims the whole message, whether or not it deletes it this time: a hint would stay under a message that is gone. No other rule reads the image.
