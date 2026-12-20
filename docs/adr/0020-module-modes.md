# 0020. Module modes

- Status: Proposed
- Date: 2026-12-20
- Deciders: the maintainer

## Context

The first deployment (the maintainer's mini PC, 2026-12-20) rolls out tags, the GitHub integrations
(`github`: references, hints, `/issue`; `extannounce`; `extlookup`, over the `extindex` service) and
the message log (`modlog`, edits and deletes only). Everything else stays off or in shadow until its
own rollout. Today each module decides that differently, at `56dd9bf`:

| Module | Today |
|---|---|
| `antispam`, `tags` | `shadow` (`settings.Shadow`, default on; ADR 0004 §9) |
| `levels` | `enabled` (no XP when off) and `shadow` (no roles, no announcements) |
| `extannounce` | `enabled` (off: the handoff job advances its cursor and deletes unsent posts) |
| `github` | per-repository `match`, `references`, `search`, `hints` `off`/`trial`/`on` (ADR 0011 §2) |
| `mod`, `modlog`, `extlookup`, `status` | always on |

Nothing turns `mod` or `modlog` off; the shadows differ (`tags`' prefix is silent while its
commands answer; `levels` needs two flags; `github` calls its shadow `trial`); the dashboard has no
single place that says what is live.

What the host does now (ADR 0003, `internal/host`): the module set is fixed at start. `Register`,
the route check, the capability gates (ADR 0018) and `Chain` run before `Start` and fail after it;
`Drainer.Drain` runs once, at shutdown. `cmd/kei-kun` `buildHost` builds each feature module or, when
its group (or `shared`) is invalid, `settings.Unavailable` (Down, the module's static permissions and
access declarations, no commands, no chain step, no dashboard section); a fixed group applies at the
next start (the settings page's "Restart required"). ADR 0019 §4 planned `POST /api/restart`
(`ops-web`, not built).

## Options

**A. Where the mode lives.** (1) A `mode` key in each module's group: `mod` and `extlookup` have no
group; an invalid group would hide its own mode. (2) **One core group `modules`**, one enum key per
feature module: one row, one history, one CLI path, valid on its own.

**B. When a change applies.** (1) **Live**: the host registers every module and gates by mode at run
time: filtered `Commands()` and a `cmdsync` wake, per-module job start and stop, a re-openable
`Drain`, routing refusals, chain skips; the route and gate checks become run-time state. Every
`Register`-time guarantee is reworked, and every module's jobs and queues must survive stop and
start. (2) **At start**: `buildHost` reads `modules` and builds each module in its mode; a change is
"Restart required" with a *Restart* button. The host barely changes, Off is true by construction
(nothing built, nothing to leak), and a restart is a ~10 s gap once per rollout step. (3) Shadow↔On
live, Off at start: two paths, and Shadow↔On still changes the command set (B1's work).

**C. Shadow and commands.** (1) Commands answer in Shadow (tags today): members see a half-live
module. (2) **Shadow registers no commands or components**: Shadow runs beside the old bot, whose
commands are the live ones; staff prepare data on the dashboard.

**Do nothing**: the rollout is a checklist of per-module flags, `mod` and `modlog` can't be off.

## Decision

A2, B2, C2.

### 1. Modes

```go
// internal/core
type Mode string

const (
	ModeOff    Mode = "off"
	ModeShadow Mode = "shadow"
	ModeOn     Mode = "on"
)

// Shadowable is a feature module that offers Shadow. The host calls EnterShadow once, before
// Start, when the module runs in Shadow.
type Shadowable interface{ EnterShadow() }

// Resumer is a feature module with work to skip after a time it didn't run. The host calls
// Resume once, before Start, when the module last ran Off or never ran.
type Resumer interface{ Resume(ctx context.Context) error }
```

- **Off**: the module isn't built. A stand-in (`settings.Unavailable` generalised to
  `settings.StandIn(name, static, mode, problems)`) keeps its name, capabilities and scopes (grants
  stay editable) and declares **no permissions**: the permission check and `kei-kun invite` cover
  the modules not Off. Health is OK with detail `Off`; `healthcheck` ignores it. An Off module whose
  group is invalid is Off, not Down; its settings page shows the problems.
- **Shadow**: built, `EnterShadow` called. The host registers its listeners, chain step, jobs,
  drainer, reporter and dashboard section, **not its commands or components** (a stale button gets
  the host's "This no longer works"), and turns its chain verdict into `Pass`. The module makes no
  Discord write and sends no reply; it logs what it would do (throttled, as tags' `shadowLog`),
  records its own rows, and posts only its skipped-action alerts to a staff log channel (ADR 0001
  §4 and its amendment). Its dashboard actions that would write to Discord answer `409`
  `module_shadow`; DB-only actions (editing tags) work.
- **On**: built, as today. On or Shadow with its group (or `shared`) invalid: `StandIn` Down with the
  problems, as `Unavailable` is today.
- **Static declarations**: `staticModules()` gains `Shadow bool` per module. The `modules` group's
  choices are built from it, so the CLI and the settings API know them without building modules; a
  test checks each built module implements `core.Shadowable` exactly when it declares `Shadow`.

### 2. Modules and services

Feature modules (mode-controlled), all **default Off**:

| Module | Modes | Shadow does | Commands |
|---|---|---|---|
| `antispam` | off, shadow, on | detects and records hits; posts "skipped (shadow mode)" alerts to `log_mod`; no delete, timeout or ban, no case, never drops | none today |
| `modlog` | off, shadow, on | caches messages, writes `message_log` and `member_events`; posts nothing (warms the cache before On) | none |
| `tags` | off, shadow, on | prefix step logs `would answer` and passes; Tags page and its DB edits work, export and import too | `/tag`, `/tags` On only |
| `levels` | off, shadow, on | counts XP; role changes and announcements logged, not made (ADR 0015 §7, §16); Resync refused | `/rank`, `/leaderboard` On only |
| `github` | off, shadow, on | sync job runs (GitHub reads, `github_*` rows); references and hints logged `would reply`, not sent | `/issue` On only |
| `extannounce` | off, shadow, on | handoff runs, posts rendered and logged `would announce`, unsent rows deleted (today's `enabled=false` path plus the log) | none |
| `extlookup` | off, on | (no passive path) | `/ext` |
| `mod` | off, on | (commands only) | `/warn`, `/timeout`, `/case`, … |

Core services, never mode-controlled: the binding guard, `logpost`, `access`, `cases`, `people`,
`extindex` (ADR 0017: a shared service registered as a module, built whatever its group's state),
`status` (`/status`), `healthcheck`, `permissions`, `cmdsync`, `dashboard`, `settingsapi`.

Replaced: `antispam.shadow`, `tags.shadow`, `levels.shadow`, `levels.enabled`,
`extannounce.enabled`, `settings.Shadow` with `FieldInfo.Shadow` and its `CheckSpec` rule, and
`core.Health.Shadow` (the host fills `core.ModuleHealth.Mode`). `github.hints` becomes a bool:
`trial` is the module's Shadow. Sub-feature switches stay (`github.references`, `search`, per-repo
`match`, `levels.announce`, `shared.log_*`): they choose what a running module does, not whether it
runs.

**Dependencies.** No feature module depends on another (ADR 0003); with `github` Off, `extlookup`
gets a literal nil issue finder, as with `github` down today. A module On whose shared service is
unconfigured (`extindex` with no repositories, for `github` hints, `extannounce`, `extlookup`) runs
and is Degraded naming the missing setting with its ADR 0017 fix link; switching On is never refused
for it, so configuration order is free.

### 3. The `modules` group

Group `modules` (spec in `internal/settings`, `Module: "core"`), one enum key per feature module,
choices from §1, default `off`, every key **Protected**. `kei-kun settings set modules.tags on` is the
break-glass path (it prints today's `RestartHint`). Its history is the settings history (ADR 0013
slice 16), with `Via`. Pre-deployment: no compat or migration of the removed keys; the test database
is reset, **except the `github_*` tables** (the backfill is hours of rate-limited GitHub reads).

### 4. Applying a change

- `buildHost` reads `modules` once and builds each module in its mode. A stored mode that differs
  from the running one sets `Restart` on the group and on the module's own settings page.
- **Module runs.** Table `module_runs (guild_id, module, mode, started_at)`, owner core, written at
  each start after `Register`. Before `Start` the host calls `Resume` on each module now Shadow or On
  whose last run was Off or absent, then posts one embed to `log_mod` (none when unset) listing the
  modes that changed since the last run, with who changed them and when (the group's latest audit
  rows). Posting at start covers the dashboard and the CLI alike and says when a change took effect.
- **Restart**: `POST /api/restart` (ADR 0019 §4, built here): the normal shutdown drain, exit 0, the
  restart policy (`restart: unless-stopped`) starts it again.

**Hard cases.**

- *Queues when a module goes Off*: the restart is the normal shutdown: in-memory queues drain
  within `drainTimeout` and what is left is discarded and counted (ADR 0014 §6). Persisted queues keep
  their rows: `level_role_syncs` rows are recomputed from current XP when they run, so a stale row is
  harmless; `extannounce_posts` rows are dropped by `Resume`.
- *Off → On catch-up*: `extannounce.Resume` deletes unsent posts and moves its cursor to the change
  log's head, so a module Off for a week posts nothing old. `levels`: none; XP missed is missed, and
  what Shadow skipped is the Rewards page's *Resync* (ADR 0015 §12). `github`: its sync resumes from
  its cursors (reads only); references and hints answer only new messages. `modlog`: messages sent
  while Off are uncached (`not cached`, as for any restart).
- *Shutdown mid-switch*: the mode write is one settings transaction; whichever state committed is
  what the next start builds.
- *Invalid settings while On*: writes are validated, so a group turns invalid only by a stored
  document a new build refuses: Down at start, as today. Off wins over invalid.

### 5. Dashboard (ADR 0019)

- **Modules page** (`/modules`, nav under Settings, `settings.view`): every feature module with its
  running mode, stored mode when different ("Shadow at restart"), health line (Degraded reasons
  such as missing repositories), and a link to its settings page; a mode control per row; then the
  core services with their health, no control. `GET /api/modules`, `PUT /api/modules/{name}`
  (`{mode}`) writing the `modules` key through the settings core, so audit and validation are the
  settings API's.
- **Each module's settings page** opens with the same mode control (`mod` and `extlookup` have no
  group: their control is on the Modules page only).
- **Restart required**: the banner on both pages names the modules whose mode changes and has
  *Restart* behind a confirmation; saving a mode offers *Save and restart*.
- **Off modules' other pages are hidden** (their `webapi.Provider` isn't registered, as for
  `Unavailable` today): they would show data nothing maintains and actions nothing runs. To prepare
  data before members see it, use Shadow (tags' import, levels' rewards).
- **Logs read clearly**: the `shared` page's log channel pickers show *Off* when empty and their
  help says "No channel: off"; the `modlog` row on the Modules page lists the categories that post
  ("Posting: Messages").

### 6. Access (ADR 0018)

No new capability. The `modules` keys are Protected, so a change needs `settings.modules` and
`settings.protected` (dangerous: owner and Administrators by default): switching a module On is a
deployment step that can ban members, the same weight as the log channels. *Restart* needs
`dashboard.setup` (ADR 0019 §4). Both routes get the refusal tests.

### 7. The first rollout, worked

```
modules.tags         on      # the Tags page imports the old bot's export (ADR 0016 tags-io)
modules.github       on      # github.repositories set; references on with reference_channels;
                             # hints on with hint_channels; search on
modules.extannounce  on      # extannounce.channel (and routes)
modules.extlookup    on
modules.modlog       on
modules.antispam     off     # default
modules.levels       off     # default
modules.mod          off     # default
extensions.repositories      # the repositories the three repo modules read
shared.log_messages  #message-log
shared.log_members, shared.log_member_updates, shared.log_mod   unset (off)
```

`modlog` On with only `log_messages` set posts edits, deletes and bulk deletes and nothing else;
it still records `member_events` and `message_log` for the dashboard (no Discord writes). The
existing "no channel = off" is enough for the categories, with §5's *Off* labels; a per-category
switch would be a second way to say the same thing. With `log_mod` unset, mode changes are in the
settings history only. Order: set the settings, set the modes, *Save and restart*; before the
restart, turn off the old bot's tags (same `!` prefix) and message log.

## Consequences

- One place says what is live; a fresh install does nothing until an admin turns modules on.
- Every mode change costs a restart (~10 s without events, the gateway's new session). Acceptable
  for rollout steps; a live switch is a later ADR if a module ever needs one.
- Removed: `settings.Shadow`, `FieldInfo.Shadow`, `core.Health.Shadow` and the five module flags;
  `github.hints` loses `trial`. ADR 0004 §9, 0011 §2, 0010's `enabled`, 0015's `enabled`/`shadow` and
  0016's `shadow` are superseded on those points; docs (`architecture.md` Shadow mode,
  `configuration.md`, `setup.md`, each module's doc) are rewritten to modes.
- New: `core.Mode`, `core.Shadowable`, `core.Resumer`, `ModuleHealth.Mode`, `settings.StandIn`,
  group `modules`, table `module_runs` (owner core), routes `GET /api/modules`, `PUT
  /api/modules/{name}`, `POST /api/restart`, the Modules page.

### Slices

1. **`modes-core`**: §1, §3–§6 and the conversion of `antispam` and `tags` (the `settings.Shadow`
   users, so the builtin goes in one step): core types, `StandIn`, host (Shadow: no commands or
   components, verdict `Pass`; `Resume` before `Start`; `Mode` in health), `buildHost` by mode,
   permission check and `invite` by mode, `module_runs` and the start post, the `modules` group,
   the restart route, the Modules page, the settings pages' control and banner, `status` and
   `healthcheck`. *Done*: Go tests (each mode per module kind registers what §1 says; Off
   registers nothing and needs no permission; Shadow's verdict; `Resume` only after Off; the start
   post; restart drains and exits 0; route refusals), each converted module's Shadow test asserting
   no Discord write on `discordtest.Rest`; Vitest in `en-XA`; phone and desktop screenshots of the
   Modules page, a settings page's control and the restart flow; docs.
2. **`modes-modules`**: `levels`, `github` (hints bool, Shadow), `extannounce` (Shadow, `Resume`),
   `modlog` (new Shadow), and the `shared` page's *Off* labels and the `modlog` row's categories.
   *Done*: per-module Shadow tests (no Discord write), `extannounce.Resume` (no old post after Off),
   Vitest, screenshots of the levels and github settings pages and the Modules page with the
   rollout configuration of §7; docs.
