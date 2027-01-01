# Translating

The bot's replies, posts and dashboard text come from message catalogs
([ADR 0007](adr/0007-internationalisation.md)). English, in `locales/en/`, is the source; a
translation is one file per namespace in `locales/<tag>/`, holding only messages. Logs, the CLI and
the docs are English only.

## A translation

1. Copy `locales/en/<namespace>.json` to `locales/<tag>/<namespace>.json`. The tag is BCP 47:
   `de`, `fr`, `pt-BR`, `zh-Hans`. A new language also gets an entry in `locales/locales.json`,
   with its name in its own language (its endonym): `{ "tag": "de", "name": "Deutsch" }`. The
   name is the language's label in the server language setting (`shared.locale`), shown as
   written in every language, so it is never translated.
2. Translate the values; keep the keys.
3. Drop the metadata: every `"@key"` object and `"@@x-owner"`. `"@@locale"` becomes the tag.
4. Run `make i18n-check` (Go only, no Node), fix what it reports, and send the change.

```json
{
  "@@locale": "de",
  "dup_title": "Doppelter Spam: {copies, plural, one {# Kopie} other {# Kopien}}"
}
```

A message left out, or left as `""`, shows in English (or the server's language) until it is
translated; `make i18n-check` lists them as coverage, not as errors:

```
i18ngen: coverage: de/antispam.json: 8 of 12 translated; missing: alert.title, nested, …
```

The English file's `description` says where each message appears and what its placeholders hold;
`x-max` is the most characters the slot takes (a Discord embed title, a command description).

Keys under `settings.` are the dashboard's settings form: a group's title
(`settings.title`), its section headings (`settings.section.<section>`), each setting's label and
help (`settings.<key>.label`, `.help`) and its choices' labels (`settings.<key>.<value>`). They sit in
the module's file (`antispam.json`); `shared.json` holds the shared group's. Translate them like any other message; the
keys follow the setting keys, so keep them as they are.

## Durations and sizes

`common.json` holds the units every duration and size in prose is built from, so a language
writes them once:

- `duration.narrow.<unit>` (`day`, `hour`, `minute`, `second`, `millisecond`): the abbreviated
  form for embed fields, health values and the gateway ping, `{n, number} min` in English.
- `duration.long.<unit>`: the words for sentences and reasons, a plural (`{n, plural, one {#
  minute} other {# minutes}}`).
- `duration.pair`: two units, the larger first (`{big} {small}`: `1 h 30 min`, `1 hour 30
  minutes`). A duration shows at most two units, the rest dropped; under a second, milliseconds.
- `size.byte`, `size.kib`, `size.mib`, `size.gib`: an amount of data in binary units (`{n,
  number} KiB`), `n` with at most one decimal.

A message's placeholder holding a duration or a size renders through these; translate the message
around it as usual. A duration a member types back (`Duration: 1m to 28d.`, `1d12h` in a settings
error) stays in that syntax in every language: its English description says so.

## Register

As terse as English, in the language's own conventions for sentences and labels: replies to
members are sentences; titles, labels and fields aren't; status lines are `Label: value`.

The messages a member reads while filing an issue (their descriptions start with *Discord, filing an issue*, *Discord, /issue new* or *Discord, /issue
mine*) are the exception: friendly whole sentences in everyday words, as one would tell a friend what to press, for somebody who reads little and
doesn't know GitHub. Keep the capitals of `NOT sent`, or another strong emphasis, and name the buttons as they are translated.

## Words

One idea has one word, in the bot and on the dashboard, in English and in a translation. A new idea gets a row here.

| Word | Means | Not |
|---|---|---|
| Feature | what can be Off, Shadow or On | module (code, the CLI and logs keep it) |
| Service | a part of the bot nobody switches | module |
| Shadow | only logged, not done | trial, silent, shadow mode |
| Permission | what a group or role may do in the bot; Discord's own is a *Discord permission* | capability, grant, scope |
| Group | a set of roles | role group |
| Exception | members a feature treats differently, labelled *No … for* | scope, exempt |
| Ignored | channels, labels or names a feature skips; never members | left out |
| Protected | a setting only some may change; never a member | |
| Changed from default | a permission or exception set by hand | override |
| Issue links | the answer to `#123` | references |
| Issue hints | open issues pointed out under a question | support hints |
| Fix notices | posts that a fix is out | fixed replies |
| Extension list | the repositories extensions are read from | |
| Prefix command | `!rules` | prefix call |
| Text | the written part of a tag, sticky or issue | body |
| Cooldown | time before the same thing happens again; a sticky's *Quiet time* is a silent channel | wait |
| Member | who is or was in the server; *user* only for who may never have joined | person |
| Mod log | the channel for mod actions; *audit log* is Discord's, *Audit* the dashboard's | mod actions |
| Cases from Discord | cases for actions done without the bot | native cases |
| Sync | bringing roles or issues up to date; the first time is *First read* | resync, backfill |
| Preview | what would happen | dry run (the CLI keeps it) |
| Post here | puts a private answer in the channel | public, show |

- A label is one to three words and makes sense alone.
- Say what happens to members, not how: *No XP for*, not *XP exempt*.
- Keys, IDs and stored values are never a label.
- American spelling: color, canceled, organization.

`TestRetiredWords` (`internal/i18n`) fails when an English text or a dashboard string uses a retired word; texts in code aren't checked.

## Other words for the search

A message whose ID ends in `.search` or `_search` holds other words people use for a setting, a feature or a list, separated by
commas: the dashboard's search finds it by them, nobody sees them. Don't translate them: write what people call it in your
language, the replaced words of [Words](#words) included, and leave out what the label says already. A search finds a word by its
start, so write the longest form: "warnings" is found by warn, warning and warnings, "warn" only by warn. The same goes for the dashboard's `search.words.*` strings; its
`search.words.small` are the words a question has and a label doesn't.

## Message format

Messages are ICU MessageFormat (a subset, ADR 0007 §4).

- **Placeholders** `{name}` stay as they are, names untranslated; they may move. Each of English's
  placeholders appears in the translation, and no other. A number may be written plain (`{n}`),
  as `{n, number}` or as a plural, whichever English uses, except that an English plural stays a
  plural.
- **Plurals** `{n, plural, one {…} other {…}}`: use the language's own categories (`zero`, `one`,
  `two`, `few`, `many`, `other`, as CLDR gives them; `other` is required) and exact cases such as
  `=0`. `#` is the number. A category the language doesn't have is an error.
- **Selects** `{x, select, ban {…} other {…}}`: translate each case's text, keep its keys, and keep
  every case English has.
- **Apostrophes**: `don't` and `l'alerte` need nothing. Before `{`, `}`, `<`, `>` (or `#` in a
  plural) an apostrophe starts quoted text, so an elision there is written twice: `l''{item}`.
  Quoting is also how a message shows a brace: `'{'key'}'` renders `{key}`.
- **Discord markup stays as English has it**: mentions (`<@{user}>`, `<#…>`), timestamps (`<t:…>`),
  `@everyone`, `@here`, code spans (`` `/ban` ``) and links, in every plural or select case where
  English has them. A translation can't add, drop or change one. A link runs to the next space, `<`,
  `>`, `)` or `*`, so text joined to it (`https://example.com/a,weiter`) becomes part of the link:
  leave a space after it, or write it as `<https://example.com/a>`.
