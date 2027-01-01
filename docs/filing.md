# Issue filing

Package `internal/github/filing`, part of the `github` module
([ADR 0026](adr/0026-filing-issues-from-discord.md)). Members file GitHub issues from Discord with
`/issue new` or a button staff posted, as an account of the project's own that an administrator
connects. No issue waits for staff's approval; what staff can do afterwards: [Staff](#staff). The setting
`mode` starts as Off.

## Setup

On the dashboard, **GitHub → Filing** (`/m/github/filing`), which is there while GitHub is Off too. Its settings
are on the same tab; without a connected account the card *Account* comes first.
It needs `github.connect`, which only the owner and Administrators hold until it is granted
([access.md](access.md#catalog)). The card *Account* lists the steps with their links:

1. On GitHub, as an owner of the organization, invite the bot's own GitHub account as a *Member*.
   Signed in as the bot's account, accept the invitation: until then GitHub doesn't offer the
   organization as a token's owner. Then give the account the role *Triage* on each repository.
2. Enter the repositories as `owner/name` (or paste their address): 1 to 10, public, all of one
   owner. They don't have to be in `github.repositories`.
3. Signed in as the bot's account, open **Create token** (it can be copied to another browser). The
   form comes filled in: owner, *Issues: Read and write*, a year. Pick *Only select repositories* and
   the same repositories.
4. As the owner, approve the token under *Pending requests*, if the organization asks for that.
5. Paste the token and **Check**. The dialog shows whose token it is, its expiry and the account's
   role in each repository. **Connect** stores it.
6. Switch the forms on under *Forms*, and set *Who can file*: *Selected members* to try it with those under *Can file*, or *Everyone*.
7. *Filing button*, if wanted: pick a channel and **Post button** ([below](#the-button)).

The token is a second one: `GITHUB_TOKEN` ([setup.md](setup.md#github-token)) goes on reading the
index, has its own limits, and neither stands in for the other. Filing doesn't need it.

### Refusals

Every refusal stands at its field and says what to change.

| At | Refused |
|---|---|
| Token | none; not a fine-grained one (`github_pat_…`); the value of `GITHUB_TOKEN`; revoked or expired; not a user's |
| Repository | not `owner/name`; listed twice; of another owner than the first; more than 10 |
| Repository, as GitHub shows it | not found; access refused; renamed; private; archived; issues off; the token can't open issues |
| Connect | the token is of another account than the one confirmed: `409` `account_changed` |

Whether the token can open issues is asked with an issue that has no title, which GitHub refuses:
`422` means it may, `403` or `404` that it may not; any other answer shows as `Opening issues: not
checked` and refuses nothing. **Check**, **Connect** and **Test** ask; nothing on a schedule does. No check creates an issue.

GitHub tells no one a token's permissions or repositories, so a token with more than asked isn't
noticed (`Permissions: Not readable`). If it were stolen, the account's role is the limit: *Triage*
can't push. A repository the account can push to shows `Write access`; one where its role is too low
for labels, assignees and types shows `Labels: not set by GitHub`; one whose issues aren't searched for
duplicates `Duplicate search: off` and why ([Duplicates](#duplicates)).

### Afterwards

| Button | Does |
|---|---|
| Test | the check on the stored token and repositories, and reads the forms again. A repository GitHub doesn't answer for (`451`, `5xx`) shows so and stays as it was; the others are checked and cleared |
| Change repositories | other repositories for the stored token, through the same check and dialog |
| Replace token | connects again. The same token revokes nothing; another one replaces the old, which is revoked |
| Disconnect | deletes the token here and, with *Revoke token* ticked (the default), on GitHub |

**Revoking** asks GitHub to revoke the token once no request runs with it, and who it belongs to, until
GitHub refuses it. Until that is over the old token stays encrypted in the database, so a restart
carries on. Another token can't be replaced or disconnected with revoking meanwhile (`409` `revoking`).

| Shown | |
|---|---|
| Revoking | GitHub is asked again, at most every 5 minutes, until it takes the request (`202`), however long that lasts |
| Not revoked yet | 10 minutes passed without GitHub's answer; it goes on. Deleting the token on GitHub ends it |
| Revoked | GitHub refuses the token; shown for a day |
| Not revoked | the token still works 10 minutes after GitHub took the request: delete it on GitHub |
| Unreadable | the stored token no longer opened ([Token](#token)), so it couldn't be revoked: delete it on GitHub, unless it is the one connected again |

The link *Tokens* leads to the account's tokens. *Not revoked* and *Unreadable* stay, and keep health
Degraded, until **Dismiss**.

## Checks

The job `filing` reads the account and its repositories every hour, and every 5 minutes while GitHub
doesn't answer.

- **State** of the account: `ok`; `rejected`, GitHub refuses the token (revoked or expired);
  `unreadable`, the bot's `DISCORD_TOKEN` changed ([Token](#token)); `none`.
- A **repository** is unavailable while it is private, archived, gone, renamed, without issues or
  refused, or while its name leads to a repository with another ID than the one connected.
- **Expiry**: 21, 7 and 1 days before the token ends the mod log (`log_mod`) gets a post, each once,
  and health is Degraded. With no mod log set the
  post waits. An `unreadable` token is posted once too.

**Health** is in the `github` row: *Filing account*, *Account token expires*, *Filing
repositories* (available of all) and the queue *Issues*. Each problem leads to GitHub → Filing.
Degraded by an issue that waits for over an hour (not while the mode is Off), by issues that failed in the last 24
hours, by those that lost a label then in a repository where the account's role is still below Triage, by a rejected, unreadable or expiring token, a previous token that isn't revoked, an
unavailable repository, a form that is switched on but can't be offered, and three checks of the
account, reads of a repository or reads of its forms in a row that failed; a repository is named. Connecting starts those counts over. The row's `No GitHub token` is about `GITHUB_TOKEN` and the index alone.

The job runs in Shadow as in On; with the module Off nothing runs and the page is gone. In Shadow there
is no `/issue`, and the job `filing-send` doesn't run: what waits stays, and is sent once the module is On.

The job also drops drafts after 48 hours, the texts of issues 30 days after they ended, and blocks that
are over, every hour, in Shadow too. **With the module Off, or down for invalid settings, nothing drops them**: a module that isn't
built has no jobs ([ADR 0020](adr/0020-module-modes.md)). They go at the next start in Shadow or On; an
old draft is never offered again.

## Token

Kept in the table `secrets` (`internal/secrets`): AES-256-GCM with a new nonce per write, under a key
derived from `DISCORD_TOKEN` (HKDF-SHA256) and bound to the server and the secret's name, so a row
copied to another name or server doesn't open. No response, log line, audit row or error holds any part
of it: the code passes a `secrets.Value`, which prints and marshals as `[redacted]`, and only the GitHub
client reads its text (`TestRevealCallers`, `TestCanary`). `internal/redact` also removes text shaped
like a GitHub token from the log.

**A new `DISCORD_TOKEN` makes it unreadable**: connect the account again. Backups:
[operations.md](operations.md#the-github-account).

## Forms

The card *Forms* lists the repositories' issue forms, each with its switch (`settings.filing`; the
`filing` group's `forms`, [configuration.md](configuration.md#issue-filing)). They are read every 10
minutes and on **Refresh**, with the connected account:

- from `.github/ISSUE_TEMPLATE` on the default branch, or from the owner's `.github` repository when
  the repository has none, as GitHub does;
- `.yml` and `.yaml` but `config.yml`; Markdown templates aren't forms. At most 50 files of 64 KiB per
  repository;
- only what changed: the folder by its `ETag`, a file by its hash. A failed read keeps the last copy,
  and the card says for which repository and why.

Under a form that is on, *Closed duplicates* is how far back closed issues are shown as
[possible duplicates](#duplicates), saved on Enter or on leaving the field; a number alone is days. Switching a
form off forgets it, and the next one.

*Extension search* (`extension_search`, off by default) [asks members which extension they mean](#the-extension) when the one they typed isn't
recognized. Leave it off for a form about extensions that don't exist yet. It is there only for a form with a field for it: the
one the repository's *Extension fields* ([github.md](github.md)) find, which has to be a text field.

A new or renamed file starts off. A form that is on and no longer there stays in the list as `Missing`
until it is switched off.

A form can't be offered, with the reason shown, when it is not valid YAML or not an issue form, has a
field of a type the bot doesn't know, requires an upload, has a dropdown of more than 100 options, a
group of options with over 4000 characters in all, a label or default text over 4000 characters, or takes
more than 40 fields or 10 pages in Discord (package `internal/github/issueform`). A file whose YAML
aliases repeat it to more than 5000 nodes or 256 KiB of text isn't read further: `Not a valid form`.

A dropdown is always chosen from: up to four selects of 25 options on one page, each labelled with its
first and last option. An option over 100 characters is numbered, with its full text above.

## Filing an issue

One window and one message, written for somebody who reads little and doesn't know GitHub. `/issue new` (options `form` and `extension`,
autocompleted) or the button staff posted, all of it visible to the member alone:

1. **Form**: a list, only when several are offered and none was named.
2. **The form's window**: at most five fields, the title first. One with more takes several, each answered with how many parts are done and a
   green button to the next. A part that asks nothing isn't one.
3. **The message before sending**. Its first line says that the report isn't sent yet. Then
   - [the title](#title) and the start of the text, with the whole as `issue.md` when it is longer than 1000 characters. What the form hides, the
     boxes below and the line `_Filed from Discord_`, which would read as if it were sent, are left out of it;
   - [which extension is meant](#the-extension), when that isn't clear;
   - at most five [issues that may be the same](#duplicates), the open ones with *Same as #12*: it says that the member is done, and keeps the
     report for *No, mine is different*;
   - the form's boxes that *Send* confirms;
   - that it is public and by which account; whether the member's name is in it; that Discord's file links expire, when it has one.
4. **Send**, or *Change something*: the window again with everything filled in, or a list of the parts.

Nothing but *Send* is needed: the questions can be left alone.

**Checkboxes.** A group whose boxes are all required isn't asked. The message lists it in full, *Send* confirms it, and it is written ticked. The groups
together take at most 1500 characters, in the form's order; one that doesn't fit, or has a box that isn't required, is asked in the window.
Whether one is asked depends on the form alone.

**What was shown is what is filed.** *Send* carries a hash of the title, text, labels, assignees, type,
repository, account and name. The text is written again and compared; when anything changed (the form,
`show_reporter`, the member's name, the account) the message says that the report was not sent, and shows it as it is now.
When the form asks for something else now, it says that the questions changed and what is missing.

**A report may have two messages**, as `/issue new` always answers with a new one. Once it is sent from one, a button
of the other says what became of it, or that it will be sent soon. A second press on *Send* says the same and files
nothing more.

**Buttons of older versions** go on with the draft: *File anyway*, *Edit* and the pages as today's, *Discard* deletes it.

### The extension

It is what the answer to the repository's *Extension fields* says; on a form with *Extension search* the message asks about it when that names no
listed extension. It names one when the [hints](github.md#catalog) find any in it, or when it is an extension's name or package: as typed,
up to a bracket, or without version numbers and brackets. What `/ext`'s filters hide counts as listed.

The list has up to ten names, those [`/ext`](extensions.md#ext) finds for the same texts, else up to five spelled nearly like one (trigram
similarity of 0.5 or more). Nothing is asked without a word of two letters, or when nothing is found.

A pick puts the name before what was typed: `exemplria 1.4.3` becomes `Exemplaria (exemplria 1.4.3)`, and the title and the similar issues follow. In
a message from before, an answer that names an extension by now, or an extension that was removed, it changes nothing. An answer whose text would
get longer than Discord's 4000 characters isn't asked about.

**The option `extension`** fills in the field on the form's first page, with the name of the one chosen or the text as typed. It is kept while the form
is picked, unless it is too long for a button (about 40 characters, fewer in other scripts).

### Title

The extension's name is put before the typed title: `Http 403 error` is filed as `Example Scans: Http 403 error`. The
message before sending then shows `Your title was: Http 403 error` too. Nothing the member typed is changed or removed, and the name is added only when

- the answer of the repository's *Extension fields* names exactly one extension (packages of one display name count as one),
  found as for [duplicates](#duplicates), with a name of at most 60 characters; names the hints leave out, ignored ones
  and those of more than three packages, don't count as a second one;
- the title doesn't name it, in any spelling the [hints](github.md#catalog) know, and doesn't start with it; a name they can't
  find, under four letters or within text without spaces, is repeated when it stands later in the title;
- the form has no `title:` of its own;
- the repository is [searched for duplicates](#duplicates) and its *Extension issues* are on;
- the title stays within GitHub's 256 characters.

After a restart nothing is added until the extensions have been read; *Send* on an older message then shows the report again first.

### Drafts

One per member, the last one started; kept 48 hours after the last change, at most 60,000
characters, and 5000 per server. When the form changes, answers follow their field by its `id`,
else its label.

Whoever starts a report with one that isn't sent sees that one, and *Delete it and start a new one*, which deletes it and opens the form they pressed.
It deletes only that draft, and only when the new one may be started. *Same as #12* keeps the draft too.

`/issue mine` lists the member's last ten with their state. `/issue new` [isn't listed](commands.md#commands-that-are-off)
while filing is off, neither of the two while no form is on. A result that comes when the card can't be
edited any more (after 15 minutes, or a restart) is a DM in the server's language; with DMs closed only
`/issue mine` has it. A DM that fails for another reason is sent again after 1 minute, doubling to 1 hour,
ten times at most. Every try carries the same nonce, made of the filing's number and when it ended: one
whose answer was lost isn't a second message. Discord remembers a nonce for some minutes only.

### Who and how much

| Check | |
|---|---|
| `mode` | *Who can file*. Off: nobody, and nothing that waits is sent. Everyone. Selected members: those under *Can file* (`github.filing_only`; nobody to begin with) |
| Blocked | not while [blocked](#blocking); the member reads the same as for *Who can file* |
| `account_age`, `member_age` | least age of the Discord account and of the membership |
| `member_daily` | submitted in 24 hours; the refusal says when the next may be |
| `server_hourly`, `server_daily` | filed for everyone; past one, issues wait. One mod log post per limit and window |
| Waiting | 200 per server; past that the report is kept, to be sent later |
| The same title, as filed, and text | refused for 7 days, with the first one's link, and the report is deleted; one that failed doesn't count |

The ages and `member_daily` don't apply to *No filing limits for* (`github.filing_trusted`, Staff), who still have
to be among those who may file. They are checked before the form opens
and again, one member at a time, on *Send*.

### Duplicates

At most five, open ones first, in this order:

1. issues another member filed from Discord under the same title in the last 24 hours;
2. open issues about the extension named in the form's field, those whose title shares the most words first;
3. issues with at least half of the title's words of three letters and more, the best match first;
4. open issues about an extension named only in the title: an everyday word may read as a name.

**Closed ones** are shown as far back as the form's *Closed duplicates* says (`closed_within`; `0`, the
default: never), after all open ones and marked `(closed)`, without a button. One filed from
Discord is as the index has it, unless the bot closed it after what the index saw; one whose text the bot removed isn't shown.

**The extension** is found as for [issue hints](github.md#catalog): one or two named in the answer
of the repository's *Extension fields*, else in the title. Its issues are those of the hints' map, so none with
an ignored label, and none while the repository's *Extension issues* are off; then only the title counts.

1 compares [the title to file](#title); 2 to 4 go by the typed one, as the words of a name put before it would count among those
an issue has to share.

2 to 4 come from the module's index ([github.md](github.md)). A repository is searched when it is in `github.repositories`,
its first sync is done and `GITHUB_TOKEN` is set. Otherwise *Filing* says why not; the member isn't told.

## Sending

The job `filing-send` files one issue at a time, at least 2 seconds apart, oldest first. **None is filed
twice, and none is lost without a word**, whatever happens in between:

1. *Send* stores the filing and drops the draft in one transaction.
2. Before the request, a transaction stores it as `sending`, with the account, repository, form, mode
   and limits checked again, and [whether the member may still file](#still-allowed). Replacing or
   disconnecting the token waits for a running request.
3. GitHub's answer decides:

   | Answer | |
   |---|---|
   | `201` | filed; a label GitHub left out is noted |
   | `401`, a rate limit | not created: waits for the account, or as long as GitHub says (else 1 minute, doubling to 1 hour) |
   | a redirect, `403`, `404`, `410` | not created: the repository is unavailable, its issues wait. After `403`, `404` or `410` only **Test** on *Filing* clears it |
   | any other `4xx` but `408` | not created: failed |
   | anything else: a timeout, a lost connection, `408`, `5xx`, a `201` that can't be read | **unclear** |
   | the bot stopped meanwhile | **unclear** |

4. An unclear one is looked for before anything is sent again: 15 seconds, 1 minute and 5 minutes after
   the request, in the repository's issues by the account since the first request. It is the one whose
   text starts with the filing's own mark, 128 random bits. Not there three times: it is sent
   once more, and when that is unclear too and not there, it fails. A look GitHub doesn't answer says
   nothing and is repeated every 5 minutes.

**What holds one issue holds no other.** A repository that is unavailable, or for which GitHub answers with
an error (`451`, `5xx`, something unreadable), keeps its own issues waiting and is asked again every 5
minutes. Only what concerns them all holds the whole queue: the mode Off, the account, a server limit, a
rate limit, a timeout or a lost connection. An issue submitted meanwhile says at once that it is saved and will be sent by itself; staff see why it waits.

A filing whose form was switched off, whose repository was removed or whose account was replaced by
another fails, and the member is told. What waits 14 days expires; an unclear one then fails.

### Still allowed

An issue may have waited for days, so the member is read from Discord right before it is sent:

| Found | Then |
|---|---|
| blocked | not filed; the member reads that they can't send reports now, as when they aren't on the list |
| not in the server: left, kicked, banned, or the account deleted | not filed; a DM is tried, which mostly fails |
| *Who can file* is Selected members and the member isn't under *Can file* | not filed; the member reads that they can't send reports now |
| the ages and `member_daily` | not asked again: they held at *Send* |
| Discord doesn't answer | this one waits a minute, the others go on |

An issue whose request ran already is looked for whatever the member may do now; not found, it isn't sent
again.

**Records**: a row per filing in `github_filings`, kept, without its text 30 days after it ended, and with whether the issue was
[fixed](github.md#fixed-reports). Each filed issue is a post in the mod log with the member, the link and its number (`F-1042`,
also in the issue).

## Staff

For holders of `github.filing` (Staff until changed; [access.md](access.md#catalog)). Everything is on the
dashboard and in its audit trail.

### Issues

**GitHub → Issues** (`/m/github/issues`) lists what was filed, the newest first, by state (*Waiting*,
*Filed*, *Failed*), member and form. An entry has its text as sent (shown as plain text), labels, history,
and what can be done:

| Button | On | Does |
|---|---|---|
| Retry | a failed one whose text is kept | sends it again, for the account connected now. One that failed as unclear is looked for first. Refused when the same text was filed since, or 200 wait |
| Close issue | a filed one | closes it as not planned, then posts the comment, if any. One closed on GitHub already is noted as closed and gets the comment |
| Remove text | a filed one, once | replaces title and text with `Removed (F-1042)`, closes the issue and drops the text here |

**Only issues the bot filed.** A request names a filing, never an issue. Before each change the issue is
read and has to be in the connected repository (by its ID), opened by the connected account, no pull
request, and carry the filing's own mark in its first line. Otherwise nothing is changed: an issue filed
by an account connected before, or whose first line was edited, is staff's to handle on GitHub.

**The comment is public**: `_Closed from Discord (F-1042):_` and the text, made harmless as an issue's
([Text](#text)), with every line quoted, so none starts a command. It doesn't say who wrote it. One
without a clear answer from GitHub shows as *Unclear* and isn't sent again.

**What *Remove text* leaves**: GitHub keeps the edit history, which only its administrators clear by
deleting the issue, and the mod log keeps the title in its post.

### Blocking

*Block* on an entry's page or on the member page, for 7 days, 30 days or permanently, with a reason
for staff. At once the member can't open, continue or submit an issue, and what they have waiting is not
filed. One whose request is running can't be called back; *Close issue* and *Remove text* are for that. The
member is told they can't file issues now, never that they are blocked or why. *Filing* lists the *Blocked members*, each
with *Unblock*.

The member page's panel *GitHub issues* has the member's last ten and the block.

### The button

*Post button* on *Filing* (`settings.filing`) posts a message with the button **File an issue** in a text or
announcement channel the viewer can see. Pressing it is `/issue new`, answered to the member alone. The
message is an ordinary one: delete it in Discord. One pressed while the mode is
Off says so; while the whole GitHub module is Off or in Shadow it answers `Expired.`

In Shadow the pages can be read, and blocks set; nothing is posted, retried, closed or removed.

## Text

What GitHub gets of a member's answers (`internal/github/issueform`, `Form.Write`). The body is the one GitHub's own form would write: per element `### <label>` and the answer,
`_No response_` for none, a code block for an element with `render`, `- [x]` or `- [ ]` per box. Above
the first heading stand a comment that marks the filing and `_Filed from Discord (F-1042)._`. With `show_reporter` it says who:
``by `Name` · [`username`](https://discord.com/users/<id>) · ID `<id>` ``, the name as the server shows it and left out when it is the username. Elements that aren't asked keep the form's default, but for the boxes *Send* confirms, which are ticked.

The answers are strangers' text under the project's name, so what could act on GitHub is broken with a
zero-width space, which leaves the text looking as typed. What the form itself says stays as it is.

| Typed | Written |
|---|---|
| `@name`, `#1`, `GH-1`, `/issues/1`, a commit's hash, `&commat;`, also in formulas and in code that isn't fenced | broken |
| an email, `name@1.2.3` | as typed |
| a fenced code block | as typed, but for the two rows on scripts below |
| `` $`…`$ `` | code between dollar signs; `$…$`, `$$` and `math` blocks stay formulas |
| an address of a web page, alone or as a link's | as typed; after an open `[` it is text |
| an address on `github.com` of an issue, pull request, discussion or commit | anew, with a letter percent-encoded (`/iss%75es/1`): it opens, but leaves no backlink |
| a link to anything but a web page, an address with a user in it, one on `github.com` with an issue's inside | text |
| `[name]: …`, `[^1]: …` | text: a definition takes its line off the page and may turn another section's words into a link |
| a code block not ended | ended after the answer |
| an empty list item, a tab before a line's text, an indented code fence | a zero-width space in it, spaces, no indentation: parsers differ on what they contain |
| an HTML tag or comment | text, shown as typed |
| a heading that reads as one of the form's, also with markup in it; an underlined one with a link | text |
| `# ` and one of the form's labels, a filing's mark: for scripts that search the source | broken, in code too |
| a line that is a bot's `/command` or a workflow's `::command::`, `##[command]` | broken, in code too; a path isn't one |
| control and invisible characters | dropped |

Each answer is read as Markdown by itself and settled so that it ends in its own section. The whole body
is then read once more: if a label is no heading there or an answer still has something to break, every
answer is written flat, with its code and links broken too. A title gets the same without Markdown.

An answer or title of blank letters only (U+3164 and the like) is none.

Refused: a title over 256 characters or a body over 65,536, counted as written.

**Tests.** `TestCorpus` (the hostile inputs of `corpus_test.go`), `TestMixtures` and `FuzzWrite` render
what is written with `cmark-gfm`, GitHub's own parser ([development.md](development.md#setup)). A longer
run than the 3,000 mixtures of every test run:

```sh
KEIKUN_TEST_MIXTURES=400000 go test -count=1 -timeout 30m -run TestMixtures ./internal/github/issueform
```

What GitHub does after parsing is recorded: its rendering of the corpus is kept in `testdata/github.json`;
cases without a recording are skipped. After a change of the corpus or of what is written, record again.
That takes no token, but GitHub renders 60 texts an hour, so run it until nothing is left (`HTTPS_PROXY`
applies):

```sh
GOLDEN_GITHUB=1 go test -count=1 -run TestRecordGitHub ./internal/github/issueform
```

## API

Under `/api/m/github`, section `github`, viewed with `dashboard.use`. Types:
`internal/github/filing/api.go`.

| Route | Needs | |
|---|---|---|
| `GET /account` | `settings.view` | the account, its repositories, the last revocation |
| `POST /account/check` | `github.connect` | what GitHub says of a token and repositories; stores nothing |
| `POST /account` | `github.connect` | connects: the token, the repositories and the account ID confirmed; checks again |
| `POST /account/targets` | `github.connect` | other repositories for the stored token |
| `POST /account/test` | `github.connect` | the check on what is stored |
| `POST /account/disconnect` | `github.connect` | `revoke`: on GitHub too |
| `POST /account/revocation/dismiss` | `github.connect` | forgets how the last revocation ended; `409` `revoking` while it runs |
| `GET /forms` | `settings.view` | the forms and why one can't be offered, and the repositories whose last read failed |
| `POST /forms/refresh` | `settings.filing` | reads them now |
| `POST /button` | `settings.filing` | posts the filing button: `channel`, and `once`, an ID of the press |
| `GET /filings` | `github.filing` | what was filed: `state`, `member`, `form`, `before`, `limit` |
| `GET /filings/{number}` | `github.filing` | one, with its text and the `actions` it offers |
| `POST /filings/{number}/retry`, `/close`, `/remove` | `github.filing` | the actions; `close` takes `comment`. `409` `refused` says why one can't be done |
| `GET /blocks` | `github.filing` | who is blocked: `user`, `before`, `limit` |
| `POST /blocks` | `github.filing` | blocks `userId` for `days` (7, 30; 0 for good) with `reason`, or changes the block |
| `DELETE /blocks/{user}` | `github.filing` | ends it; `404` for somebody not blocked |

A refused token or repository is `422` `validation` with `fields` `token` and `targets.<n>`; GitHub not
answering or limiting is `503` `github_unavailable`; no account `409` `not_connected`. Audit summaries name
the login and the repositories, a filing's number, or the blocked member's ID; never a comment or a reason.

The account's picture is fetched by the bot, without a credential, and kept with the account: the page
loads nothing from GitHub.
