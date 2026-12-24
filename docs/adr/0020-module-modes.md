# 0020. Module modes

- Status: Accepted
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

A2, B2, C2. The module mode is the outer switch; the per-feature switches inside a module stay
(operator, 2026-12-20: "keep everything individually configurable").

### 1. Modes

```go
// internal/core
type Mode string

const (
	ModeOff    Mode = "off"
	ModeShadow Mode = "shadow"
	ModeOn     Mode = "on"
)

// Shadowable is a feature module that offers Shadow. buildHost calls EnterShadow once, before
// Register, when the module runs in Shadow.
type Shadowable interface{ EnterShadow() }

// Resumer is a feature module with work to skip after a time it didn't run. buildHost calls
// Resume once, before Register, when the module's last run was Off, Down or absent (§4).
type Resumer interface{ Resume(ctx context.Context) error }
```

- **Off**: the module isn't built. A stand-in (`settings.Unavailable` generalised to
  `settings.StandIn(name, static, mode, problems)`) keeps its name, capabilities and scopes (grants
  stay editable) and its static permissions: `kei-kun invite` keeps asking for the full union (ADR
  0009, the `Permissioned` contract unchanged); only the permissions health row checks modules that
  aren't Off. Health is OK with detail `Off`; `healthcheck` ignores it. An Off module whose group is
  invalid is Off, not Down; its settings page shows the problems. Its inner switches are ignored.
