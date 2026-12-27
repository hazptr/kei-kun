# Development

## Setup

- Go: the version in `go.mod` (`toolchain` line). With `GOTOOLCHAIN=auto` (Go's default) any Go 1.21+
  downloads it.
- Docker, for `make test-db` and `make docker`.
- Nothing to install for the tools: `make lint`, `make fmt` and `make generate` build the pinned golangci-lint
  and sqlc with `go run` (cached after the first run; sqlc runs without cgo, so no C compiler).
- `cmark-gfm` (Debian and Ubuntu: `apt install cmark-gfm`), the parser GitHub uses, for the tests of what
  issue filing writes ([filing.md](filing.md#text)). Without it they skip; CI installs it.
- `make hooks` once per clone to enable the pre-commit and pre-push hooks.
- Only for the dashboard's front end (`web/`): Node at the version in `web/.node-version` and pnpm
  at the version `web/package.json`'s `packageManager` names
  (`npm install --global --ignore-scripts pnpm@<that version>`), then `make web-install`; or just
  Docker, which the `web-*` targets and the hook then use (below). Go work never needs them.

To run the bot locally, see [setup.md](setup.md); configuration is in [configuration.md](configuration.md).

## Make targets

| Target | Does |
|---|---|
| `make generate` | Regenerates the query code (`internal/<package>/internal/queries`) from the `queries.sql` files and the migrations with sqlc ([ADR 0005](adr/0005-generated-queries-with-sqlc.md)), the dashboard API's TypeScript types (`web/src/api/gen/`) from the `api.go` files `tygo.yaml` lists with tygo ([ADR 0006](adr/0006-dashboard-web-foundation.md) §12), and the message accessors (`messages_gen.go` in each owner package) from `locales/en` with `cmd/i18ngen` ([Messages](#messages)). All run pinned through `go run`; no Node needed. |
| `make generate-check` | Fails with the diff if the generated query code (`sqlc diff`) or TypeScript types (regenerated into a temporary directory and compared) are stale, then runs `make i18n-check`. CI runs it in the lint job. |
| `make i18n-check` | The message catalogs' checks (`i18ngen -check`, [Messages](#messages)): English metadata, each translation against English, markup, length limits, stale accessor files and unused messages; prints each translation's coverage. Go only; translators run it too ([translating.md](translating.md)). |
| `make fmt` | Formats everything with gofumpt and gci, `ocr/` too. |
| `make fmt-check` | Fails with the diff if anything is unformatted. |
| `make vet` | `go vet ./...` |
| `make lint` | `lint-bot`, then `lint-ocr`. |
| `make lint-bot` | `fmt-check`, `vet`, golangci-lint with `.golangci.yml`, then `cmd/handlercheck` as a `go vet` tool (the module's own go/analysis passes, [below](#static-checks)). CI runs it too, after checking that `go mod tidy` changes nothing. |
| `make test` | `test-bot`, then `test-ocr`. |
| `make test-bot` | `go test -race ./...`. Database tests skip. |
| `make test-db` | Every test, including database integration tests, against a throwaway Postgres container of the version `compose.yaml` pins (`kei-kun-test-<pid>-<n>`, tmpfs storage, removed afterwards even on failure). Extra `go test` flags: `scripts/test-db.sh -run TestX ./internal/modlog`. |
| `make test-scale` | The scale tests (`TestScale…`) with `KEIKUN_TEST_SCALE=1`, on the same throwaway container: list plans against tables seeded to production's size and the host's queue bounds on a simulated clock ([below](#testing)). Slow; not part of `make test-db` or CI. |
| `make build` | Static binary `./kei-kun` with the version from `git describe`. |
| `make docker` | The production image, tagged `kei-kun:<version>` and `:latest`. Its first stage builds the SPA into `/web`. |
| `make lint-ocr`, `test-ocr`, `docker-ocr`, `ocr-models`, `ocr-screens` | The image reader's module, `ocr/` ([below](#the-image-reader)). |
| `make web-install` | Installs `web/`'s dependencies from the lockfile (`pnpm install --frozen-lockfile`). |
| `make web-lint` | `biome ci` (format, import order, lint) and `tsc --noEmit` on `web/`. CI runs it in the web job. |
| `make web-fmt` | Rewrites `web/` files with Biome (format, import order, safe fixes). |
| `make web-test` | `vitest run`. |
| `make web-build` | The SPA into `web/dist`. |
| `make dev-web` | The Vite dev server on `127.0.0.1:5173` ([below](#web-front-end)). |
| `make hooks` | Points git at `scripts/hooks`. |
| `make help` | Lists targets. |

`make lint` and `make test` are Go-only; `make all` adds `web-lint`, `web-test` and `web-build`.

## Code standard

Every change follows [code-standard.md](code-standard.md). `make lint` enforces the mechanical part;
reviewers check the rest.

### Static checks

`cmd/handlercheck` runs a check golangci-lint has no linter for. `make lint` builds it into `bin/` and runs it with `go vet`.

**`internal/handlercheck`** finds event handlers that wait: a path of calls from a handler, key function, chain step,
`EventsDropped` or `actionq.Item.Drop` to a Discord call, outbound HTTP, a blocking channel or `time.Sleep`
([the rule](code-standard.md#concurrency)). What it can't follow is listed in [ADR 0014](adr/0014-action-queue.md) §2.

- A finding names the path: `core.On handler blocks: (*modlog.Module).onCreate → <-ctx.Done()`. The fix is to queue the work, not
  to allow it.
- `core.On handler unchecked` means it can't read the handler: pass a literal, a declared function or a method value.
- An exception goes in `handlerAllow` (`cmd/handlercheck/main.go`), only after its design is agreed. A new queue type goes in its
  `Enqueue` list.

A new check is a package under `internal/` built like `handlercheck`, with tests on `testdata/src`, and an entry in `analyzers` in
`cmd/handlercheck/main.go`.

## Hooks

`make hooks` sets `core.hooksPath` to `scripts/hooks`. The pre-commit hook runs `make generate-check`
when a `.sql` file, `sqlc.yaml`, the `Makefile`, `go.mod`, generated query code, an `internal/*/api.go`,
`tygo.yaml` or a file under `web/src/api/gen/` is staged (and fails if the generated files have
unstaged changes), else `make i18n-check` when a file under `locales/` or any `.go` file outside
`testdata/` is staged (and fails if catalogs or `messages_gen.go` files, new ones included, have
unstaged changes), then `make lint-ocr` when anything under `ocr/` is staged, and,
on the staged `.go` files outside `testdata/` and `ocr/` only, the format check on those files and
golangci-lint on their packages, and, when anything under `web/` is staged (deletions too), `biome ci` on the
staged files and `tsc --noEmit` on the project through `scripts/web-pnpm` (a local pnpm, else
Docker; with a local pnpm and no `web/node_modules` it fails: run `make web-install`; with neither
pnpm nor Docker it fails). It checks the files as they are in the working tree, so stage what you
lint. `git commit --no-verify` skips it; CI runs the full checks anyway.

The pre-push hook runs what CI runs before anything leaves the machine: `make generate-check`,
`make lint`, the full suite with `-race` against a throwaway Postgres (`scripts/test-db.sh`),
`make test-ocr` when `ocr/` differs from `origin/main`, and,
when `web/` differs from `origin/main`, `web-install`, `web-lint`, `web-test` and `web-build`. A
push that only deletes branches skips it. Push a branch only once it passes; CI confirms, it is not
the test runner. `git push --no-verify` is for commits already checked, such as a rebase onto docs.

## The image reader

`ocr/` ([imagetext.md](imagetext.md)) is a second Go module with its own `go.mod`: `./...` in the
repository's root doesn't reach it, and it shares no code with the bot, only the protocol. Its engine
needs `GOEXPERIMENT=simd`, which the make targets, its image and CI set for it alone; without it the
build fails on purpose, since the engine would be many times slower. A Go upgrade can break it.

- **`make test-ocr`** fetches the models into `ocr/models` once (`ocr/models.sh`: Hugging Face, by
  pinned revision and SHA-256) and needs AVX2. It counts what the reader gets right and wrong on
  `ocr/internal/engine/testdata`, sends it slow and refused files, and measures its worst-case memory
  under the container's settings. The race detector leaves the engine out: it makes its tests minutes
  long.
- **The test screens** are rendered from `screens.html` with `make ocr-screens` (Docker). Never add a
  real screenshot: they hold people's names and libraries.
- **Upgrading GoMLX or a model**: tagged releases only. Run `make test-ocr`; the counts must not drop.
  If `TestWorstCaseMemory` grows past its bound, raise it with `compose.yaml`'s `mem_limit`, a fifth
  above.
- **CI** has a job of its own for it, beside the others.

## Web front end

The dashboard is a single-page app in `web/` (Vite, React, TypeScript, Tailwind, shadcn/ui;
[ADR 0006](adr/0006-dashboard-web-foundation.md)). The image builds it into `/web` in its first
stage; `go build` and the Go tests never need it. Serving it, the `/api` and `/auth` routes and the
`DASHBOARD_*` variables below come with the dashboard server (`internal/dashboard`).

- **pnpm:** the `web-*` targets and the pre-commit hook run pnpm through `scripts/web-pnpm`: the
  pnpm on `PATH` when there is one, else a `node:<web/.node-version>` container with the pnpm
  `packageManager` names, run as you, which installs the dependencies from the lockfile first. Its
  state lives in two Docker volumes: `kei-kun-web-pnpm` (the store and pnpm, shared) and
  `kei-kun-web-modules-<hash of the checkout>` (`web/node_modules`, mounted over the checkout's
  empty directory). `docker volume rm` either to start clean. Without pnpm or Docker it fails.

- **Dev loop:** `make dev-web` runs Vite on `127.0.0.1:5173` with hot reload and proxies `/api`,
  `/auth`, `/favicon.png` and `/privacy` to the bot on `127.0.0.1:8080`, keeping the `Host` header. Run the bot with
  `DASHBOARD_BASE_URL=http://localhost:5173`, so the redirect URI, cookies and host check all name the
  Vite origin, and open `http://localhost:5173`.
- **The production path:** `make web-build`, then run the bot with `DASHBOARD_WEB_DIR=$PWD/web/dist`
  and `DASHBOARD_BASE_URL=http://localhost:8080`.
- **Layout:** `src/app/` the shell (API client, router, session, sign-in, overview), `src/lib/`
  helpers (`cn`), `src/components/ui/` shadcn components (added with its CLI at a fixed version,
  `pnpm dlx shadcn@4.24.1 add <name>`, and reviewed like our code; the CLI is not a dependency; it
  writes `import { cn } from "cn"` and adds a `cn` package, so point the import back at
  `@/lib/utils` and `pnpm remove cn`), `src/sections/<name>/` one folder per section, whose
  `routes.tsx` exports `section` with `name` equal to the folder, a feature's `tabs`, its `routes`
  (relative to `/m/<name>/`) and optionally a navigation `icon`; the shell finds them by glob, and a
  test checks that every folder yields a section.
- **shadcn variants:** `src/index.css` carries the `@custom-variant` blocks (`data-open`,
  `data-closed`, `data-active`, `data-horizontal`, …) and the `no-scrollbar` utility from
  `shadcn@4.24.1`'s `dist/tailwind.css`; its components' classes need them to match Radix's
  `data-state` and `data-orientation`. A shadcn version bump copies them again.
- **Text:** every string the app shows is a flat ID in `src/app/strings.ts` (shadcn components
  included), in ICU syntax with `{name}` placeholders, rendered with `t(id, args)` where it is
  shown; text is never put together in code. Server messages (the error envelope's `message`) are
  shown as they come; a failure without one carries only a code, which `errorText` words.
- **Theme:** `public/theme.js`, a blocking classic script in `index.html`'s head (`script-src
  'self'` allows it), sets the `dark` class from the stored choice before the first paint;
  `src/app/theme.tsx` keeps it after that. Both read the same `localStorage` key.
- **API calls:** through `useApi()` (`src/app/api.ts`) inside TanStack Query, never `fetch`. The
  client sends the CSRF token from `/api/me` on every unsafe call (after a `403` `csrf` it fetches
  `/api/me` once and sends again), takes TanStack's `signal`, and throws `ApiError` (status,
  `code`, `message`, `fields`, `requestId`); a `401` anywhere shows the sign-in screen.
- **Tests** take what they share from `src/test/`: in `app.tsx`, `answering(viewer, gets, answer)` is the
  API (reads by path, changes by `answer`, both recorded), `renderApp(api, { path, sections })` the
  page, `pass(ms)`, `settled()` and `deferred()` the waiting, `person`, `me` and `staff` the people;
  `features.ts` is a server with every feature. A section's data is in its `fixtures.ts`. The files of a
  worker share its window and modules (`isolate: false`): what a test changes beside what
  `src/test/setup.ts` and `vite.config.ts` restore, it puts back itself, and `vi.mock` is for
  `src/test/pseudo-setup.ts` alone.
- **What pages have in common is tested once**, over all of them: a record's page and its form in
  `src/app/record.test.tsx`, a list's address in `filters.test.tsx`, new rows in `list-data.test.tsx`,
  polling in `live.test.tsx`. A new page gets an entry there; its own tests are about what it alone does.
- **Live pages:** every query polls ([ADR 0029](adr/0029-live-dashboard.md) §1); see
  [Polling](#polling).
- **Text the bot posts:** its field is `PostText` (`src/components/post-text/post-text.tsx`), whose
  `offers` say what may be put in ([dashboard.md](dashboard.md#text-fields)); names, patterns, links
  and numbers are plain inputs. What a typed character opens is a row of `triggers.ts`, what it lists a case
  in `suggestions.tsx`; text goes in through `replaceText` (`caret.ts`) alone, which keeps the undo.
- **A new placeholder** is an entry of `src/components/fill-ins.ts` beside the bot's code for it: what the
  list says of it and what the previews show (`fill-ins.test.ts` compares a tag's with the bot's). A
  date's format is read in `date-format.ts` and `internal/tags/tagdate`, both tested with its `testdata/dates.json`.
- **Standard emoji:** `src/components/post-text/emoji-data.ts` is generated and committed: Discord's names
  from the package `emojibase-data` (MIT), a chunk loaded with the first emoji list. To update it, set
  the version and its checksum in `scripts/emoji-data.mjs` and run `scripts/web-pnpm run emoji-data`.
- **Untranslated text:** until ADR 0007's `i18n-web`, `src/test/pseudo.ts` is the `en-XA` check
  for the app, a port of `internal/i18n`'s: in a file named `*.pseudo.test.tsx`, `t()` renders
  `en-XA`, and `expectNoEnglish(renderedTexts(), values)` reports what `i18n.Leftover` would, with
  each of `values` (data shown as it comes, such as the bot's name) counted as an argument.
  `src/test/pseudo.test.ts` pins its accent tables and marks to `pseudo.go` and runs
  `internal/i18n/testdata/leftover.json`, the cases the Go check runs.
- **Dependencies:** `pnpm-lock.yaml` is committed; versions are exact (`saveExact`). `pnpm-workspace.yaml` holds
  new releases back 7 days (`minimumReleaseAge`) and lets no dependency run a build script
  (`allowBuilds` is empty; an entry needs a comment saying why). A new dependency names its reason in
  the branch description; a runtime one needs the maintainer's yes.
- **No inline script:** `make web-build` fails if the built `index.html` has a `<script>` without
  `src` (the server's CSP would refuse it); `/theme.js` is the one classic script beside the
  module entry.
- **Node and pnpm** are pinned in `web/.node-version` (also the Dockerfile's `node:` image; CI fails
  if they differ) and `packageManager`. Dependabot doesn't move either: bump them by hand.

The rules for web code are in [code-standard.md](code-standard.md#web).

### Polling

`createQueryClient` (`src/app/query.ts`) gives every query a `refetchInterval` of `pollMs` (10 s) while
it is shown in a visible tab, so a new page is live without doing anything. An exception sits on its query:

```tsx
refetchInterval: pollEvery(slowPollMs), // seldom changes: channels, roles
refetchInterval: pollEvery((r: Rewards) => (draining(r) ? outboxPollMs : pollMs)), // from its data
refetchInterval: false, // a search, a preview
```

- Always through `pollEvery`, never a bare number: it leaves a query without data to its page's Retry,
  and ends with **New version**.
- A list with Load more goes through [`useList` or `useSortedList`](#lists), never `useInfiniteQuery`: an
  interval there asks for every loaded page.
- An unchanged answer keeps the same data object, so nothing renders again. Key rows by their ID, and
  give a picture an address that changes only with it (`rev`), or each poll loads it anew.
- A picker's `status` is `listStatus(query)`: a failed poll keeps the list it has.
- Text relative to now takes the time from `useNow()` (`src/app/clock.ts`), which renders it again
  every 30 s.

`src/app/live.test.tsx` counts each page's requests over a minute on fake timers and compares five
tabs of it with the server's limit; a new page gets a line there.

### Lists

A list that loads page by page (`webapi.Page`) takes its data from `src/app/list-data.ts` and is shown by
`ListState` (`src/app/list.tsx`), which has its loading, failure and empty states, Load more and the button
for new rows ([ADR 0029](adr/0029-live-dashboard.md) §4; what the viewer sees:
[dashboard.md](dashboard.md#live-pages)).

```tsx
const list = useList<CaseRow, Cases>({ key: ["mod", "cases", path], path, id: (c) => c.number });
const people = usePagePeople(list.pages);
return <ListState list={list}>{(items) => <CaseTable items={items} people={people} />}</ListState>;
```

- **`useList`** is for newest first: it polls the first page and works out what goes in and what waits
  (`src/app/pages.ts`). `id` tells rows apart and, a number, orders them, higher first; a list in another
  order, or whose `id` is text, also gives `newer`. `read` turns an answer that isn't a page into one.
- **`useSortedList`** is for an order of its own: one changed by hand and seldom, or one whose rows move
  (the leaderboard). Every page loaded is polled; where rows move, one may be in two pages: show it once.
- **Filters** are said once, with `listFilters` (`src/app/filters.tsx`): the address, the request and the chips come from it
  through `useListFilters`, and the common fields are there too. An address keeps its meaning: a new list goes into
  `filters.test.tsx`. A search that reads much of the database gets `onEnter` on its `SearchBox`.
- `latest` on `ListState` leaves out Load more: a panel of the latest rows, with `limit` in its path.
- `useNewest` is the first page alone, of the same query: a header beside the list.
- Key every row by its ID, and what groups rows by something that stays when a row comes in at either end
  (`runKeys` of the Messages page): a changed key closes what is open in it and drops its focus.
- A menu or a popover in a row has `aria-expanded` on its trigger (Radix sets it): that is how an open one
  is known.

`src/app/list-data.test.tsx` runs each list while rows come in; a new one gets an entry there.

### Edit forms

Someone else may save what a form is editing, and a query may be read again at any time. Every form
that edits a stored record therefore keeps the record it started from, its base
([ADR 0029](adr/0029-live-dashboard.md) §3), with `src/app/form-base.ts`. What it looks like to the
viewer: [dashboard.md](dashboard.md#changed-elsewhere).

**The route takes the base and refuses a stale one.** The body carries the record's version as the
editor read it (`baseVersion`, `baseRevision`, `baseUpdatedAt`), compared in the write's transaction:
another or a missing one is `409` `webapi.CodeConflict`. A record without a version carries the values
the edit replaces (`baseName`; a missing one is `400`). A conflict may answer the current record as `data`.

**A form of one record's fields** uses `useRecordForm`:

```tsx
const install = useInstall();
const form = useRecordForm<Rule, RuleInput>({
  current: rule, // what the query has now
  version: (r) => r.updatedAt,
  gone: isNotFound(query.error),
  reread: useReread<Rule>(ruleKey(rule.id)),
  fields: ruleInput, // Rule → RuleInput, declared outside the component
  save: (input, base) =>
    api.send<Rule>("PATCH", path, { rule: input, baseUpdatedAt: base.updatedAt } satisfies EditRule),
  onSaved: (saved) => install<Rule>(ruleKey(saved.id), latest(saved, (r) => r.updatedAt)),
});
```

- `form.value` and `form.change({ name })` for the inputs, `form.errors` for refused fields,
  `form.problem` for any other failure, `form.submit()`, and Save disabled unless `form.ready`.
- `<ConflictNotice conflict={form.conflict} onReload={form.reload} />` (`src/components/form.tsx`)
  beside Save; `detail` names who changed it (`ChangedBy`).
- `<form {...useSubmit(form, ready).element}>` (`src/app/refused-focus.ts`): Save sends it, once until the answer, and a refusal puts the focus, which the
  browser drops while the form is disabled, on the notice, the first refused field or back on Save.
- A record with a page of its own uses `usePageForm` (`src/app/record.tsx`) instead: `useRecordForm` and `useSubmit` in one, `ok`
  being the form's own checks, and the page asks before it is left unsaved. Give the form to its `RecordPage` and to `useDelete`, and
  let `onSaved` only say where to go next, through its `open`. `readOnly` is a viewer without the right to save: a page that sends
  such a viewer away (`<Navigate>`) does so only while `form.guard.leaving.held` is false. What must be asked before it is sent goes in `ask`: every way to send passes through it. A second form on the page is `useSentForm`, passed as `beside`: the router takes one guard at a time.
- Any other page whose form can be left unsaved uses `useGuard` and `LeaveForms` (`src/app/leave.tsx`).
- `form.base` for anything else of the record the form shows, never the query's data: two versions on
  one page are how an edit gets lost.
- Without a `version`, `same(base, now)` says whether the record still has what the form edits.
- A new record passes `current: null`, and `fields` answers the blank form.

**A form with its own kind of edits** (a settings group's draft, a document of many records) uses
`useFormBase`, which `useRecordForm` is built on: `edit(update)` changes the edits, `base` is the
record a save goes against, `same` lets the base follow changes to the document's other records, and
`onto` moves the edits to the newer record on Reload instead of dropping them.

**Every change writes its answer with `useInstall()`**, forms or not (a switch, an upload): it cancels
the query's running fetch first, so a `GET` sent before the change can't put the old data back.
`latest()` keeps a newer version already in the cache.

**A page of one record** is built from `src/app/record.tsx`: the frame with the way back, loading and Not found (`RecordState`),
and, for records with `updatedAt`, deletion and the list's switch. **A form in a dialog** is a `FormDialog`
(`src/components/form-dialog.tsx`): it stays open while it sends and when it is refused, and gives the focus back.

**The page shows the data it has**: test `query.data !== undefined` first, then `isPending`, and only
then the error. An error that comes first unmounts the form with everything typed in it. Don't give a
form a `key` made of the version, and don't copy the record into `useState`: both drop edits or save
them over someone else's.

Create, add and import forms have no base. A preview beside a form reads `form.value`.

Tests of a form that isn't a record's page (those are in `src/app/record.test.tsx`): someone else's
save brought by a refetch (`refetched()` in `src/test/app.tsx`), a refused save, a failed refetch,
and a `GET` answered after the save (`deferred()`).

## Architecture check

Every feature or fix starts with an architecture check against [architecture.md](architecture.md):

1. Which package (module) owns it?
2. Which seams and shared types does it use (`db`, `cases`, `logpost`, `discordfmt`, settings, the `core`
   capabilities)?
3. Does it need anything new from core (a shared type, a new seam, a schema change outside its own
   tables)?
4. Does this module read anything another feature owns (its tables, outbox, settings or in-memory
   state, or the feature itself handed in by `main`)? Features depend only on core, the
   infrastructure and shared services ([ADR 0003](adr/0003-module-architecture.md) §4); data two features need belongs to a shared service such as `extindex`.

If it fits, build it. If it would be cleaner with an architecture change (a new shared abstraction, a
boundary move, a schema reshaping, a change to the `Module` interface), **stop**: don't work around it
inside the feature and don't make the change unilaterally. Investigate, then send a proposal up the
chain (whoever assigned the work, and ultimately the maintainer) covering:

- the problem, with the code that shows it;
- the options, including "do nothing";
- the recommendation;
- the migration: steps, and whether it can land ahead of the feature;
- the impact on existing modules and their tests.

The decision is recorded as an ADR ([adr/README.md](adr/README.md)) before the code that depends on it.

Every branch or PR description states the result in one line: `Architecture check: fits as-is` or
`Architecture check: needs ADR NNNN`.

## Writing a module

A feature is one package under `internal/` with a `Module`: `Name()` and the optional interfaces of `internal/core` it
needs. The [host](architecture.md#the-module-host) finds them by type. Assert each one at compile time
(`var _ core.Listener = (*Module)(nil)`): a method whose signature is off would otherwise be skipped silently.

### How a module is built

Every job has one way it is done today. The link is to the code to copy from. The best modules to read whole are
`extlookup` (one command, the smallest), `sticky` (listener, queue and page) and `autoresp` (a step of the message chain and
page). A test checks that each link still holds what it names (`TestPatternLinks`).

| Job | How | Example |
|---|---|---|
| Construct | `New` takes one struct with named fields. It starts nothing and copies no setting. | [`Deps`](../internal/autoresp/autoresp.go), [`New`](../internal/autoresp/autoresp.go) |
| Build in a mode | One function in `main`, over `featureDeps`. `featureBuild.feature` gives it a stand-in while Off and refusing clients in Shadow, and finds its chain step and its page by type. `featureOrOffPage` keeps the page while Off. | [`welcomeModule`](../cmd/kei-kun/main.go), [`stickyModule`](../cmd/kei-kun/main.go), [`feature`](../cmd/kei-kun/modes.go), [`featureOrOffPage`](../cmd/kei-kun/modes.go) |
| Reach Discord | A small interface of the module's own, with only the calls it makes. | [`discordREST`](../internal/sticky/sticky.go) |
| Answer a command | `Command.Caps` names each path's capability. One that only reads a few rows answers at once, on one `db.Bound`. The answer only its user sees is an `answer.Text`. | [`Commands`](../internal/extlookup/lookup.go), [`slashExt`](../internal/extlookup/lookup.go) |
| Leave out a command that is off | `Command.Offered`, from the settings in memory. Discord doesn't list the path while it is false; the handler still answers. | [`suggestCommand`](../internal/emoji/suggest.go), [`votes`](../internal/emoji/suggest.go) |
| Answer a slow command | Defer first, then draw or call Discord. | [`answerCard`](../internal/levels/rank.go) |
| Act on messages | A step of the message chain. It decides from memory and queues the answer. | [`OnMessage`](../internal/autoresp/step.go) |
| Watch events | `core.On` with a key that keeps the right events in order. | [`Listen`](../internal/sticky/sticky.go) |
| Write to Discord | An `actionq` queue with limits by count and bytes, run as a job and drained at shutdown. | [`queueConfig`](../internal/sticky/item.go), [`enqueue`](../internal/sticky/item.go), [`Drain`](../internal/sticky/sticky.go) |
| Post to the mod log | `logpost`, never REST. | [`Enqueue`](../internal/logpost/logpost.go) |
| Work on a schedule | `core.Every`. | [`Every`](../internal/core/job.go), [`Jobs`](../internal/autoresp/autoresp.go) |
| Work when something is due | `core.Loop` in the job's `Run`: the step returns its wait, and a `core.Wake` ends one early. | [`Loop`](../internal/core/job.go), [`unbanLoop`](../internal/mod/expiry.go) |
| Say what Shadow would do | Record it in the shadow log; a chain step then returns `core.Pass`. | [`wouldLocked`](../internal/sticky/sticky.go) |
| Change a record | Clean the input and collect every refusal in `webapi.Refusals`, whose `Err` is nil when nothing is refused and whose `Answer` is the 422 with its fields; then one transaction checks the limits and the version, and writes. | [`clean`](../internal/autoresp/rules.go), [`create`](../internal/autoresp/rules.go), [`change`](../internal/autoresp/rules.go) |
| Keep a copy in memory | One writer. Reload after the commit, on a context the browser can't cancel. | [`write`](../internal/autoresp/autoresp.go), [`load`](../internal/autoresp/autoresp.go) |
| Serve a page | Typed routes under `r.Need`. The errors turn into a status in one place. | [`API`](../internal/autoresp/section.go), [`answer`](../internal/autoresp/section.go) |
| Read a request | `webapi`'s readers: `Params`, `Once`, `Limit`, `Text`, `ID`, `IDs`, `Range` for the query, `PathID` and `PathNumber` for the path, `Changer` for who makes a change. | [`parseCaseFilter`](../internal/mod/section.go), [`changer`](../internal/tags/section.go) |
| Offer channels or roles | `pickers.ChannelsFor` for the channels the viewer may see, `pickers.RolesFor` for the roles. | [`channels`](../internal/autoresp/section.go), [`roles`](../internal/autoresp/section.go) |
| Take an upload | `webapi.Raw`, the form read by `webapi.ReadForm`, `ReadPart` and `ReadFlag`. The handler returns its error like a typed one. | [`importTags`](../internal/tags/io.go), [`read`](../internal/tags/io.go) |
| Allow a slow route | `r.Need(cap).Within(limit)`. | [`API`](../internal/emoji/section.go) |
| Declare access | Capabilities and scopes as static lists. | [`Capabilities`](../internal/sticky/access.go) |
| Report health | A `core.Health` with problems, figures and queues. | [`Health`](../internal/autoresp/autoresp.go) |
| Declare what it keeps about people | `core.Privacy` with every table. | [`Privacy`](../internal/sticky/privacy.go) |
| Delete a member's data | `DeleteMember` in the package, called from `main`. | [`Delete`](../cmd/kei-kun/memberdata.go) |
| Show a list on the web | `useSortedList` or `useList`. | [`useSortedList`](../web/src/sections/autoresp/list.tsx) |
| Filter a list on the web | `listFilters` and `useListFilters`. | [`hitFilters`](../web/src/sections/antispam/model.ts) |
| Edit a record on the web | `usePageForm`, for a new one too; `useRecordForm` in a dialog. | [`usePageForm`](../web/src/sections/autoresp/rule.tsx) |
| Edit something else on the web | `useFormBase`. | [`useFormBase`](../web/src/sections/levels/cards.tsx) |

`mod` and `emoji` check first and act later (`Prepare…` and `Run`) for a reason: there are downloads or calls to Discord in
between. For a record in our own database one checked write is enough.

**Checklist for a new module:**

- the package, and its entry in the depguard rule `features-independent` (`.golangci.yml`);
- its migration with `-- owner:`, its `queries.sql`, and its entry in `sqlc.yaml`;
- its [settings](#writing-settings), if it has any, in `settingsList`;
- its mode: a field in `settings.Modules`, `modeFields` and `DefaultModules` (`internal/settings/modules.go`), and its texts in
  `locales/en/modules.json`. Nothing fails without the field, but the module can never be turned on;
- its entry in `staticModules` with `feature: true`, and `shadow: true` if it has a Shadow; its permissions in
  `requiredPermissions` (all in `cmd/kei-kun`);
- its build function in `cmd/kei-kun/main.go`, called in `featureModules`, and its place in the lists there: the
  registration, and the message chain and the navigation if it has a step or a page. A missing step fails the start, a
  missing page `TestFeaturesGolden`, whose golden gets the feature's rows (`GOLDEN_UPDATE=1`);
- its texts in `locales/en`;
- `privacy.go` in `privacyParts`, and `DeleteMember` in `memberdata.go` if it stores anything about people;
- its tests: the seam test ([Testing](#testing)) and the health golden;
- its row in the [memory budget](architecture.md#memory-budget), its page in `docs/`, and its settings in
  [configuration.md](configuration.md).

### Interfaces of a module

| Interface | For |
|---|---|
| `core.Commander` | Slash commands. `Mount` registers every full path and its autocomplete; `Caps` names each path's capability, or `core.Public`; `Offered` says of a path whether it can do anything with the settings in force. |
| `core.MessageCommander` | Commands in a message's menu, at most 5 per server ([ADR 0022](adr/0022-emoji.md) §1). |
| `core.Interactive` | Buttons, selects and modals, mounted under `/<name>`. `ComponentCaps` names each pattern's capability. |
| `core.Capable`, `core.Scoped` | The capabilities and scopes it declares ([access.md](access.md)). |
| `core.Listener` | Gateway events, through `core.On(s, key, handler)`. |
| `core.Trigger` | A step of the message chain. |
| `core.Worker` | Jobs that run until shutdown. |
| `core.Drainer` | Work still queued at shutdown: it runs or drops what waits, by the deadline. It may post to `logpost`, never into another module's queue. |
| `core.DropObserver` | Being told which events were dropped. |
| `core.Reporter` | Its health, answered within 2 s. |
| `core.Limited` | Its own time limit and queue size. |
| `core.Permissioned` | The server permissions its calls need, those another module declares too. |
| `core.Shadowable`, `core.Resumer` | Running in Shadow; being told that it ran Off or Down before. |

The host checks what it can when it starts and refuses to run with a command nobody handles, a path without a capability,
an event the client has no intent for, or a step missing from the chain. A new kind of interface needs its own ADR.

### Rules the host relies on

- **Keys order events.** Events with the same key are handled one at a time, in order. Key what must not overtake each other: a
  message's create, edit and delete by channel, member events by user. A key function reads a field of the event and
  nothing else.
- **A chain step that also listens** to new messages gets each one twice, at the same time. Don't rely on an order.
- **State comes from the event.** Disgo's cache may already hold a later change. Read it only for what later events don't
  change in a way that matters.
- **Handlers never wait.** What a handler may do is in the [code standard](code-standard.md#concurrency). A branch that adds
  one says which queue its side effects use.
- **Defer before slow work.** Defer an interaction before any call to Discord. A short read of the database before the
  answer is fine, and a modal can't follow a defer. Return errors: the host logs them and answers. Once the user has the answer,
  log what failed afterwards and return nil, or the host's text replaces it.
- **Paths match by prefix.** Register each full path, not `/tag` before `/tag/create`.
- **Settings are read per use**: `Current()` once per call, never kept in a field.
- **Time comes from a clock** given to `New`, so tests can set it.
- **Shadow never claims or drops a message.** The [shadow log](shadowlog.md) is reached through `shadowlog.Service.For(<module>)`. A new
  kind of entry is a constant in `internal/shadowlog/entry.go`.

### Side effects

A branch that adds a side effect answers these in its review ([ADR 0014](adr/0014-action-queue.md) §9):

- **Limits.** How many items it holds and how many bytes. At the limit the new item is dropped, never one already queued.
- **One noisy key.** How much of the queue one member or channel can take.
- **Drops.** Every drop runs its `Drop`, is counted and is logged at most once a minute. A drop that leaves moderation undone
  names its `Subject`, so staff are told.
- **Health.** `queue.Report` adds the queue to the module's row.
- **Failures.** Discord errors go through `discorderr`: refused, or perhaps done.
- **Routes and expiry.** Every call is observed under a route (`actionq.Observe`), and the item lists the routes it depends on.
  An optional follow-up call, whose failure mustn't hold the item, goes on a route the item doesn't list, and asks
  `actionq.Attempt` first. `Config.MaxAge` is set, or 0 with a reason.
- **Shutdown.** The queue is drained by the module's `Drain`, inside the [shutdown budget](architecture.md#shutdown-budget).
  What outlives an item's own context ends by the drain's deadline.
- **Memory.** Its worst case has a row in the [memory budget](architecture.md#memory-budget).

### The privacy page

A package that reads, keeps or sends away members' data has a `privacy.go` with a function returning a
`core.Privacy`, listed in `privacyParts` (`cmd/kei-kun/privacy.go`); the public page is written from them
([ADR 0036](adr/0036-privacy-page.md)).

- **Keeps** has a line per thing kept, with its tables. `Until` takes the constant or setting the deletion itself uses, never a
  number of its own; none means that it goes only when a member asks (about staff: never). `ByFeature` is what only the feature's own jobs delete, `Idle` what
  the settings in force don't store, `Public` a copy of what is public elsewhere, which no request deletes.
- **Reads** and **Seen** follow the settings too: nothing is said about what is switched off.
- The text is for members who aren't technical, and names no setting, channel or role.
- `TestPrivacyCoversSchema` fails for a new table until it is declared or listed as holding nothing about people.
  `TestPrivacyPage` pins the whole text: after a change, set `textChanged` in `internal/privacy` to the day.

### Adding a dashboard section

A section is a `webapi.Provider`: a name, a title, the capability that views it (`Cap`; `webapi.CapUse` when every staff member may),
and `API`, which registers its routes under `/api/m/<name>/`. `main` lists the providers in the order of the navigation.

**Routes.**

- Each is registered with `webapi.Get`, `Query`, `Post`, `Patch`, `Delete` or `Raw` on `r.Need(cap)`, the capability it needs
  besides the section's. A route without one fails the start. What depends on the row asks `Viewer.Can`.
- A handler returns a value, sent as JSON, or an error. A `*webapi.Error` is shown as it is; anything else is a logged
  `500`. An empty list is `[]`, never `null`. Unknown fields in a body are refused.
- A handler that changes something calls `webapi.SetAuditSummary` with one line for its audit row.
- A request has 15 s; `r.Need(cap).Within(limit)` gives routes another limit.
- `GetPlain` is `Get` for a read without query parameters: it refuses any.
- `Raw` is for files, uploads and streams, with its own body limit and time limit (`RawOpts`). It writes its own answer, or
  returns an error before it wrote anything, which is answered like any other route's. Its writer supports `Flush`. A panic after part of an answer is
  out drops the connection, so a client never takes half an answer for a whole one.
- The types go in the package's `api.go`, listed in `tygo.yaml`. `make generate` writes them for the web app to
  `web/src/api/gen/`. Their comments are the reference for the API.

**Commands.** The section's [commands](cli.md) come from its routes (`internal/apicli`); no code is written for them.

- `r.Home("/rules")` names the path the section is about, so that it is `autoresp add` and not `autoresp rules add`.
- A `webapi.Raw` route names its types in `RawOpts`: `Resp` its answer, `Req` the form's fields besides the file. A GET without `Resp` answers a file.
- `cli:"left out"` on a field of a change's answer marks what wasn't done though the rest was (an import's conflicts), `cli:"nothing done"` why
  nothing was: the command says so with the field and fails.
- `cli:"not all deleted=false"` counts with these values only, more of them with commas; it also works on a field of an answer's list.
- A `DELETE` and a change under a dangerous capability take `--yes`. `r.Confirm()` asks for it on any other change
  that reaches many people or is hard to undo.
- An object in a list of a request needs all its fields but the optional ones (`omitzero`, `omitempty`): one left out would mean nobody, or off.
- A parameter or an ID field with "user" or "member" in its name is a member: a change names them before its answer.
- `default:"random"` is a new random ID, for a `Once`. A `Secret` field is read from standard input only.
- `default:"10s"` on a field of a create request is what a command sends when it isn't given. It is the form's default on the dashboard.
- The comment of a field in `api.go` is its flag's help, that of a `Path…` constant the command's.
- An edit is filled from the `GET` of its path, or of the record it is under: by the field of the same name and type, else the only one
  of its type. It is answered with the same type. A field with no such source, a type without a form on the command line and a `Raw` route
  that isn't in `Skipped` fail the table.
- `channel:rules` is looked up in the section's own `/channels`, `role:Mods` in its `/roles`, else in the first section's that has one. A field takes
  roles if its name has "role" in it, else channels.
- A change's answer is compared with what was sent, by the same source; `TestEveryRouteHasCommand` lists the fields it can't be done for.
- A route is refused by `TestEveryRouteHasCommand` until it has a command or stands in `Skipped` with a reason. `TestEveryEditByValue` checks that no
  edit loses a field.

**Lists** ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §3) answer a `webapi.Page`, newest first.

- They page by key, never by offset: `webapi.Cursor` makes `next` from the last row, `webapi.DecodeCursor` reads it back.
- `webapi.Limit` reads the page size (50, at most 100), `webapi.Text` a search text, `webapi.ID` and `webapi.IDs` IDs, and
  `webapi.Range` a `from` and a `to`. `webapi.Params` refuses any other parameter, `webapi.Once` one given twice.
- Names come from the `people` resolver, in a `people` map beside the items.
- Queries run inside `db.Read`: a read-only transaction with 2 s for a statement. One that runs out of time is `422`
  `too_broad`.

**Pages** are a folder `web/src/sections/<name>/` whose `routes.tsx` exports `section`: its name, its `routes`, and for a feature its
`tabs`. It can also add panels to the member page (`memberPanels`) and a tab to the Audit page (`auditTab`). Every
field is described at the type `Section` in `web/src/app/sections.ts`. Pages call the API through `useApi()` inside TanStack Query.

Handlers are tested directly, with `httptest.NewRequestWithContext` and `webapi.WithViewer` for the signed-in member.

### Answers a member may post

A command whose private answer others may see offers *Post here* ([ADR 0033](adr/0033-post-here.md)): take `main`'s
`posthere.Service` in `New`, keep `posts.Poster(name, "/post", posthere.Options{})`, call its `Mount` in `Components` and its
`Caps` in `ComponentCaps`, include `posthere.Permissions`, and answer with `Poster.Answer`. A command that may answer in
public has an *Answers* setting: `settings.Enum` over `posthere.Choices()`, default `posthere.Private`. Refusals, empty and
staff answers don't go through it. Test a press with `postheretest`.

### Health

A `Reporter` returns a `core.Health`: what is wrong, its figures and its queues. The host adds its own
measurements and the state; `/status`, the dashboard and the health file render it
([ADR 0003](adr/0003-module-architecture.md) §1).

For example [`Health`](../internal/autoresp/autoresp.go) of auto responses.

- **A problem** is written for the person who runs the server: what is wrong and what to do, in a few
  words. What it is about (a channel, a role, a repository) is its `Subject`, the next try its `Retry`,
  and where to fix it its `Fix` (`core.FixSetting(group, key)`): never in the text. If the fix isn't among the
  settings of the part that needs it, `Part` is that part's switch (`github.hints`). Down makes the container
  unhealthy; most problems are Degraded.
- **Never an error's text**: log it. A reason stored in the database reads through `failtext`.
- **Figures**: `Headline` for the one to three that `/status` and the module's row show, `Figure` for the
  rest, `Technical` for a count nobody can act on, which the dashboard folds away; a counter of losses is left out at zero. A time is a `core.At`, a link a `core.Link`, never text.
- **Lists** go through `AddAll`, `AddGroups` and `NewList`: 10, then *and N more*.
- **Test**: `healthtest.Golden(t, cases)`, one case OK and one per problem (`GOLDEN_UPDATE=1` writes
  the golden). `cmd/kei-kun` fails for a module without a golden, a queue missing from it and a fix that
  names no setting.

## Writing settings

A module's settings are one group: a struct, its defaults and a spec listing its fields
([ADR 0004](adr/0004-settings-in-database.md), [architecture.md](architecture.md#settings)). For a new
module:

1. A `Settings` struct in the package, with `Validate` returning `core.FieldError`s by key, by value
   (not pointer), joined with `errors.Join`; a cross-field rule names the field to change. An ID or
   list that must be set is a `Validate` rule: the kinds themselves allow unset. See
   [Field errors](#field-errors) for the message.
2. `DefaultSettings()`: safe values. Empty lists are `nil`; each call returns fresh
   slices, since the value becomes a read-only snapshot.
3. `SettingsSpec()`: one field per leaf of the struct, keyed `[a-z][a-z0-9_]*`, each in a section
   (`Opts.Section`, the key of the form's heading), a section's fields listed together;
   no on/off or shadow switch for the module, whose mode in the `modules` group is the only one
   ([architecture.md](architecture.md#module-modes)). Their
   text goes in the module's catalog file ([Settings text](#settings-text)). Bounds stay in
   `Validate`, not in the field's help.
4. A test: `settings.CheckSpec(SettingsSpec(), i18ntest.English(t))`, plus `Validate` cases checking
   the `FieldError` key of each rule.
5. `New` takes `core.Source[Settings]`; read `Current()` once per use.
6. Rebuild derived state by comparing what it came from, never at construction (anti-spam keeps the
   `DupConfig` its `Detector` was built from).
7. Tests pass `core.Fixed(...)`.
8. `main`: a field in `botSettings`; in `buildHost`, a group with problems registers
   `settings.Unavailable(name, problems)` instead of the module (with `shared`'s problems too if it
   takes `core.Source[core.Shared]`).
9. One entry in `main`'s `settingsList` (`cmd/kei-kun/settings.go`): the spec and the `botSettings` field. The bot registers it from there and the CLI
   (`kei-kun settings`) describes it from there; neither it nor the dashboard page needs further code.
10. Document the keys in `docs/<feature>.md`; records staff manage get their own table instead.

**Sections.** Every field has a section key (`CheckSpec` refuses a missing one, and a section
whose fields are split by another): the dashboard groups the form by it, in spec order, under the
section's message. Name it after what the fields do, in a word or two (`honeypot`, `duplicates`,
`log_channels`; their titles `Honeypot`, `Duplicate messages`, `Log channels`).

**Settings that depend on another.** A setting that counts only with some choice of another one names it:
`Opts.When: settings.When{Key: "announce", Values: []string{"channel"}}`, without `Values` for a kind
other than an enum (any value: a switch on, a channel set, a list not empty). The form then shows it only
with that choice. The other one is listed first, in the same group (in the same record, for a record
field); `CheckSpec` refuses anything else. It hides the field and nothing more: the value is stored and
validated either way, so the feature checks the other setting itself, and its health reports no problem
with a value it doesn't use. Leave it out where the setting still counts for something else.

**Other words.** `Search: true` in `settings.Opts` takes a message `<group>.settings.<key>.search`: what people call the setting
and its label doesn't say, separated by commas, for the dashboard's [search](dashboard.md#search). A setting without is found by its
label, choices and help. A feature's mode in the `modules` group and every scope (`core.Scope.Search`) have to have some: their
tests fail without.

**Access and scopes.** Who may do what is the access service
([access.md](access.md), [ADR 0018](adr/0018-access-control.md)): a feature declares capabilities
and scopes (`core.Capable`, `core.Scoped`), names one in `Command.Caps`, `ComponentCaps` and every
dashboard route's `r.Need`, and asks `In(member, scope)` through a consumer interface where a scope
applies; `Can` only where a check depends on data. Never read roles or permissions to decide access
in a feature (no permission-based "moderator" checks, no role-list setting of its own:
`TestNoAccessReadsInFeatures` fails for either); tests build a real service with `accesstest`. A
feature that acts on members and should leave some members alone declares a scope (anti-spam's
`antispam.exempt`, levels' `levels.no_xp`), asks `In` with the member from
`core.MemberFromCache`, and places the scope in its settings form with `Spec.Scopes`
(`settings.ScopeRef{Scope, Section, After, When}`): a list of groups and roles in that section, after the
field `After` or after them all, shown while the setting `When` names has that choice, as `Opts.When`. The form
edits it there; it is stored where every scope is, in the `access` group, and its `Editor` decides who may.

A small group to copy from is extension lookup's: [`SettingsSpec`](../internal/extlookup/settings.go), with its texts in
`locales/en/extlookup.json`.

Kinds: `Bool`, `Int`, `Duration` (`duration.Parse`: Go's syntax plus `d` and `w`, stored as
`duration.Format` writes it, whole units largest first, `1d12h`), `String` (`MaxLen` in runes; no control characters but newline
and tab), `Enum` (a `~string` type and its `settings.Choice` values, each a key part with a
label message),
`Channel`/`Channels` (`ChannelTypes` filters the picker), `Role`/`Roles` (IDs up to 2⁶³−1),
`Records` (a bounded list of records read and written as one value, such as the saved commands).
IDs and lists may always be unset (`null`, empty), meaning off. `Optional` lets a string be `""`; any other
string must not be blank nor start or end with whitespace, checked before `Validate` runs. `Words` marks a
string of words: extra white space and repeated words are dropped before those checks. `settings.ParseText` turns trimmed text (a
CLI argument, a form field) into a value of the field's kind; `""` unsets. `settings.FormatText` is
its inverse (every stored value's text parses back to it), which `kei-kun settings show` prints.

**Records.** `settings.Records(key, f, fields, opts)` is a list of at most `Opts.MaxItems` (1 to
128) records of a struct `R`, each of `R`'s leaves one field built with `Enum`, `Duration`,
`String`, `Channel` or `Roles` over `R`, with a label and help message (no section; `Optional` and
`MaxLen` for a string, `ChannelTypes` for a channel).
An item decodes from `R`'s zero value: an omitted duration is 0, an omitted channel unset, an
omitted string `""` (a problem unless `Optional`), an omitted enum a problem (the enum is
required). It is for a list that is always written whole; anything staff add, remove or edit one
at a time is a table. Its text is `warn duration=0; timeout duration=10m`; values are
single-quoted where needed (`'https://example.org/index.json' channel=''`,
[configuration.md](configuration.md#value-formats)).

A record has no identity of its own unless one required field is its **natural key**
(`Opts.NaturalKey`, at most one per `Records`; [ADR 0010](adr/0010-extension-repository-announcements.md)
§2): the group's `Validate` keeps it unique, compared normalised, and `FieldInfo.NaturalKey` says
so. Feature state may be keyed by it, in the feature's tables, and is deleted when its key
leaves the list; changing the key is removing one record and adding another. No feature state is
keyed by records without one.

**Further capabilities.** `Opts.Caps` names those a change of the field takes besides `settings.<group>` and, where `Protected`,
`settings.protected`: for a setting that hands out what the capabilities allow
([ADR 0035](adr/0035-saved-commands.md) §2). The settings API checks it, the CLI doesn't.

An example is moderation's saved commands ([`SettingsSpec`](../internal/mod/settings.go)).

`Validate` names a problem with one item's field by `core.ItemField(key, n, field)`, `n` from 1
(`core.ErrBetween(core.ItemField("saved_commands", 2, "duration"), time.Minute, duration.MaxTimeout)`): the CLI
shows `saved_commands.2.duration: must be between 1m and 27d23h59m`, the dashboard `Saved commands 2: Duration:
must be between 1m and 27d23h59m.` One about an item as a whole names `core.Item(key, n)`, one about
the list the key; a name past the value's last item is group-level.

### Field errors

A problem with a setting is a `core.FieldError`: the key (`Field()`) and a `core.Msg` from
`core`'s catalog namespace (`Msg()`; `locales/en/core.json`, [Messages](#messages)), built with
the message's constructor in `internal/core/messages.go` (`core.ErrAboveZero(key)`,
`core.ErrBetween(key, low, high)`), so no argument can be missing or of the wrong kind. Each
message's `{field}` placeholder is the setting itself, its subject. Both are unexported:
`WithField(key)` is the only way to change the key (a decoded value's, or one qualified by its
group) and changes the subject with it. A group-level problem is `core.TextError(text)`.

Each editor renders the message with the setting before a colon: the CLI and the logs
(`err.Error()`) in English with keys and values, the dashboard (`settings.FormMessage(p, fields,
err, names)`, `p` the request's printer) with labels, choice labels and role or channel names in
its locale, and a printer (`(*i18n.Printer).FieldError(err, name)`) in a locale. All go through `err.Render(name, text)`: a
`core.Namer` names a setting (`name(key, "")`) or one value of it (a choice, or a role or channel
ID in decimal) as a `core.Msg`, more than one value joined by `core.list`, and a problem with no
setting leaves out the subject with the colon and space beside it. The CLI and the logs stay English. An API
returning field errors takes the renderer (`webapi.FieldErrors(err, message)`).

```go
core.ErrAboveZeroWhen(keyDeleteMessages, keyAction, string(ActionSoftban))
// catalog:   {field}: must be above 0 when {setting} is {value}
// CLI:       honeypot_delete_messages: must be above 0 when honeypot_action is softban
// dashboard: Delete messages: must be above 0 when Honeypot action is Softban.
core.ErrBetween(keyDuplicateTimeout, time.Second, duration.MaxTimeout)
// CLI:       duplicate_timeout: must be between 1s and 27d23h59m
core.ErrTooLong(keyReply, 2000)
// catalog:   {field}: must be at most {max, plural, one {# character} other {# characters}}
// CLI:       reply: must be at most 2,000 characters
```

Argument kinds: `core.KeyRef` (another setting: its key, or its label), `core.ValueRef` (values
of a setting, an enum's as choice labels on the dashboard), `core.Quoted` (input, shown quoted), a
`time.Duration` (a `value` duration: `duration.Format`'s syntax in every locale), an `int` (in a `plural` or `{n, number}`, grouped), a
`snowflake.ID` of the setting (a role or channel, by name on the dashboard), a `string` for text
from outside the catalog. Reuse a message when one fits. A new one is a message in `core.json`
(placeholder types `Ref`, `Quoted`, `Duration` with `"format": "value"`, `int`, `ID`, `String`; `{field}` a `Ref`), then
`make generate` for its `Msg…` accessor, and an `Err…` constructor calling it with `KeyRef(key)`
as the field; a bound that may be a number or a duration takes one message per type (`between`,
`between_duration`) behind one generic constructor, their descriptions naming each other.
`TestCatalog` checks that every message has a constructor, that each constructor's arguments are
its pattern's placeholders, and that the pattern starts with `{field}: `; `TestCatalogPseudo`
renders each in `en-XA`. Write it lowercase, terse, without a final period or an explanation
(`{field}: must be above 0`, `{field}: lists {id} twice`). Never put a key, a label or input into
the text itself. `core.TextError(text)` (group-level) and `core.ErrText(key, text)` pass on an
error from outside the catalog as a `String` argument, untranslated. Tests check the renderings
(`antispam`'s `TestSettingsMessages`); golden files hold every constructor's English output:
`internal/settings` (CLI, `English`, dashboard with and without names), `internal/settingscli`
(`show` and a refused write) and `cmd/kei-kun` (qualified start-up problems, and every group's
`GET /groups` body), rewritten with `GOLDEN_UPDATE=1`.

### Settings text

A group's title, sections, labels, help and choice labels are catalog messages in the group's
namespace (its name: `locales/en/<group>.json`; `shared`'s and the `settings` namespace's files
are owned by `internal/settings`), with IDs the spec's keys derive ([ADR
0007](adr/0007-internationalisation.md) §5, `settings.MessageIDs`):

| Text | Message ID |
|---|---|
| Title | `<group>.settings.title` |
| Section | `<group>.settings.section.<section>`, a scope line's too |
| Label, help | `<group>.settings.<key>.label`, `.help` |
| Choice | `<group>.settings.<key>.<value>` (none for a `settings.LiteralEnum`) |
| Record field | `<group>.settings.<key>.<item>.label`, `.help`, `.<value>` |

Every field has a label and help. Keys, item keys, section keys and choice values are key parts
(`[a-z][a-z0-9_]*`); an item key, section key or choice value is never `label`, `help` or
`section`, a field key never `section`, and no group is named `settings` (`CheckSpec` refuses
each). They get no accessor: `settings.NewRegistry` takes the English (`(*i18n.Catalog).English`,
loaded once by `main` and by the CLI's `open`), and `Describe` and `Register` resolve each
`FieldInfo`'s `core.Msg`s through it, refusing a spec whose messages it lacks, so a missing one
stops the bot and the CLI. A bare `Field.Info()` has the text zero; a test reading labels or
choices calls `settings.Fields(spec, i18ntest.English(t))`. `cmd/kei-kun`'s
`TestSettingsMessagesUsed` checks the reverse: every settings message belongs to a group of
`settingsList`. Renaming a key renames its messages, in every locale; renaming a section key
touches only messages. The CLI shows the English title (`Title().English()`); the dashboard
renders the text in the request's locale.

A `settings.LiteralEnum` is an enum whose choices come from data, not code: each a
`settings.LiteralChoice` with a value of any form (`pt-BR`) and a label shown as written in every
locale (a `core.Literal`). Its choices derive no message ID and skip the key-part rule; only its
label and help are messages. `shared.locale` is one, its choices the shipped locales, each labelled
by the language's own name (`settings.SharedSpec(locales)`; `main` and the CLI map
`Catalog.Locales()`). With `Opts.StaleAsDefault`, a stored value the choices no longer list reads as
the field's default with a warning at start instead of invalidating the group; the document keeps
it, and a write setting the field must still name a choice. `shared.locale` uses it, so dropping a
locale from the manifest never takes the modules down.

## Messages

User-facing text is a catalog message ([ADR 0007](adr/0007-internationalisation.md)):
`locales/en/<namespace>.json`, owned by the package `"@@x-owner"` names. `make generate` runs
`cmd/i18ngen`, which writes `messages_gen.go` into each owner: one function per message, named
`msg` and the key in CamelCase (`dup_title` → `msgDupTitle`; `Msg…`, exported, for the shared `core`,
`common` and `webapi`), its doc comment the English pattern, its parameters the placeholders in pattern
order, and it returns the `core.Msg`.

```go
// msgDupTitle: "Duplicate spam: {copies, plural, one {# copy} other {# copies}}"
func msgDupTitle(copies int) core.Msg
```

Each placeholder's type comes from the message's `"@key"` metadata: `String` → `string`, `int` →
`int`, `num` → `float64`, `Duration` → `time.Duration`, `Size` → `core.Size`, `Ref` → `core.Ref`,
`Quoted` → `core.Quoted`, `Msg` → `core.Msg`, `ID` → `snowflake.ID`. A plural or `number` takes
`int` or `num`, a `select` takes `String`; a `Duration`, `Size` or `Msg` is a plain placeholder.
`Ref` and `ID` are for `core`'s messages only: a `Ref` names a setting by key or value unless the
editor's `core.Namer` names it, and an `ID` is a setting's role or channel, which the dashboard
names. `web-*` messages take no `Duration`, `Size` or `Msg` either: the dashboard formats its own
with `Intl`.

- **`Duration`** needs `"format"` in its placeholder (`{"type": "Duration", "format": "narrow"}`),
  which the printer reads from English at load:
  - `narrow` for embed fields, health values and the ping: `1 h 30 min`, `42 ms`;
  - `long` for reasons and sentences about what happened: `1 hour 30 minutes`;
  - `value` for a duration the reader types back (a range in a refusal, a settings bound): the
    settings syntax `duration.Format` writes, `1d12h`, the same in every locale.

  Narrow and long show the two largest non-zero units (`duration.Parts`), the rest truncated,
  milliseconds only under a second (`12 s` for 12.345 s), zero as `0 s`; round first where the caller wants
  (`ping.Round(time.Millisecond)`). Each unit is a `common.duration.<format>.<unit>` message, two
  joined by `common.duration.pair`.
- **`Size`** is bytes (`core.Size(n)`), shown in bytes under 1 KiB, then in the largest binary
  unit to one decimal without `.0` (`512 B`, `2.4 KiB`, `19 MiB`), through `common.size.<unit>`.
- **`Msg`** is another message, rendered in the same locale from the locale that supplied the
  outer one on: a list joined pairwise (`status.list`), an action's label.

`m.English()` writes every duration as `duration.Format` does, whatever its format, and a size as
`core.Size.English` does (the `en` printer's rule and units), so the CLI, the logs and
`healthcheck` read as the `en` printer except in narrow and long durations
(`TestEnglishAgreesWithPrinter`).

Keys are `[a-z][a-z0-9_]*` parts joined by dots; placeholder names are `[a-z][a-z0-9_]*` and become
camelCase parameters (`max_len` → `maxLen`; a Go keyword, `core`, `time` and `snowflake` get a
trailing `_`), a part that is one of revive's initialisms as Go writes it (`not_id` →
`MsgNotID`, `user_id` → `userID`, `role_ids` → `roleIDs`), adjacent ones of one type grouped. Settings messages (keys under `settings.`,
[Settings text](#settings-text)) and `web-*` namespaces get no accessor. The generator refuses a catalog whose accessors wouldn't compile: two
keys or two placeholders giving one name, an accessor name or an imported package name the owner
already declares.

A `core.Msg` renders in English with `m.English()` (the CLI, the logs, every fallback; `core`
renders it with `msgfmt`, no catalog loaded) and in a locale with `(*i18n.Printer).Text(m)`.
`core.Literal(s)` is text from outside the catalog, the same in every locale and never parsed. Text
from outside the catalog inside a message (an error's text, user content) is a `String`
argument.

`make i18n-check` (`i18ngen -check`, also the end of `make generate-check`) fails when a generated
file differs from what the catalogs give, and when nothing refers to an accessor: in its owner (for `core`, `common` and `webapi`, anywhere in the
module), counting identifiers that resolve to it, not fields, methods, struct literal keys or
locals of the same name, and only files the host's default build compiles (no tests, no generated
files, no `vendor/`, no nested modules). A call to an accessor that doesn't exist is the compiler's
error. Add a message and its first call together, then `make generate`. `i18ngen` exits 0 when done
(and for `-h`), 1 on findings, 2 on a usage error.

It also checks the catalogs (ADR 0007 §9), each finding as `<file>: <key>: <problem>`:

- **Loading**: `locales/` loads as the bot loads it (`i18n.Load`: the manifest, JSON, keys, every
  message parsing); when it doesn't, that is all it reports, with the apostrophe finding below for
  a message that doesn't parse because of one. A locale directory `locales/locales.json` doesn't
  list is a finding.
- **English**: every message has a `description`; a `"@key"` object has only `description`,
  `placeholders`, `x-max`, `x-discord` and `example`, and belongs to a message; settings and
  `web-*` messages declare their placeholders as the others must for their accessors; a `web-*`
  owner is a directory; `x-max` is a positive integer; `x-discord` is `description` or `choice`,
  its limit Discord's 100 characters (`x-max` may lower it); a message with placeholders and a
  limit has an `example` giving each placeholder a value of its type (a number for `int`, `num`
  and `ID`, an integer of bytes for `Size`, rendered as English writes it, a string otherwise);
  a `Duration` placeholder has a `format` of `value`, `narrow` or `long`, and no other type has
  one; markup doesn't span a plural's or select's cases
  (`i18n.MarkupAcrossCases`, as the `i18n` tests).
- **Translations**: keys, namespaces and metadata (`"@key"`, `"@@x-owner"`) English lacks or
  only English has are findings; missing or empty messages are coverage, printed per locale and
  namespace (`i18ngen: coverage: de/antispam.json: 8 of 12 translated; missing: …`, or `none of
  21 translated`). Placeholders have English's names and kinds, except that an `int` or `num`
  placeholder may be plain, `number` or `plural` (but an English plural doesn't become plain); a
  `select` stays one, with English's cases.
- **Every locale**: a plural uses only `=N`, `other` and the categories `x/text` gives the locale
  (also `many` for `fr`, `es`, `pt`, `it`); an apostrophe after a letter doesn't start quoted text
  (`l'{item}` swallows the placeholder: write `l''{item}`).
- **Markup parity**: the Discord markup in a translation (`i18n.Markup`, the pattern the
  pseudo-locale keeps: mentions, `<t:…>`, custom emoji, command mentions, `@everyone`, `@here`,
  code spans and blocks, links up to white space, `<`, `>`, `)` or `*`, without trailing
  sentence punctuation), with a plain placeholder by its name (`<@{user}>`), is English's: the
  same set over the whole message, and case by case, each rendering's markup is that of some
  rendering of English and the other way round. Past `i18n.Variants`' 1,024 combinations of
  cases the rest isn't checked, which is a finding.
- **Limits**: a message with a limit, rendered in each locale (in characters, as
  `discordfmt.Truncate` counts) without arguments or with the `example`'s (a `Quoted` one escaped
  into `common.quoted` of the locale, a shorter tag or English), fits it and isn't blank.

### API errors

A dashboard endpoint refuses with a `*webapi.Error`, returned (wrapped or not): `Status`, `Code`
and `Msg`, a `core.Msg` the dashboard renders in the request's locale when it writes the envelope.
A code listed in `internal/webapi/api.go` has a default message, `webapi.<code>` (`Not found.`),
used when `Msg` is zero; a code added to the list gets its `webapi.<code>` message
(`TestCodeDefaults`). Other wording is a `Msg`: a shared one from `webapi` (`webapi.MsgBadParam(name)`,
`webapi.MsgBadRange()`, `webapi.MsgTooManyIDs(limit, name)`), else a message in the package's
own namespace (`msgRangeTooLong(days)` in `modlog.json`). A code a feature defines
(`range_too_long`) has no default, so its `Error` always carries a `Msg`
(`TestNoZeroMsgOutsideList`). `Error()` is `code: ` and the English, for logs. Only the code is
wire contract: a message may be reworded or get another ID.

```go
return webapi.NotFound() // Not found.
return webapi.BadParam("from")
return &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Msg: msgEditStale()}
```

A section's test writes an envelope with a printer, `webapi.WriteError(w,
i18ntest.Catalog(t).Printer(), e, "")` in English or `i18ntest.Pseudo(t)` in `en-XA`; a dashboard
test injects `Deps.Locales`, `i18ntest.Fixed{Printer: i18ntest.Pseudo(t)}`, and checks each
message with `i18ntest.NoEnglish`.

The rest of the dashboard's server text is rendered the same way, per request: a section's
navigation heading is its provider's `Title()`, a `core.Msg` from its own namespace
(`section_title`: `msgSectionTitle()`), which `/api/me` renders; the plain-text pages outside
`/api` are `dashboard.page_*` messages, or `webapi`'s where the wording is the same
(`webapi.MsgNotFound()`), written by `writeText` with the request's printer.

### Choosing a printer

Every Discord output takes exactly one printer from `i18n.Locales` (ADR 0007 §2), which a module
declares as a consumer-side interface and its tests fill with `i18ntest.Fixed`:

| Output | Printer |
|---|---|
| Ephemeral reply, follow-up or edit; modal; autocomplete choices; the host's error reply on an ephemeral or unsent response; a DM sent because of the recipient's own interaction | `ForInteraction(i)`: the member's Discord language, the server's, English |
| Non-ephemeral reply; an edit of a message others see (a component on a public message, the host's error reply on a public deferral); channel, log and alert posts; every other DM; audit-log and case reasons and other text stored once rendered | `ForServer()`: the server's language (`shared.locale`), English |
| Dashboard API responses | `ForRequest(r)`: `Accept-Language`, the server's, English |
| Command, option and choice descriptions | `Descriptions(m)`, at registration: each Discord locale whose catalog has the message |
| The CLI, logs, `healthcheck` | `m.English()` |

Visibility is the message's, not the command's. A printer is built per output and not kept: a post
is rendered when it is built, so a change of `shared.locale` applies from the next one. A test that
text follows a locale renders with `i18ntest.Translated(t, tag, messages)`, the shipped catalogs plus
a test locale holding only `messages`, and `i18n.NewLocales(catalog, shared)` over
`i18ntest.NewSharedLocale(tag)`, a shared source whose locale the test changes with `Set`.

## Writing a query

Queries are SQL in the owning package's `internal/<package>/queries.sql`; sqlc
([ADR 0005](adr/0005-generated-queries-with-sqlc.md)) checks them against the migrations and generates
typed Go into `internal/<package>/internal/queries`, which only that package can import.

1. Add the query to `queries.sql` under a `-- name: <Name> <kind>` line: an UpperCamelCase,
   verb-first name matching the function that will wrap it, and `:one`, `:many`, `:exec` or
   `:execrows`. Comment lines right after it become the method's doc comment.
2. Name every parameter sqlc can't name from a column (casts, expressions, CTEs) with
   `sqlc.arg(name)`, or `sqlc.narg(name)` if it may be NULL. A parameter that is never NULL but goes
   into a nullable column gets a cast (`sqlc.arg(x)::bigint`) so it isn't a pointer.
3. `make generate`. An unknown table or column, a type mismatch or an ambiguous name fails here.
4. Wrap it in the package's `queries.go`: convert snowflakes with `db.ID64`/`db.FromDB`, encode and
   decode JSONB (`[]byte`), map zero values to `nil` where the package means "none", turn
   `pgx.ErrNoRows` into `(zero, false, nil)`, read a refused second row with `db.IsUnique`, escape a search
   with `db.EscapeLike`, and wrap errors with context. Call it as
   `queries.New().Name(ctx, q, …)` with the `db.DBTX` you were given; transactions are the caller's.
   Generated types stay inside the package.
5. Test the wrapper against Postgres (below).

A new package that owns tables adds an entry to `sqlc.yaml` (copy one; `TestQueryFilesGenerated`
fails until it's there). A schema change is a migration plus `make generate`. Commit the generated
files; never edit them, `make generate-check` fails on any difference. Generated types are
`int64` for `BIGINT`, `int32` for `INTEGER`, `time.Time` for `timestamptz`, `[]byte` for `jsonb`, and a
pointer for anything nullable. Cast every computed column (`count(*)::bigint`, `(a || b)::jsonb`,
`coalesce(x, 0)::bigint`): sqlc can't always infer an expression's type and then generates
`interface{}`. When SQL may still be hand-written:
[code-standard.md](code-standard.md#sql).

### Deleting a member's data

A table with anything of a member's (their ID, name or words) needs a decision on what **Delete data** does to it
([ADR 0013](adr/0013-dashboard-history-and-actions.md) §18). The owning package's
`DeleteMember` deletes the member's rows, or empties their columns where the row belongs to something else;
what they did as staff stays. A module that holds such data in memory and writes it later gets a `Settle` that writes it first,
called in `cmd/kei-kun/memberdata.go`. `cmd/kei-kun/memberdata_test.go` lists every table, and fails for a new one:
add a row of a member's to `memberRows`, or the table to `notPersonal`. It doesn't see a new column of a table it knows:
one that holds something of a member's goes into `memberRows` by hand.

## Testing

Run `make test-db` before pushing; CI runs the same script, `scripts/test-db.sh`, with `-shuffle=on`:
the same server, and database tests that would skip fail.

**Unit tests** (no Discord, no database, no network) are required for:

- all decision logic: what to do with an event (anti-spam decisions, matchers, permission checks,
  XP maths, parsing of commands and audit entries);
- every embed or message builder: titles, fields, truncation to Discord's limits, escaping of user text;
- configuration parsing and validation, including each error;
- anything with edge cases in time, Unicode or limits.

**Integration tests** against Postgres are required for every query and migration: each query (its
wrapper in the owning package's `queries.go`) gets a test that writes, reads back and checks the edge cases (missing rows, conflicts, constraint
violations, ordering, concurrency where it matters). Use `internal/testdb`:

```go
func TestSomething(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t) // own database, all migrations applied, dropped after the test
	...
}
```

A migration on `main` is never edited, only followed by a new one: goose doesn't run a version again
that a database has applied.

The first `Pool` on a server migrates a template database; each `Pool` is a copy of it.
Changed migrations get a new template, and building it drops the ones no test process uses.
`testdb.URL(t)` gives a bare connection URL with its own empty schema when a test needs to run
migrations itself. Tests of `internal/db` are in the external package `db_test`, because `testdb`
imports `db`. `TestTableOwners` there checks that each package's SQL (its `queries.sql` and any
hand-written SQL in its Go files) only names tables its migrations own (`-- owner:` lines) or that moved to it (`movedTables`).

**Discord side effects** (bans, posts) are tested with `internal/discordtest`: `discordtest.Rest`
records every REST call (method, IDs, audit log reason, whether a deadline was set and whether
the context had already ended, message and files; interaction edits through `Edits`)
and fails chosen calls on request (`Fail`, `FailWhere`) or holds them until their context ends
(`Block`, a request stuck on a rate limit); `discordtest.Client(r)` is a real `bot.Client`
around it whose caches hold the bot's own user, so `ID()` works; `GuildMessage`, `MemberJoin`,
`AuditLogEntry`, … build the events disgo dispatches, and `Slash`/`Interaction` build interactions
from Discord's JSON with a recording responder. The characterisation tests of `antispam` and `modlog`
(`honeypot_test.go`, `duplicates_test.go`, `messages_test.go`, `members_test.go`) send events this way
through a real host with `Inline: true` against `testdb`, flush the queued log posts after each event
(`logpost.Poster.Flush`), and pin the REST calls, rows, alerts, timestamps (a fixed clock) and the exact
number of error-level log records of every path. Only their `newHarness` knows how a module is built:
modules take `discordtest.Rest` (through `logpost.New(r, clock, log)` for posts), `client.Caches`, the
client itself (`ID()`) and the clock like `main` passes the real ones.

**The seam test** ([ADR 0014](adr/0014-action-queue.md) §2) holds every module with handlers or
a chain step to the rule that handlers never call Discord. `r.Forbid(tb, allow...)` on a
`discordtest.Rest` opens a window that fails the test on any REST call made until the returned
`done` runs, whichever goroutine makes it; every call is still recorded and goes through. `done`
also runs at the test's cleanup. It sees only REST wired through that same `discordtest.Rest`: a
module that posts through `logpost` (built on it) is covered, a fake of another interface isn't.
It covers synchronous handler calls: a goroutine a handler spawned may call after `done` unseen,
so the seam relies on the rule that a module starts no goroutines for events, and a test whose
handlers wake a job calls `synctest.Wait()` before `done()` (`cmd/handlercheck` follows a `go`
statement's call like any other, so a spawned blocking call is flagged, but it doesn't flag the
`go` statement itself).
`discordtest.Allow(method, why)` lets a named exception through, `why` naming it and its ADR
(none is allowed today; one would read `discordtest.Allow(discordtest.Method…, "<the exception>,
ADR <n>")` and need its own design gate). The test builds the module with no jobs started (register a wrapper with only the
listener or chain step, as `modlog`'s and anti-spam's seam tests do), so no log post is sent and
no queued action runs; sends every event type the module subscribes to and the cache-miss variants
that reach different code inside the window (the tests of a `Listener` compare
`core.Subscriptions.List()` with the event types they send, so a new `core.On` fails until it is
covered); then, after `done()`, runs the queued work (`Flush`, `Drain`, the job) and checks it as
the other tests do. A listener's other slow dependencies (an
HTTP check, a member request) are fakes whose calls the test checks are zero inside the window.
A REST call the seam test finds on a handler path is a design question, not a quick fix: it goes
to a design gate (ADR 0014 §9).

**Translated text** is checked in the pseudo-locale `en-XA` (ADR 0007 §10) with
`internal/i18n/i18ntest`: render the output (a reply, an embed, a reason) through `i18ntest.Pseudo(t)`
and pass the texts to `i18ntest.NoEnglish(t, texts...)`. A message comes out accented and marked
(`⟦Ŝĥåðöŵ ɱöðé⟧`), each argument between sentinels, and a message passed as another's argument as
`i18n.Rendered`. `NoEnglish` reports:

- outside `⟦…⟧`, any text but white space, arguments and Discord markup (mentions, `<t:…>`, emoji,
  command mentions, `@everyone`, `@here`, URLs): a literal, a missing message (its ID or English
  pattern), a number or an emoji written by code, however short;
- inside `⟦…⟧`, each run of three or more ASCII letters outside Discord markup, code spans,
  identifiers joined by `_` (`not_found`) and values starting with a digit (`1d12h`).

It doesn't see English of one or two letters inside a message, nor anything inside an argument
(user content and values), nor a nested message passed as a plain string rather than `Rendered`.
In a message, markup and code must not span a plural's or select's boundary (`MarkupAcrossCases`,
checked on the shipped catalog).

**Scale tests** check a dashboard list's queries against a table seeded to the sizes of [ADR
0013](adr/0013-dashboard-history-and-actions.md) §15 (1 M `message_log` rows, 250,000 cases, 750,000
`member_events` rows) by plan shape, never by time: the named index, no sequential scan of the
history table, and bounds on the rows read (`RowsRead`: rows returned and filtered out) and the
buffers touched (`Buffers`, which also sees index entries walked past without fetching their
rows). They are named `TestScale…`, call `testdb.Scale(t)` first (it skips unless `make
test-scale` set `KEIKUN_TEST_SCALE`), fill the table with `testdb.Seed` (streamed through `COPY`,
then `ANALYZE`) and read plans with `testdb.Explain` and `testdb.ExplainGeneric` (the generic plan
pgx's cached statements may switch to; inside a `db.Read`), `Plan.JSON` for the branch
description. Each list's slice carries its own; `testdb`'s `TestScaleKeyset` is the pattern. The
throwaway server keeps its data in RAM (tmpfs), so `make test-scale` runs one package at a time
(`-p 1`).

The host's scale tests ([ADR 0014](adr/0014-action-queue.md) G9) run under the same target without
a database: the hard cases of the shard byte bound (a raid, a gateway resume, a database outage,
shutdown with full queues, one hot channel) on a simulated clock (`testing/synctest`), with the
default limits, the real size estimate, decoded copies of the corpus's message shapes and handlers
that sleep their simulated duration. They check the heap growth (`HeapAlloc` after GC), the
counters and the warnings, and that the estimate of the raid reply (the corpus's reply with 10 attachments and 90 mentions on both
sides, ~174 KiB estimated) stays under 100 µs.

**Live tests** (`TestLive…`) talk to Discord with a bot in a test server and skip unless their
variables are set; they are not part of any target or CI. Anti-spam's `TestLiveBanBucketHeaders`
fetches one throwaway user (not in the server) as a member three times, logging the member
route's rate-limit headers and its answer (a 404 with code 10007, `Unknown Member`; ADR 0014 G2),
then bans and unbans them three times and logs the ban route's rate-limit headers
([ADR 0014](adr/0014-action-queue.md) §8):
`KEIKUN_TEST_LIVE_TOKEN=<bot token> KEIKUN_TEST_LIVE_GUILD=<server ID>
KEIKUN_TEST_LIVE_BAN_USER=<user ID> go test -run '^TestLiveBanBucketHeaders$' -count=1 -v
./internal/antispam/`.

`testdb` creates `pg_trgm` in the test database's `public` schema before the migrations run, as
production's database has it; migrations name its operator classes schema-qualified
(`public.gin_trgm_ops`). `TestDatabaseLocale` in `db` fails when the database's `LC_CTYPE` isn't a
UTF-8 locale ([operations.md](operations.md#postgres-version)).

The shared test helpers are packages of their own, which only tests may import (depguard rule `test-only`;
[architecture.md](architecture.md) lists them). Use them before writing a local one: `goldentest.Check` for a golden file,
`clocktest.New` for a clock, `logtest.Log` for what is logged, `settingstest.NewLive` for settings that change,
`i18ntest.Fixed` for the locales, `peopletest.Names` for people's names, `discordtest.RESTError` for an answer of Discord's.

Log posts are queued: a test that checks posts calls `Flush` on its `logpost.Poster` (built without the
send job) before reading `discordtest.Rest`. Posts flushed together are coalesced as in production.

**Modules** are tested by calling their handlers directly (`m.onDelete(ctx, ev)`, `m.OnMessage(ctx,
msg)`) with `discordtest`. Dispatch (ordering, shards, drops, timeouts, the chain, interaction replies,
shutdown) is covered once, by the tests of `internal/host`; a test that wants the whole path builds a
real host with `host.Config{Inline: true}`, which runs each event to completion inside `OnEvent`.

Conventions: table-driven tests, `t.Parallel()` where safe, helpers with `t.Helper()`, fakes over mocks,
no sleeps. See [code-standard.md](code-standard.md#tests).

## Commits and branches

One branch per slice or fix, with the commits the [code standard](code-standard.md#commits) asks for. Its description states the
result of the [architecture check](#architecture-check). CI (`.github/workflows/ci.yml`) must be green before merge.

## Releases

A signed version tag on a commit of `main` whose CI is green publishes the image
(`.github/workflows/release.yml`): `ghcr.io/hazptr/kei-kun` for amd64 and arm64, tagged `1.2.3`, `1.2`
and `latest`; and the image reader, `ghcr.io/hazptr/kei-kun-ocr`, for amd64 only, tagged alike. A pre-release tag (`v1.2.3-rc.1`) gets only its own tag.

```sh
git tag -s v1.2.3 -m v1.2.3 && git push origin v1.2.3
```

The binary reports the tag as its version (`/status`, the log's `running` line). The package's
visibility is set once on GitHub (Package settings): public, or deployments `docker login ghcr.io`.

## Private docs submodule

`private-docs/` points at a private repository with operational notes for the maintainers. It's marked
`update = none`, so ordinary and recursive clones skip it, and nothing in the build or tests uses it.
With access: `git submodule update --init --checkout private-docs`.
