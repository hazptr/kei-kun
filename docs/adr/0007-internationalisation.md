# 0007. Internationalisation

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

## Context

kei-kun is self-hosted by any server, and many of them don't speak English. Its text reaches members in Discord, staff in
the dashboard, and whoever runs the process in logs and the CLI. A translator should need no Go and no Node, and a partly
translated language should be usable from its first message.

`golang.org/x/text` is a dependency anyway. Its data is CLDR 32: plural rules, language tags and number formatting, but no
units, durations or dates, and no ICU MessageFormat.

Out of scope: translating the docs and user content.

## Options

| Question | Chosen | Rejected |
|---|---|---|
| What is translated | What members and staff read | *Everything*: logs can't be searched and CLI output isn't stable. *Replies only*: staff keep an English log and dashboard |
| Server's language | A setting | *Discord's preferred locale*: only Community servers can change it. *An environment variable*: takes a restart |
| Language in Discord | By who sees the message | *The server's everywhere*: ignores the reader. *The member's last known*: data about members, stale when used |
| Server text on the dashboard | The server renders it | *The browser, from IDs*: every Go message in the web bundle, and two renderers that must agree |
| Format | ICU MessageFormat 1 | *printf*: no `select`, plurals in Go. *MessageFormat 2*: young implementations |
| Go renderer | Our own subset over `x/text` | See below |
| Files | One directory, a file per namespace and language | *By package*: translators hunt. *One per language*: merge conflicts, no owner |

Renderers rejected: `go-i18n` isn't ICU and has no `select`; `messageformat-go` is pre-1.0, brings a second CLDR data set and
renders a missing argument as empty; `gotnospirit/messageformat` is unmaintained.

## Decision

### 1. What is translated

| Translated | Stays English |
|---|---|
| Replies, modals, choices, controls, posts, `/status` | Logs, `kei-kun settings` and the other CLI output, docs |
| Reasons the bot writes into Discord's audit log and into cases | Command and option names, setting keys, codes, IDs |
| Descriptions of commands and options, names of choices | Value syntax (`1d12h`), an error quoted from Go |
| Everything the server sends the dashboard to show | The transcript of a bulk delete: an export, read as data |

- **User content is never translated**: tags, replies, names, reasons a moderator types. It enters a message as an argument.
- **Stored text keeps the language it was written in**, the server's at the time: case reasons, audit summaries. Changing
  the language doesn't rewrite history.

### 2. Which language

- **Tags are BCP 47.** `en` is the source and always complete. `locales/locales.json` lists the shipped languages with their
  native names, which are the labels of the choices in every language.
- **The server's language** is the setting `shared.locale`, default `en`, read per use. A stored tag that isn't shipped reads
  as English with a warning, so removing a language never takes the shared settings down.
- **In Discord, visibility decides.** What only the caller sees (private replies, modals, autocomplete) follows the
  interaction's locale, as does a DM the member's own interaction caused. What others see, and any other DM, is in the
  server's: a bot can't learn a member's language outside an interaction. The message's visibility counts, not the command's.
- **In the dashboard** the server follows the request's `Accept-Language`, then the server's language (§6).
- **Matching** goes through a hand-written table from Discord's locales to tags, then drops subtags (`de-AT` to `de`), but
  never a script: `zh-TW` means `zh-Hant` and doesn't fall back to `zh`. No fuzzy matcher: a table can be reviewed.
- **Fallback is per message**: the reader's language, the server's, English. Mixing them is intended. Everything inside a
  message (units, quotes, nested messages) is in the language that supplied it.
- A printer is built for each output and never cached: that is cheap, and a cache would have to follow the setting.

### 3. Messages in Go

- **`internal/msgfmt`** parses and renders the format and imports only `x/text`. `core` calls it for the English form, so an
  error renders without a catalog or state. **`internal/i18n`** loads the catalogs and picks the language, so modules don't.
- **`core.Msg`** is an ID, named arguments and the English pattern. `core.Literal` is text that is the same everywhere.
- **Code names a message through a generated accessor** (`cmd/i18ngen`): its doc comment is the English text and its
  parameters are the placeholders, so a missing message or a wrong argument doesn't compile. A feature's are unexported: no
  feature uses another's messages.
- **A placeholder's declared type is its Go type.** So a rule that applies to numbers and to durations is two messages.
  Only `core`'s messages take a setting or a Discord ID as an argument, as the place that shows them has to name it.
- **Settings text has no accessors**: its IDs follow from the group and the key (§5) and are checked against the English
  catalog at start.
- **`core.FieldError`** carries a `Msg`. The setting's name comes before a colon in every rendering, never inside the
  sentence, so no language has to inflect a label.
- **Logs and the CLI use the English form** (`Msg.English`, `Error()`).

### 4. The format

