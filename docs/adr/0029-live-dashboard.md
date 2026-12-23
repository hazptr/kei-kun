# 0029. Live dashboard

- Status: Accepted (2026-12-22)
- Date: 2026-12-22
- Deciders: the maintainer

## Context

The maintainer: "can we also fix the dashboard design so that you dont have to refresh it manually?"
Most pages load once. Someone watching cases, the message log or a settings page doesn't see what other
staff and the bot do until they reload.

What the code does today:

- Only the overview (30 s), the rewards while role syncs wait and stickies being posted (3 s), a restart
  under way (2 s) and the signed-out screens poll. Other queries refetch when their page opens or the
  window regains focus.
- Edits aren't safe against a refetch. The Access page and the module modes read the revision they save
  against from the query cache at the moment of saving, so after a refetch a save overwrites the other
  person's change. A tag's edit sends no base at all. An auto response's form starts over when its rule
  changes. The tag, rewards and emoji pages replace an open form with an error when a refetch fails.
- A `GET` in flight while a save finishes puts the old data back in the cache.
- Every request moves the session's `seen_at`, so the overview's poll keeps an unattended tab signed in
  for the full 7 days.

Scale: a handful of staff at once; 50,000 members, 100,000 messages a day, 512 MiB.

## Options

1. **Every query polls, every 10 s by default.** One setting of the query client; a new page is live
   without doing anything. The member page's six queries make 36 requests a minute, about 48 with
   `/api/me` and the navigation, of the 240 a person has. Ten visible tabs are about 8 requests a second.
   Unchanged answers keep the same data object, so nothing renders again.
2. **A change feed**: triggers that `NOTIFY`, a listener connection, topics, and a small route the pages
   poll (or a stream) to learn what to refetch. Changes show in about 3 s and quiet pages cost almost
   nothing. It costs a migration per owner, one more Postgres connection, a core service with a health
   row, a topic on every route and query, and its own polling loop; a wrong topic makes a page quietly
   stale. Applying `kei-kun settings set` to the running bot was part of it and would be its own ADR.
3. **Do nothing**: staff keep reloading.

## Decision

**Option 1.** Revisit option 2 if 10 s proves too slow or the load shows; §2 to §4 would stay as they are.

### 1. Polling

`createQueryClient` sets `refetchInterval: 10_000`. Exceptions sit on the query:

| Interval | Queries |
|---|---|
| 60 s | channels, roles, emoji, the member check, message lists with a text filter |
| 30 s | `/api/me`, the settings groups |
| none | searches, previews, the resync count, people's names |
| their own | setup, brand, a restart under way, the rewards' and stickies' 3 s |

- A hidden tab makes no requests; one that becomes visible refetches what is stale.
- Until §4 is built, `useList` and the member timeline set `refetchInterval: false`: an interval
  refetches every loaded page.
- `When` and other relative times take the time from one shared 30 s clock.
- The overview's *Refresh* goes.
- What another process writes to the settings still shows after a restart, as today: the settings and
  access pages answer from the registry's snapshot.

### 2. The server

Two additions, nothing else:

- **Idle expiry.** A request moves `seen_at` only if it is a change or carries `X-Active: 1`. The API
  client sends that header when there was input (pointer, key, touch, scroll) or a page load since the
  last successful request that carried it. A tab left alone for 24 hours is signed out. The absolute
  7 days are unchanged.
- **The app's version.** `/api/me` gains `app`, a hash of the built `index.html`, which names every asset
  by its content hash. When it differs from the first one the tab was given, the app shows **New version**
  with *Reload* and stops polling. It never reloads by itself: a form that forgot to report its edits
  would lose them.

### 3. Forms

**A form edits a base: the record it started from, fixed at the first edit.** A refetch never moves the
base of a form with edits, and a save sends that base, never what the cache holds by then. Every edit
form uses the one shared base (`web/src/app/form-base.ts`):

| The stored record moved and the form | The person sees |
|---|---|
| has no edits | the new values, in place; the focus stays |
| has edits | the edits untouched and at once the notice a refused save shows: who or what changed it, when, and a way to take it. Save is off until then |
| has edits and the record is gone | the edits untouched, "Deleted", Save off |

- **Only a newer version counts as moved.** An answer that arrives late with an older one raises nothing.
  An emoji has no version (Discord keeps none), so its base is the value itself.
- **A save cancels its query's running fetch before it writes its answer to the cache**, and never puts
  an older version over a newer one.
- While the form's own save is in flight a new version raises nothing.
- **The API refuses a stale base** (`409` `conflict`); the notice only comes earlier. Every edit that
  replaces what someone else may have changed carries its base, tags (`baseUpdatedAt`) and emoji
  (`baseName`, `baseRoles`) included.
- A settings group keeps the edits on *Reload* and marks the keys both changed; the other forms *Discard
  and reload*.
- One document can hold many records (access grants, module modes). The base then follows changes to the
  others by itself; only a change to the record being edited is a conflict.
- New, add and import forms have no base: refused saves show as now.
- **Pages render the data they have.** An error replaces a page only when it has none.

### 4. Lists

A live list shows new rows and never moves what someone is reading.

- **Newest first** (cases, messages, audit, binding, the timeline, access history): only the first page is
  fetched. Rows on screen get their new content in place. New rows go in when nobody is reading; else a
  button stuck under the header says **3 new** (**50+ new** when the first page has no row in common with
  the list) and applies them, scrolls to the top and moves the focus to the list. *Reading* means the top
  of the list is out of view, or it holds the focus, a text selection or an open menu. The button is
  announced politely once per appearance. *Load more* continues from the fresh first page.
- **By name or type** (tags, auto responses): every loaded page, in place. They change by hand, a few
  times a day.

Known limit: rows past the first page of a newest-first list keep their content while someone reads there.

## Consequences

- A change shows within about 10 s on every visible tab. Quiet pages repeat cheap queries.
- No migration, connection, service or dependency.
- A new page is live by default; a new form is safe when it uses the shared base, and a new edit route
  takes a base.
- An unattended tab is signed out after 24 hours.
- CLI settings changes need a restart, as now.
- Dated entries in [0006](0006-dashboard-web-foundation.md), [0013](0013-dashboard-history-and-actions.md),
  [0018](0018-access-control.md), [0019](0019-dashboard-first.md) and [0022](0022-emoji.md).

### Slices

1. **`form-bases`**: §3. It fixes lost updates that exist today, so it lands strictly before any polling.
   *Done*: for each form, Vitest for two people saving, a refetch during an edit, a `GET` landing after a
   save and a failed refetch; API tests that a stale or missing base is refused; screenshots of the notice.
2. **`live`**: §1 and §2. *Done*: Vitest on fake timers for the default, each exception and a hidden tab;
   an unchanged `seen_at` without `X-Active`, a session idle for 24 h ending under a polling tab; the
   banner.
3. **`live-lists`**: §4 on every list and the timeline. *Done*: Vitest for reading by scroll, focus,
   selection and menu, the counts and *Load more* during a refresh; a scripted raid of 400 cases watched
   on a desktop and at 390 px.
   *As built*: another list of the page in use counts as reading too, since rows coming in above it would
   push it away; a member's cases and messages follow the same rule. Tags and auto responses are asked for
   every 10 s for each page loaded, so a long list makes no more requests than a short one.

Branches in flight merge in any order. Read-only pages need nothing; a page with an edit form adopts the
shared base ([development.md](../development.md#edit-forms)).
