# 0017. The extension index as a shared service

- Status: Accepted
- Date: 2026-12-13
- Deciders: the maintainer

## Context

Three features need the list of extensions that the configured repositories publish: the announcements of new versions, the
lookup `/ext`, and GitHub's support hints. At first one module held all of it: the repositories, the polling, the
announcements and `/ext`. A repository couldn't be configured without a channel to announce it in, and hints silently did
nothing on a server without announcements. No package imported another, so the linter was content, but each feature read
another's data and settings.

## Options

- **Where the list lives.** A feature module `extensions` that others read is the same coupling, one level down. One module
  with an optional channel fixes the symptom, and the next consumer joins the same knot. Chosen: a shared service that isn't
  a feature.
- **How announcements learn of changes.**
  - An event in the process is lost in a crash, and by a consumer that is down.
  - A row the service writes into the consumer's outbox makes the service depend on a feature.
  - Consumers that compare packages themselves each rebuild the diff, with its renames and downgrades.
  - Chosen: a change log in the service, which each consumer reads with a cursor of its own.

## Decision

### 1. The dependency rule

**Features depend on core, the infrastructure and shared services, never on each other, data included.**

- A feature doesn't import another. It also doesn't take another through an interface that `main` fills, nor read its tables,
  settings or state.
- What two features need belongs to a shared service: a package that owns its tables, and its settings group if it has one.
  A shared service never imports or calls a feature.
- Consumers that need to learn of changes pull them.
- Infrastructure that shows every module (`/status`, the health check, the Overview) reads their health through the host.
  That is no dependency on a feature.

The linter checks the imports; the rest is for review. The exceptions are listed in
[ADR 0003](0003-module-architecture.md) §4.

GitHub's open issues follow the same rule: `github` publishes them to `internal/extissues`, a shared snapshot in memory, and
`/ext` and the auto responses read them there. GitHub's tables stay its own, since no other feature needs them.

### 2. The packages

| Package | Kind | Module and settings group | Has |
|---|---|---|---|
| `internal/extindex` | shared service, registered as a module for its job and its health | `extensions` | the repositories, polling, the packages, the change log, the catalog |
| `internal/extannounce` | feature | `extannounce` | the cursor, the outbox, the posts, the routes |
| `internal/extlookup` | feature | `extlookup` | `/ext`, no tables |

`extindex` makes no Discord call and needs no permission. Text that goes to Discord stays in the features.

### 3. What consumers read

Only calls, never tables. A read takes a `db.DBTX` where a caller may want it in its own transaction. The calls are in
[extensions.md](../extensions.md#calls).

**A repository has three states**, so that a consumer never deletes on a guess:

- *Present*: configured, stored and seeded.
- *Removed*: the settings are valid, it isn't among them, and a poll has deleted what was stored of it.
- *Unknown*: everything else. Consumers hold what they have.

**While the settings are invalid** the service is still there, unlike a feature. It polls and deletes nothing, every
repository is Unknown, and hints and `/ext` go on with the stored data.

### 4. Settings

- `extensions` has the repositories, the display filters and the interval, and nothing about announcements. A repository's
  link settings are there too, because `/ext` links with them as well as the posts. The filters apply to posts and `/ext`,
  not to hints.
- `extannounce` has the default channel and a route per repository. A route for a repository that isn't configured is ignored
  and shown in health, since a group's `Validate` can't see another group.

### 5. The change log and its consumers

- **One row per changed index**, written in the transaction that stores the packages. The first read of a repository writes
  none, so a new repository announces nothing.
- **A consumer moves rows into its own tables and its cursor in one transaction.** A crash leaves both as they were, so
  nothing is lost or doubled between the two. The outbox has no foreign key to the index, since a feature depends on the
  service's calls and not on its tables.
- **A cursor by ID skips nothing because there is one writer.** IDs are taken at the insert, not at the commit: with two
  writers a lower ID could appear after the cursor has passed it. Polls run one at a time, and a test pins that nothing else
  writes the log. A second writer must take the same lock, or the consumers must stop relying on the order.
- **One clock.** The time of a change and the time of a repository's first read both come from the database. A change older
  than that first read belongs to an earlier time the same URL was configured, and its post is deleted. With two clocks that
  comparison would be wrong.
- **Rows are kept for seven days**, as long as a post may wait. The service remembers the highest ID it has deleted, so a
  consumer that was away longer knows that it missed some, and says so once.
- **A row carries what can't be read later**, because a post may go out after further polls: how many packages the index
  listed, since when the stored index was known to be current, and whether a version was listed before.
- **Off and back on.** A consumer that didn't run sets its cursor to the end of the log and drops its unsent rows. Turning
  announcements on posts what changes from then on ([ADR 0020](0020-module-modes.md)).

### 7. Problems lead to the setting that fixes them

A hint that can't work names its cause: invalid extension settings, no repository, or none loaded yet. Each problem in a
module's health can carry the setting that fixes it (`core.Problem.Fix`), also one of another group. The dashboard makes it a
link.

### 8. Scale

A consumer reads five change sets at a time, each of at most 2 MiB, so a handoff holds 10 MiB at worst. A sent post's changes
are emptied, unless its message has a button that opens them.

## Consequences

- The repositories are configured once. Hints, `/ext` and announcements each work without the others.
- Every change is stored twice for a while: in the log and in the outbox.
- An outage of the announcements shorter than seven days loses nothing. The posts come one per publish, not as one combined
  change.
- `EXTREPOS_ALLOW_PRIVATE_ADDRESSES` keeps the name of the first module: renamed, it would silently stop working for whoever
  set it.
