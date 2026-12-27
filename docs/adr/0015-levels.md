# 0015. Levels: XP, role rewards, /rank and /leaderboard

- Status: Accepted
- Date: 2026-12-13
- Deciders: the maintainer

## Context

Members earn XP for chatting, reach levels, get roles at chosen levels and look up their rank. The module replaces Amari and
takes over its XP, so what members already have must survive the change.

It is built for 50,000 members and 100,000 messages a day, in bursts of tens a second and raids of a thousand accounts. It
sits on the busiest path of the bot, in a container with tens of MiB to spare. What members see, and how staff run it, is in
[levels.md](../levels.md).

## Options

- **A. Where an award is written.** One statement each: a stalled database stalls every message. Redis: a new service for one
  counter. Chosen: in memory, written in batches by a job; a crash loses some seconds.
- **B. How a level's roles are given.** From the flush job: a stuck Discord route stalls the saving of XP. From a queue in
  memory: what a shutdown, a full queue or a long pause drops is lost until the next level. Chosen: from a table read into a
  queue, written with the XP and deleted when done.
- **C. How spam is kept from earning.** Anti-spam tells levels whom it acted on: a new link between features for at most one
  award per raider in a cooldown, below level 1. Chosen: the message chain; anti-spam runs first and drops what it acts on.
- **D. Where XP changes are recorded.** As cases: changing XP isn't moderation and would count in a member's history. In the
  dashboard's audit log: it holds requests, and `/xp` is none. Chosen: a table of the module's own and a mod-log post.
- **E. How Amari's XP becomes ours.** E1, the XP as it is: the curves differ, so levels change and no longer match the roles
  members hold. Chosen: E2, the level and the progress through it; order is kept, because both curves rise.

## Decision

### 1. Place in the chain

Levels is the last step, so it sees every message anti-spam lets through. One that a tag answers still earns XP. The step
always passes, and makes no statement and no Discord call.

### 2. Settings

- **The curve is no setting**: changing it would move every member's level.
- **The defaults are MEE6's**, which Amari's users know: 15 to 25 XP, once a minute.
- **`reward_roles` is a switch of its own**, off by default. It lets the bot run next to another levels bot, and it leaves
  announcements of every level alone.
- **Staff earn like anyone.** Who doesn't is the scope `levels.no_xp` ([ADR 0018](0018-access-control.md) §13).

### 3. The curve

Level `L` to `L + 1` takes `5L² + 50L + 100` XP. The level is always computed from the XP, never stored. XP is capped at
1,000,000,000 (level 838) wherever it is written, so every value has a level and fits the arithmetic. The database has the
curve too, as `levels_cum`, so a statement can compare XP with the lowest reward; a test holds the two together.

### 4. What earns XP

- Only a member's own message, a reply included. Edits don't count.
- **A thread follows its parent channel.** With ignored channels set, a channel missing from the cache earns nothing, so that
  threads of an ignored forum never earn through a cache miss.
- One award per cooldown, however many messages: that is the only limit on a flood in one channel. The cooldowns are in
  memory, so a restart allows one early award; keeping them would mean reading 50,000 rows at every start.
- Cooldowns run on a monotonic clock, so a step of the system clock changes nothing.

### 5. The buffer and the flush

- **The buffer holds 100,000 members**, twice the server it is built for. Members bound it, not messages. Past the bound, new
  members' messages count nothing, and a notice in the mod log names them.
- **The flush runs every 10 seconds**, which is what a crash loses at most while the database answers. In an outage XP waits
  in the buffer.
- **Each batch has a number**, and its transaction moves `levels_flush.seq` from N − 1 to N. So batch N was saved exactly
  when the row says N, and a commit without an answer is neither lost nor counted twice.
- A failed batch is settled in a transaction of its own before the next is taken, so there are never two of unknown fate. A
  batch whose number isn't certain is kept without one and never taken for saved.
- Any other number means a restored database or a second bot: the batch is renumbered and counted once where it now goes.
- **At shutdown** the last flush leaves up to 5 seconds of its time to post the names of those whose XP it couldn't save.
  Their notices are ordinary posts: lost XP isn't moderation.
- A level-up counts only what the batch itself added, so XP set by staff or the import announces nothing.

### 6. Members who leave, and what is stored

- **XP is kept** when a member leaves (`xp.left_at`) and counts again when they return.
- **`reconcile` corrects `left_at`** from the member cache, for joins and leaves the bot missed. It skips its run when the
  cache holds under 95 % of the server's member count: a partial cache would mark thousands as gone, while the usual drift is
  a handful. A join or leave handled meanwhile wins over it.
- **`level_role_syncs`** has at most one row per member. Merging keeps the lower starting level, a full sync before any
  level, makes the row due now and raises its generation, `gen`.
