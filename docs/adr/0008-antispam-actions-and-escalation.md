# 0008. Anti-spam actions and the escalation ladder

- Status: Accepted (2026-12-12)
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The maintainer (2026-12-12): configurable and tuneable anti-spam, starting with basic timeouts and
warnings. Per rule an action with its parameters: none (alert only), delete, warn, timeout, kick, ban,
or escalate. Warn is a DM to the member plus an optional channel notice, its text from a template with
`{user}`, `{channel}`, `{rule}` and `{server}`; the DM adds the strike, the next step and the case
number. An optional escalation ladder counts strikes within one window and steps through actions
(warn, then timeout 10m, then timeout 1d), with a rule for what follows the last step. Every threshold
is a setting; shadow mode and `exempt_roles` apply; warnings and strikes are cases. The approved
mockups are the *Anti-spam actions* concept page and its preview sheet.

The maintainer's answers on the first draft: timeouts, kicks and bans DM the member too, through a
per-action toggle (default on), and for a kick or ban the DM goes out before the action; a moderator's
`/warn` never counts as an anti-spam strike; one warning template for the module.

What exists:

- **Two rules with fixed actions** (`internal/antispam`, [antispam.md](../antispam.md)). The honeypot
  bans or softbans (`honeypot_action`, an `Enum` of `ban`/`softban`, and `honeypot_delete_messages`,
  the ban's history span). Duplicates time out for `duplicate_timeout` and delete every copy. A
  ten-minute in-memory "recently acted on" claim turns bursts into one action, whatever the action's
  outcome (`recent.go`). Each honeypot hit is a `honeypot_hits` row whose `action` is `CHECK`ed to
  `ban`/`softban`. A honeypot alert reports failures in an *Error* field, a duplicate alert in
  *Errors*. `alert_role` is pinged on every live duplicate alert.
- **Settings** ([ADR 0004](0004-settings-in-database.md)): one JSONB document per group, flat keys,
  scalar and ID-list kinds only, `Validate` keyed by setting, one version per group, an audit row per
  write, the generic dashboard form (ADR 0006 §8, built in D2) and `kei-kun settings set`
  (`ParseText`). §1: a setting is one fixed-shape value; records staff add and remove are feature data
  with their own tables. One `Shadow` field per acting module (§9, `CheckSpec`).
- **Cases** (ADR 0003 amendments `fix-schema`, `cases-core`): one case per action; the case post is
  the alert (`cases.Post` puts the case embed in front of the feature's alert, one message); shadow
  runs and failed actions open no case and post the plain alert. Cases are never deleted.
- **Member DMs** (`internal/cases/dm.go`): `cases.DMEmbed(d DMContent)` builds the DM and
  `cases.SendDM(ctx, userID, embed)` sends it, with no rate limit. The case's `dm` column holds
  `pending`, `sent`, `failed`, `off` or `skipped` (`cases.DMSkipped`, no producer yet), or nothing for
  an action that sends none; the case embed shows it. `cases.MaxReason` is 512. The DM's strings are
  English constants in `cases/messages.go`.
- **`/warn` and the member actions** (`/timeout`, `/kick`, `/ban`, `/softban`, merged; `mod.act`):
  before anything is sent, the bot's permission (`botPermissionRefusal`) and the role hierarchy
  (`hierarchyRefusal`) are checked from the cache. A kick, ban or softban's DM goes before the action
  and its outcome is passed to `cases.Create`. A warning's or timeout's DM goes after the case: the
  case opens with `dm = pending`, then `cases.SetDM` records the outcome. `antispam` can't import
  `mod` (`features-independent`); both import `cases`.
- **Acting checks in `core`** (branch `perms-invite`, with an ADR 0003 amendment): `core.BotCanAct`
  (the bot holds a permission, the target isn't the owner, the target's highest role is below the
  bot's, all from a `core.RoleCache`) returns a `core.ActRefusal` (`ActAllowed`,
  `ActLacksPermission`, `ActTargetOwner`, `ActTargetAbove`) or an error for a cache miss; with it
  `CachedMember`, `EffectivePermissions`, `RoleRank`/`Below`, `HighestRole` and `PermissionName` (a
  permission's display name). The permission per action stays with each caller. This ADR depends on
  that branch.
- **Declared permissions** ([ADR 0009](0009-required-permissions.md), `perms-invite`): a module
  implements `core.Permissioned`; `antispam.Permissions` is the constant it returns, the invite link
  and the permissions check use the union, and `setup.md` lists it.
- **i18n** ([ADR 0007](0007-internationalisation.md)): a DM not sent because of the recipient's own
  interaction is rendered in the server locale (`shared.locale`); user content is never translated;
  grammar stays inside one message (`select` over an action, no concatenated titles). Merged:
  `msgfmt`, the `i18n` loader with `Printer.Render(id, pattern, args)`, and `cmd/i18ngen`, which
  parses every message as ICU and stops on a placeholder without a type. Not merged: `i18n-check`,
  the feature catalogs (`locales/en` holds only `common.json`) and `i18n-bot`.
- **Discord**: a timeout is at most 28 days (the bot uses `duration.MaxTimeout`, 28d − 1m); a ban
  deletes at most `duration.MaxBanDelete` (7d) of history; a kicked or banned member shares no server
  with the bot, so a DM after the action fails; opening DMs too fast is refused with JSON error 40003;
  message content is at most 2000 characters, an embed description 4096, a whole message's embeds
  6000.
- **Dispatch** (ADR 0003): the chain is sharded by message author, so one author's messages are
  handled one at a time. A user-installed app's message is keyed by the app's ID, but anti-spam acts on
  the installing member, so that member's messages and the app's can run at once.

Out of scope: new rules, temporary bans (they need the scheduler), notice auto-deletion
(scheduler), pardons (a later amendment, §7). The dashboard preview panel is slice 9 (§9).

## Options

**A. Representing actions and the ladder.**
1. *Flat keys plus a minimal list-of-records kind in the DSL*: per rule `<rule>_action` and its
   parameter keys; the ladder one setting whose value is a bounded list of `{action, duration}` steps.
   Same document, version, `Validate`, audit, history, CLI and form as every other setting. Needs a
   kind with sub-fields in the codec, the text form, `FieldInfo` and the form.
2. *A table for ladder steps*: no DSL change, but the ladder leaves the group's version and
   `Validate`, so "duplicates escalate and the ladder is empty" spans two stores with no atomic check;
   it needs its own API, history, conflict handling, CLI and form.
3. *Fixed step slots as flat keys* (`step1_action`, `step1_duration`, … up to N): no DSL change; a fixed
   maximum, "empty slot" semantics and gaps, N rows always shown.
4. *The ladder as a `String` in a mini-syntax* parsed by anti-spam: no structured form, no per-step
   errors, a second parser beside `ParseText`.

**B. Ladders per rule or one per module.** (1) *One ladder for the module*, shared by every rule whose
action is escalate: what the mockup shows; a member spamming two ways climbs one ladder. (2) *A ladder
per rule*: twice the settings, and a honeypot ladder is rarely wanted.

**C. Counting strikes.**
1. *From cases*: every anti-spam case in the window is a strike; the count is a query. Survives
   restarts and is visible in `/history`.
2. *A strike table in anti-spam*: duplicates what the case already records.
3. *In memory*: a restart forgives everyone.

**D. Where the member DM lives.** (1) *In `cases`*: it already owns the case embed and the `dm`
outcome; both `mod` and `antispam` import it. (2) *A new shared package*: a package for one builder
and one sender. (3) *Stays in `mod`*, anti-spam builds its own: two DMs that drift apart, and two
senders that can't share a rate limit.

**E. Shadow mode.** (1) *The module's one `shadow`*, as ADR 0004 §9. (2) *Per-rule shadow keys*: two
switches whose combination has to be explained, `CheckSpec`'s one-shadow rule broken, and `/status`
and the dashboard's mode list no longer one state.

**F. Template syntax.** (1) *Plain `{name}` substitution of four known names*; unknown names refused.
(2) *ICU MessageFormat* like catalog messages: apostrophe and brace rules that surprise staff writing
plain text. (3) *Go `text/template`*: a programming language in a settings field.

**Do nothing:** every server gets ban-on-honeypot and a fixed timeout for duplicates; no warnings, no
escalation, no alert-only trial of a rule.

## Decision

A1, B1, C1, D1, E1, F1. The details below are what the code is checked against.

### 1. Actions

An **action** is what a rule does when it fires:

| Action | Discord | Case | Chain verdict (live) |
|---|---|---|---|
| `none` | nothing | none | `Pass` |
| `delete` | delete the offending message(s) | none | `Drop` |
| `warn` | DM and/or channel notice (§5), delete | `warn` | `Drop` |
| `timeout` | DM, time out for `<rule>_timeout`, delete | `timeout`, `expires_at` | `Drop` |
| `kick` | DM, kick, delete | `kick` | `Drop` |
| `softban` | DM, ban with `<rule>_delete_messages` and lift it | `softban` (`ban` if the lift fails, as today) | `Drop` |
| `ban` | DM, ban with `<rule>_delete_messages` | `ban` | `Drop` |
| `escalate` | the ladder's step (§3) | the step's | `Drop` |

- **`none` is alert only** and returns `Pass`: the message is not spam as far as the chain is
  concerned, so later steps (tags, auto responses, levels) see it. Every other action returns `Drop`,
  also when it failed (ADR 0003 amendment, `0b-modules`). Shadow mode always returns `Pass`.
- **Alerts go out for every action**, `none` included.
- **The can-act check** runs for `timeout`, `kick`, `softban` and `ban` (a ladder's step included)
  after the strike count and before any DM: `core.BotCanAct` with the action's permission from
  anti-spam's own mapping (`timeout` Moderate Members, `kick` Kick Members, `softban` and `ban` Ban
  Members). On a refusal: no DM, no Discord call for the member action, no case, no strike; the
  messages are still deleted; the alert is the action's `… failed` title with *Errors* naming the
  cause: `ActLacksPermission` `Bot lacks <name>` (`core.PermissionName`: `Bot lacks Kick Members`),
  `ActTargetOwner` `Member owns the server`, `ActTargetAbove` `Member's top role is at or above the
  bot's`. A cache miss (`BotCanAct`'s error) is a refusal whose cause is the error, logged at
  error.
- **Deleting** follows the rule, not a key of its own: every action but `none` deletes the offending
  message (honeypot) or every tracked copy (duplicates), after the member action, whether or not it
  worked. A ban's history span covers the member's own messages; the explicit delete stays for an
  app's message and for actions that don't ban. Late copies and honeypot repeats are deleted as
  today, unless the action is `none`; under `none` they return `Pass`. (The draft's
  `duplicate_delete` and the mockup's *Delete copies* are cut: alerting without deleting is `none`.)
- **The DM** goes to the member for `warn`, `timeout`, `kick`, `softban` and `ban` while that action
  kind's toggle (`<action>_dm`, §3, default on) is on (§5). For `kick`, `softban` and `ban` it goes
  out **before** the action, since afterwards the member shares no server with the bot; for `warn`
  and `timeout` after the case, so it carries the number.
- **Staff, exempt roles, bots** are skipped before any rule, as today.

### 2. Bursts

`recent.go`'s claim keeps one action, case, strike and alert per burst. Its length now depends on what
the claim's action did:

- after a `timeout` or `ban` that succeeded, or a `softban` whose lift failed (the ban stands): ten
  minutes, as today; the member can't post, and what still arrives is a late copy;
- after a `kick` or `softban` that succeeded: ten seconds; the member is gone, and posts after a
  rejoin are a new offence;
- after `none`, `delete` or `warn`: ten seconds, enough for copies already on their way, so spam that
  continues after a warning is a new offence and strikes again;
- after a **failed** action (refused by the can-act check or by Discord): ten seconds, so a member the
  bot can't act on produces one failed alert per ten seconds, not one per message.

The claim is taken at ten minutes, before the member lock (§7), and shortened once the outcome is
known, so messages arriving while a slow action is in flight are repeats. It is released when the
lock isn't acquired. Both lengths stay internal constants, not settings. `escalation_window` must
exceed the ten minutes (§3), so a claim never outlives a strike.

### 3. Settings

New keys of the `antispam` group. Defaults reproduce today's behaviour; the ladder's defaults are the
mockup's.

| Key | Kind | Default | Section |
|---|---|---|---|
| `honeypot_action` | enum: `none`, `delete`, `warn`, `timeout`, `kick`, `softban`, `ban`, `escalate` | `ban` (existing) | Honeypot |
| `honeypot_timeout` | duration, 1s to `duration.MaxTimeout` | `1h` | Honeypot |
| `honeypot_delete_messages` | duration, 0 to `duration.MaxBanDelete` (existing) | `1h` | Honeypot |
| `duplicate_action` | enum, as `honeypot_action` | `timeout` | Duplicate messages |
| `duplicate_timeout` | duration, 1s to `duration.MaxTimeout` (existing) | `1h` | Duplicate messages |
| `duplicate_delete_messages` | duration, 0 to `duration.MaxBanDelete` | `1h` | Duplicate messages |
| `escalation_steps` | records (§4), 1 to 10 steps | `warn duration=0; timeout duration=10m; timeout duration=1d` | Escalation |
| `escalation_window` | duration, 15m to 365d | `1d` | Escalation |
| `escalation_after_last` | enum: `repeat` (the last step again), `alert` (alert only) | `repeat` | Escalation |
| `warn_dm` | bool | `true` | Member DMs |
| `timeout_dm` | bool | `true` | Member DMs |
| `kick_dm` | bool | `true` | Member DMs |
| `softban_dm` | bool | `true` | Member DMs |
| `ban_dm` | bool | `true` | Member DMs |
| `warn_notice` | bool | `false` | Warning |
| `warn_message` | string, optional, at most 1500 characters; label `Message`, help `Body of every anti-spam DM and notice` | `""`: the built-in text (§6) | Warning |

Section order: Mode, Honeypot, Duplicate messages, Escalation, Member DMs, Warning, Alerts,
Exemptions.

`<rule>_delete_messages` is the history span of the rule's `ban` and `softban`, a ladder's `ban` step
included. **`<action>_dm` is one toggle per action kind**: it covers every DM of that kind, from both
rules and every ladder step, so a ladder can DM on its timeout step and not on its ban step.
`warn_notice` is the module's.

**Validate** adds, by key:

- `<rule>_timeout` 1s to `duration.MaxTimeout`; `<rule>_delete_messages` 0 to `duration.MaxBanDelete`
  and above 0 when `<rule>_action` is `softban` (today's rule, extended to duplicates);
- `escalation_steps`: 1 to 10 steps (the decoder refuses more than 10, §4); each step's rules (§4);
- `escalation_window` 15m to 365d: above the ten-minute burst claim (§2);
- **a warning nobody receives is refused**: with `warn_notice` off, a rule whose action is `warn`, or
  is `escalate` with a `warn` step, needs `warn_dm` on (`core.ErrRequiredWhen` on `warn_dm`);
- `warn_message`: only the four placeholders (`core.ErrUnknownPlaceholder(key, name)`), and a worst
  case rendering within 2000 characters (§6, `core.ErrRenderedTooLong(key, most)`).

A rule's parameters that its action doesn't use (`honeypot_timeout` while the action is `ban`) are kept
and ignored, so switching an action back restores them. The form hides them once it can (§9).

New rules follow the same pattern: `<rule>_action` and the parameter keys their actions need, in a
section of their own; the `<action>_dm` toggles apply to them unchanged; `{rule}` names come from the
catalog (§6).

### 4. The escalation ladder and the records kind

**The ladder.**

- **One ladder for the module.** Every rule whose action is `escalate` uses `escalation_steps`.
- **A step is `{action, duration}`**: `action` one of `warn`, `timeout`, `kick`, `ban`; `duration` the
  timeout's length, 1s to `duration.MaxTimeout` for `timeout` and 0 otherwise (`core.ErrOnlyFor`, so a
  stray length isn't silently ignored). `softban`, `none`, `delete` and `escalate` are not steps. A
  `ban` step uses the rule's `<rule>_delete_messages`. Deleting follows the rule (§1); the DM follows
  the step's action toggle (`timeout_dm` for a timeout step).
- **The strike number** of an offence is the member's strikes (§7) plus one. Strike *n* takes step
  *n*. Past the last step, `escalation_after_last` decides: `repeat` takes the last step again; `alert`
  takes no member action and opens no case (messages are still deleted), so the count doesn't grow and
  every later offence in the window alerts again.
- **A changed ladder applies to the next offence**: strikes are counted, not stored as positions.

**The records kind.** ADR 0004 §1 is amended: **a setting may be a bounded list of records** with no
identity of their own, read and written as one value. Anything with an identity, an unbounded number
of entries, or edits one entry at a time (tags, role rewards, auto responses) stays feature data in
its own table. The kind is cut to what the ladder needs (ADR 0010 §2 adds `String` and `Channel`
record fields, quoting and the natural key; ADR 0004 amendment `records-strings`):

```go
package settings

// Records is a list of at most o.MaxItems records of
// R, read and written as one value. fields describe R;
// each is Enum or Duration. A record decodes from R's
// zero value.
func Records[T, R any](key string, f func(*T) *[]R,
	fields []Field[R], o Opts) Field[T]

type Opts struct {
	// … as today, plus:
	MaxItems int // Records: required, at most 25
}

const KindRecords Kind = "records"

type FieldInfo struct {
	// … as today, plus:
	Items    []FieldInfo // Records: the record's fields
	MaxItems int
}
```

- **Document**: a JSON array of objects, in order: `[{"action": "warn", "duration": "0"},
  {"action": "timeout", "duration": "10m"}]`. Writes store every record field, canonical (ADR 0004
  amendment `d0-store`). **A key no record field knows is dropped**, logged once per decode: the list
  is always written whole, so unlike a group's unknown key it can't be kept; `antispam.md` and
  `configuration.md` say so. A stored `null` decodes as empty; a change to `null` is refused (ADR
  0004 amendment `settings-records`). More than `MaxItems` records is a decode
  problem on the key (`core.ErrAtMostItems`).
- **Problems are path-aware**: a record field's problem is named `<key>.<n>.<field>`, `n` from 1
  (`escalation_steps.2.duration: must be between 1s and 27d23h59m`); `core.ItemField(key, n, field)`
  builds the name. The decoder's field-error collection and the rule that drops `Validate`'s problems
  about keys that failed to decode (ADR 0004 amendment `d0-store`) compare by the path's first part,
  so a decode problem in step 2 suppresses `Validate`'s problems about `escalation_steps` and keeps
  the path in what it reports. `settings.FormMessage` renders the path as the setting's label, the
  step and the record field's label (`Steps 2: Duration must be between 1s and 27d23h59m.`, ADR
  0007 message `settings.item_field`).
- **Text form** (`ParseText`, `FormatText`, the CLI): records separated by `;`; in each, the first
  field bare and the others `field=value`. On input, omitted fields take the zero value. **`FormatText`
  writes every field**, in declared order: `warn duration=0; timeout duration=10m; timeout
  duration=1d`. Values use each kind's own text, so **`CheckSpec` refuses an enum choice containing
  `;`, `=` or whitespace** inside a record, and record fields other than `Enum`, `Duration`,
  `String` and `Channel`. Other values are single-quoted where needed (ADR 0004 amendment
  `records-strings`).
- **`CheckSpec`** also checks record keys valid and unique, every leaf of R reached by one field, and
  `MaxItems` set and at most 25. **`SameValue`** compares records decoded, in order.
- **i18n**: a record field's IDs derive under its setting
  (`antispam.settings.escalation_steps.duration.label`, ADR 0007 §5).
- **Until D2** the ladder is edited with `kei-kun settings set antispam escalation_steps '…'` and
  applies on restart (ADR 0004, Admin CLI); `settings show` prints it in the text form above.

### 5. The member DM and the notice

**What a DM holds**: `cases.DMContent`, built by `cases.DMEmbed(d DMContent)` and sent by
`cases.SendDM`, as on `main`. `SendDM` gains a class for the rate limit:

```go
package cases

// DMClass is who caused a DM, for the rate limit.
type DMClass int

const (
	// DMAutomatic is a feature acting on its own
	// (anti-spam). The zero value.
	DMAutomatic DMClass = iota
	// DMModerator is a moderator's command (/warn,
	// /timeout, …): it has a reserved bucket.
	DMModerator
)

// SendDM sends e to userID through the bot's one DM
// sender (rate limit below) and returns the outcome.
// The caller records it on the case.
func (s *Service) SendDM(ctx context.Context,
	userID snowflake.ID, class DMClass, e discord.Embed) DM
```

- **Who escapes what**: `DMEmbed` escapes `Server`. `/warn` passes the moderator's reason escaped
  (`discordfmt.Escape`) as `Body`. Anti-spam passes the staff template rendered with escaped
  substitutions (§6) as `Body`. Its `Fields`: for a timeout *Ends* (the end's date and relative time,
  as `mod`'s timeout DM; the builder moves from `mod`'s `msgEnds` into `cases` so both use it); for a
  ladder *Strike* (`2 of 3`; past the end `4`) and *Next* (the step a further strike takes, or `Alert
  only`). The title names the action, so there is no *Action* field. Its `Footer` is `Strike window:
  1d` for a ladder, else empty.
- **The DM state** is the case's `dm` column. A DM after the case (`warn`, `timeout`) opens the case
  with `dm = pending`, then `cases.SetDM` records the outcome. A DM before the action (`kick`,
  `softban`, `ban`) is sent before the case exists, under its own deadline of 5 s (internal
  constant); when it expires the DM is `failed` and the action proceeds; its outcome goes into
  `cases.Create` directly, as `mod.act` does, and is dropped (logged) if the action fails and no
  case is opened. A toggle that is off gives `off`; the rate limit gives `skipped`,
  `cases.DMSkipped`'s first producer. The state is shown on the case embed only, not in the
  anti-spam alert.
- **One DM sender for the bot, rate limited** (internal constants): an automatic DM takes a token
  from the shared bucket (10 tokens, one back every 5 s); a moderator's DM takes one from its reserved
  bucket (5 tokens, one back every 5 s), then from the shared one. Without a token `SendDM` sends
  nothing and returns `skipped`, so anti-spam can't drain the moderators' reserve. A 40003 refusal
  ("opening DMs too fast") starts a ten-minute cool-off, shared by both classes, in which every DM is
  `skipped`. A refusal by the member (closed DMs, no mutual server) is `failed` and logged at info;
  other failures `failed` at warn. Nothing is retried.
- **The notice** (`warn_notice`, warnings only) is the same rendered template, posted by anti-spam
  as plain content in the triggering message's channel: the thread or forum post it was sent in, the
  honeypot's for a honeypot hit. `{user}` notifies the member. `AllowedMentions` names that user
  only, never roles, `@everyone` or `@here`, whatever the template or the server's name says. **At
  most three notices per channel and ten for the module per minute** (internal constants); beyond
  either, the notice is skipped and the alert says *Notice: Skipped*. Posting needs Send Messages,
  and Send Messages in Threads for a thread or forum post (slice 5b declares both). Notices stay;
  deleting them after a delay waits for the scheduler.
- **Locale**: until `i18n-bot` every DM string is an English constant (`cases/messages.go`,
  `antispam/messages.go`). `i18n-bot` renders them with `Locales.ForServer()` (ADR 0007 §2; the member
  didn't run the command, so `/warn` too).

### 6. Templates

- **Storage**: `warn_message`, one optional `String` setting for the module; `""` means the built-in
  text. It is the body of every DM and notice anti-spam sends.
- **Placeholders**, the only four: `{user}` the member's mention (`<@id>`), `{channel}` the channel
  mention (`<#id>`), `{rule}` the rule's name in the server locale (`Honeypot`, `Duplicate messages`),
  Markdown escaped, `{server}` the guild's name from the cache, Markdown escaped. Substitution is plain
  (`internal/antispam`, `template.go`); no ICU parsing, so apostrophes mean what they say.
- **`{rule}` names the rule that fired, the honeypot included**: the member learns which rule fired.
  This is intended.
- **Braces**: `{{` writes `{` and `}}` writes `}`. A placeholder is lexically `{[a-z_]+}`; one whose
  name isn't of the four is refused by `Validate` (`core.ErrUnknownPlaceholder`). Every other brace
  is literal text (`{User}`, `{ user }`, `{1}`). So `{{user}}` shows `{user}`.
- **Markdown** in the template is the staff's and is kept; it is user content (ADR 0007 §1), escaped
  nowhere and translated never. Mentions in it ping nobody: DMs ping no one, and the notice's
  `AllowedMentions` allows only the member.
- **Length**: at most 1500 characters stored (`Opts.MaxLen`). `Validate` bounds the **worst case
  rendering** at 2000, the notice's content limit: each placeholder at its longest (`{user}` and
  `{channel}` 22, `{server}` 200: 100 characters all escaped, `{rule}` 200: a rule name of at most 100
  characters, escaped). The DM's description (4096) and total (6000) then fit with room.
  `discordfmt.Truncate` at run time stays the guard.
- **The built-in text** is a message to the member: `Your message in {channel} on {server} was
  removed: {rule}.` Until slice 8 it, the rule names and anti-spam's other DM strings (*Strike*,
  *Next*, `Alert only`, `Strike window`) are English constants in `antispam/messages.go`; `i18n-bot`
  leaves them there. The built-in text renders with the same substitution as a staff template; rule
  names are at most 100 characters (a unit test).
- **The built-in text in the catalog** (slice 8, with an **ADR 0007 amendment**): slice 8 moves
  every constant of `antispam/messages.go` to the antispam catalog: `antispam.rule.honeypot` and
  `antispam.rule.duplicates` (`x-max` 100), the DM strings, and `antispam.warn_default`, which
  carries `"x-template": true` in its metadata. That amendment covers: `i18ngen` skips an
  `x-template` message (no ICU parse, no accessor, no unused scan); `Printer` gains a raw accessor
  that returns the locale's text unparsed through the fallback chain; and an `i18n-check` rule that
  a translation of an `x-template` message uses only English's placeholder names, no other `{…}` and
  no ICU syntax, with markup parity as any message. The built-in text then follows `shared.locale`;
  a staff template doesn't.

### 7. Counting strikes

- **A strike is a case anti-spam opened**: every case with `source = 'antispam'` counts, from any rule
  and any action, ladder or fixed. Shadow mode opens no cases, so only live actions count. A
  moderator's cases (`source = 'bot'`, `/warn` included) and audit-log cases never count. No new
  column.
- **The window runs from the sanction's end**: a strike counts while `coalesce(expires_at,
  created_at) > now() - escalation_window`. A timeout counts for the window after it ends, so the
  default ladder (timeout 1d, window 1d) can't forgive itself while the member is still timed out.
- **The database's clock**: `cases.Service.CountRecent(ctx, q, guildID, targetID, source, window)`
  counts the member's cases of one source and compares with `now()` in SQL, the clock `created_at`
  was written with (`now()` is the start of the transaction). `expires_at` is written from the
  process clock (`now().Add(d)` in the module), so a skew between the two clocks shifts a timeout's
  window by the skew. Tests move cases relative to `now()` with `casestest.Age` (an `UPDATE` in
  `internal/cases/casestest`, a non-test file: the owner test attributes it to `cases`, which owns
  the table, and depguard `test-only` keeps it out of the binary). `cases`' own `testdb` tests and
  anti-spam's ladder tests both use it, and never fake the module's clock for counting.
- **A failed action opens no case**, so it isn't a strike and the next offence tries the same step
  again (a member above the bot's role never climbs; each alert says why).
- **Pardons are deferred** to a later amendment of this ADR. Until then a strike can't be voided, and
  `/untimeout` lifts a timeout without voiding its strike.
- **Concurrency**: only anti-spam opens `source = 'antispam'` cases, and only this process runs
  anti-spam for the guild (one process per guild, ADR 0004 §8). Anti-spam takes a **per-member lock**
  (`strikes.go`: a keyed lock whose acquisition waits with the message's `ctx` and gives up when it
  ends; entries dropped when free) around count, can-act check, pre-action DM, Discord action and
  case insert, and **releases it right after the insert**; DMs after the case, the notice, deletes and
  the post run unlocked. Needed because the chain shards by author and an app's messages for the same
  member run on another shard. A database transaction across Discord calls was rejected: a spam wave
  would pin a pool connection per member for up to the module's one-minute budget.
- **Count failure**: the offence takes step 1, the alert's *Errors* says `strike count: …`, and the
  error is logged. Spam is still handled.
- **Shadow mode** counts nothing. An escalate alert in shadow mode shows step 1's action and, in
  place of *Strike* and *Next*, the field `Escalate: step 1 of 3 (shadow mode)` (§8).

### 8. The mod-log post

One message per offence, as today: with a case, the case embed then the alert (`cases.Post`); without
one (shadow, `none`, `delete`, a failed action, `alert` past the ladder), the alert alone.

- **Case embed** (`cases`): `Case 1285: warning`, member, moderator (the bot), source *Anti-spam*,
  *Expires* for a timeout, *DM* (`Pending`, `Sent`, `Failed`, `Off`, `Skipped`), the reason. The reason
  is the rule's, as today (`Duplicate spam: same message in 3 channels within 30s`), never the
  template.
- **Alert embed** (`antispam`): the rule's detection as today (sender, quoted text, channels,
  copies, attachments, *Via app*), then *Action* (`Timeout 10m`, `Warning`, `Kick`, …), for a ladder
  *Strike* (`2 of 3`) and *Next* (live) or *Escalate* (`step 1 of 3 (shadow mode)`, in shadow mode),
  *Notice* (`Posted`, `Failed`, `Skipped`) when one was due, and *Errors*. Both rules use the one
  *Errors* field; the honeypot's *Error* is renamed.
- **Titles** are one message per rule with a `select` over the outcome (ADR 0007 §4):
  `Duplicate spam: warned`, `… timed out`, `… kicked`, `… banned`, `… softbanned`, `… deleted`, `…
  alert only`, `… timeout failed` (each action), and in shadow mode `… timeout skipped (shadow mode)`.
  Colour by action as the case embed's (grey in shadow mode and for `none`).
- **Ping**: `alert_role` on live duplicate alerts, as today, **at most once per member per ten
  minutes** (internal constant); later alerts for that member post without the ping.
- **Budget**: the new alert fields add under 300 characters; the quote limit with a case (2400 today)
  is lowered by what they take, so the message stays within 6000 after a 512-character reason edit
  (escaped up to 1024), checked by `TestAlertWithCaseFits` with every field at its longest.
- **`honeypot_hits.action`** records the action actually taken, the ladder's step for `escalate`
  (step 1 in shadow mode); `none` for `alert` past the ladder; for a can-act refusal the attempted
  action, with the refusal in `error`, as for an action Discord refuses. Its `CHECK` is edited in
  place in `00009_antispam.sql` while nothing is deployed, by the slice that first writes each
  value: `none`, `delete`, `timeout`, `kick` in slice 4a-2, `warn` in slice 5a.

### 9. The dashboard

- **The generic settings form renders everything** (ADR 0006 §8): rule actions are selects, the
  ladder a `records` input (rows of the record's inputs, add, remove, reorder, at most `MaxItems`),
  the template a text area with a character counter against 1500. No anti-spam validation in the SPA;
  `check` reports per-step problems by `escalation_steps.<n>.<field>`.
- **Visibility hints**: `Opts.ShownWhen` (`{Key, Values}`), carried in `FieldInfo`, hides a field
  while another field's value is outside `Values` (`honeypot_timeout` when `honeypot_action` isn't
  `timeout`; a step's `duration` unless its `action` is `timeout`). Display only: the server stores and
  validates every key regardless.
- **Placeholders**: `Opts.Placeholders` (`[]string`) on a `String` field gives the form insert chips
  and highlighting.
- **The preview panel** of the mockup is slice 9. It renders in the **server locale**, as the real
  DM does, not the viewer's.

### 10. Failure handling

| Failure | Effect |
|---|---|
| Can-act check refuses (permission missing, member owns the server, member at or above the bot) | No DM, no Discord call for the member action, no case, no strike; ten-second claim (§2); messages still deleted; alert `… failed` with *Errors* naming the cause; logged at warn. |
| Can-act check can't run (guild, bot member or a role not cached) | As a refusal, the cause the cache error; logged at error. |
| DM refused by the member (closed DMs, no mutual server) | `dm = failed` on the case, logged at info; the action and strike stand. |
| DM failed otherwise | `dm = failed`, logged at warn. Not retried. |
| DM without a token, or within a 40003 cool-off | `dm = skipped`; the action and strike stand. |
| Pre-action DM past its 5 s deadline | `dm = failed`, logged at warn; the action proceeds. |
| Kick or ban refused by Discord after its DM was sent | The member was told of an action that didn't happen; no case, so the outcome is only logged (warn); ten-second claim; the alert says the action failed. |
| Notice refused for missing Send Messages or Send Messages in Threads | Alert *Notice: Failed* and *Errors*; logged at warn; the warning stands. |
| Notice failed otherwise (channel gone, Discord error) | Alert *Notice: Failed* and *Errors*; logged at error; the warning stands. |
| Notice over the per-channel or module cap | Alert *Notice: Skipped*. |
| Timeout, kick or ban refused by Discord (member gone, a change since the cache) | No case, no strike, ten-second claim (§2); messages still deleted; alert `… failed` with *Errors*; logged at error. |
| Softban's lift refused | As today: case `ban`, alert `banned, unban failed`. |
| Case insert fails | The action stood; the alert goes alone with *Errors*; no post-case DM, no strike. Logged at error. |
| Strike count fails | Step 1, *Errors* `strike count: …` (§7). |
| Lock not acquired before `ctx` ends | The message isn't acted on; the burst claim is released; logged at error. |

**Order of calls**: claim → lock → count → can-act check → (kick, softban, ban: DM) → Discord action →
case → unlock → (warn, timeout: DM → `SetDM`) → notice → deletes → post. Everything stays inside the
module's one-minute budget; nothing is retried.

**A restart** empties the DM buckets, the 40003 cool-off, the burst claims, the ping memory and the
notice caps. Strikes are cases and survive it.

### 11. Shadow mode and exemptions

- The module's one `shadow` (E1) covers every rule and the ladder: no Discord calls (no DM, notice,
  delete, timeout, kick, ban), no case, no strike; the alert says what live mode would do, with step 1
  for a ladder (§7). A single rule is trialled by setting its action to `none` (alert only).
- `exempt_roles`, staff and bots are skipped before any rule, so they never strike.

### 12. Migration from today's settings

- `honeypot_action`: the enum widens; stored `ban` and `softban` stay valid.
- `duplicate_timeout` keeps its key and meaning; `duplicate_action` defaults to `timeout`, so a stored
  group decodes to what it does now. Every new key takes its default when absent (ADR 0004 §3); no
  JSONB migration.
- **One intended change**: `timeout_dm`, `softban_dm` and `ban_dm` default on, so a live honeypot ban
  or softban DMs the member first and a duplicate timeout DMs the member after the case (the
  maintainer's answer (a)).
- `softban` with `honeypot_delete_messages` 0 stays refused.
- Env seeding (`HONEYPOT_ACTION` = `ban` or `softban`) is unchanged and gains no variables.
- `honeypot_hits.action`'s `CHECK` widens in place (§8).

## Consequences

- Staff choose per rule between alerting, deleting, warning, timing out, kicking, banning and a ladder,
  try a rule with `none` first, choose per action kind whether the member gets a DM, and tune the
  numbers with the CLI now and the dashboard after D2.
- The settings DSL gains a minimal composite kind; the codec, `ParseText`/`FormatText`, `FormMessage`
  and `CheckSpec` grow with it.
- `cases` gains the DM rate limit (`DMClass`, the buckets, the cool-off, `skipped`), the *Ends* field
  builder and `CountRecent`; `mod` passes `DMModerator`. `antispam` gains the can-act check (from
  `core`), `kick`, `CreateMessage` for notices, the template renderer, the member lock and the ping
  limit.
- `antispam.Permissions` (ADR 0009) adds Kick Members (slice 4a-2) and Send Messages and Send
  Messages in Threads (slice 5b, for notices in channels, threads and forum posts). Existing servers
  edit the bot's role to grant them; until then the permissions check reports them missing.
- Docs: `antispam.md` (actions, the can-act check, bursts, ladder, DMs, notices, titles, the ping
  limit), `cases.md` (`CountRecent`, DM states, classes and rate limit; the moderator reserve doesn't
  bypass the shared 40003 cool-off), `configuration.md` (keys,
  the records text form, dropped record keys), `dashboard.md` (after D2); ADR 0004 gets an amendment
  pointing here for §1 and the records kind (slice 2); ADR 0007 gets the `x-template` amendment of §6
  (slice 8); `setup.md` and ADR 0009's union gain the notice permissions (slice 5b). The ADR 0003
  amendment moving the acting checks into `core` is `perms-invite`'s. New `core` field errors land
  with their catalog messages in the slice that first uses them: `ErrAtMostItems` and `ItemField` in
  2, `ErrRequiredWhen`, `ErrUnknownPlaceholder` and `ErrRenderedTooLong` in 5a, `ErrOnlyFor` in 6.

### Branches (one or two commits each)

**Dependency**: `perms-invite` (ADR 0003 amendment, ADR 0009) adds `core.BotCanAct` and its helpers
and `core.Permissioned`. No slice here redoes it; 4a-1 waits for it.

- **1. `antispam-strikes`**: `cases.CountRecent` on the database clock (§7), its test helper
  `casestest.Age`, and the `cases.Source*` constants (an unknown source is an error).
  *Done*: `testdb` tests for counting (window from `expires_at` or `created_at`, the edge, another
  source, `source = 'bot'` and audit cases excluded, other members and guilds excluded); CI green.
- **2. `settings-records`**: §4's minimal `Records` kind, path-aware problems through decoding and the
  suppression rule, `ParseText`/`FormatText` (every field), `CheckSpec` (Enum and Duration only, no
  `;`, `=` or whitespace in choices, `MaxItems`), `SameValue`, `core.ItemField` and
  `core.ErrAtMostItems` with their catalog messages, `FormMessage`, the CLI; ADR 0004 amendment.
  *Done*: codec and text round trips, unknown record keys dropped and logged, a step-2 decode problem
  reported by path and suppressing `Validate`'s on the key, `CheckSpec` refusals, a `testdb` write and
  history of a records field, CLI `set`/`show`; CI green.
- **3. `cases-dm-limit`**: `DMClass` (zero value `DMAutomatic`) and `SendDM`'s class parameter, the
  shared and reserved buckets, the shared 40003 cool-off, `skipped` (§5); `mod` passes `DMModerator`.
  *Done*: unit tests with an injected clock for shared-bucket exhaustion giving `skipped`, automatic
  DMs leaving the reserve untouched, a moderator DM drawing on the shared bucket once its reserve is
  empty, refill, a 40003 starting the cool-off for both classes and its end; a `/warn` answer and case
  showing `Skipped`; `cases.md`, including that the reserve doesn't bypass the cool-off; CI green.
- **4a-1. `antispam-canact`**, after `perms-invite`: the can-act check (§1) for today's actions (ban,
  softban, timeout) through `core.BotCanAct` and anti-spam's permission mapping, its *Errors* wording,
  the claim taken at ten minutes and shortened by outcome (§2), the one *Errors* field (§8), the
  `alert_role` ping limit, `honeypot_hits.action` and `error` for a refusal (§8). *Intended changes*:
  a refused member gets no Discord call and an alert naming the cause; a failed action is retried
  after ten seconds instead of ten minutes; a softban that lifted holds a ten-second claim; the
  honeypot alert's *Error* is *Errors*; `alert_role` is pinged at most once per member per ten
  minutes. *Done*: refusals per `ActRefusal` and a cache miss
  making no Discord call for the member action, alerting `… failed` with the cause and keeping a
  ten-second claim; a slow action (blocked REST call) during which a second message is a repeat; claim
  lengths per outcome (timeout, ban and a softban whose lift failed ten minutes, failure ten seconds);
  one ping per member per ten minutes; `antispam.Permissions` unchanged; docs; CI green.
- **4a-2. `antispam-actions`**, after 4a-1: the action enum without `warn` and `escalate` (`none`,
  `delete`, `timeout`, `kick`, `softban`, `ban`), `<rule>_timeout`, `<rule>_delete_messages`, the kick
  call and its permission mapping, `Pass` for `none` (repeats and late copies included), `delete`,
  the `select` titles of §8, the `CHECK` widened to `none`, `delete`, `timeout`, `kick`, Kick Members
  in `antispam.Permissions`. No DMs. *Intended changes*: the alert titles and *Action* field of §8;
  otherwise behaviour unchanged for today's settings. *Done*: decision tests per action × rule ×
  shadow; kick and softban claims of ten seconds; failure tests per row of §10 with injected REST
  errors; `antispam.Permissions` including Kick Members (the permissions test); docs; CI green.
- **4b. `antispam-dm`**, after 3 and 4a-2: `timeout_dm`, `kick_dm`, `softban_dm`, `ban_dm`; the DM
  before kick, softban and ban (outcome into `cases.Create`, 5 s deadline) and after a timeout's
  case (`pending`, then `SetDM`); `DMAutomatic`; the template renderer (`template.go`, §6) with the
  built-in English text, rule names and DM strings as constants in `antispam/messages.go`; the
  *Ends* builder moved from `mod` into `cases`. *Done*: a renderer test per placeholder, for
  `{{`/`}}` and for literal braces; DM order per action; each toggle off giving `off` for its action
  only; a can-act refusal sending no DM; an empty bucket recorded as `skipped`; a pre-action DM past
  its deadline recorded as `failed` with the action still taken; a guild named `@everyone` pinging
  nobody; rule names within 100 characters; `antispam.Permissions` unchanged; docs (§12's intended
  change); CI green.
- **5a. `antispam-warn`**, after 4b: `warn`, `warn_dm`, `warn_message` (label and help of §3) and its
  `Validate` (placeholders, the worst-case bound, the warn-needs-a-receiver check; until 5b a warning
  always needs `warn_dm`), `core.ErrRequiredWhen`, `core.ErrUnknownPlaceholder` and
  `core.ErrRenderedTooLong` with their catalog messages, the `CHECK` widened to `warn`. *Done*: the
  lexical rule (unknown `{[a-z_]+}` names refused, other braces literal), the worst-case bound, a
  warning DM with a staff template; docs; CI green.
- **5b. `antispam-notice`**, after 5a: `warn_notice`, the notice in the triggering message's channel,
  thread or forum post with its `AllowedMentions`, the per-channel and module caps, Send Messages and
  Send Messages in Threads in `antispam.Permissions`, a `namedPermissions` row for Send Messages in
  Threads, `setup.md` and ADR 0009's union, a release note to edit the bot's role. *Done*: a
  template with `@here` pinging nobody (notice `AllowedMentions` checked); a notice posted in a
  channel, a thread and a forum post; both caps; a notice refused for either permission logged at
  warn; `antispam.Permissions` and the invite integer including both permissions; docs; CI green.
- **6. `antispam-ladder`**, after 1, 2 and 5b: `escalate`, the Escalation keys, `core.ErrOnlyFor` with
  its catalog message, strike counting under the member lock, `escalation_after_last`, the shadow
  field, *Strike*/*Next* in the DM and alert, a step's DM following its action toggle. *Done*: `testdb`
  tests climbing a three-step ladder, window expiry from a timeout's end, `repeat` and `alert` past
  the end (`honeypot_hits.action` `none`), a failed step not striking, a count failure taking step 1,
  a ladder DMing on its timeout step with `ban_dm` off and not on its ban step, a honeypot hit and a
  duplicate run by one member at once (two rules, an app's message for one) getting strikes 1 and 2
  under `-race`, lock acquisition ending with `ctx` and releasing the claim; alert text per §8; docs;
  CI green.
- **7. `d2-records`**, after 2, 6 and D2: the `records` input, `ShownWhen`, `Placeholders` chips and
  the counter in the generic form, and the `ShownWhen` and `Placeholders` annotations on every
  anti-spam key of §9. *Done*: Vitest for add, remove, reorder and the limit, hidden fields, server
  problems mapped to rows; CI green.
- **8. `antispam-template-i18n`**, after 4b, `i18n-check` and `i18n-bot`: the ADR 0007 amendment of
  §6, `i18ngen` skipping `x-template` messages, the raw accessor on `Printer`, the `i18n-check` rule,
  and every constant of `antispam/messages.go` moved to the catalog (`antispam.warn_default`,
  `antispam.rule.*`, the DM strings). *Done*: generator golden test with an `x-template` message, a
  failing `i18n-check` fixture per refusal (unknown name, ICU syntax, extra markup), the built-in text
  rendered in a test locale and through the fallback chain, `en-XA` leftover test for anti-spam's DM;
  CI green.
- **9. `antispam-dm-preview`**, after 5a, 7 and 8: `Opts.Preview` on a `String` setting (a
  module function rendering the value as its member would see it, in the server locale, with
  sample values: the viewer as the member, the server, a channel, the rule), carried in `FieldInfo`;
  `POST /api/m/settings/groups/{group}/preview` `{key, value}` under the group's `settings.<group>`,
  answering the rendered DM embed or the field's problems; the generic form's panel under the text
  area, debounced; `warn_message` and the ladder's DM declaring it. *Done*: the preview equal to
  the DM `DMEmbed` builds for the same template and values; an invalid template answering its
  problems; nothing written or audited; the permission test; Vitest; screenshots; `antispam.md`,
  `dashboard.md`.

1, 2, 3 and 4a-1 run in parallel; 4a-2 after 4a-1; 4b after 3 and 4a-2; 5a after 4b; 5b after 5a; 6
after 1, 2 and 5b; 7 after 2, 6 and D2; 8 after 4b, `i18n-check` and `i18n-bot`; 9 after 5a, 7 and
8. No slice enables a DM before 3. Of the parallel slices, 1 and 3 both touch `cases`: whichever
merges second rebases onto the first. 2 (`settings`) and 4a-1 (`antispam`) share no package with
another parallel slice. Pardons come with ADR 0013 §17.

### Risks

- **DM volume in a raid**: bounded by the shared bucket and the 40003 cool-off; the excess is
  `skipped`, visible on each case. Moderators' DMs keep their reserve.
- **A DM announcing a kick or ban that then fails**: the price of sending it while the member can
  still receive it; the can-act check catches the cases the cache knows of; the rest is logged.
- **Notices in public channels** add noise and ping the member; off by default and capped per channel
  and per module.
- **A ladder that never climbs** when the bot can't act on a member (role hierarchy): one failed alert
  per ten seconds naming the cause, `alert_role` pinged at most once per ten minutes.
- **Strikes can't be voided** until pardons land; a wrong strike ages out with the window.
- **The records kind widens the DSL**: bounded by §4 (Enum and Duration fields, `MaxItems` ≤ 25);
  anything else stays a table.

## Amendments

- 2026-12-12, `cases-dm-limit` review: **both DM buckets come out of a 40003 cool-off empty** and
  refill from its end (§5), so DMs resume at the refill rate rather than in a burst of 15 right
  after Discord said "too fast". A later 40003 restarts the cool-off.
- 2026-12-12, `records-strings` ([ADR 0010](0010-extension-repository-announcements.md) §2): **the
  records kind grows**: record fields may be `String` (zero value `""`) and `Channel` (zero value
  `null`), with `Help`, `Optional`, `MaxLen` (strings) and `ChannelTypes` (channels); a records
  setting may name one required record field its natural key; the text form single-quotes values
  (`\'` and `\\` escapes inside quotes, a backslash literal outside), with `core.unterminated_quote`
  and `core.after_quote` for a quote left open and text after a closing quote, `core.double_quote`
  and `core.needs_quotes`; `core.same_key` refuses a repeated natural key. Details: ADR 0004
  amendment `records-strings`. The ladder's text is unchanged.
- 2026-12-12, `antispam-action-queue` (scale): **actions run on a bounded queue off the chain**, so a
  raid of bans waiting on the server's one ban bucket holds up neither the chain nor other members'
  timeouts, deletes and duplicate checks. The chain step decides (exemptions, detection, the burst
  claim of §2) and queues the action; the verdict is `Drop` once it decides to act, whatever then
  happens to the action, a drop by the queue included (§1 unchanged). **Each member's actions run in
  queue order, one at a time** (the member: the installing member for an app's message); different
  members' in no set order. Four workers take members in turn, **at most three of them on bans**,
  so one always serves non-ban work in a raid. An action **reads the settings when it runs**: shadow
  mode, the rule's action and channel, exemptions (the member's roles from the cache, else the
  snapshot taken at decision time), the timeout, the ping and the log channel are the current ones, so switching shadow mode on stops a backlog. Each action gets the one-minute budget
  of §10 for its Discord calls from when a worker picks it up; its hit row, case and alert get 5 s
  of their own on a context detached from the action's. The queue holds 1000 actions; a full queue
  **drops** the new action (nothing done, claim released, counted in the module's health, warned at
  most once a minute, Degraded for a minute); health also goes Degraded at 500 queued or the oldest
  waiting 2 minutes. Coalescing member actions was rejected: the claim already makes one per member
  and burst. Repeat and late-copy deletes, which hold no claim, are coalesced: a member's join the
  member's batch while it is queued, up to 100; the batch re-checks each message like an action
  (shadow mode, exemption from the cached member, honeypot channel) and deletes per channel and
  reason in bulk, each id once, singly for a lone message, one older than 14 days, or a chunk whose
  bulk delete Discord refuses with a 4xx; a 429, 5xx or timeout fails the chunk without a retry.
  Such deletes reach the message log as bulk-delete posts. The workers outlive the queue's job like `logpost`'s
  senders (ADR 0003) and drain at the module's `Close`, which `main` calls after the host's
  shutdown within the same 10 s drain (and when the host fails to start); what is left then is
  cancelled (5 s before the drain ends, at most half of what is left, so the cancelled actions' hit
  rows, cases and alerts fit inside it) and dropped. **Invariant**: every path that opens an `antispam` case, or acts on a member
  for anti-spam, goes through the queue keyed by that member; the per-member order is what makes a
  strike count see the earlier strike. What changes here:
  - §7: **the queue's per-member order replaces the member lock**. Count, can-act check, pre-action
    DM, Discord action and case insert of one member never overlap because the member's actions run
    one at a time; slice 6 adds no lock in `strikes.go`. Its done-criterion of two rules striking one
    member at once (strikes 1 and 2, under `-race`) stands; "lock acquisition ending with `ctx` and
    releasing the claim" becomes a dropped action releasing the claim.
  - §2: **a claim is kept only on a definite refusal**: a 4xx other than 429, from Discord, or the
    can-act check (ten seconds; ten minutes until 4a-1). Anything else (429 after disgo's retries,
    the budget running out, shutdown cancelling it, a reset connection, a 5xx) **releases the
    claim**, so the next offence acts again; so does an action that does nothing because the
    settings changed while it waited. The claim is still taken before queuing and **holds while the
    action is queued or running, however long**; its length per outcome then counts from the
    outcome, so messages arriving while the action waits are repeats and a long wait can't let a
    second action in. A member may hold claims for several duplicate runs (different keys); a new
    one never replaces a pending one.
  - §10: the order is claim → queue → (worker, current settings) count → can-act check → (kick,
    softban, ban: DM) → Discord action → case → (warn, timeout: DM → `SetDM`) → notice → deletes →
    post. The row *Lock not acquired before `ctx` ends* becomes *Action dropped (queue full,
    shutdown)*: nothing done for the message, claim released, counted and warned, Degraded for a
    minute. An action's errors are logged by the queue, not returned to the chain. Repeat and
    late-copy deletes are actions too, in batches at the member's place in the queue.
- 2026-12-13, `action-bytes` ([ADR 0014](0014-action-queue.md) G9c): **the action queue is bounded
  by memory too**: 512 MiB estimated over the queued and running actions, each sized when queued
  (its message, sender and verdict, plus 512 B) and a delete charged as it joins a batch. Bans,
  softbans and duplicate runs, which hold a claim, are protected and may use every slot and byte;
  delete batches are low priority, admitted only while fewer than 500 actions wait and within
  256 MiB. A full queue still drops the new action, never a queued one, now with the reasons
  `queue full`, `queue bytes full` and `low-priority share full` (and `shutdown`); protected drops
  are counted apart (`Dropped protected actions`, the warning's `protected` and
  `protected_reason`, Degraded `dropping protected actions: <reason>`). §10's row *Action dropped*
  gains those reasons; what a drop costs is unchanged (nothing done, claim released).
- 2026-12-13, `actionq` ([ADR 0014](0014-action-queue.md) slice 4a): **the action queue moves into
  the shared `internal/actionq`**, line for line: its sizes become anti-spam's `actionq.Config`
  (4 workers, a cap of 3 on class `ban`, 1000 actions, 512 MiB, 1 min per action, 5 s bookkeeping,
  Degraded at 500 queued or 2 minutes), an action is an `actionq.Item` keyed by member. Nothing
  here changes but one log attribute: `action failed` and `action panicked` name the member as
  `key` instead of `user`. Measured with a pool that never answers (`TestHungDatabase`): each
  statement waits its 5 s bookkeeping bound and the ban stands; a honeypot action's case and hit row
  run on two bookkeeping contexts, so it holds its worker 10 s, and a duplicate run's case 5 s. The
  ban bucket then stops being the bottleneck: three ban workers at one ban per ~10 s clear a
  300-member raid in about 17 minutes in total, against the 5-minute baseline (ADR 0014 §8, G10;
  G19 would share one context and halve the hold).
- 2026-12-13, `app-member` ([ADR 0014](0014-action-queue.md) G2): **a user-installed app's owner
  the member cache lacks is checked at run time**. The chain step makes no Discord call: it treats
  such an owner as staff only if they own the server, otherwise as a member without roles, takes the
  claim, feeds the detector under the owner's ID and queues the action keyed by owner, as for a
  cached one. The action reads the cache again and otherwise fetches the member (`GetMember`, 5 s
  of the action's minute), then applies the staff rule and the exempt roles as it already does at
  run time; staff or exempt, it does nothing and gives the claim back. **A 404 with code 10007**
  (`Unknown Member`, not in the server) means neither staff nor exempt, so the action acts: the
  honeypot bans by ID (lifting it for a softban) and deletes the app's message; a duplicate run
  skips the timeout, keeps its claim, deletes the copies and alerts as `Duplicate spam: copies
  deleted (not in the server)` without a case. Any other failed fetch does nothing, releases the
  claim and warns (`app message sender unknown, not checked`, with `action`), but a fetch cut at
  shutdown is a failed action, counted like a cancelled ban. A delete batch fetches once for all
  its unresolved deletes (none in shadow mode); if that fails they are skipped and the others run.
- 2026-12-13, `unhandled-members` ([ADR 0014](0014-action-queue.md) G5b, G5 and G17's queue half):
  **staff are told whom a dropped action left unhandled**. Honeypot and duplicate actions carry the
  member as `actionq.Item.Subject` (delete batches none); the queue reports the members of the
  protected actions it dropped, per period of drops at `queue full` or `queue bytes full` (a
  minute after the last, at least 10 minutes apart, held while a global reset pauses the queue,
  a member taken off when a later action of theirs is queued) and once at the end of `Drain` for
  those dropped at shutdown. Anti-spam logs each list at warn (`members with dropped actions`) and
  posts one mod-log message with an embed per kind, `Actions dropped for <n> members`, the IDs as
  text (at most 100, no pings), in `logpost`'s `First` lane, its text in `locales/en/antispam.json`
  (English until the module gets the server locale). Actions the drain's cut cancelled are not
  listed: they ran and count as failed (G2's cut fetch included). The post says an action was
  dropped for each member, not that they are still unhandled.
- 2026-12-13, `antispam-pause` ([ADR 0014](0014-action-queue.md) G3c): **actions are held per
  route while Discord fails, their claims kept**. Each Discord call an action makes counts under a
  route (`ban`, `timeout`, `messages`, `member`); 5 transient failures in a row (a 5xx, a failed
  connection, a timeout) within a minute of each other pause that route, and the queued actions
  that depend on it (a honeypot action on `ban`, a duplicate run on `timeout`, a delete batch on
  `messages`, each on `member` when it fetches an app's owner) wait in the member's order with
  their claims and memory instead of failing one after another, so a raider's further messages
  stay repeats and no failed alerts pile up; one held action probes the route after 5 s, then 10,
  20, 40 s and every minute until Discord answers, and the rest then run. §2 gains a case: **a
  claim holds while its action is held**, however long the pause. §10's failure rows are
  unchanged for the at most 8 actions per route that fail before the pause (5 to trip it, up to 3
  running). Shutdown drops the held actions at once (reason `shutdown`, claims released, listed in
  the shutdown notice). **Decision 5's expiry stays at its default: actions never expire** (the
  queue's `MaxAge` 0, pending the operator): a ban held through an outage is as right when Discord
  returns, at the cost of late timeouts and double cases for members staff handled meanwhile. The
  notice's wording for expired actions (`antispam.dropped_expired`) is in place; before a `MaxAge`
  is set, two G3a review notes must be settled (ADR 0014 G3, Done): an expired action's note must
  be forgotten when a later action of the same member is still queued, and its `Drop` (the claim
  and batch releases) can run concurrently with that member's next action.
- 2026-12-13, [ADR 0019](0019-dashboard-first.md) (dashboard first): **the DM preview panel is
  slice 9 `antispam-dm-preview`**, after 5a, 7 and 8: a generic `Opts.Preview` hook and `POST
  /api/m/settings/groups/{group}/preview`, rendering a template in the server locale beside the
  text area, so the generic form keeps every anti-spam key (§9).