- **Shadow**: built, `EnterShadow` called. The host registers its listeners, chain step, jobs,
  drainer, reporter and dashboard section, **not its commands or components** (a stale button gets
  the host's "This no longer works"), and turns its chain verdict into `Pass`. The module logs what
  it would do (throttled, as tags' `shadowLog`) and records its own rows. Enforced in code:
  `buildHost` gives a Shadow module a `rest.Client` wrapper over `client.Rest`'s client (same
  `restlimit`) whose `Do` refuses every request but GET and HEAD, and a `logpost.Poster` wrapper
  whose `Enqueue` passes only posts to the current `shared.log_mod` channel (read on each call) and
  refuses the rest; refusals are logged. So only the skipped-action alerts (ADR 0001 §4 and its
  amendment) and the host's drop notices (`EventsDropped` to `log_mod`) go out, both staff-only. Dashboard
  actions that would write to Discord answer `409` `module_shadow`, except levels' *Resync*, which
  runs and logs `would sync`; DB-only actions (editing tags) work.
- **On**: built, as today. On or Shadow with its group (or `shared`) invalid: `StandIn` Down with the
  problems, as `Unavailable` is today.
- **How the host learns the mode**: `host.Config.Modes` (`map[string]core.Mode`, from `buildHost`);
  `Register` applies Shadow's rules to the modules it names Shadow, a module it doesn't name is On.
- **Static declarations**: `staticModules()` (`cmd/kei-kun`) lists `status`, a core service, and
  lacks `extlookup`. Each entry gains `Feature bool` and `Shadow bool`; `extlookup` is added
  (Feature, no Shadow), `status` stays with Feature false. The `modules` group's keys and choices are
  built from the Feature entries only, so the CLI and the settings API know them without building
  modules; a test checks each built module implements `core.Shadowable` exactly when it declares
  `Shadow`.

**Mode × inner switch.** The inner switches are `tags.shadow` (prefix silent, `/tag` live),
`levels.shadow` (no roles, no announcements), `github.hints` `off`/`trial`/`on`, `github.references`,
`search` and per-repo `match`, `extannounce.enabled`, `levels.announce` and the `shared.log_*`
channels. They keep the `settings.Shadow` builtin (default true) where they use it today, and stay
live (a dashboard save applies without a restart).

| Module mode | Feature disabled (`off`, `enabled=false`, `log_*` unset) | Feature enabled (`on`, `trial`) |
|---|---|---|
| Off | ignored | ignored |
| Shadow | doesn't run | runs as would-do: logged, never sent (`hints` `on` behaves as `trial`) |
| On | as today | as today |

In module Shadow a `*.shadow` switch has no effect (either value is would-do); `log_mod` still
receives the skipped-action alerts. The kept shadow builtins get per-group labels: "Prefix: silent"
(`tags.shadow`), "Roles and announcements: silent" (`levels.shadow`).
Under On, `extannounce.enabled=false` is Shadow without the `would announce` log. A module On with an
inner switch silent reports it in `core.Health.Silent` (`[]string` of setting keys, `"tags.shadow"`,
`"github.hints"`, replacing `Health.Shadow`); the web renders them with the settings index's labels
(localised), so Health and the Modules page read "On, Prefix: silent".

### 2. Modules and services

Feature modules (mode-controlled), all **default Off**:

| Module | Modes | Shadow does | Commands |
|---|---|---|---|
| `antispam` | off, shadow, on | detects and records hits; posts "skipped (shadow mode)" alerts to `log_mod`; no delete, timeout or ban, no case, never drops | none today |
| `modlog` | off, on | (On with no `log_*` channel set caches and records `message_log` and `member_events`, posts nothing) | none |
| `tags` | off, shadow, on | prefix step logs `would answer` and passes without claiming (so `github` references may answer the message); Tags page and its DB edits work, export and import too | `/tag`, `/tags` On only |
| `levels` | off, shadow, on | counts XP; role changes and announcements logged, not made (ADR 0015 §7, §16); *Resync* logs `would sync` | `/rank`, `/leaderboard` On only |
| `github` | off, shadow, on | sync job runs (GitHub reads, `github_*` rows); references and hints logged `would reply`, not sent; no dismiss component | `/issue` On only |
| `extannounce` | off, shadow, on | handoff runs, posts rendered and logged `would announce`, unsent rows deleted | none |
| `extlookup` | off, on | (no passive path) | `/ext` |
| `mod` | off, on | (commands only) | `/warn`, `/timeout`, `/case`, … |

Core services, never mode-controlled: the binding guard, `logpost`, `access`, `cases`, `people`,
`extindex` (ADR 0017: a shared service registered as a module, built whatever its group's state; it
keeps fetching while its consumers are Off), `status` (`/status`), `healthcheck`, `permissions`,
`cmdsync`, `dashboard`, `settingsapi`.

**Replaced** (now literally redundant): `antispam.shadow` (antispam's Shadow is the module's),
`levels.enabled` (levels Off), and `core.Health.Shadow` (the host fills `core.ModuleHealth.Mode`;
inner silence is `Health.Silent`). Everything else above stays.

**Dependencies.** No feature module depends on another (ADR 0003); with `github` Off, `extlookup`
gets a literal nil issue finder, as with `github` down today. A module On whose shared service is
unconfigured (`extindex` with no repositories, for `github` hints, `extannounce`, `extlookup`) runs
and is Degraded naming the missing setting with its ADR 0017 fix link; switching On is never refused
for it, so configuration order is free.

### 3. The `modules` group

Group `modules` (spec in `internal/settings`, `Module: "core"`), one enum key per feature module,
choices from §1, default `off`, every key **Protected**. `kei-kun settings set modules.tags on` is the
break-glass path (it prints today's `RestartHint`). Its history is the settings history (ADR 0013
slice 16), with `Via`. The group is decoded per key: an invalid key is Off and the others keep their
stored mode; unknown keys are ignored and listed among the problems; start never fails on this
group, and the Modules page shows the problems.
Pre-deployment: no compat or migration of the removed keys; the test database is reset, **except the
`github_*` tables** (the backfill is hours of rate-limited GitHub reads).

### 4. Applying a change

- `buildHost` reads `modules` once and builds each module in its mode. A stored mode that differs
  from the running one sets `Restart` on the group and on the module's own settings page.
- **Module runs.** Table `module_runs (guild_id, module, mode, built, started_at)`, owner core, one
  row per module (upsert on `(guild_id, module)`: only the last run is needed, the history is the
  settings audit). `buildHost` takes a `ctx`, reads the last runs, and for each module it built
  calls `EnterShadow` (Shadow) and `Resume` (now Shadow or On, last run Off, Down — `built` false —
  or absent), all **before** `h.Register`. A `Resume` error swaps in `StandIn(name, static, mode,
  problems)`, Down, so the module runs nothing this time. Only after `h.Start` succeeds are the
  runs upserted, a Resume-failed module's excluded, so the next start retries it. Then one embed
  goes to `log_mod` (none when unset) listing the modes that changed since the last run, with who
  changed them and when (the group's latest audit rows).
- **Restart**: `POST /api/restart` (ADR 0019 §4, built here) answers `202`, then runs the normal
  shutdown drain and exits with code 75, so both `on-failure` and `unless-stopped` start it again.
  It answers `409` while shutting down or with uptime under 60 s. The *Restart* button shows only
  when `RESTART_POLICY` is `unless-stopped`, `always` or `on-failure`; unset or `no` hides it and the
  banner says to restart the container. `compose.yaml` feeds both from one variable:
  `restart: ${RESTART_POLICY:-unless-stopped}` and the same value under `environment`.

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
  running mode and inner silence ("On, prefix shadow"), stored mode when different ("Shadow at
  restart"), "running since" from `module_runs`, health line (Degraded reasons such as missing
  repositories) and a link to its settings page; a mode control per row; the `modules` group's
  problems; then the core services with their health, no control. It replaces the generic settings
  page of the `modules` group. `GET /api/modules` is a dashboard own route, Cap `settings.view`
  (it shows core health too; staff either way). The mode control sends the existing `PATCH
  /api/m/settings/groups/modules` with `{"<module>": "<mode>"}`: `checkKeyCaps` already enforces
  `settings.modules` and `settings.protected`, and the audit and `Via` are the settings API's. No new
  write route.
- **Restart flag across groups**: `settingsapi` gets the running modes (`settingsSection` takes a
  `Running func(module string) core.Mode` from `buildHost`) and sets `Restart` on the `modules`
  group and on each module's own group whose stored mode differs from the running one.
- **Each module's settings page** opens with the same mode control (`mod` and `extlookup` have no
  group: their control is on the Modules page only).
- **Restart required**: the banner on both pages names the modules whose mode changes and has
  *Restart* behind a confirmation. Saving a mode offers *Save and restart* only to a user with both
  `settings.protected` and `dashboard.setup`; with `settings.protected` alone it is *Save* and the
  banner without the button; with `dashboard.setup` alone the control is read-only and the banner
  keeps *Restart* (it applies modes others saved). With only `settings.<module>` the control is
  read-only.
- **Off modules' other pages are hidden** (their `webapi.Provider` isn't registered, as for
  `Unavailable` today): they would show data nothing maintains and actions nothing runs. To prepare
  data before members see it, use Shadow (levels' rewards) or On with the inner switch silent (tags
  with `tags.shadow`).
