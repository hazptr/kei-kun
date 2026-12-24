# 0007. Internationalisation

- Status: Accepted (2026-12-12)
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The maintainer (2026-12-12): "we should support i18n as well". kei-kun is self-hosted by any server
(repository `CLAUDE.md`, Generic by design), and many of those servers don't speak English. Today every
user-facing string is an English literal in Go, written to the Wording rule.

Where the text is today:

| Surface | Code | Who reads it |
|---|---|---|
| Interaction replies | `host/interactions.go` (`Error. Logged.`, `Expired.`), `status` (`Not staff.`), `mod` on `cases-core` (`Case %d: not found.`) | the member who ran the command, mostly ephemeral |
| `/status` embed | `status.Embed`, `rowText`: headings, state words, host counters; modules' `core.Health` field names and details | staff, ephemeral |
| Mod-log embeds | `modlog/embeds.go`: titles, field names, `Under 7 days old`, sizes (`%.1f MB`) | everyone who can read the log channel |
| Anti-spam alerts and reasons | `antispam.go`: alert titles (`Honeypot: banned`), fields, Discord audit-log reasons and case reasons | staff, the server's audit log, the cases table |
| Case embeds and mod commands | `cases/messages.go`, `mod/messages.go` on `cases-core`: named constants and typed format functions, titles built by concatenation (`Case %d: %s`) | log channel, replies |
| Slash commands | `core.Command.Create` (`Name`, `Description`, options, choices) | everyone in the guild, in Discord's command picker |
| Settings | labels, help, sections, choice labels, group titles, `core.FieldError` messages | the dashboard (D2) and the CLI |
| Dashboard | `web/` (`d1a-web`), the `webapi` error envelope (`d1a-server`) | staff in a browser |
| Operator logs, `kei-kun settings`, `kei-kun healthcheck`, docs | slog messages, `settingscli`, `docs/` | whoever runs the deployment |

Work in flight this ADR fixes the final shape of:

- **`settings-polish`** (under review): `core.FieldError` is `{Field, ID, Args}` built with
  `core.NewFieldError`; one English catalog, `internal/core/messages.go`, holds 21 generic rule IDs
  (`above_zero`, `between`, `above_zero_when`, the decode messages) as printf formats with positional
  `%s`. Arguments are typed: `core.Ref` (`KeyRef`, another setting; `ValueRef`, values of one),
  `core.Quoted` (input text), `time.Duration`, numbers, and `string` only for `MsgText`. `Error()` is
  the English CLI and log form with keys; `settings.FormMessage(fields, err)` the dashboard's with
  labels; `Render(catalog, ref)` takes another catalog. Labels, help, sections and choice labels are
  still English strings. It adopts named arguments before merging (§3).
- **`d1a-server`** (under review): the `webapi` error envelope; it adopts §6's shape now.
- **`cases-core`** (under review): member-facing strings already sit in one file per package.

Facts this relies on:

- **Discord** (disgo v0.20.0): every interaction except a ping carries the user's client locale
  (`Interaction.Locale()`). Outside an interaction a bot can't learn a user's locale. Commands, options
  and choices take `NameLocalizations` and `DescriptionLocalizations` over Discord's 32 locale codes
  (`en-US`, `en-GB`, `es-ES`, `es-419`, `pt-BR`, `zh-CN`, `zh-TW`, `sv-SE`, `no`, `de`, `fr`, …);
  interaction data always carries the default (English) names. Timestamp markup (`<t:…:R>`) and an
  embed's `timestamp` are rendered by each viewer's client in their own language and time zone.
- **Limits** a translation can overflow: embed title and field name 256, field value 1024, footer
  2048, embed total 6000, message 2000, choice name and description 100, audit-log reason 512.
- **`golang.org/x/text` v0.44.0** is already a dependency (`unicode/norm` in anti-spam). Its tables
  are **CLDR 32**: plural rules (`feature/plural`), language tags, number formatting (`number`,
  `message.Printer`). It has no list, unit, duration or date formatting and no ICU MessageFormat.
  CLDR 38 and later give French, Spanish, Portuguese and Italian a `many` plural category (large
  round numbers); CLDR 32 doesn't, so `x/text` never selects it.
- The dashboard is React + TypeScript built by Vite (ADR 0006); its server is the bot's binary.
- The code standard: no globals, no `init`, constructor injection, consumer-side interfaces; `core`
  holds the contract and no other logic.

Out of scope: translating the docs, user content (tags, auto responses, reasons a moderator types),
and choosing the first real locale.

## Options

**A. What is translated.**
1. *What members and staff read in Discord or the dashboard; English for operators* (logs, CLI,
   docs).
2. *Everything, operator surfaces included*: logs lose grep-ability and the CLI its stable output for
   scripts, for readers who run a server and read English docs anyway.
3. *Member-facing replies only*: staff on a non-English server keep English logs and an English
   dashboard, where they spend most time.

**B. Server locale.** (1) *A setting, `shared.locale`*, default `en`. (2) *Discord's guild preferred
locale*: only Community servers can change it, so most report `en-US`. (3) *An environment variable*:
a restart to change, outside the dashboard (ADR 0004).

**C. Who sees which locale in Discord.** (1) *Visibility decides*: what only the invoking member sees
follows the interaction's locale; what others see uses the server locale. (2) *Server locale
everywhere*: ignores what Discord tells us about the reader. (3) *Remember each member's last
interaction locale*: stores data about members, stale by the time it's used.

**D. Who renders server-originated text for the dashboard** (field errors, labels, help, statuses).
1. *The server, in the viewer's locale*: the API takes the locale and returns rendered text plus a
   stable code. One renderer (Go) for every server message; the web ships only its own UI catalogs.
2. *The browser, from IDs and typed arguments*: the web bundle carries every Go namespace, the wire
   carries typed arguments, settings references are resolved in the SPA, and two ICU implementations
   must render identically (a parity test, CLDR versions that differ).

