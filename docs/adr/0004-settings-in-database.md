# 0004. Settings in the database

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

## Context

What a server configures (channels, roles, limits, texts) has to be changed on the dashboard while the bot runs, with a
history and without a file on the host. The dashboard also needs to build a form for each group without code of its own, and
the same settings must be reachable when the dashboard is down.

How the pieces work is in [architecture.md](../architecture.md#settings); every setting is in
[configuration.md](../configuration.md).

## Options

- **Storage**: with a typed column for each setting, every new one is a migration. With a row for each value, nothing holds
  the values together that a rule compares. Chosen: one JSON document per group.
- **Describing the fields**: struct tags fail at run time and let Go's names into the database. A codec per module is the
  same code again and again. Chosen: an explicit list of fields with typed accessors.
- **How a module learns of a change**: a subscription for consumers that don't exist. Chosen: it reads the value at each use.
- **The environment**: as an override it is a second source of truth, and an edit on the dashboard is undone by a file.
  Chosen: the database only.
- **Changes from another process**: notifications between processes need reconnects and a resync, for a second live writer
  that doesn't exist. Chosen: they apply at the next start.

## Decision

### 1. What a setting is

One value of a fixed shape for each server: a channel, a list of roles, a switch, a limit, a text. It may also be a bounded
list of records that is read and written as a whole ([ADR 0008](0008-antispam-actions-and-escalation.md) §4). What staff add
and edit one at a time, or what has no bound, such as tags and auto responses, is feature data with its own table and page.

### 2. Packages

`internal/settings` has the field list, the codec, the live values and the store, and imports no feature. Each feature
declares its group's `Spec` beside its settings. A module may own a second group for a part of itself: while that one is
invalid only that part is off (`filing` in `github`).

### 3. Storage

- One row per server and group: the document and its version. Every version ever written is kept, with who wrote it and how.
- **An absent key takes its default**, so adding a setting needs no migration. Unknown keys are kept, so an older version of
  the bot doesn't lose what a newer one wrote.
- **A write changes only the keys it names**, in one transaction that locks the row, decodes and validates the whole document
  and adds the version. A write that changes no value adds none. Clearing a value and resetting it to its default are two
  things: a reset removes the key, and it follows the default from then on.
- **Values are compared as decoded**, so writing one in another form (`60m`, `1h`) is no change.
- **A write names the version it was made on.** If another came first it is a conflict, for the whole group.
- **A migration that changes a key's shape or meaning rewrites every stored version**, because old ones can be restored and
  must mean what they meant. One that only removes or moves a key adds a version and leaves the old ones as they were.
- **A stricter rule comes with a migration** of what is stored, so that no upgrade makes a group invalid.

### 4. The field list

One list drives the document, the text form of the CLI and the dashboard's form. `CheckSpec` refuses, in each group's test
and at the start, a setting without a field, a default that doesn't validate and a missing text.

- Rules about values live only in the group's `Validate`, which names the field to change. All problems are reported at once.
- Titles, labels, help and choices are catalog messages whose IDs follow from the keys
  ([ADR 0007](0007-internationalisation.md) §5).
- `Protected` marks what staff mustn't change for themselves, such as where logs go. On the dashboard it needs a capability
  more ([ADR 0018](0018-access-control.md) §8).

### 5. Live values

- A module holds a `core.Source[T]` and calls `Current()` at each use. It gets a snapshot that nobody changes. What it
  derives from settings it rebuilds when they differ from last time.
- **Only a committed and valid document is installed**, under a lock for each group, so installs happen in the order of the
  commits.
- **A refused save installs what is stored.** After a conflict the running bot has the value the other writer left, a CLI
  write included.

### 7. The start

- **The environment holds what the process needs before it can read the database**: the token, the database, the dashboard's
  address and secrets, logging. A bad value there ends the start.
- A group without a row is stored with its defaults as version 1, which the history calls `seed`. No environment variable
  sets a setting.
- **An invalid group stops its modules, not the bot.** A stand-in in their place is Down with the problems, the dashboard
  shows the document with what is wrong, and a fix applies at the next start. If `shared` is invalid, every module that reads
  it is down; the dashboard isn't, so it can be fixed.
- A credential connected on the dashboard is stored encrypted by `internal/secrets`, never in a settings document, its history
  or the CLI ([ADR 0026](0026-filing-issues-from-discord.md)).

### 8. One process, and the CLI

One bot process per server writes live values. `kei-kun settings` (`show`, `set`, `reset`, `history`) is for the host when the
dashboard isn't there. It uses the same checks and history, and has a running bot put what it wrote in use ([ADR
0043](0043-local-api.md) §7).

The name given with `--by` is a label for the history. Nothing could verify it.

## Consequences

- A new setting is a field in a list, its texts and a rule. It then has a form, a history, a restore and a CLI.
- Settings can't be read off a file. The dashboard and `kei-kun settings show` are where to look.
- Reading them costs nothing on the message path. A save holds its group's lock during the transaction, which is fine because
  saves are rare.
- Restoring an old version of a group names the keys the group no longer has and doesn't restore them.