- **`xp_changes`** has a row for each change by staff or an import. The rows are kept: they say why someone has their XP.

### 7. Role rewards

- **`stack`** gives every reward reached, **`replace`** only those of the highest level reached.
- **A level-up adds only the roles of the new levels**, so a reward role that staff took away stays away. **A full sync**
  makes the roles exactly right. It follows a return to the server, a changed XP and *Sync roles*. A join always queues it,
  because who rejoins has no roles, whatever the row says.
- A sync computes from the XP the member has when it runs. It writes to its row only under the generation it read; otherwise
  it would delete a sync that was merged in meanwhile and never ran.
- **Roles the bot can't give** are left out before the change is computed, so `replace` never takes a role without giving the
  next. Health names them. The reward isn't removed: staff see what they configured.
- **With `reward_roles` off, syncs due are deleted**, so turning it on changes roles only from then on. In Shadow they are
  logged. *Sync roles* catches up either way, and is refused while nothing would come of it.
- **A new reward changes nobody at once.** *Sync roles* gives it to those who passed the level; it costs Discord only the
  changes.
- The queue has no age limit and no notice for what it drops, because the row stays. Shadow posts nothing to the mod log: a
  post for each level-up would bury it.

### 8. `/rank`

The XP shown includes what isn't saved yet; the rank is the saved one, so it is up to 10 seconds behind. Where it answers is
[ADR 0033](0033-post-here.md).

### 9. `/leaderboard`

- Equal XP is an equal rank, ordered by user ID, so that pages are stable.
- **Pages go by position**, not by number. The button holds the last row with its rank, so the next page needs no count, a
  tie of 10,000 members costs no more than any other page, and buttons work after a restart. XP that changes in between may
  skip or repeat someone.
- Names in an image can't be tapped, so a menu under it lists the page's members, and picking one shows their card. Mentions
  as text don't resolve for members the reader's app hasn't loaded.

### 10. Changes by staff

`/xp` and *Adjust XP* are one function, under `levels.xp`.

- **A change first saves the buffer**, holding the flush, so it works on all the member has earned. If that fails, the change
  is refused. The price is a flush per change, a few a day. Level-ups found by it wait for the next flush's message, to leave
  the channel its turn (§16).
- **It is made once.** The interaction or the dialog gives it an ID, unique per moderator, so a repeat after a lost answer
  finds it done.
- **`set` on the dashboard is refused when another change came since** the one it was made on: it would replace what the
  moderator hasn't seen. XP earned since is no conflict, and adding and removing go on top of each other.
- A reason is required, because the record is there to say why. A change to the same XP is refused and not recorded.

### 11. The dashboard

- Every viewer sees what `/rank` and `/leaderboard` show everyone. The changes with their reasons need `levels.xp`.
- **Rewards need `levels.rewards` and Manage Roles.** A role at or above the viewer's highest is refused, as in Discord: they
  couldn't give it by hand. Removing one checks no rank, so that a reward the bot can't give can go.
- A search keeps everyone's rank among all members, not among the matches.

### 12. The Amari import

- **From the file Amari's website exports**, never from Amari's API: no key, no paging, no rate limit. The work is bounded by
  the file (20 MiB, 200,000 members), so it runs in the request, without a background job.
- **Amari's curve** is `35 + 20(L − 1)²`, found by comparing a full export. A row that doesn't fit it stops the import,
  because every level would then be wrong.
- **Refused as well**: another server's file, always; an incomplete export and a second import, unless asked for.
- **One transaction** under an advisory lock, so there is one import at a time across the bot and the CLI, and an interrupted
  one wrote nothing. It takes the `levels_flush` row first and then the members' rows by user ID, the order of every writer
  of many XP rows, so none of them deadlock; a flush waits and adds on top.
- The XP is replaced, not added: Amari counted the same messages. Members Amari lacks are left alone. No roles are synced:
  Amari gave them already. Rewards are compared in the report, never written.
- **The order of the change-over**: count beside Amari in Shadow; turn on the module and `reward_roles` while Amari runs, so
  nobody is ever without a bot giving roles; stop Amari; import; mark who left; then *Sync roles*, for what Shadow skipped
  and for the imported levels.

### 15. Memory

At the bound, the buffer takes some 5 MiB and a batch 3. A failed and a new batch exist together only at shutdown, so all of
it stays under 12 MiB, which a test holds. The cards' memory is in [cards.md](../cards.md#limits).

### 16. Announcements

- **A courtesy**: off by default, never stored, and dropped when late (a minute), over a limit or without permission. Drops
  are counted. None is made for a batch that turns out to be saved, nor at shutdown.
- **One message per channel in 10 seconds**, the flush's own pace, with at most 10 members, each once at the highest level
  reached.
- **It pings the members it names and nobody else.** In a channel of its own the ping is how they learn of it, and levels get
  rarer as they rise.