- **Logs read clearly**: the `shared` page's log channel pickers show *Off* when empty and their
  help says "No channel: off"; the `modlog` row on the Modules page lists the categories that post
  ("Posting: Messages").

### 6. Access (ADR 0018)

No new capability. The `modules` keys are Protected, so a change needs `settings.modules` and
`settings.protected` (dangerous: owner and Administrators by default): switching a module On is a
deployment step that can ban members, the same weight as the log channels. *Restart* needs
`dashboard.setup` (ADR 0019 §4). The PATCH keeps its refusal tests; `GET /api/modules` and `POST
/api/restart` get theirs and join `TestEveryRouteGated`'s own-route list.

### 7. The first rollout, worked

Before the restart (settings saved on the dashboard or with the CLI):

```
modules.tags         on      # tags.shadow true (default): prefix silent beside the old bot's
modules.github       on      # github.repositories set; references on with reference_channels;
                             # hints on with hint_channels; search on
modules.extannounce  on      # extannounce.channel (and routes)
modules.extlookup    on
modules.modlog       on      # every shared.log_* unset: caches and records, posts nothing
modules.antispam     off     # default
modules.levels       off     # default
modules.mod          off     # default
extensions.repositories      # the repositories the three repo modules read
```

1. Import the old bot's tags with `kei-kun tags import` (works while Off), or on the Tags page after
   the restart.
2. *Save and restart*. At the same time switch off the old bots' features the new modules take over
   at once, where the old bots have them: GitHub references and hints, extension announcements and
   `/ext`.