A subset of ICU MessageFormat 1, with the rules FormatJS has when it ignores tags:

- `{name}`, `{n, number}`, `{n, plural, …}` with `=N` and `#`, `{x, select, …}`; `other` is required.
- **`<` and `>` are text**, so Discord's markup (`<t:123:R>`, `<@1>`) needs no escaping.
- `''` is an apostrophe. A single one starts quoted text only before `{`, `}`, `<` or `>`, and before `#` in a plural. So
  `don't` is fine, but an elision such as `l'{item}` would swallow the placeholder: the checks ask for `''`.
- **Dates and times are never formatted in a message** (§7).
- Not supported until a message needs them: `selectordinal`, `offset`, number and date styles, tags.
- **Grammar stays inside one message**: a `select` over the action, not a title built from parts. `Label: value` is fine.
- **Plurals and numbers follow `x/text`'s CLDR 32.** Newer data gives French, Spanish, Portuguese and Italian a `many` form;
  the checks accept it, and the bot renders `other`.

### 5. Catalog files

- `locales/<tag>/<namespace>.json`, embedded in the binary. English adds `@key` metadata: a description for the translator,
  the placeholders' types, the slot's length limit, an example. The shape is ARB's so that its tools read it, but keys have
  dots and the types are ours. A translation holds messages only.
- **An ID is `<namespace>.<key>`**, the key made of `[a-z][a-z0-9_]*` parts joined by dots. It names the slot, not the text.
- **A setting's IDs are derived**: `<group>.settings.<key>.label` and `.help`, and `<group>.settings.<key>.<value>` for a
  choice. `label`, `help` and `section` are therefore reserved in keys that become part of an ID.
- **A rewording keeps the ID; a new meaning takes a new one**, so that translations fall back to English until redone.

How to add a message is in [development.md](../development.md#messages), how to translate in
[translating.md](../translating.md).

### 6. The dashboard

- **The server renders all of its own text** in the request's language: titles, labels, help, health, errors.
- **An error carries `code` and `message`.** Only `code` is a contract; `message` is shown as it is and may be reworded. For
  the envelope the code's default message is `webapi.<code>`, an ID no client sees. For a field the code is the message's
  whole ID (`core.above_zero`), so those IDs are part of the contract. No arguments go over the wire.
- **Data stays data**: times and numbers go out as such, and the app formats them.
- **The app's own text is English**, in `web/src/app/strings.ts`, with the same placeholder syntax. Namespaces starting with
  `web-` are reserved for it.

### 7. Numbers, durations, sizes, times

- **Times are Discord's markup** (`<t:…:R>`): each reader's client shows its own language and time zone.
- **Numbers** get the language's digits and grouping. IDs, case numbers and versions are strings, so they are never grouped.
- **Durations** have three formats: `value`, the syntax a setting takes (`1d12h`), for what the reader types back and never
  translated; `narrow` for fields; `long` for prose. The last two show the two largest units. `x/text` has no units, so they
  are messages in `common`, as are sizes and quotes.
- The English form always writes a duration as a value: logs and the CLI stay stable.

### 8. Slash commands

Names of commands and options are never localised: they are the router's paths, and what docs and staff quote. Descriptions
and the names of choices are, at registration, for each Discord locale whose catalog has the message itself. Discord shows
English to everyone else.

### 9. Checks

`make i18n-check` needs only Go and runs in CI and the pre-commit hook.

- **English is complete**: every message parses, is described, declares exactly the placeholders it uses, and is used.
- **A translation has nothing extra**: the same placeholders and `select` cases, and plural forms the language has. A missing
  message is coverage, not an error, or a language couldn't ship before it is finished.
- **Its markup equals English's** (mentions, links, code), so a translation can't add a ping or a link.
- **Lengths** are checked where they can be known: messages without arguments or with an example. Truncating when the text is
  sent stays the real guard.

### 10. The pseudo-locale

`en-XA` is made from English in memory: accented letters, `⟦…⟧` around each message, marks around each argument. No tag
selects it, so nobody is ever shown it. Tests render a module's output in it and fail on plain English left over, which is a
literal that bypassed the catalog. The marks are what lets user content and stored text pass.
Each case of a plural or `select` is changed on its own, so markup in English mustn't cross a case's edge.

## Consequences

- User-facing text is a catalog message, never a literal in code. Not there yet, and English in every
  language: log posts, case posts, the titles of moderation DMs, anti-spam's alerts, and the answers and posts about GitHub
  issues and extensions.
- English is the only language shipped; a language ships when a translator brings one.
- The parser is ours to keep right; a fuzz test helps.
- Translating the app's own text needs an ICU library in the browser, `react-intl` being the one approved. Its plural rules
  are the browser's, newer than the bot's.
- Right-to-left layout isn't handled.