**E. Message format.** (1) *ICU MessageFormat 1*: what JS libraries and translation platforms speak;
`plural` and `select` keep grammar inside one message. (2) *printf formats* (`x/text/message`,
today's `settings-polish` catalog): positional, no `select`, plurals declared in Go code. (3)
*Unicode MessageFormat 2*: the successor; young implementations.

**F. Go library.**
1. *`golang.org/x/text/message` + `catalog`*: printf-style messages, selects built in Go code, an
   experimental extraction tool (`gotext`) with its own JSON; no ICU, so the web's UI catalogs would
   be a second format for translators.
2. *`nicksnyder/go-i18n` v2* (v2.7.0): mature; `text/template` placeholders (`{{.Count}}`), plurals
   as per-form keys, no `select`; not ICU.
3. *`kaptinlin/messageformat-go/mf1`* (v0.8.7, first release 2026-06): a full ICU MessageFormat 1
   port. Pre-1.0 and six months old; brings `agentable/go-intl` and `cockroachdb/apd` with their own
   CLDR data beside `x/text`'s, so plural and number behaviour would follow two data sets; renders a
   missing argument as empty unless configured; its surface (number and date skeletons, styles) is
   far beyond what we use, all of it ours to audit. Its MF2 sibling `messageformat-go` is the same
   project.
4. *`gotnospirit/messageformat`*: ICU MessageFormat 1, unmaintained for years.
5. *A small in-house renderer over an ICU MessageFormat 1 subset*, with `x/text` for plural rules and
   numbers: a few hundred lines we own, one CLDR data set, exactly the rules §4 states.

**G. React library.**
1. *FormatJS (`react-intl`)*: the reference ICU implementation in JS; explicit IDs; precompiled
   messages keep the parser out of the bundle. Measured (react-intl 12.2.3, esbuild, minified, React
   external): 15.0 KB gzipped with the parser, 7.8 KB with precompiled messages.
2. *Lingui*: smallest runtime, a subset of ICU; its macros need a compile-time transform (Babel or
   SWC) in the Vite pipeline, and its IDs are derived from the English text.
3. *react-i18next*: i18next's own format (`{{x}}`, `_one`/`_other` keys); ICU only through a plugin and
   `intl-messageformat` on top of i18next, larger than FormatJS alone.

**H. Catalog location.** (1) *Next to each package*: translators face files scattered over the tree.
(2) *One file per locale*: a merge-conflict magnet across parallel branches, ownership lost. (3) *One
directory, one file per namespace per locale*, each namespace owned by one package. (4) *One central
catalog in `core`*, as `settings-polish` starts: right for the generic rule messages every group
shares, wrong for module text (`core` would hold every feature's words).

**I. Do nothing.** Every non-English server reads an English bot; literals and concatenations keep
accreting and get harder to move.

## Decision

A1, B1, C1, D1, E1 (a subset), F5, G1, H3 with H4 for the shared rule messages. The maintainer's
answers of 2026-12-12 are folded in: `react-intl` approved, `shared.locale` defaults to `en`, slash
commands localise descriptions and choice names only. The details below are what the code is checked
against.

### 1. Surfaces

| Translated | Stays English |
|---|---|
| Interaction replies, modals, autocomplete choices, component labels | Operator log messages and attributes |
| Embeds: `/status`, mod-log posts, alerts, case embeds | `kei-kun settings` and `kei-kun healthcheck` output |
| Discord audit-log reasons and the reasons the bot writes into cases | Docs, ADRs, code comments |
| Slash command, option and choice *descriptions*, choice *names* | Command and option *names* |
| The dashboard: its own UI and every server message it shows | Setting keys, group names, module names, codes, IDs |
| Settings: group titles, labels, help, sections, choice labels, field errors | Value syntax (`1d12h`, lists, IDs), health details quoting a Go error |

- **User content is never translated**: tag and auto-response text, moderators' reasons, names,
  message content. It enters messages as arguments, escaped as today (`discordfmt`).
- **Stored text keeps its language**: a reason the bot writes into a case or Discord's audit log is
  rendered once, in the server locale at the time. Changing `shared.locale` doesn't rewrite history.
- **Health**: `/status`'s headings, state words and counters are messages; `core.Health` field names
  become `core.Msg` (the `i18n-bot` slice); a `Detail` quoting an error stays as the error reads.

### 2. Locales and selection

- **Tags**: BCP 47 (`en`, `de`, `pt-BR`). `en` is the source and always complete. `en-XA` is the
  pseudo-locale (§10), never offered.
- **The manifest** `locales/locales.json` lists the shipped locales with their endonyms (`{"tag":
  "de", "name": "Deutsch"}`). Shipping a locale is adding it there (the maintainer's call).
- **Server locale**: `shared.locale`, an `Enum` over the manifest, endonyms as choice labels (shown
  as they are in every locale), default `en`, read per use.
- **Discord, by visibility** (C1):
  - *only the invoking member sees it* (ephemeral replies and follow-ups, modals, autocomplete
    choices, the host's error replies, and a DM sent because of the recipient's own interaction): the
    interaction's locale;
  - *anyone else sees it* (non-ephemeral replies, channel posts, mod-log and alert posts, other DMs,
    audit-log and case reasons): the server locale. A bot can't learn a user's locale outside an
    interaction.
- **Matching** is a hand-written table in `internal/i18n` from each of Discord's 32 locale codes to a
  catalog tag (`en-US`, `en-GB` → `en`; `es-ES`, `es-419` → `es`; `pt-BR` → `pt-BR`; `no` → `nb`;
  `zh-CN` → `zh-Hans`; `zh-TW` → `zh-Hant`; `sv-SE` → `sv`; …), used when that tag is shipped. A tag
  that isn't (a browser's `de-AT`, or a table entry not shipped) falls back to its base language
  (`de-AT` → `de`) if shipped. No fuzzy matcher: the table is tested and reviewable.
- **Dashboard**: the SPA picks its locale from the viewer's choice in `localStorage`, else the first
  of `navigator.languages` that matches, else the server locale (from `GET /api/me`, with the
  manifest), else `en`. It sends that one tag as `Accept-Language` on every API call; the server
  matches it the same way and renders every server message in it (§6).
- **Fallback is per message and mixes languages on purpose**: the chosen locale, then the server
  locale, then English. A partly translated locale is usable from its first message; the rest shows
  in the next language of the chain.

### 3. Messages in Go

- **Packages.**
  - `internal/msgfmt` (leaf; imports `x/text` only): the ICU subset parser and renderer (§4), CLDR
    plurals and numbers. The one renderer, for English and every other locale.
  - `core` keeps the data types and calls `msgfmt` for the English forms (`Error()`, `Msg.English`):
    the one piece of logic `core` gains, so errors render without a catalog or state.
  - `internal/i18n` (shared layer; imports `core`, `msgfmt`, `locales`): loads the catalogs at start,
    holds the locale table, builds printers.
  - `locales` (repository root): the files and `//go:embed`.

```go
package core

// Msg is user-facing text: a message ID, its arguments
// and its English pattern. Built by generated accessors,
// or Literal.
type Msg struct {
	ID      MsgID  // "<namespace>.<key>"; "" for Literal
	Args    []Arg
	Pattern string // the English source pattern
}

// English renders Pattern in en: the CLI's, the logs'
// and every fallback's text.
func (m Msg) English() string

// Arg is one named argument. Value is a string (shown
// as it is: user content, a mention, Discord timestamp
// markup, an ID), an integer or float (a number, per
// locale), a time.Duration, a Ref, a Quoted, or a Msg
// (rendered in the same locale).
type Arg struct {
	Name  string
	Value any
}

func Literal(s string) Msg // the same text in every locale
```

- **`core.FieldError`** is `{Field, ID, Args []Arg}`: `settings-polish`'s shape with named arguments,
  which it adopts before merging. Its 21 IDs become `core.<id>` in `locales/en/core.json` with named
  placeholders (`must be between {low} and {high}`, `must be above 0 when {setting} is {values}`);
  its argument kinds carry over. `Error()` renders the English pattern with each `Ref` as its key or
  values.
- **`Render` becomes the printer's**: `(*i18n.Printer).FieldError(e, ref func(core.Ref) string)`,
  the same contract with a locale's catalog in place of `settings-polish`'s `catalog` function and the
  fallback chain in place of "English when missing". `settings.FormMessage` takes the printer and
  renders `Ref`s as labels and choice labels in the printer's locale. `ArgText`'s per-kind rules move
  into `msgfmt`, per locale (numbers with the locale's digits, durations and `Quoted` through
  `common`, §7).
- **Printers.**

```go
package i18n

func Load(fsys fs.FS) (*Catalog, error) // main; error exits 1

func (c *Catalog) Printer(tag language.Tag) *Printer // chain of §2
func (p *Printer) Text(m core.Msg) string
func (p *Printer) FieldError(e core.FieldError, ref func(core.Ref) string) string

// Locales picks the locale, so modules don't.
func NewLocales(c *Catalog, shared core.Source[core.Shared]) *Locales
func (l *Locales) ForInteraction(i discord.Interaction) *Printer
func (l *Locales) ForServer() *Printer                 // shared.locale, read per call
func (l *Locales) ForRequest(r *http.Request) *Printer // Accept-Language

// Descriptions maps each Discord locale whose catalog
// has the message itself, for command localisation.
func (c *Catalog) Descriptions(m core.Msg) map[discord.Locale]string
```

  Modules get `*Locales` through `New` and declare the interface they use.
- **Accessors.** `cmd/i18ngen` (run with `go run`, part of `make generate` and `generate-check`)
  writes `messages_gen.go` into each namespace's owner package: one function per message, its doc
  comment the English text, its parameters the placeholders, its body the `Msg` with the English
  pattern. Unexported in a feature namespace (no feature uses another's messages), exported in the
  shared `core` and `common`.

```go
// msgDupTitle: "Duplicate spam: {copies, plural, one {# copy} other {# copies}}"
func msgDupTitle(copies int) core.Msg
```

  Placeholder types come from the metadata (§5): `String` → `string`, `int` → `int`, `num` →
  `float64`, `Duration` → `time.Duration`, `Ref` → `core.Ref`, `Quoted` → `core.Quoted`, `Msg` →
  `core.Msg`. A missing message or a wrong argument doesn't compile.
- **Which messages get accessors**: every message code calls by name (replies, embeds, reasons,
  rule messages, `common`, `webapi`'s). **Settings messages don't**: the DSL derives their IDs from
  the group and key (§5) and `CheckSpec` checks each exists in English; a `settings` test over
  `main`'s spec list checks the reverse (no settings message without its field).
- **The CLI and logs** use the English forms (`Msg.English()`, `FieldError.Error()`) and never load a
  catalog.

### 4. Message format: an ICU MessageFormat 1 subset

Supported, the same rules in `msgfmt` and in FormatJS with `ignoreTag`:

- placeholders `{name}`; `{n, number}`;
- `{n, plural, =0 {…} one {…} other {…}}` with `#`; `other` required;
- `{x, select, a {…} other {…}}`; `other` required;
- **no tags**: `<` and `>` are literal text, so Discord markup (`<t:123:R>`, `<@1>`, `<#2>`,
  `<https://example.com>`) is plain text in a message. FormatJS gets `ignoreTag: true` at run time
  (`IntlProvider`) and at compile time (`formatjs compile --ignore-tag`); a test in each catches a
  message with `<…>` being parsed as a tag;
- **apostrophes** as ICU's default mode: `''` is one apostrophe; `'` starts quoted text only before
  `{` or `}` (and before `#` inside a plural), up to the next single `'`; any other `'` is literal, so
  `don't` needs no escaping.

Not supported until a message needs one (each an amendment): `selectordinal`, `offset`, number and
date skeletons and styles, tags, MessageFormat 2. Dates and times are never formatted inside a
message (§7).

**Grammar stays inside one message**: `Case %d: %s` with an action label becomes one message with a
`select` over the action. `Label: value` lines are fine; sentences built from parts are not.

**Plurals follow `x/text`** (CLDR 32) in Go and the browser's `Intl.PluralRules` (a newer CLDR) on
the web; for a few languages they differ. The checks (§9) follow `x/text`, and also accept `many` in
French, Spanish, Portuguese and Italian, which `x/text` never selects (it renders `other`) and the web
may.

### 5. Catalog files

```
locales/
  locales.json          manifest: shipped tags and endonyms
  embed.go              package locales: //go:embed */*.json locales.json
  en/                   the source, hand-edited
    common.json         owner internal/i18n: yes/no, units, duration parts, quotes
    core.json           owner internal/core: the generic rule messages
    webapi.json         owner internal/webapi: envelope codes
    host.json, status.json, antispam.json, modlog.json, settings.json, shared.json, …
    web-shell.json      owner web/src/app
  de/
    antispam.json       messages only
```

- **One translator-facing format: JSON with ARB-shaped metadata.** Each file is a JSON object of
  `"key": "ICU message"` pairs; the English file adds `"@key"` metadata and `"@@x-owner"`. It is
  shaped like ARB so ARB-aware tools read it, but it isn't strict ARB: keys contain dots, placeholder
  types are ours, and there are `x-` attributes.

```json
{
  "@@locale": "en",
  "@@x-owner": "internal/antispam",
  "dup_title": "Duplicate spam: {copies, plural, one {# copy} other {# copies}}",
  "@dup_title": {
    "description": "Alert embed title: one member posted the same message in several channels.",
    "placeholders": { "copies": { "type": "int" } },
    "x-max": 256,
    "example": { "copies": 3 }
  }
}
```

- **IDs**: `<namespace>.<key>`. The namespace is the file name (`[a-z0-9-]+`), usually the owning
  module's `Name()`; the key is one or more `[a-z][a-z0-9_]*` parts joined by dots. IDs name the slot,
  not the text.
- **Settings IDs** are derived by the DSL, under `settings.` in the group's namespace (a module's
  group is named after it; `shared` is owned by `internal/settings`): `<group>.settings.title`,
  `<group>.settings.section.<name>`, `<group>.settings.<key>.label`, `.help`,
  `<group>.settings.<key>.<value>` for a choice. `Opts.Label` and `Opts.Help` go; `Section` names a
  section key. The `settings.` prefix is what tells `i18ngen` these have no accessor. `Shadow` and
  `ExemptRoles` use `settings.settings.shadow.label` and the like, once.
- **Metadata** (English only): `description` required; `placeholders` declares each placeholder and
  its type; `x-max` the Discord or form limit of the slot; `x-discord: "description"` marks a command,
  option or choice description, `x-discord: "choice"` a choice name; `example` gives arguments for
  the limits check (§9), required on a message with both placeholders and `x-max`.
- **The web reads only `web-*` namespaces.** `i18ngen` turns them into FormatJS `simple` JSON
  (`web/src/i18n/gen/<tag>.json`, flat `"id": "message"`) and the build precompiles those with
  `formatjs compile --ast --ignore-tag`.

### 6. The dashboard

- **The server renders every server-originated message** in the viewer's locale: field errors,
  settings titles, labels, help, sections and choice labels, statuses, health rows, `webapi` errors.
  `ForRequest` reads `Accept-Language` (the SPA sends one tag; any other client gets its own header
  matched, or the server locale, or English). Responses are `Cache-Control: no-store` already (ADR
  0006 §11), so no `Vary` handling is needed.
- **The envelope** (`d1a-server` adopts it now):

```json
{"error": {"code": "validation", "message": "<localised>",
  "fields": [{"field": "dup_window", "code": "core.above_zero", "message": "<localised>"}]}}
```

  `code` is the stable code (ADR 0006's `conflict`, `validation`, `csrf`, …, whose message is
  `webapi.<code>`; for a field, the full message ID); `message` is rendered in the viewer's locale.
  `requestId` stays for internal errors. **No arguments on the wire**: the SPA shows `message` and
  branches on `code`; a client that wants English sends `Accept-Language: en`.
- **Settings descriptions** (D2's `GET /groups`) carry rendered `title`, `label`, `help`, `section`
  and choice labels beside the stable keys and values; a field error's `Ref`s are rendered as labels
  by the server (`FormMessage`).
- **The SPA's own text** (shell, sign-in outcomes, buttons, section UI) is in `web-*` namespaces,
  rendered by `react-intl`, the one new runtime dependency (approved), with `ignoreTag`.
  `@formatjs/cli` is a dev dependency. `i18ngen` writes `web/src/i18n/gen/messages.ts`: the
  `MessageId` union of the `web-*` IDs and each message's argument type, so `useT()` (a wrapper over
  `formatMessage`) is checked by `tsc`.
- **Data stays data**: timestamps in API responses are RFC 3339 and numbers are numbers; the SPA
  formats them with `Intl` (`FormattedDate`, `FormattedRelativeTime`, `FormattedNumber`) in its locale.
- **Changing the locale** in the SPA refetches (React Query keys include the locale).
- The Dockerfile's `web` stage gets `web/src/i18n/gen/` from the checkout (generated, committed); it
  doesn't read `locales/`.

### 7. Formatting numbers, durations, times

- **Times in Discord are Discord's**: `<t:…:R>`, `<t:…:f>`, embed `timestamp`, rendered by each
  reader's client in their language and time zone. The bot never writes a date as text in a Discord
  message; `discordfmt.Relative`/`Full` produce the markup, passed as `String` arguments.
- **Numbers**: `{n, number}` and plural `#` use the locale's digits and grouping (`x/text`). IDs, case
  numbers and versions are `String` arguments, never grouped (`Case 1042`).
- **Durations** (alert fields, `/status` ping, settings values in prose): `msgfmt` renders a
  `Duration` argument through `common` messages (`{n, plural, one {# day} other {# days}}`, a narrow
  `{n, number} d` for fields), the two largest units. The *input* syntax (`1d12h`, `FormatDuration`)
  is a value, not prose, and isn't localised.
- **Sizes** (`2.4 MB`): `common` messages over `{n, number}`.
- **`Quoted`**: `common.quoted` (`"{text}"` in English; `«{text}»` where a language wants it).

### 8. Slash commands

- Command and option **names are never localised**: they stay the router's paths and the data keys,
  and what docs and staff quote.
- **Descriptions** of commands and options and choice **names** are localised:
  `Catalog.Descriptions` builds each localisation map at registration from every Discord locale whose
  catalog (by the §2 table) has the message itself; others see English. Registration doesn't read
  `shared.locale`.

### 9. Checks

`make i18n-check`, Go only, part of `cmd/i18ngen`; in CI's lint job and the pre-commit hook when
`locales/`, an owner's code or generated files are staged:

- **English is the source**: every key has a `description`; every placeholder is declared and every
  declared one used; the owner exists; every message parses.
- **Other locales**: extra keys are errors; missing keys are coverage, reported per locale and
  namespace; every message parses; placeholders have the same names and kinds (plain, `number`,
  `plural`, `select`) as English; a `select` keeps English's cases; a `plural` has `other` and only
  categories `x/text` gives that locale (plus `many` for `fr`, `es`, `pt`, `it`, §4).
- **Markup parity**: the Discord markup in a translation (`<@…>`, `<#…>`, `<@&…>`, `@everyone`,
  `@here`, `<t:…>`, code spans, links) equals English's, so a translation can't add a ping or a link.
- **Limits**, on what can be known statically: argument-free messages, `x-discord` messages (also
  against Discord's rules) and messages with an `example`, rendered in every locale against `x-max`.
  Run-time truncation (`discordfmt.Truncate`, the embed-size checks) stays the real guard.
- **Unused messages**: `i18ngen` scans the owner's non-generated Go for each accessor's name, and the
  owner's TS for each `web-*` ID; one unreferenced is an error. Settings messages are covered by the
  `settings` test of §3.
- **Generated code current** (`generate-check`).
- **Parser**: `msgfmt` has a fuzz test (parse never panics; whatever parses renders and round-trips
  through its printer).

### 10. Pseudo-locale

- **`en-XA`** is built from English in memory, never shipped: letters accented (`Ŝĥåðöŵ ɱöðé`),
  each message wrapped in `⟦…⟧`, ICU syntax kept. Its `Printer` wraps every rendered argument in
  sentinels (`U+E000 … U+E001`).
- **Go tests** render each module's output (replies, embeds, posts, reasons, `/status`) in `en-XA` and
  fail on English left over: a run of three or more ASCII letters outside sentinel spans and outside
  the stays-English categories (Discord markup, keys, IDs, codes, value syntax) is a literal that
  bypassed the catalog.
- **Web**: Vitest renders the shell and each section in `en-XA` with the same check; layout is checked
  by hand in `en-XA` (a dev-only menu entry).

### 11. Wording and authoring

- **Tone and scope are separate.** The Wording rule (repository `CLAUDE.md`) governs every English
  text: replies, embeds, the dashboard, and operator logs and CLI output too. Translation covers only
  the surfaces in §1; logs, the CLI and docs are English only.
- `CLAUDE.md` gains, beside Wording: *User-facing text other than logs, CLI output and docs is a
  catalog message, never a literal in code.*
- **IDs are stable**: a rewording that keeps the meaning keeps the ID; a change of meaning takes a
  new ID, so translations fall back to English until redone.
- `docs/translating.md` (new): copy `locales/en/<ns>.json` to `locales/<tag>/<ns>.json`, translate
  the values, drop the metadata, run `make i18n-check` (no Node), send the change. Same register as
  English: terse, the language's own conventions for sentences and labels, the `description` as the
  guide to the slot.
- **The first release ships English only**; `en-XA` proves the machinery. A locale ships when a
  translator brings one.

### 12. Deferred, each to its own amendment

- the migration that resets `shared.locale` when a locale leaves the manifest;
- lazy per-locale chunks for the web catalogs (all `web-*` locales are in the bundle until then);
- `Intl.Collator` sorting of names in the dashboard;
- a `Time` argument with an `x-format` (relative, full, date) rendered per surface;
- length padding in `en-XA` (an expansion check beyond §9's limits);
- a translation platform (Weblate or Crowdin) and its workflow;
- right-to-left layout (`dir`, logical CSS properties);
- a parent-locale chain beyond §2's base-language step (`pt-BR` → `pt` per message).

## Consequences

- Every user-facing string goes through a catalog; code shows an accessor whose doc comment holds the
  English. Tests still compare English.
- New: `locales`, `internal/msgfmt`, `internal/i18n`, `cmd/i18ngen`, `core.Msg`/`Arg`/`Literal`,
  `shared.locale`, `react-intl` (7.8 KB gzipped precompiled) and `@formatjs/cli`. No new Go module.
- `core` gains one call into `msgfmt` (English rendering); `architecture.md` records it.
- Go is the only renderer of server text, so there is one CLDR data set (`x/text`'s) for it; the web
  renders only its own UI with the browser's `Intl`.
- The ICU subset parser is our code; its fuzz test and the format rules of §4 keep it honest.
- On acceptance: `architecture.md`, `configuration.md` (`shared.locale`), `development.md` (adding a
  message, `make i18n-check`), `code-standard.md`, `CLAUDE.md` (§11), `docs/translating.md`; ADR
  0004 (`core.FieldError`, the DSL's labels) and ADR 0006 (envelope, `Accept-Language`) get amendments
  pointing here.

### Branches (one or two commits each)

None blocks the dashboard track: `settings-polish` and `d1a-server` take §3's and §6's shapes now;
D1b–D1d need none of these; D2 renders through `FormMessage` and the printer whichever lands first.

1. **`i18n-msgfmt`**: `internal/msgfmt` (parser, renderer, `x/text` plurals and numbers, the rules of
   §4), `locales/` with the manifest and `common.json`, `internal/i18n` (loader, locale table,
   fallback, printers). *Done*: tests per construct, quoting, literal `<…>`, plural categories for
   `en`, `de`, `fr`, `pl`, `ar`, `ja`; the fuzz test; the locale table against all 32 Discord codes;
   CI green.
2. **`i18n-gen`**: `cmd/i18ngen` accessors and the reference scan, `make generate`/`generate-check`.
   *Done*: golden tests of generated code, a failing fixture for an unused and a missing message, CI
   green.
3. **`i18n-core-catalog`**: `core.Msg`, `Arg`, `Literal`; the 21 rule messages to
   `locales/en/core.json`; `FieldError.Error()` and `Printer.FieldError` on `msgfmt`;
   `settings-polish`'s reordering test against a test catalog. *Done*: CLI and settings tests
   unchanged in their English output, CI green.
4. **`i18n-check`**: `make i18n-check` with every check of §9, the hook's branch,
   `docs/translating.md`, the `CLAUDE.md` rule. *Done*: a failing fixture per check, CI green.
5. **`i18n-pseudo`**: `en-XA` and its sentinel printer, the leftover-English helper for module tests.
   *Done*: the helper's own tests, CI green.
6. **`i18n-settings`**: DSL-derived settings IDs and their English files, `CheckSpec` and the reverse
   test, `FormMessage` over a printer, `ForRequest`, the envelope rendered per locale. *Done*: settings
   and CLI English output unchanged, a `webapi` test rendering a field error in `en-XA`, CI green.
7. **`i18n-bot`**: `shared.locale`, `ForInteraction`/`ForServer`, `host`, `status`, `modlog`,
   `antispam`, `cases`, `mod` on the catalog; concatenated titles as `select` messages;
   `core.Health` field names as messages; command descriptions and choice names localised.
   *Done*: English output byte-identical except durations and sizes (`42ms` → `42 ms`, `1h0m0s` →
   `1 h`); `en-XA` leftover tests per module; an ephemeral reply following the interaction's locale
   and a log post the server's; `configuration.md`; CI green.
8. **`i18n-web`**, after `d1d-shell`: `react-intl` with `ignoreTag`, precompiled `web-*` catalogs,
   `useT()`, the locale menu and `Accept-Language` in the API client, the shell's strings in
   `web-shell.json`. *Done*: `en-XA` Vitest tests, a test that `<t:1:R>` stays literal, bundle size in
   the branch description, CI green.

1 comes first; 2–5 follow it in any order; 6 after 3; 7 after 2, 3 and 5; 8 after 2 and `d1d-shell`.

### Risks

- **Translations overflow Discord limits or add pings**: limits where they can be checked, markup
  parity, `logpost` pinging nobody unless a post asks, run-time truncation.
- **Literals creep back in**: `en-XA` leftover tests per module and section.
- **Plural differences between `x/text`'s CLDR 32 and the browser's**: only the web's own UI text is
  rendered by the browser; server text has one renderer.
- **A server message in the wrong language** if the SPA sends no `Accept-Language`: the server locale
  then applies, which is the intended fallback.
- **Stale translations after an English change**: a change of meaning is a new ID.

## Amendments

- 2026-12-12, `i18n-msgfmt`:
  - **Quoting also starts before `<` and `>`** (§4). FormatJS's parser opens quoted text at an
    apostrophe before `{`, `}`, `<` or `>` (and `#` directly in a plural), `ignoreTag` or not, so
    `msgfmt` does too: `'<t:1:R>'` renders `<t:1:R>`. Where the subset allows a pattern, `msgfmt`
    reads it as FormatJS does, checked against a corpus FormatJS rendered
    (`internal/msgfmt/testdata/formatjs`); valid ICU outside the subset is an `Error` marked
    `Unsupported`. The subset is narrowed to what translators and accessors need: argument names
    `[A-Za-z_][A-Za-z0-9_]*`, select keys `[A-Za-z0-9_]+`, plural keys the CLDR categories, and
    `=N` written without `+`, leading zeros or `-0`.
  - **Numbers follow `x/text`'s CLDR 32** (§4, §7), which differs from the browser's `Intl` in
    places: no minimum grouping digits (Polish and Spanish `1 234`, where `Intl` writes `1234`),
    French grouping with U+00A0 (`Intl`: U+202F), Arabic-Indic digits for `ar` (current `Intl`:
    Latin), and ties rounded half to even on the float's binary value (`Intl`: half away from
    zero). Server text has only the Go renderer, so each surface is consistent with itself. A
    number in a plain `{n}` prints in plain decimal, as in FormatJS; `{n, number}` and `#` are
    localised.
  - **Arguments that need a catalog reach `msgfmt` as strings** (§3). `msgfmt` is a leaf and holds no
    catalog, so the `i18n` printer renders durations, `Quoted` (`common.quoted`), `Ref`s and nested
    `Msg`s to strings before formatting; `msgfmt` renders strings and numbers. A type defined on a
    number counts as one in `plural`, `number` and `#`; in a plain placeholder it prints as `fmt`
    prints it, so a `snowflake.ID` is never grouped. For later slices `msgfmt` also offers
    `Message.Placeholders` (names, kinds, cases: slice 4) and `Locale.WrapArgs` (the pseudo-locale's
    sentinels: slice 5).
  - **Matching drops one subtag at a time, with aliases** (§2): the tag, then each shorter tag
    (`de-CH-1996`, `de-CH`, `de`); `zh-CN` and `zh-SG` stand for `zh-Hans`, `zh-TW`, `zh-HK` and
    `zh-MO` for `zh-Hant`, `no` for `nb`. A script subtag is never dropped, so `zh-TW` doesn't fall
    back to a bare `zh`; extensions and private use are ignored. `Printer` takes the chain
    (`Printer(reader, server)`, then English), and renders by ID and English pattern
    (`Render(id, pattern, args)`) until `core.Msg` exists (slice 3). An empty translation outside
    English counts as missing.
  - **The `locales/` skeleton ships in slice 1**: the manifest with `en`, `embed.go`, and
    `en/common.json` with `common.quoted`, so the loader runs against the real files.
  - **For `i18n-check` (slice 4)**: flag an apostrophe that follows a letter and precedes `{`, `}`,
    `<` or `>` (or `#` in a plural). ICU reads it as the start of quoted text, so an elision such as
    French `l'{item}` swallows the placeholder; the fix is `''`.
- 2026-12-12, `i18n-gen`:
  - **`core.Msg` lands with the accessors** (§3, slice 2). Slices 2 and 3 are unordered, and the
    accessors return `core.Msg`, so slice 2 adds the type as §3 shapes it (`ID`, `Args`, `Pattern`)
    and nothing else; `English`, `Literal` and the `FieldError` move stay in slice 3. Slice 3's
    `core.json` gives accessors `MsgAboveZero`…, the names of today's `MsgID` constants, which it
    replaces (the generator refuses an accessor name its owner already declares).
  - **Names** (§3, §5): keys are checked against §5 (`[a-z][a-z0-9_]*` parts joined by dots), and
    placeholder names are `[a-z][a-z0-9_]*`, as `core`'s argument names. The accessor is `msg`
    (`Msg` for `core` and `common`) and the key's dot- and underscore-separated parts in CamelCase
    (`alert.title` → `msgAlertTitle`). Parameters are the placeholders in pattern order, camelCase,
    a Go keyword, `core` or `time` with a trailing `_`, adjacent ones of one type grouped. The doc
    comment is `// msgX: "<pattern>"`, Go-quoted. An owner of several namespaces gets one
    `messages_gen.go`.
  - **The generator refuses what wouldn't compile**: two keys or two placeholders giving one name,
    an accessor name or an imported package name (`core`, `time`) the owner already declares.
  - **Types are checked against kinds**: a plural or `number` placeholder takes `int` or `num`, a
    `select` `String`; a placeholder without a type, a declared one the pattern doesn't use, and an
    unknown type stop generation (§9's English checks, which slice 4 keeps for `i18n-check`).
  - **`Msg`, `Ref` and `Duration` are `core`'s only for now**: the printer doesn't render them until
    slices 3 and 7, so a feature catalog using them is refused; the restriction goes when they do.
  - **The unused scan runs in `i18ngen -check`**, part of `make generate-check` (§9), and in the
    pre-commit hook for any staged Go. Generating never fails on use, so a message and its first
    call can be added in either order. Exported accessors are looked for in the whole module (other
    packages are why they're exported), unexported ones in the owner. A use is an identifier that
    resolves to the accessor (per-file parser resolution: not a local, field, method or struct
    literal key of the same name), in files the host's default build context compiles, outside
    tests, generated files, `vendor/` and nested modules. A message code calls but the catalog
    lacks is the compiler's error; the scan doesn't repeat it.
  - **The web's catalogs wait for `i18n-web`** (§5, §6): `i18ngen` skips `web-*` namespaces until
    slice 8 adds the simple JSON, `messages.ts` and the TS half of the scan with the build that
    reads them.
  - **`Quoted` renders through `common.quoted` with the CLI's escaping** (§7, slice 1's amendment on
    arguments that need a catalog). The printer finds the outer message first; the `Quoted`
    argument is rendered from the locale that supplied it on down the chain (English when the
    outer message falls back to its pattern), so the quote marks match the sentence around them.
    The text is escaped as `core.ArgText` escapes it (`strconv.Quote` without its outer quotes)
    and put into that locale's `common.quoted`: English output is byte-identical to the CLI's
    (`"a\"b"`), and each locale picks its own quote marks. `core.ArgText` keeps `strconv.Quote`.
- 2026-12-12, `i18n-pseudo`:
  - **`en-XA` is `Catalog.Pseudo()`** (§10), a `Printer` outside the chain `Printer(tags...)` builds,
    so no tag selects it; `internal/i18n/i18ntest` (test-only) wraps it for module tests as
    `Pseudo(t)` (loaded once per process) and `NoEnglish(t, texts...)` over `i18n.Leftover`.
  - **Marks, not only sentinels.** Each message is wrapped in `⟦…⟧`; each argument value in
    `U+E000 … U+E001` (those marks inside a value become `U+FFFD`); a message passed as another's
    argument (`i18n.Rendered`: the printer passes a `Quoted` rendered through `common.quoted` as one,
    and slices 3 and 7 do the same for nested `core.Msg`s, `Ref`s and durations) in `U+E002 … U+E003`, so it is
    checked as a message, not skipped as an argument. `msgfmt.Locale.WrapArgs` passes the wrap the
    value as well as its text for this.
  - **What `Leftover` reports.** Outside any `⟦…⟧` (at the top and inside a nested message's marks)
    every run of text but white space, arguments and Discord markup: a literal, a missing message
    (the pseudo printer renders its ID or English pattern unmarked), a number or an emoji written by
    code. Inside `⟦…⟧`, each run of three or more ASCII letters outside the stays-English text.
    Not caught: English of one or two letters inside a message, anything inside an argument, a
    nested message passed as a plain string.
  - **The stays-English text inside a message is one pattern**, used by both the transform and the
    check: Discord markup (`<@…>`, `<@!…>`, `<@&…>`, `<#…>` and `<t:…>` over digits or an argument,
    `<t:…>` with its style letter, custom emoji, command mentions in Discord's name charset,
    `@everyone`, `@here`, URLs up to white space, `<`, `>`, `)` or `*`), code spans and blocks within
    one message, identifiers joined by `_` (`not_found`; not `_emphasis_`), and values starting
    with a digit (`1d12h`). Text is matched across a placeholder, so `<@{user}>` stays markup.
    Dotted words are prose (`e.g.`, `config.json` and `shared.locale` read alike): a key a message
    quotes goes in a code span or an argument.
  - **Markup must not span a plural's or select's boundary** (`` `code {n, plural, …}` ``): the
    transform sees each case on its own. `i18n.MarkupAcrossCases` finds it by rendering every case
    (`i18n.Variants`) in English and in `en-XA`; the shipped catalog is checked in the `i18n`
    tests, and `i18n-check` (slice 4) runs the same function.
  - **`msgfmt` gains `Message.MapText` and `Message.Surround`**, which map a message's literal text
    or add text around it and keep its placeholders, plurals, selects and `#`; the accenting lives
    in `i18n`. `testdata/leftover.json` holds the check's cases for the dashboard's check (slice 8)
    to share.
- 2026-12-12, `i18n-core-catalog`:
  - **`core.FieldError` is a key and a `Msg`, both unexported** (§3), not `{Field, ID, Args}`: the
    message carries its English pattern, so `Error()` renders without a catalog. `Field()` and
    `Msg()` read them; the `Err…` constructors build them, the message's `{field}` a `Ref` set to
    `KeyRef(key)`; `WithField(key)` is the only way to change the key and changes the subject with
    it (decoding, the start-up qualification), so the two never diverge. A group-level problem is
    `core.text` (`TextError`); `WithField` turns it into `core.field_text`. `Render`,
    `English(id)`, `EnglishCatalog`, `ArgText` and the `MsgID` constants go; the IDs are
    `core.<key>` and the accessors `MsgAboveZero`…, today's names.
  - **Every rendering is a sentence with the setting in it** (§3, §6): `Render(name, text)` with a
    `core.Namer`, which names a setting (`name(key, "")`) or one value of it (a choice, or a role or
    channel ID in decimal) as a `Msg` (a `Literal`, or a catalog message such as a label), more
    than one value joined by `core.list` (`{head}, {tail}`, applied per comma; a translation picks
    its separator). `Error()` is the CLI's and the logs' English (`count: must be above 0`),
    `English()` the same without the colon, `(*i18n.Printer).FieldError(e, name)` a locale's.
    The subjectless `Msg()` (`must be above 0`) goes: a predicate without its subject isn't a
    sentence in every language. The API's field `message` (422) and the health fields of an
    invalid group use the sentence: `webapi.FieldErrors(err, message)` takes the renderer, the
    health fields `English()` until `i18n-bot`. A subject of `""` is left out with the space beside
    it, wherever a locale puts it.
  - **`core.list` is `core`'s, not `common`'s** (§5): `core` builds the list (`Ref.Msg`) and can't
    import `internal/i18n`, which owns `common`, and a `Msg` placeholder is `core`'s only for now.
  - **A bound has one message per type**: an accessor's parameter has one type, so `at_least` and
    `between` take `int` and `at_least_duration` and `between_duration` a `Duration`, their
    descriptions naming each other. `ErrAtLeast` and `ErrBetween` stay generic over `core.Bound`.
  - **Numbers are localised now**: `too_long` is a plural (`{max, plural, one {# character} other
    {# characters}}`), `at_least` and `between` take `{n, number}`. English changes on purpose,
    and only there: `must be at most 1 characters` → `1 character`, and the grouped numbers
    `2000` → `2,000`, `10000` → `10,000`, `100000` → `100,000`, `1234567` → `1,234,567` in
    `too_long`, `at_least` and `between` (the goldens' changed lines, CLI, health and dashboard
    alike). A smaller number, a duration and every other message read as before.
  - **For `i18n-check` (slice 4)**: a translation may write a plain `int` or `num` placeholder of
    English as `number` or `plural`; only `select`s and the reverse keep English's kind.
  - **Placeholder type `ID` → `snowflake.ID`** (§3, §5), `core`'s only for now: a setting's role or
    channel, which an editor names through the `Namer`. It renders as a plain decimal in every
    locale. Accessor and parameter names write revive's initialisms as Go does (`not_id_or_null` →
    `MsgNotIDOrNull`, `user_id` → `userID`, `role_ids` → `roleIDs`), so the constants' names carry
    over, and `snowflake` is reserved like `core` and `time`.
  - **The printer** (§3): `Text(m core.Msg)` renders a message (a `Literal`, with ID `""`, as its
    text, never parsed); `Render(id, pattern, args)` stays beside it. A nested `core.Msg`, a `Ref`
    (as `Ref.Msg(nil)`) and a duration (`duration.Format`) render first and pass on as
    `Rendered`, as `i18n-pseudo` asks, until `i18n-bot` makes durations messages. `core.Quoted`'s
    escaping is `Quoted.Escaped`, used by `core`'s English and `common.quoted` alike.
    `settings.FormMessage` renders English through its own `Namer` (labels, choice labels, role and
    channel names) until `i18n-settings` moves it onto a printer.
  - **`core` imports `msgfmt`** (§3, Consequences), through `msgfmt.FormatEnglish`, and nothing of
    `x/text`; depguard `core-imports` allows the standard library, disgo, snowflake, `duration` and
    `msgfmt`.
- 2026-12-12, `d2a-settings-api`: the dashboard renders field errors per request before
  `i18n-settings`. **`i18n.AcceptLanguage(header)`** gives a header's tags by preference (`*`,
  `q=0` and malformed ones skipped), and `main` builds `Catalog.Printer(tags...)` per request: §6's
  `ForRequest` without the server locale, which waits for `shared.locale`. **`common.sentence`**
  (`{text}.`) and `Printer.Sentence` end a rendered field error as a sentence (trailing space
  trimmed; left as it is when it ends with `.`, `!`, `?`, `…` or their full-width forms), so the
  final period is the catalog's. `AcceptLanguage` reads the header entry by entry, so one
  malformed entry drops only itself.
- 2026-12-12, `d2a-settings-api`: **§6 is amended: message IDs are wire contract.** A field
  error's `code` in the envelope is its message's ID (`core.above_zero`), which the app may branch
  on. Renaming or removing an ID is a breaking change of the dashboard API, like renaming a code;
  rewording a message isn't. A message whose meaning changes gets a new ID.
- 2026-12-12, `bind-web`: the dashboard's `en-XA` check before slice 8 is a test helper,
  `web/src/test/pseudo.ts`, porting `Pseudo`'s transform and `Leftover` and running
  `testdata/leftover.json`; `i18n-web` (slice 8) replaces it with its catalogs' own.
- 2026-12-13, `i18n-settings` (Accepted 2026-12-13, through the design gate with changes):
  **slice 6 splits into 6a and 6b, with 6c for what neither covers**, and §3, §5 and §6 are
  amended where the slice found them short.
  - **Settings text is a `core.Msg` resolved from an English lookup** (§3, §5). `FieldInfo.Label`,
    `Help` and `Section`, `Choice.Label` and the group's title become `core.Msg{ID, Pattern}`:
    the ID derived by the DSL, the pattern the English catalog's. `Opts.Label`, `Opts.Help`,
    `Spec.Title` and `Choice.Label` go; `Opts.Section` names a section key. The pattern comes from
    `settings.English` (`func(id core.MsgID) (pattern string, ok bool)`), which
    `(*i18n.Catalog).English` implements. `settings.NewRegistry` takes it (23 places: the
    definition and 22 calls, tests included); `Describe` and `Register` resolve a spec's IDs
    through it and fail on any it lacks, through `CheckSpec`'s existence check
    (`CheckSpec(s, english)`), so a missing message stops the start and the CLI rather than
    showing an ID. Module tests call `CheckSpec(spec, i18ntest.English(t))` (new: the shipped
    English, loaded once per process). The CLI still prints `<group> (<title>)` byte for byte,
    through `Title().English()`.
  - **Before resolution**, a bare `Field.Info()` has its text zero (`core.Msg{}`: a field doesn't
    know its group, so it can't derive the IDs), so its `English()` is empty and it is fit only for
    keys, kinds and options.
    `settings.Fields(spec, english) ([]FieldInfo, error)` gives resolved `FieldInfo`s without a
    registry, for the module tests that read labels or choices through `Info()` (11 calls in
    `antispam`, `extrepos`, `github` and `modlog`).
  - **Load order and the CLI's failure mode.** `main` loads the catalog once, before
    `settings.NewRegistry`, and hands the same `*Catalog` to the dashboard; `settingsSection` no
    longer loads. The CLI loads inside `open`, so usage and `--help` need no catalog; a `Load`
    error exits 1 with `load message catalogs: <file>: <key>` before the database is reached.
    `Load` parses every shipped locale (1.5 ms for today's 30 KB English), so a broken
    translation file also stops the CLI; the shipped catalog is embedded and loaded by `i18n`'s
    tests and `i18n-check`.
  - **§3 amended**, the bullet *The CLI and logs* reads: "The CLI and logs use the English forms
    (`Msg.English()`, `FieldError.Error()`) and build no printer. The CLI loads the catalog for
    one purpose: the English patterns of settings text (`Catalog.English`), which have no
    accessors; logs never load it."
  - **IDs, completed** (§5): a section is `<group>.settings.section.<key>`; a record field is
    `<group>.settings.<key>.<item>.label`, `.help`, and `<group>.settings.<key>.<item>.<value>`
    for its choices. Field keys, item keys, section keys and choice values must be key parts
    (`[a-z][a-z0-9_]*`); item keys, section keys and choice values other than `label`, `help`
    and `section`; a field key other than `section`; a group not named `settings`. `CheckSpec`
    refuses each. Section keys `mode` and `exemptions` always resolve under
    `settings.settings.section.`. Every key and value shipped today fits (`ban`, `softban`,
    `apk`, `page`, `none`, `all`, `hide_nsfw`, `safe_only`, `on`, `off`, `trial`).
  - **Renames.** A derived ID changes with its key. Renaming a field key, item key or choice
    value is already a stored-data and API change needing a migration; the same change renames
    the messages in `en` and in every locale (§9's extra-key error forces it). Renaming a section
    key touches only messages. Settings label IDs aren't on the wire.
  - **The reverse test** (§3, §9) lives in `cmd/kei-kun`, the only package that sees
    `settingsList`: every `<ns>.settings.*` English message names a title, section, field, item
    field or choice of a spec in the list (`settings.MessageIDs(spec)`), and the `settings`
    namespace only `Shadow`'s and `ExemptRoles`' messages.
  - **`FormMessage` takes the printer** (§3): `FormMessage(p, fields, e, names)` replaces
    `FormMessage` and `FormMessageIn`; `settings.Printer` gains `Text(core.Msg) string`, and the
    namer gives the catalog messages of labels and choice labels instead of `Literal`s. Tests
    that want English pass `catalog.Printer()` (no tags: English).
  - **One envelope message per site, in its owner's namespace** (§6 amended). §6's "whose message
    is `webapi.<code>`" reads: "`webapi.<code>` is the default message of a code, used only by an
    error without wording of its own; an error with its own wording keeps it as a message of the
    package that writes it, so a code may come with several messages (`bad_request`: `Limit must
    be 1 to 100.`, `Unknown parameter: x.`)." `webapi.Error.Msg` becomes a `core.Msg` (zero: the
    code's default), rendered when the envelope is written. Every code in `webapi`'s code list
    has a `webapi.<code>` message (a test over the list). A code a feature owns (`query_short`,
    `range_too_long`, `unknown_setting`) has no default, so its `Error` must carry a `Msg`
    (`set_and_reset` is a message of `settingsapi` under `bad_request`, not a code); a test fails on a zero `Msg` with a code outside the list. `Error()` is
    `code: ` plus the English. Only `code` is wire contract; envelope message IDs may be renamed.
    `webapi`'s namespace is shared, so its accessors are exported like `core`'s and `common`'s
    (§3's accessor rule; `i18ngen`'s exported list gains `webapi`), and a feature reuses
    `webapi.MsgBadCursor`, `webapi.MsgBadParam(name)` and the like instead of repeating the
    wording. The sites, by each literal's start line (struct literals plus `mod`'s
    `badRequest`; slice 6's first count of 51 was a loose grep):

    | Package | Sites | Where | Wordings |
    |---|---|---|---|
    | `webapi` | 9 | `json.go` 49, 52, 55, 58 (`decodeMessage`: 4 wordings); `list.go` 35, 64, 91, 119, 139 | 11 |
    | `dashboard` | 22 | `lists.go` 158, 168, 172, 214; `members.go` 59; `mount.go` 110, 118, 190, 197; `ratelimit.go` 181, 191; `own.go` 172; `csrf.go` 55; `access.go` 215, 226; `sessions.go` 196, 210 (the 499, never written), 213; `middleware.go` 130; `mux.go` 52, 86, 110 | 16 |
    | `settingsapi` | 6 | `settingsapi.go` 131, 177, 179, 213, 220, 230 | 6 |
    | `mod` | 7 | `section.go` 75, 112, 234, and `badRequest` (334) from 276, 322, 329 | 6 |
    | `modlog` | 5 | `pages.go` 305, 337, 374, 426, 442 | 5 |

    49 sites, 48 written. `msgInternalWithRequest` is `writeText`'s only, so not counted. Most
    `dashboard`, `mod` and `modlog` wordings are generic (`Not found.`, `Invalid cursor.`,
    `Invalid parameter: {name}.`, `From must be before To.`, `At most {limit} values of
    {name}.`) and become `webapi` messages; the rest stay with their owner (`mod`'s
    `query_short`, `modlog`'s `range_too_long`, `settingsapi`'s `unknown_setting` and its
    `set_and_reset` message, sent as `bad_request`).
  - **`i18n.NewLocales(c)` now, the server locale later** (§3, §6): `NewLocales(c *Catalog)
    *Locales` with `ForRequest(r) *Printer` = `c.Printer(AcceptLanguage(r.Header.Get(
    "Accept-Language"))...)`, then English; it replaces `main`'s closure (`d2a-settings-api`'s
    amendment). Consumers declare their own interface (`ForRequest(*http.Request)` returning
    what they render with). `i18n-bot` (slice 7) changes it to `NewLocales(c, shared)`, puts
    `shared.locale` after the request's tags, and adds `ForInteraction` and `ForServer`.
  - **The slices**, in the order **6a, then 6b, then 7**; 6c after 6b, in any order with 7. Each
    branch is two commits: the first pins its goldens against today's code, the second changes
    the code and leaves them unchanged.
    - **6a `i18n-settings-text`**: the derived IDs and `Opts`/`Spec`/`Choice` changes above; the
      English settings messages of `shared` and `settings` (owner `internal/settings`, new files)
      and of `antispam`, `modlog`, `extrepos`, `github` (their files); `settings.English`,
      `Catalog.English`, `settings.Fields`, `i18ntest.English`; `CheckSpec`'s existence check,
      its name rules and the reverse test; `FormMessage` over the printer; `settingsapi`'s
      `GET /groups` rendering title, sections, labels, help and choice labels through the
      request's printer; the CLI's title through `English()`; the load order above. *Done*:
      goldens pinned in the branch's first commit, unchanged by the second:
      `internal/settings/testdata/messages.golden`, `internal/settingscli/testdata/problems.golden`,
      `cmd/kei-kun/testdata/qualify.golden`, and a new golden of every group's `GET /groups` body
      in English; an `en-XA` test of `GET /groups` and of a field error through settingsapi
      (`i18ntest.Pseudo`, `NoEnglish`); a failing fixture for a missing and for an unused
      settings message; a failing `CheckSpec` case per refused name; a `settingsCommand` test
      over a broken catalog FS (exit 1, the file named, no database connect); CI green. *Docs*:
      `development.md` (the settings section's example and the "English strings in the spec for
      now" paragraph), `architecture.md` (the settings spec, `i18n`'s `English`),
      `translating.md` if slice 4 has landed (the settings namespaces), and an ADR 0004
      amendment pointing here.
    - **6b `i18n-envelope`**: `webapi.Error.Msg` as a `core.Msg`, `locales/en/webapi.json` with
      the code defaults and the shared wordings, the owners' remaining wordings, `i18n.Locales`
      with `ForRequest`, and `WriteError` taking the request's printer (the dashboard's mux,
      mount, middleware and `own.go` get it through a consumer-side `ForRequest` interface).
      *Done*: goldens pinned in the branch's first commit, unchanged by the second: one table
      test per package that reaches each inventoried site, the golden's rows equal to the
      inventory (9, 22 less the unwritten 499, 6, 7, 5), each row the `code`, the English
      `message` and `Error()`; the code-default test and the zero-`Msg` test above; a `webapi`
      test rendering a field error and an envelope message in `en-XA`; the dashboard's tests
      inject a locale picker that returns `i18ntest.Pseudo` and check every envelope with
      `NoEnglish`, and a separate test shows `Accept-Language: en-XA` answers in English (the
      pseudo-locale is never selected by a tag); CI green. *Docs*: `dashboard.md` ("English for
      now" on the envelope), `architecture.md` (the `webapi` row and the envelope paragraph),
      `development.md` (adding an API error), and an ADR 0006 amendment pointing here.
    - **6c `i18n-dashboard-text`**: the dashboard's server text that isn't an envelope: the
      `writeText` pages (invalid path, not built, unknown host, the internal error with its
      request ID), the audit summaries of the dashboard's own rows (rendered when shown, per
      viewer, if stored as a code; stored text keeps its language per §1), the dashboard's
      health strings (details and fields, as `core.Health` becomes messages in slice 7), and
      `webapi.Section` titles (the navigation headings, `Title()` returning a `core.Msg`
      rendered per request). *Done*: the English of each unchanged (goldens pinned in the
      branch's first commit, unchanged by the second); `en-XA` tests over each with
      `NoEnglish`; CI green. *Docs*: `dashboard.md`, `architecture.md`, `development.md`.
  - **Conflicts with slice 7.** 6a: slice 7 adds `shared.locale` to `SharedSpec` and its
    messages to `shared.json`, which 6a creates; landing 6a first means slice 7 writes the field
    in the new DSL instead of an `Opts.Label` that 6a removes. `shared.locale`'s choices are
    manifest tags with literal endonym labels: slice 7 adds a literal choice (value any tag,
    label a `core.Literal`, no derived ID), exempt from the key-part rule. 6a leaves room for it
    by keeping the choice's label a `core.Msg`. 6b touches `mod` and `modlog` in their dashboard
    halves only: `mod/section.go` (the 7 sites) and `mod/messages.go` (the six envelope
    constants go, `query_short` moves to a new `locales/en/mod.json`), `modlog/pages.go` (the 5
    sites and their constants, `range_too_long` into the existing `modlog.json`). Slice 7 moves
    the member-facing rest of the same two packages onto the catalog and extends the same files,
    and extends `i18n.Locales`, which 6b creates; landing 6b first means slice 7 rebases over a
    handful of call sites and adds to `mod.json` and `Locales` rather than both creating them.
  - **Noted, not blocking.** `ForRequest` reads the first `Accept-Language` header line only
    (`Header.Get`), which is all a browser sends. Until slice 8 the SPA sends no header of its
    own, so the browser's language list picks the locale. The CLI's catalog load costs about
    1.5 ms per command.
- 2026-12-13, `i18n-check`:
  - **`make i18n-check` is `i18ngen -check`** (§9), and `make generate-check` ends with it, so CI's
    lint job runs it there; the pre-commit hook runs it when a catalog or any Go file outside
    `testdata/` is staged. Coverage goes to standard output, findings to standard error.
  - **The bot's loader comes first**: the check reads `locales/` with `i18n.Load`, and when that
    refuses the catalogs it reports only that, plus the apostrophe finding for a message that
    doesn't parse because of one (`l'# copie` in a plural quotes the rest of the case). English
    placeholders are checked by generation's function, which the check also runs on settings and
    `web-*` messages (no accessor, so generation doesn't read them). A locale directory the
    manifest doesn't list, a translation's namespace without an English file, an English
    `"@key"` member other than `description`, `placeholders`, `x-max`, `x-discord` and `example`
    (or for no message), and metadata in a translation (`"@key"`, `"@@x-owner"`) are findings.
  - **Kinds** (amending `i18n-core-catalog`'s note for slice 4): an `int` or `num` placeholder is
    one family across plain, `number` and `plural`, so a translation may use any of them for one
    English uses as any, except an English `plural` written plain, whose cases' words would be
    lost. A `select` stays a `select` and nothing else becomes one.
  - **Limits**: `x-discord` means Discord's 100 characters (`x-max` may lower it, not raise it), so
    an `x-discord` message with placeholders needs an `example` as one with `x-max` does. Example
    values are numbers for `int`, `num` and `ID`, strings otherwise; a `Quoted` one renders as the
    printer renders it, escaped (`Quoted.Escaped`) into `common.quoted` of the locale, a shorter
    tag (`pt-BR`, `pt`) or English. Length is in characters, as `discordfmt.Truncate` counts; a
    blank rendering is refused.
  - **Markup parity uses the pseudo-locale's pattern** (`i18n.Markup`, the markup and code of the
    stays-English text; an argument may carry its name between the marks, so `<@{user}>` and
    `<@{target}>` differ), and links end at any Unicode space as well (`\p{Z}`: French `!` after
    U+202F, `«` `»` with U+00A0, U+3000), in the pseudo-locale and its web port too (a `testdata/leftover.json` case). Trailing sentence punctuation
    isn't part of a link. Over the whole message the markup is English's set; case by case, each
    rendering's markup (`i18n.Variants` in each locale) equals that of some rendering of English,
    and each of English's that of some rendering of the translation, so a mention dropped from one
    plural case or an `@everyone` added to a case English keeps clean is found, while a language
    with more plural categories may repeat a case. Past `Variants`' 1,024 sets the rest isn't
    checked, which is reported.
  - **The apostrophe rule and the plural categories apply in every locale**, English included.
    `msgfmt` decides the apostrophe: one after a letter is reported when doubling it changes the
    parsed message (or whether, or how, it fails to parse). A locale's categories are those
    `x/text` gives over integers and one- and two-digit decimals.
- 2026-12-13, `i18n-envelope` (slice 6b), as built:
  - **`set_and_reset` is a message, not a code**: a key both set and reset is `400` `bad_request`
    with `settingsapi.set_and_reset` as its message, as before; the two places above are corrected.
  - **The dashboard's golden rows have no `Error()`**: most of its envelopes are written where
    they are built (the mux, mount, middleware) and never returned, so a test sees only the
    response; its golden pins each row's status and envelope, and `webapi`, `settingsapi`, `mod`
    and `modlog` pin `Error()` as well.
  - **Three counts are plurals**: `webapi.too_many_ids` (`{limit, plural, …}`),
    `modlog.range_too_long` and `mod.query_short` (`{days, plural, one {# day} other {# days}}`).
    English changes only at one, on purpose: `At most 1 values` → `At most 1 value`, `at most 1
    days` → `at most 1 day` (a one-day retention); the shipped limits (25, 30, 90) read as before.
  - **`Locales.ForRequest` returns `*i18n.Printer`**: Go has no covariant results, so a
    consumer's interface names `*i18n.Printer` (the dashboard's and `settingsapi`'s `locales`),
    and tests inject `i18ntest.Fixed`. `main` builds one `Locales` for the full dashboard and its
    settings section, and the setup host its own.
- 2026-12-13, `i18n-dashboard-text` (slice 6c), narrowed before it was built:
  - **6c covers two parts**: the `writeText` pages (all six wordings: not found and method not
    allowed, which reuse `webapi.not_found` and `webapi.method_not_allowed`, and invalid path,
    not built, unknown host and the internal error with its request ID, `dashboard.page_*`), and
    `webapi.Section` titles (`Provider.Title()` returns a `core.Msg`, each section's
    `section_title`, rendered per request in `/api/me`). Its goldens are
    `internal/dashboard/testdata/text.golden` and `cmd/kei-kun/testdata/sections.golden` (the
    features' titles: `dashboard` may not import `mod` or `modlog`).
  - **Audit summaries move to slice 7**: the dashboard's four (`Signed in`, `Sign-in refused`,
    `Signed out`, `Access revoked`) and `settingsapi`'s, built with `Sprintf` from five
    `settings …` formats (patch, no change, saved with its revision, no such group, bad request),
    the installed-revision suffix (`; installed revision %d (%s)`) and `normalised` for a save
    that changed no value in use, are stored rendered in `dashboard_audit.summary` (`TEXT`) and
    shown as stored. Slice 7 renders them once, at write time, with `ForServer`; storage is
    unchanged and stored text keeps its language (§1).
  - **The dashboard's health strings move to slice 7**, with `core.Health`'s change to
    messages: `Health(ctx)` has no request, so its text can't follow the viewer until `Detail` and
    `Field.Name` carry a `core.Msg`. Two things there compare or build text that will be
    translated: `redact` (`own.go`) and `/api/status`'s `permissions.FieldInvite` filter pick
    fields by `Field.Name`, so they need a key; and `Detail` is several problems joined with
    `; `, a sentence built from parts (§4), so it needs a list of messages.

- 2026-12-13, `i18n-bot` split (Accepted 2026-12-13, through the design gate with changes):
  **slice 7 splits into nine branches, 7a1 to 7g**, and
  settles what the slice list leaves open: which printer each Discord output uses, how health
  renders per viewer, durations, sizes and counts. It takes two pieces from 6c, which narrows to
  the `writeText` pages and the `webapi.Section` titles: the dashboard's health strings (to 7b)
  and the audit summaries (to 7g).
  - **Inventory** at `0f999c9`, by grep over non-test, non-generated Go, counted per site (a
    format with cases counts once per case): *literals* are user-facing strings still in code;
    *catalogued* are messages already in `locales/en` that the code renders with
    `core.Msg.English`; *health* is field names, details and fixed values a `core.Health` carries.

    | Package | Literals | Catalogued | Embeds | Replies | Posts, reasons | Health | Descriptions | Choices | Durations | Sizes |
    |---|---|---|---|---|---|---|---|---|---|---|
    | `host` | 8 | 0 | 0 | 2 (`Error. Logged.`, `Expired.`) | 0 | 2 fields, 4 details | 0 | 0 | 1 (`Running: … for N s`) | 0 |
    | `status` | 18 | 0 | 1 (title, 2 fields, a row per module) | 1 (`Not staff.`) | 0 | renders every row: 4 state words, 9 counter labels | 1 | 0 | 1 (ping, `Duration.String`) | 1 (`Queued size`, KiB/MiB) |
    | `modlog` | 45 | 6 (missed events) | 13 titles, 15 field names, 6 fixed values, 5 composed descriptions, 2 footers | 0 | every embed is a log post | 1 field, 1 detail | 0 | 0 | 0 | 1 (attachments, B/KB/MB) |
    | `antispam` | 30 | 6 (dropped actions) | 2 alert builders: 9 titles, 7 field names | 0 | 3 audit-log and case reasons, 4 error-line prefixes | 4 fields, `on`/`off`, 2 details | 0 | 0 | 3 (reason window, `Timeout`, detector detail) | 0 |
    | `cases` | 32 | 0 | case embed (8 field names, 7 values, 2 sources, 9 action labels, title); DM embed (10 titles, 2 footers) | 0 | the case embed's log post; DMs | 0 | 0 | 0 | 0 | 0 |
    | `mod` | 69 | 1 (6b) | `/history` (title, member line, case line, page footer); timeout DM's `Ends` | 22 formats and 15 constants (results, refusals, failures), 2 buttons | 2 audit-log reasons | 0 | 20 (11 commands, 9 options) | 0 | 9 (in 4 formats: 2 descriptions, 2 refusals) | 0 |
    | `extrepos` | 11 | 29 (posts, `/ext`) | posts, answers | `/ext` | posts | 8 literals | 3 | 0 | 3 (`next …`) | 0 |
    | `github` | 23 | 19 (refs, hints, search) | items, lists, hints | `/issue search`, `Posted privately.` | refs, hints | 14 literals | 6 | 3 (state) | 4 (`resets in`, `next` ×2, `ago`) | 0 |
    | `actionq` | 16 | 0 | 0 | 0 | 0 | 9 fields, 5 details, `no`/`until` | 0 | 0 | 2 (oldest action) | 1 (KiB/MiB) |
    | `logpost` | 7 | 0 | 0 | 0 | 0 | 5 fields, 2 details | 0 | 0 | 0 | 1 (B/KiB/MiB) |
    | `permissions`, `cmdsync`, `binding`, `settings` | 15 | 0 | 0 | 0 | 0 | 5 fields, 10 details (`invalid settings: …` with each problem) | 0 | 0 | 0 | 0 |
    | `dashboard` | 17 | 0 | 0 | 0 | 4 audit summaries | 3 fields, 8 details, 2 session values (`unknown`, `N+`) | 0 | 0 | 0 | 0 |
    | `settingsapi` | 8 | 0 | 0 | 0 | 6 audit-summary formats, 2 appended fragments | 0 | 0 | 0 | 0 | 0 |

    In all: 30 command and option descriptions (`status` 1, `mod` 20, `github` 6, `extrepos` 3)
    and 3 static choice names, all in `github`; 14 health producers in 13 files; durations
    rendered at 23 sites, plus `core`'s two duration messages (`at_least_duration`,
    `between_duration`); 4 size renderers in three styles (`status` and `actionq`: KiB under
    1 MiB, then MiB, one decimal; `logpost`: B under 1 KiB, then KiB and MiB; `modlog`: B, KB, MB
    over powers of 1024). Concatenated text the slices turn into one message each (§4):
    `cases`' title and DM title, `mod`'s result lines (action × DM outcome), its failure line
    (action × cause × DM sent), its `/history` title, `antispam`'s alert titles (rule × outcome),
    `modlog`'s audit titles, `settingsapi`'s `; installed revision …` suffix, and every health
    detail joined from problems.
  - **Who reads what** (§2, completed). `Locales` gives three printers, and every Discord output
    takes exactly one:

    | Output | Printer | Chain |
    |---|---|---|
    | Ephemeral reply, follow-up or edit; modal; autocomplete choices and their order; the host's error replies on an ephemeral or unsent response; a DM sent because of the recipient's own interaction (none today) | `ForInteraction(i)` | the interaction's locale, `shared.locale`, `en` |
    | Non-ephemeral reply (`show`); an edit, by component or by the host's error reply, of a message others see; channel, log and alert posts; every other DM (`/warn`'s and anti-spam's too, ADR 0008); Discord audit-log reasons, case reasons and dashboard audit summaries (rendered once, stored) | `ForServer()` | `shared.locale`, `en` |
    | Dashboard API responses (envelopes, settings text, `/api/status`) | `ForRequest(r)` | `Accept-Language`'s tags, `shared.locale`, `en` |
    | Command, option and choice descriptions | `Descriptions(m)`, at registration | each Discord locale whose catalog has the message itself; nothing else (Discord shows the English default) |
    | `kei-kun healthcheck`, the CLI, logs | `Msg.English()` | English |

    - *Visibility is the message's, not the command's*: a component on a public message (a
      hint's `Dismiss`, a public answer's buttons) renders the update in `ForServer`; on an
      ephemeral one, in `ForInteraction`. The host records whether a deferred response was
      ephemeral (its `ack` state gains the flag), so its error reply on a public deferral follows
      the server locale.
    - *Rendered when built*: a post is rendered by the module that builds it, at that moment;
      `logpost` queues rendered messages, so a `shared.locale` change applies to the next post
      built, not to posts already queued. `extrepos` renders at send (ADR 0010), which is the
      same rule. An edit re-renders: a case's post is edited through `logpost.Edit`
      (`cases/post.go` 93), whose `Update` builds the whole message again with the printer current
      at the edit, so a post may change language after `shared.locale` changes; reasons the bot
      wrote and stored keep theirs (§1). One value renders on two surfaces in two locales: the case embed is a log post
      (`ForServer`) and `/case`'s ephemeral answer (`ForInteraction`), so `cases.PostEmbeds`
      takes the printer.
    - *Fallback is per message* (§2): a message missing in the reader's locale shows in the
      server's, then in English. The pseudo-locale is never in a chain.
    - *Discord's codes are never stored or compared to the manifest*: `ForInteraction` maps
      `Interaction.Locale()` through `DiscordTag` (the 32-code table), then `Catalog.Match` (the
      table's tag, then shorter tags); a code outside the table (one Discord adds later) or a
      ping's empty locale matches nothing and the chain starts at the server locale.
      `shared.locale` holds a manifest tag (BCP 47, `pt-BR`); `Descriptions` goes the other way,
      from each Discord code through the same table to a catalog, so `es-ES` and `es-419` both
      get `es`, and `en-US` and `en-GB` get nothing (English is the default). Discord's
      `guild_locale` is not read (option B2).
  - **`shared.locale`** (§2; 6a's note on literal choices): `core.Shared.Locale string`, a
    manifest tag, default `en`. `settings.SharedSpec(locales []settings.LiteralChoice)` takes the
    manifest (`main` and the CLI map `Catalog.Locales()`; the CLI already loads the catalog in
    `open`), and the field is `settings.LiteralEnum`: each choice's value is a tag and its label a
    `core.Literal` endonym, shown as written in every locale; no derived ID, so the key-part rule
    and the reverse test skip it (`settings.MessageIDs` lists only the field's label and help).
    Removing a locale from the manifest ships only with the reset migration of §12, so a stored
    tag is always in the manifest; a test checks every manifest tag parses, matches itself, and
    has a non-empty endonym.
  - **Health is locale-free data, rendered at the edge** (§1, amended):

    ```go
    type Health struct {
    	State  State
    	Detail core.Msg // zero when OK; several problems are one list message
    	Shadow bool
    	Fields []Field
    }

    type Field struct {
    	Key   string   // stable, snake_case, for code that selects the field; "" when none does
    	Name  core.Msg // the label
    	Value core.Msg
    }
    ```

    `/status` renders it with `ForInteraction`, `/api/status` with `ForRequest`, `kei-kun
    healthcheck` with `English()`. The JSON shape gains one member, additively: `fields[].key`
    (the field's `Key`, `""` when it has none); `detail`, `fields[].name` and `.value` are
    rendered strings, `state` stays the code. Code that picks a field compares `Key`, never a
    rendered name. The keys, final: `invite` (`permissions.FieldInvite` becomes it; `permissions`'
    and `cmdsync`'s rows), `listen`, `web_dir` and `sessions` (the dashboard's, which `redact`
    drops by key) and `running` (the host's). Every other field's `Key` is `""`, `github`'s
    per-repository fields included; keys are unique per report among the non-empty ones. A new
    key comes only with the code that selects by it. Several problems are one message:
    `core.ProblemList(msgs...)` nests them in `core.problems` (`{head}; {tail}`, applied pairwise
    as `core.list` is), and a detail that joins with commas today uses `core.list`, so English
    stays byte-identical. An error's text is `core.Literal(err.Error())` (§1: details quoting an
    error stay as it reads), and so are names from outside the bot (a repository, a channel
    mention, a setting key); words around them are a message with the error or name as a
    `String` argument (`message cache: {error}`). A time in a health value (`actionq`'s `until
    2026-12-13T10:00:00Z`) stays RFC 3339 as a `String` argument until §12's `Time` argument.
    **Producers bound by count, edges by characters**: a producer bounds its detail and values by
    how many items it lists (`extrepos`' `bound`, `github`'s 10 repositories), never by
    characters; character truncation happens only where text is shown (`/status` cuts each row
    at 1,024). `github`'s composed detail becomes `core.list` over its problems (literals) plus
    the queue's message, and `maxDetail` and its two `Truncate`s go; `antispam` passes the
    queue's detail through as the `core.Msg` it is.
  - **Durations and sizes are printer arguments** (§7, completing the `i18n-core-catalog` and
    `i18n-gen` notes). `Duration`, `Size` (new, `core.Size`, bytes as `int64`) and `Msg`
    placeholders open to feature catalogs; `Ref` and `ID` stay `core`'s.
    - A `Duration` placeholder takes `"format"` (the ARB placeholder attribute) `value`, `narrow`
      or `long`; it is required, and any other value is an `i18n-check` finding. The printer reads
      it from the English metadata at `Load`.
      - *Value* is for a duration the reader types back: `duration.Format` (`1d12h`), the same in
        every locale and in `English()`. `core`'s `at_least_duration` and `between_duration`,
        `mod`'s two range refusals (`Duration: 1m to 28d.`, `Delete messages: …`) and its two
        option descriptions use it, so they read as today.
      - *Narrow* is for embed fields, health values and the ping:
        `common.duration.narrow.<unit>` (`{n, number} d`, `h`, `min`, `s`, `ms`).
      - *Long* is for reasons and sentences about what happened (`antispam`'s duplicate reason):
        `common.duration.long.<unit>` (`{n, plural, one {# day} other {# days}}`, and hour,
        minute, second, millisecond).

      Narrow and long show the two largest non-zero units, the rest truncated, joined by
      `common.duration.pair` (`{big} {small}`); under a second, whole milliseconds; zero is
      `0 s` or `0 seconds`. Callers keep their rounding (`Round(time.Minute)` and the like).
      English changes, only in narrow and long: `42ms` → `42 ms`, `1h0m0s` → `1 h`, `next 1h30m`
      → `next 1 h 30 min`, `within 10m` → `within 10 minutes`.
    - `Msg.English()` renders every duration as `duration.Format`, whatever its format: the CLI,
      logs and `healthcheck` speak value syntax. So the `en` printer and `English()` differ only
      in narrow and long durations.
    - Durations a member types back inside a message's own text stay as written (`/timeout`'s
      examples `10m, 1h, 1d`; digits-first, so the pseudo-locale's stays-English rule keeps them).
    - A `Size` renders through `common.size.<unit>` (`{n, number} B`, `KiB`, `MiB`, `GiB`): bytes
      under 1 KiB, then the largest unit at most one decimal (rounded to a tenth by the printer,
      `.0` dropped, so `2.0 KiB` → `2 KiB`). One rule for the four renderers: `modlog`'s `MB`
      and `KB` become `MiB` and `KiB` (the values were always binary), and `status`'s and
      `actionq`'s `0.5 KiB` for 512 bytes becomes `512 B`. `Msg.English()` renders a `core.Size`
      with `core`'s own English size renderer, the same rule with English's digits and units, so
      the `en` printer and `English()` agree on sizes.
  - **Counts** (§7): a plain count in a field or health value is `{n}` (plain decimal, as
    today); a count that drives words is a `plural`, whose `#` groups (`History: 1234 cases` →
    `1,234 cases`, as slice 3 accepted for `core`'s). Case numbers and IDs are `String` arguments
    (`Case 1042`).
  - **Concatenations become selects** (§4). An action's label appears in many sentences, each
    with its own `select` over the action (`warn`, `note`, `timeout`, `untimeout`, `kick`, `ban`,
    `tempban`, `unban`, `softban`, `other {{action}}` for one stored by a newer version), so a
    language can inflect it per sentence; no message takes the label as a nested `Msg`. Variants
    stay under `Variants`' 1,024 (the largest, `mod`'s failure line, has 6 × 5 × 2 = 60).
  - **Stays English**: the bulk-delete transcript file (name, timestamps, `attachment:` lines,
    the truncation line): it is an export in a fixed format, read as data, like CLI output.
  - **Operator-visible changes**, for the release notes: attachment sizes in mod-log posts read
    `MiB` and `KiB` where they read `MB` and `KB`; sizes drop a trailing `.0` and show bytes under
    1 KiB; narrow and long durations gain spaces and words (`42 ms`, `1 h 30 min`, `within 10
    minutes`); counts of 1,000 or more in a plural are grouped (`1,234 cases`); audit summaries
    are written in the server locale, and rows written before stay English; `/api/status` fields
    carry `key`.
  - **The slices**, nine. Each is two commits: the first pins goldens against today's code; the second
    changes the code and leaves them unchanged, except the lines its Done names. Every slice ends
    with `make fmt lint test-db` and CI green. `i18ntest` gains `Translated(t, tag, messages)`
    in 7a1: the shipped English plus a partial test locale, for the "follows the locale" tests.
    - **7a1 `i18n-bot-locale`**: `shared.locale` and `LiteralEnum`; `NewLocales(c, shared)` with
      `ForServer`, `ForInteraction`, `ForRequest` gaining the server locale after the request's
      tags, and `Descriptions`; `host`'s two replies through `ForInteraction`, or `ForServer` on a
      public deferral (the `ack` state's new flag); `i18ntest.Translated`; the three benchmarks
      behind the scale notes below (`Catalog.Printer` with a server tag, with a matched Discord
      code, and a plural render) committed in `internal/i18n`. *Done*: goldens of `host`'s replies
      per ack state pinned first, unchanged; an `en-XA` test of the host replies; `Translated`
      tests: an ephemeral reply in the interaction's locale, the same from an unmatched Discord
      code in the server locale, the host's error on a public deferral in the server locale, and
      a `ForServer` printer following a `shared.locale` change on the next call; the manifest
      test. *Docs*: `configuration.md` (`shared.locale`), `architecture.md` (`Locales`, which
      printer for which output), `development.md` (choosing a printer), `translating.md` (the
      endonym).
    - **7a2 `i18n-bot-formats`**: `Duration` formats, `Size` and `Msg` placeholders for feature
      catalogs in `i18ngen` and `i18n-check`; the `common` duration and size messages; the printer
      and `core`'s English rendering both; `core`'s two duration messages marked `value`;
      `/status`'s own text (title, `Up since`, `Gateway ping`, state words, counter labels, the
      ` · ` joins as `status.list`) through `ForInteraction`. *Done*: goldens pinned first:
      `/status`'s embed over fixed rows, `core`'s and `settings`' field-error goldens and the
      `GET /groups` golden; changed lines only for the ping and `Queued size`; an `en-XA` test of
      `/status` with rows whose health has no text (rows wait for 7b); the duration renderer per
      format, unit and boundary (999 ms, 59 s, 23 h 59 min) and locale; the size renderer per
      unit and boundary (1023 B, 1023.95 KiB) and locale; a test over every shipped message that
      the `en` printer and `English()` agree on all that have no narrow or long duration;
      `i18n-check` fixtures for a missing and an unknown `format` and a `Size` placeholder outside
      `int`. *Docs*: `development.md` (`Duration`, `Size`, `Msg` placeholders and `format`),
      `translating.md` (`common`'s duration and size messages), `commands.md` (`/status`),
      `operations.md` (`/status`'s units).
    - **7b `i18n-health`**: `core.Health` as above, its three edges, `core.ProblemList`, and every
      infrastructure producer's text as messages: `host` (its fields and the queue-full details),
      `actionq`, `logpost`, `permissions`, `cmdsync`, `binding`, `settings`' unavailable report
      (each problem's field error as the value), `dashboard` (`dashboard.go`'s health strings and
      `sessions.go`'s session values; the final keys above; `fields[].key` on the wire and its
      generated type). Feature modules' health
      (`antispam`, `modlog`, `extrepos`, `github`) is wrapped as `core.Literal` byte for byte here
      and becomes messages in their own slices, except `github`'s detail composition and
      `antispam`'s pass-through above, which land here with `maxDetail`'s removal. *Done*: goldens pinned first: `/status`'s embed,
      the `/api/status` body (admin and non-admin) and `healthcheck`'s output over a fixture with
      every producer's states; changed lines only for `actionq`'s and `logpost`'s durations and
      sizes; an `en-XA` test of `/status` and `/api/status` over the infrastructure producers
      with `NoEnglish` (the feature rows listed as pending, removed by their slices); a test that
      the non-empty keys are unique per report; the redaction and invite tests selecting by key; a
      `github` detail of more than 10 failing repositories bounded by count, and `/status`
      cutting a long row at 1,024. *Docs*:
      `architecture.md` (`core.Health`), `development.md` (reporting health), `operations.md`
      (health text per viewer, `healthcheck` in English), `dashboard.md` (`/api/status` in the
      viewer's locale).
    - **7c `i18n-modlog`**: every embed of `embeds.go` and `memberevents.go` (audit titles as one
      `select` over the kind; composed descriptions as one message each; `*(not cached)*` and the
      other fixed values), attachment sizes as `Size`, the missed-events notice on `ForServer`,
      its health as messages. *Done*: goldens of every embed in English pinned first; changed
      lines only for attachment sizes; `en-XA` tests per embed and for health; a log post
      following `shared.locale` (`Translated`); the transcript unchanged in a test locale.
      *Docs*: `logging.md`.
    - **7d `i18n-antispam`**: alert titles (rule × outcome selects), fields, error lines,
      Discord audit-log reasons and case reasons (`ForServer`, rendered once), the dropped-actions
      notice on `ForServer`, health as messages. ADR 0008's DM strings, if slice 4b has landed,
      stay English constants: ADR 0008 slice 8 moves them and renders them with `ForServer`
      (ADR 0008 §5's "i18n-bot renders them" reads "slice 8 renders them"). *Done*: goldens of
      both alerts per outcome, the reasons and health pinned first; changed lines only for the
      durations (`Timeout` and the detector detail narrow, the reason's window long); `en-XA` tests for alerts,
      reasons, the notice and health; an alert and a case reason in the server locale
      (`Translated`). *Docs*: `antispam.md`.
    - **7e1 `i18n-cases`**: `cases/messages.go` to the catalog (title and DM title as `select`s
      over the action, field names and values, sources, footers); `cases.PostEmbeds` taking the
      printer; DMs on `ForServer`; the post's edits re-rendered as above. *Done*: goldens of the
      case embed per action and state, each DM title and footer pinned first, unchanged; `en-XA`
      tests for the embed and DM; the case embed in a test locale and through the fallback chain;
      a post built in `en`, edited after `shared.locale` changes, re-rendered whole in the new
      locale while its stored reason stays as written. *Docs*: `cases.md`.
    - **7e2 `i18n-mod`**: `mod/messages.go`'s member-facing text, about 69 literals, to the
      catalog: replies and refusals on `ForInteraction` (the result, failure, soft-ban and history
      lines each one message; the failure line the 60-variant `select`), `/history`'s embed and
      buttons, the timeout DM's `Ends` on `ForServer`, audit-log reasons on `ForServer`, the two
      range refusals with `value` durations. Command and option descriptions stay for 7f.
      *Done*: goldens of every reply and refusal (per action, DM outcome and failure cause),
      `/history` and the audit reasons pinned first; changed lines only for plural counts of
      1,000 or more (durations unchanged); `en-XA` tests for replies and `/history`; `/case`
      answered in the interaction's locale while the same case's log post uses the server's.
      *Docs*: `commands.md`.
    - **7f `i18n-commands`**: descriptions and choice names of every command shipped then
      (`/status`, `mod`'s eleven, `/ext`, `/issue`) as messages with `x-discord`, built as
      `Description: m.English()` and `DescriptionLocalizations: locales.Descriptions(m)` (choices'
      `NameLocalizations` likewise); `mod`'s two duration descriptions with `value` durations.
      *Done*: a golden of the registered command JSON in English pinned first, unchanged; a test over the host's command list that every
      description and choice name has a localisation map from a `Translated` catalog, each entry
      within 100 characters; Discord's 8,000-character command total checked per locale in the
      same test. *Docs*: `commands.md`, `development.md` (adding a command), `translating.md`
      (`x-discord`).
    - **7g `i18n-audit`**: the dashboard's four audit summaries and `settingsapi`'s six formats
      (with the installed-revision suffix as a `select` inside one message, not appended) as
      messages, rendered at write time with `ForServer`; `dashboard_audit.summary` stays rendered
      `TEXT` (§1: stored text keeps its language), old rows stay English. *Done*: goldens of each
      summary pinned first, unchanged; `en-XA` tests per summary; a summary written in the server
      locale (`Translated`). *Docs*: `dashboard.md` (history: summaries in the server locale at
      the time).
    - **Order**: 7a1 first; 7a2 after 7a1; 7b after 7a2; 7c, 7d and 7e1 after 7b, in any order
      (7d and 7e1 meet only at `cases.New`'s reason, a rebase); 7e2 after 7e1; 7f after 7e2 (both
      edit `mod/messages.go`); 7g after 7a1, in any order with the rest. 6c (narrowed) in any
      order with all of them.
  - **`extrepos` and `github` stay in their own ADRs**: their text is already catalogued, so
    each is the one-line printer switch those ADRs planned plus their health. ADR 0010 slice 4
    (`extrepos-i18n`) and ADR 0011 slice 10 (`github-i18n`) wait on 7a1, 7a2 and 7b instead of
    "`i18n-bot`", convert their health from 7b's literals to messages, and leave command
    descriptions to 7f; on acceptance each ADR gets a pointer amendment.
  - **Scale and performance**, measured on `0f999c9` (Go benchmarks on the development host, an
    8-core Ryzen 7 5800XT; 7a1 commits the benchmarks): a printer is built per output, never cached. `Catalog.Printer` with
    the server's tag costs 0.6 µs and 7 allocations (300 B); with an interaction's Discord code
    matched first, 1.0 µs and 14 allocations (592 B). Rendering a plural message is 0.7 µs (505
    B), a `Quoted` argument 0.4 µs. A mod-log embed of about ten messages is then about 8 µs
    and 6 KB of short-lived garbage. A raid of 1,000 joins renders 1,000 join posts in about 8 ms of CPU and 6 MB of garbage, against the REST calls that pace them
    at seconds; anti-spam's alerts and reasons are fewer. `ForServer` reads `shared.locale`
    with one `Source.Current()` (an atomic load) per call. A cache of printers per chain would
    save under a microsecond per post and add state; it waits for a profile that shows printers.
    A message missing from every catalog would parse its English pattern per render, which
    can't ship: every accessor's message is in English (`i18ngen`) and a `Literal` isn't
    parsed.
  - **Memory**: the loaded catalog retains 122 KB for today's 267 English messages (about 450 B
    each; measured with `runtime.ReadMemStats` around `Load`). Slice 7 adds about 350 (the
    inventory less what is catalogued, plus `common`'s 14 duration and size messages), so English
    grows to about 270 KB, and each complete translation adds about as much: ten complete
    locales are under 3 MB against the 1,536 MiB limit. Printers and rendered strings are
    per output and garbage at once; `Translated` and the pseudo-locale are test-only. The
    duration-format table read at `Load` is one small map entry per `Duration` placeholder.
    Command registration sends each of the 33 descriptions and choice names in up to 30 more
    languages (Discord's 32 codes less the two English ones): at most 33 × 30 × 100 characters,
    about 99 KB per sync, once per `GUILD_CREATE`.
- 2026-12-13, `i18n-bot-locale` (slice 7a1), as built:
  - **The host takes `Config.Locales`**, a consumer-side interface (`ForInteraction`, `ForServer`);
    a guild host's `Start` fails without it, the setup host needs none. The acknowledgement state's
    flag is a state of its own, `ackDeferredPublic` (a deferred create without the ephemeral flag),
    whose error reply renders with `ForServer`. `host.error` and `host.expired` are
    `locales/en/host.json`.
  - **`shared.locale`** is the last field of `shared`, in its own section `language`, admin-only
    like the log channels; `settings.DefaultShared()` gives the defaults the spec and the seed share.
    `Locales` reads the server locale with `language.Make`, so `""` (the stand-in for an invalid
    `shared`, and the setup host's) matches nothing and the chain goes on to English. A
    `LiteralEnum` is refused inside a records field.
  - **A stored tag no longer shipped doesn't invalidate `shared`** (a locale dropped from the
    manifest, or a rollback to a build without it): the field is a `LiteralEnum` with
    `Opts.StaleAsDefault`, so the running bot reads it as English, `Register` logs one warning
    with the stored value, and modlog, antispam and mod stay up. The document keeps the tag
    through writes of other fields, so a build that ships it again uses it; a write or `Check`
    that sets `locale` must name a shipped tag (the dashboard's PATCH answers 422, `ParseText`
    refuses it in the CLI). A seed is checked strictly. `TestShippedManifest` checks every
    manifest tag against `SharedSpec`.
  - **`i18ntest.Fixed` gains `ForInteraction` and `ForServer`**, so module tests inject one helper
    for every picker; `Translated` lists the test locale last with its tag as its name.
  - **The benchmarks** (`BenchmarkPrinterServer`, `BenchmarkPrinterInteraction`,
    `BenchmarkRenderPlural` in `internal/i18n`) run through `Locales` over the package's test
    catalog (four locales) and measure 0.76 µs and 11 allocations (544 B) for `ForServer`, 1.8 µs and
    24 allocations (1,144 B) for `ForInteraction` with a matched Discord code and a two-tag chain
    (`de`, then `pt-BR`), and 0.66 µs (472 B) for a plural; `language.Make` of the server tag is
    0.28 µs of `ForServer`. A raid's 1,000 posts stay around 1 ms of printer building.
- 2026-12-13, `i18n-audit` (slice 7g), as built:
  - **Each section renders its own summaries** with `ForServer` and hands the text to
    `webapi.SetAuditSummary`, whose `string` contract (ADR 0006) is unchanged; the dashboard's and
    `settingsapi`'s consumer-side `locales` interfaces gain `ForServer`. The dashboard's four are
    `dashboard.audit_*`; an access revocation renders the same message at both sites, the row it
    writes itself and the change's row.
  - **`settingsapi`'s six formats are five messages**: `audit_patch` holds the installed-revision
    suffix as `{installed, select, yes {…} other {}}`, and `audit_saved` holds `normalised` as a
    `select` in place of the keys (it replaced them, it was never appended). The no-such-group
    name is a `Quoted` argument, so it renders through `common.quoted`, escaped as `%q` was. The
    keys stay one `String` argument joined with `, ` (setting keys, value syntax, §1); revisions
    are plain `{revision}`, never grouped.
- 2026-12-13, `i18n-bot-formats` (slice 7a2), as built:
  - **The goldens pinned first** are `internal/status/testdata/embed.golden` (the embed over fixed
    rows, then the ping at each unit's boundary) and `internal/core/testdata/fielderrors.golden`
    (every constructor and the duration bounds per unit: `Error`, `English` and the shipped `en`
    printer). `settings`' field-error golden and the `GET /groups` golden were already pinned on
    `main` and stay unchanged; so does core's, `core`'s two duration messages being `value`.
  - **The units** live where both renderers reach them: `duration.Parts` (the two largest
    non-zero units of `Days` to `Seconds`, truncated, or whole `Milliseconds` alone under a
    second) and `core.Size.Scaled` (the unit and the value rounded to a tenth, moving up when the
    tenth rounds to 1,024). "Two largest non-zero" is literal: 1 d 0 h 5 min reads `1 d 5 min`;
    1 h 5 ms reads `1 h` and 12 s 345 ms `12 s`, so the ping at 1.5 s reads `1 s` (the caller
    rounds it to the millisecond, nothing more). A duration under a millisecond, and a negative
    one, reads as zero (`0 s`). `core.Size.String` is its English, so fmt prints a size as English
    writes it.
  - **`common`'s messages** are fifteen, not fourteen: `duration.narrow.<unit>` and
    `duration.long.<unit>` over `day`, `hour`, `minute`, `second`, `millisecond`,
    `duration.pair`, and `size.byte`, `size.kib`, `size.mib`, `size.gib` (`n` a `num`). `{n,
    number}` groups, so a size reads `1,023 B` and `1,023.9 KiB` in English, in every locale's
    digits where it has the unit's message.
  - **Formats are read leniently at `Load`** (only `narrow` and `long` are kept; a missing or
    unknown format renders as `value`): `i18n-check` is the gate, reporting a `Duration` without
    a format, an unknown one, and a `format` on any other type. A duration inside a message
    renders from the locale that supplied the message on, as a nested `Msg` does, so a message
    that falls back to English has English units.
  - **"A `Size` placeholder outside `int`"** is read as a `Size` used anywhere but a plain
    placeholder: `{size, number}` and a plural over it are refused (as for every non-number
    type), and an `example` value for a `Size` must be an integer of bytes. The limit check
    renders it explicitly with `core.Size.English`, so limits are measured with English's unit
    text and digits, the same as `Duration` examples. The fixtures cover all three. `web-*`
    messages take no `Duration`, `Size` or `Msg`: the dashboard formats its own with `Intl`.
  - **`/status`'s text**: the title, the two field names, the ping (`status.ping`, `{ping}`
    narrow, so the value is a message of its own), the state as one `select` over
    `core.State.String()`, each counter as one message with its count (`Handled: {n}`, `Queued
    size: {size}`) rather than a label joined to a value, and `status.list` applied pairwise.
    The refusal `Not staff.` (`status.not_staff`) moves too, being `/status`'s own reply. The
    health detail and fields stay the module's strings until 7b, but their joins are messages
    already (`status.state_detail`, `{state}: {detail}`; `status.field`, `{name}: {value}`), so 7b
    only changes those arguments' types. `status.New` takes the picker and `status.Embed` the
    printer.
  - **The format names** (`value`, `narrow`, `long`) are `i18n.DurationFormats`, which
    `i18n-check` reads too, so the loader and the gate can't drift apart.
  - **Long durations are free-standing `common` messages**, so a locale with case can't decline
    them per sentence; when 7c or 7d need that, a message may carry its own `select` over the
    unit instead.
- 2026-12-22, `overview-design`, Accepted: the `Health` and `Field` shapes above (`Detail Msg`,
  `Field{Key, Name, Value Msg}`, `core.ProblemList`) are replaced by [ADR 0003](0003-module-architecture.md)'s typed
  health of the same date, whose labels and texts are `core.Msg` and whose values the edge formats.
- 2026-12-24, `language`: a field error puts the setting before a colon in every rendering (`Keep messages for: must be above
  0.`), so no label has to fit into a sentence. `FieldError.English()` goes: it is `Error()` now. The words of all texts are in
  [translating.md](../translating.md#words), kept by `TestRetiredWords`.