- A queue of its own, not the log's, whose posts may wait without limit. A channel that refuses is left alone for an hour.
- **`announce_levels` `roles` announces the reward passed**, if the bot can give its role, whether or not the member holds it. The
  line says which level they reached, which is true either way, and what they hold can't be told safely: a sync may have given the
  role before the flush, or the cache not know the member. It isn't sent by the sync itself, which may be retried for hours and
  no longer knows the channel. The cost: a role Discord then refuses was announced.
- **Text, not a card**: a mention pings only as text, and a card for each member would fill a busy channel.

### 17. Cards

`/rank` and `/leaderboard` answer with images. There is no text version beside them, but every fact is in the alt text.
The drawing, the avatars and the look are shared packages, one of each for the whole bot ([cards.md](../cards.md)).

- **Drawn in Go**, without a browser or cgo. `go-text/typesetting` shapes the text, since nothing smaller handles Arabic and
  the Indic scripts. The order of mixed text and the line breaks are the package's own: the library's put a number after
  right-to-left words on the wrong side. It stays at v0.3.3: the next two versions break joined Arabic letters, which `TestArabicJoined` guards.
- **Fonts are in the binary**, 8.5 MiB for every script many Discord users write in. Rare Han characters and small scripts
  are left out, and a name with nothing left is drawn as the username. Han has its Japanese forms: a font per region would
  add 5 MiB each.
- **Avatars** come from Discord's CDN alone. A card waits 1.5 seconds for them, then draws a letter instead.
- **The reward role on a card is one the member holds**, not one their level earns, so a card never claims what Discord
  doesn't show.
- **The look is a row of its own, `level_cards`**, not a settings group: it holds a file, and its form is its preview. A save
  carries the version it was made on. Its capability is `levels.cards`.
- **An uploaded image is stored only as a new JPEG** the bot wrote. Size is checked before decoding (4 MiB, 4 megapixels) and
  one is decoded at a time: a small file can hold minutes of work.

### 18. This week

- **Two columns on the member's row**: the week they last earned in, and its XP. A table per week, or a job that resets the
  counts, would be something to run at midnight and to miss while the bot is down. An old row isn't listed and starts over
  with the next award.
- **The flush writes them in the statement that writes the XP**, under the same batch number, so a week's XP can be neither
  lost nor doubled when the XP isn't. A batch that waited past the turn never overwrites a newer week.
- **XP belongs to the week of the member's last award in the batch**, taken when the batch is made. Exact weeks would need a
  second count per member in memory, for some seconds' XP a week.
- **Monday, 00:00 UTC, for every server.** No setting: nobody asked for another day, and a changed one would leave rows of
  two calendars.
- **What staff take is taken from the week too**, or a caught farmer would stay on top of it. What they give, and the import,
  isn't earned this week.
- **A page button carries its week**, so a press after the turn finds the new week's first page, not a mix of both.
- On the rank card it stands where the messages stood, which were blank for everyone whose XP was imported.

### 19. Styles

- **Two columns on the member's row**, a background and a color by name. Leaving, returning and *Delete data* then cover them
  without code.
- **A pick inserts the row when there is none**: a new member's first XP is in memory for up to 10 seconds, and an update
  alone would lose the pick. It writes no XP, so it needs neither the flush's lock nor its batch number.
- **Unlocked by level, checked when picked and when drawn**, never awarded. So nothing is back-filled after an import, nothing
  is announced, and a level that comes back brings the look with it.
- **The ladder is code and ends at level 20**: most members are at levels 0 to 5. Two short menus give more looks than one list
  of whole designs. No own images or free colors: somebody would have to moderate them.
- **Contrast is a rule of the drawing, not of the choice**: every built-in background is held to the light a rank card's texts allow, the
  server's own look too, so no combination has to be left out.

### 20. Badges

- **Worked out when a card is drawn, never awarded**: nothing to back-fill after an import, to announce, or to take back when
  it no longer holds.
- **Years count from the date Discord gives with the member**, not from one the bot keeps: who comes back starts again, and
  without a date there is no badge rather than a guess.
- **Fixed counts what a change closed**, as fixed replies do ([ADR 0027](0027-fixed-replies.md) §1), not GitHub's "completed", which is also
  the default when closing by hand. The GitHub module stores it with the filing; `main` hands levels the function that counts a
  member's, so neither feature knows the other and a card never asks GitHub.
- **No badge, no row**: most cards stay as they were. The row's words give way to numbers together, so its pills look alike in
  every language.

## Consequences

- A crash costs up to 10 seconds of XP. A crash during a database outage costs everything since the outage began.
- Reward roles survive restarts and pauses. Syncing a whole server can take hours when many roles change.
- Low-effort chatting earns like anything else; the cooldown caps it.