3. When the old bot's prefix goes off, set `tags.shadow=false` on the Tags settings page: live, no
   second restart.
4. With the cache warm, set `shared.log_messages` and turn the old message log off at once (live).
   `modlog` then posts edits, deletes and bulk deletes and nothing else; the other `log_*` stay
   unset (*Off*), so mode changes are in the settings history only.

## Consequences

- One place says what is live; a fresh install does nothing until an admin turns modules on. Inside
  a running module everything stays individually configurable.
- Every mode change costs a restart (~10 s without events, the gateway's new session). Acceptable
  for rollout steps; a live switch is a later ADR if a module ever needs one. Inner switches stay
  live.
- Removed: `antispam.shadow`, `levels.enabled`, `core.Health.Shadow`. `settings.Shadow`,
  `FieldInfo.Shadow` and its default-true rule stay for `tags.shadow` and `levels.shadow`. ADR 0004
  §9 (for antispam), 0015's `enabled` and the module-level reading of 0011 §2 `trial` are superseded
  on those points; docs (`architecture.md` Shadow mode, `configuration.md`, `setup.md`, each
  converted module's doc) describe modes and the mode × inner switch table.
- New: `core.Mode`, `core.Shadowable`, `core.Resumer`, `ModuleHealth.Mode`, `Health.Silent`,
  `host.Config.Modes`, `settings.StandIn`, group `modules` (edited through the existing settings
  PATCH), table `module_runs` (owner core), routes `GET /api/modules` and `POST /api/restart`, the
  Modules page (replacing the `modules` group's generic page), `RESTART_POLICY`.

### Slices

1. **`modes-core`**: §1, §3–§6 for every feature module, with Shadow declared only by `antispam`;
   the others offer off and on until slice 2 (their inner switches unchanged). Core types,
   `StandIn`, `staticModules()` `Feature`/`Shadow` and `extlookup`, host (`Config.Modes`; Shadow: no
   commands or components, verdict `Pass`; `Mode` in health), `buildHost` by mode (ctx,
   `EnterShadow` and `Resume` before `Register`, write-refusing REST and `Poster`), the permissions row by mode, `module_runs` and the start post, the
   `modules` group (per-key decode), the restart route (exit 75, `RESTART_POLICY`), the Modules
   page, the settings pages' control and banner, `status` and `healthcheck`. Converts `antispam`
   (drops `antispam.shadow`, `cfg.Shadow` becomes the module's mode) and removes
   `core.Health.Shadow` for `Health.Silent` (`tags/tags.go:147`, `antispam/antispam.go:163`,
   `dashboard` `own.go`/`api.go`, the web overview's shadow banner). *Done*: Go tests (each mode per
   module kind registers what §1 says; Off registers nothing and is skipped by the permissions row
   but not by `invite`; Shadow's verdict and refused writes; `Resume` after Off, Down or absent, and
   its error path (StandIn Down, no row); runs upserted only after `Start`; per-key decode; the start
   post; `TestEveryRouteGated` and `TestCommandPickerVisibility` building with every module On plus
   one pass with Shadow; restart answers 202, drains and exits 75, 409
   early; route refusals), antispam's Shadow test asserting no Discord write on
   `discordtest.Rest`; Vitest in `en-XA` (`Health.Silent` labels included); phone and desktop screenshots of the Modules page, a
   settings page's control and the restart flow; docs.
2. **`modes-modules`**: Shadow for `tags`, `levels` (drops `levels.enabled`; `levels.shadow` stays),
   `github` (hints `on` as `trial` in Shadow) and `extannounce` (with `Resume`); the `shared` page's
   *Off* labels and the `modlog` row's categories. *Done*: per-module Shadow tests (no Discord
   write, inner switches per the table), `extannounce.Resume` (no old post after Off), Vitest,
   screenshots of the levels and github settings pages and the Modules page with the rollout
   configuration of §7; docs.

## Amendments

- 2026-12-20, `modes-core` (slice 1 as built; where the code differs from the text above):
  - **`module_runs` is owned by `internal/modes`**, not core: the package holds the table's
    queries, `Runs`/`SaveRuns`, the Shadow REST client and poster and the start embed, so core
    stays free of SQL. Migration `00032_module_runs.sql` (owner `modes`). `started_at` is kept
    while a module runs in the same mode, built the same, which gives the Modules page's "Since".
  - **The runs reach `buildHost` through `fullBuilder`**, which reads them (`modes.Runs`) and
    passes them in with the process's restarter (`hostOps`); `buildHost` doesn't touch the
    database for them. `buildHost` takes a context, used only for `Resume`.
  - **A Shadow mode the module doesn't implement fails the build** (`staticModules()` declaring
    `shadow` for a module that isn't `core.Shadowable`); `TestShadowDeclared` keeps the two in
    step. A stored `shadow` for a module without one never gets that far: its field's choices
    refuse it, so it reads as Off with a problem.
  - **Restart is refused (409) under a restart policy that doesn't start the bot again every
    time** (`no`, unset, or `on-failure:N`, whose count Docker doesn't reset while the container
    runs, so the (N+1)th restart would leave the bot down), besides the first minute and an ongoing shutdown: exiting would leave the bot down.
    The page shows "Restart the container to apply." instead of the button. `RESTART_POLICY`
    takes Docker's values (`no`, `always`, `unless-stopped`, `on-failure[:N]`); anything else is a
    config error.
  - **An Off stand-in's health has no detail** (OK, detail empty): every view names Off from the
    row's mode, in its own language, so no English "Off" rides in the detail.
  - **A module whose Resume failed is left out of the start post** as well as the saved runs: it
    is Down, not in its mode; the start that resumes it saves its run and posts its change, once.
  - **The modules group's problem keys are part of the Modules page's draft**: a stored value
    that doesn't read (or a key no module has) blocks every save until it is corrected, so the
    page sends the shown mode (Off) for each bad value and resets each unknown key with the next
    save.
  - **Save and restart is a save, then a restart**: the save stands whatever the restart does,
    and a refused restart is shown as such. A taken restart polls `GET /api/modules` until its
    `restart.startedAt` (the process's start) changes, then reloads the page's data.
  - **The Modules page lives in the settings section** at `/m/settings/modules` (the `modules`
    group's entry in the Settings navigation; `/modules` redirects there), gated by
    `settings.view` like every settings page; it reads `GET /api/modules` and the groups index (for
    each control's `readOnly`).
  - **Silent labels per group** ("Prefix: silent" next to a row) are left to slice 2 with the
    per-module inner switches; slice 1 shows the `Silent` keys as they come (`tags.shadow`) on
    the Overview, the Modules page and `/status`.
- 2026-12-20, `modes-modules` (slice 2 as built):
  - **Silent labels are rendered by the server.** `core.Health.Silent` stays setting keys; the
    dashboard's `silent` (in `/api/status` and `/api/modules`) is `[{"key", "label"}]`, the label
    rendered from the catalog in the request's language by main's `fieldText`, and `/status`
    renders the same labels. The web doesn't look them up in the settings index: the Overview's
    viewer may lack `settings.view`. Neither shows a "Silent:" prefix: the label says it
    ("Prefix: silent").
  - **A silent label per field.** The shadow builtin's label and help are its group's
    (`<group>.settings.shadow.label`, "Prefix: silent", "Roles and announcements: silent"), and
    its label is its silent text; the settings section holding it is headed "Silent". A switch
    that isn't a shadow builtin marks itself with `settings.Opts.Silent` and names its silent state
    in `<group>.settings.<key>.silent` (`github.hints`: "Hints: trial"); the spec check allows it
    on a bool or an enum only.
  - **Unset log channels read *Off*** through `settings.Opts.UnsetOff` (`Field.unsetOff`, channel
    fields only, set on the four `shared.log_*`); their help ends "No channel: off.". The `modlog`
    row's categories are `FeatureModule.posting`: the labels of the log channels set, `[]` none,
    `null` for every other module.
  - **No `409` `module_shadow`.** None of the Shadow modules' dashboard actions writes to Discord:
    tags' edits, levels' rewards and both resyncs are database writes (a resync's rows are logged
    `would sync roles` by the shadow sync), and `github` and `extannounce` have no actions. The
    error code wasn't added.
  - **levels**: `levels.enabled` is gone, and with it the `Off.` refusals of `/rank` and
    `/leaderboard` and the rewards API's `syncs` `off` (`syncs` is `on` or `shadow`). Silent is
    the module in Shadow or `levels.shadow`.
  - **github**: in Shadow a reference reply is logged `would reply` (`refs`) and counted in health
    (`Would reply`), never queued; hints `on` take `trial`'s path, the `Would hint` field included.
    `extlookup` keeps using `github`'s issue index while `github` is in Shadow: reads only, kept
    current by the Shadow sync.
  - **extannounce**: Shadow's send renders each due post, logs `would announce` (`embeds`) and
    deletes it; a post without a channel waits, as On. `Resume` deletes the unsent posts and moves
    the cursor to the change log's head, read through a new index call `extindex.Head` (the newest
    change set or the purge mark, whichever is newer). No migration.
  - **Writes only through the wrappers.** `modlog`, `antispam`, `levels` and `mod` get the bot's ID
    through `botSelf` instead of the `bot.Client`, and post through the build's poster, so a
    Shadow module has no path around `ShadowREST` and `ShadowPoster`.
  - **Tests through `buildHost`** (`cmd/kei-kun/shadow_test.go`) drive `tags` and `levels` in
    Shadow and On on the recording REST fake: Shadow makes no write, On makes the one it guards
    against. For `github` and `extannounce` they check registration and the silent switches only:
    their passive paths need GitHub or a fetched index, so their no-write tests are the modules'
    own (`TestShadowNoDiscordWrite`, `TestShadowWouldAnnounce`, `TestResume`).
- 2026-12-22, [ADR 0026](0026-filing-issues-from-discord.md): **`github` in Shadow files nothing** (§2):
  `/issue new`, `/issue mine` and the filing components aren't registered and queued filings wait;
  connecting the account, its test and reading the forms work.
- 2026-12-23, [ADR 0027](0027-fixed-replies.md): **`github.fixed` is an inner silent switch** like `github.hints`.
  In Shadow, `on` behaves as `trial`: mentions and fixes are stored, the reply is logged `would reply fixed` and
  recorded as `trial`, so turning on sends nothing old.
- 2026-12-23, [ADR 0031](0031-shadow-log.md): **what a module in Shadow, or a silent inner switch, would have done is stored** and listed on the dashboard's Shadow log, beside the log lines.
- 2026-12-23, `levels-split`: **`levels.shadow` is gone**, and with it "Roles and announcements: silent". It tied
  two features to one switch. `levels.reward_roles` (default off) governs the role changes and `levels.announce` the
  announcements; both are plain settings, not silent switches: off does nothing and logs nothing, and a trial is
  the module's Shadow. The inner silent switches are `tags.shadow`, `github.hints` and `github.fixed`. The rewards API's
  `syncs` is `on`, `off` or `shadow`. With `reward_roles` off the role syncs waiting are deleted, so turning it on
  gives nothing for the time before; *Resync*, refused while off, does. Migration `00060` keeps silent what was silent.
- 2026-12-24, `one-switch`: **`tags.shadow` and `extannounce.enabled` are gone** (§1): On works, a trial is the module's
  Shadow. The inner silent switches left are `github.hints` and `github.fixed`. Migration `00063` turns a module On that
  one of them kept silent into Shadow, so there `/tag` and `/tags`, which `tags.shadow` left answering, stop until it is On.
  Extension announcements On without a channel or route are Degraded; their posts wait, at most 7 days. Logging's own
  channels (`log_messages`, `log_members`, `log_member_updates`) move from `shared` to `modlog` with their env seeds.
  A purge and the honeypot notice, which stay out of every log channel, get them all from `main`, Logging Off too.
- 2026-12-24, [ADR 0032](0032-feature-pages.md) §7: **`tags`, `autoresp`, `sticky` and `levels` keep their dashboard
  section while Off** (§1): built for it alone, on write-refusing clients, nothing of them started.
