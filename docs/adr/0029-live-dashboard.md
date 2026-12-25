# 0029. Live dashboard

- Status: Accepted
- Date: 2026-12-22
- Deciders: the maintainer

## Context

Staff watch cases, messages and settings while others and the bot change them. A page that loads once is soon wrong, and staff
shouldn't have to reload it.

Refreshing alone isn't safe. A form that starts over loses what someone typed, and one that saves against the newest version
overwrites a change nobody saw. A list that grows at the top moves what someone is reading.

A handful of staff use the dashboard at once. How it looks to them is in [dashboard.md](../dashboard.md#live-pages), how to
build a page in [development.md](../development.md#edit-forms).

## Options

- **A feed of changes**: triggers in the database, a listener and a route that says what to read again. Changes show in about
  three seconds and quiet pages cost nothing. But every route and query needs its topic, a wrong one leaves a page stale
  without a sign, and it adds a connection and a service.
- **Every page asks again**, every ten seconds by default. Chosen: a new page is live without doing anything, and the load is
  small for a few people. If ten seconds are too slow or the load shows, the feed can replace it; §3 and §4 would stay.

## Decision

### 1. Asking again

The interval is one setting of the query client. What changes rarely or costs more is asked for less often, and something
under way more often; each such interval sits on its query. A test counts what every page asks in a minute: five tabs of one
must stay under the server's limit for a person.

- **A hidden tab asks nothing**, and reads what is old when it is visible again.
- **A page shows the data it has.** A failed refresh never replaces it with an error.
- What another process writes to the settings shows after a restart, because the settings are answered from memory
  ([ADR 0004](0004-settings-in-database.md)).

### 2. Sessions and versions

- **Refreshing isn't use.** Only a change, or a request the app marks after someone clicked or typed, keeps a session alive.
  Else a tab left open would stay signed in.
- **A new version of the app is announced**, and the open page stops asking. It never reloads by itself, since that could lose
  what someone typed.

### 3. Forms

**A form edits the record it started from.** That base is fixed at the first edit. A refresh never moves it, and a save sends
it, never what was loaded since. All edit forms share one implementation (`web/src/app/form-base.ts`).

| The record changed, and the form | The person sees |
|---|---|
| has no edits | the new values, in place |
| has edits | the edits untouched, who changed what, and a way to take it. Save is off until then |
| has edits, and the record is gone | the edits untouched, "Deleted", and Save off |

- **The server refuses a stale base**; the notice only comes earlier. So every route that replaces what someone else may have
  changed takes a base.
- Only a newer version counts as changed. An old answer that arrives late raises nothing, and a save cancels its page's
  running read, which would put the old data back.
- Where one document holds many records, such as grants, only a change of the record being edited is a conflict.

### 4. Lists

A list shows new rows and never moves what someone is reading.

- **Newest first**: only the first page is asked for again, since the interval would read every loaded page. Rows on screen
  change in place. New rows go in when nobody is reading; else a button says how many there are and shows them. Someone is
  reading when the top is out of view, or when the list has the focus, a selection or an open menu.
- **By name**: every loaded page is refreshed in place, since these lists change by hand and seldom.

## Consequences

- A change shows within about ten seconds on every visible page. Quiet pages repeat cheap queries.
- A new page is live by default. A new form is safe when it uses the shared base and its route takes one.
- Rows past the first page of a newest-first list keep their content until the list is opened again.
- A tab left alone is signed out after 24 hours.
