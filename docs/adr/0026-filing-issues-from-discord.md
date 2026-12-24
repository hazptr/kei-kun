# 0026. Filing GitHub issues from Discord

- Status: Accepted (2026-12-22)
- Date: 2026-12-22
- Deciders: the maintainer

## Context

**Any member can file an issue from Discord; a GitHub user account the project already has creates it.**
The person who sets this up has no access to the host, so everything happens on the dashboard.

It must work for any public repository with any issue forms. The example it was sized against has six
forms of up to 10 elements, long acknowledgement lists with links, and a workflow that closes issues by
patterns, compares URLs under named headings for issues with certain labels, and runs commands from
comments by organisation members.

Decided by the operator on 2026-12-22:

- issues are filed as the project's existing GitHub **user** account; an app acting as itself is out;
- the person connecting may be signed in as himself, so the dashboard shows whose credential it is and
  asks before using it;
- **filing is easy**: no issue waits for staff unless the server turns review on, and a member goes
  through as few steps as possible;
- the review queue and showing the reporter's name are settings, both off by default.

He can sign in as that account, and he owns the GitHub organisation, so the account can join it.

### GitHub facts (docs.github.com and live issues, 2026-12-22)

- **Creating an issue**: anyone who can read a repository can. `labels`, `assignees` and `type` from an
  account without push access are **silently dropped**; the web form applies a form's labels for
  everyone. There is no idempotency key. `410`: issues disabled.
- **Fine-grained personal access tokens** (`github_pat_`): one resource owner, chosen repositories or
  all of the owner's, chosen permissions; every public repository can be read. They **can't write to an
  organisation the account isn't a member of**, even as a collaborator. By default an owner approves
  each one, until when it only reads public data, and it lasts at most 366 days. A URL can prefill the
  creation page, except for the repositories. **Nothing documented lists a token's permissions or
  repositories.**

- `POST /credentials/revoke`, unauthenticated: `202` means accepted, not revoked. A revocation can't be
  undone.
- **Limits**: about 80 creations a minute and 500 an hour, one at a time. GitHub ends a request after 10
  seconds.
- **Mentions** and references (`#1`, `GH-1`, `o/r#1`, commit hashes, URLs of issues and commits) work in
  issues made through the API, and an issue reference leaves a backlink. GitHub first decodes character
  references (`&commat;name`, `&num;1`) and backslash escapes, also in link destinations. Nothing links
  in code. Checked with `POST /markdown`.
- **What the web form writes**, read from live issues: per element `### <label>`, a blank line, the
  answer, a blank line. An empty answer is `_No response_`; an element with `render` is a fenced block
  with that language, and an empty one is an empty fence (```` ```txt ````, blank line, ```` ``` ````),
  not `_No response_`. A checkbox is `- [x] <label>` or `- [ ] <label>`. `markdown` elements write
  nothing.

### Discord facts (docs.discord.com, 2026-12-22; disgo v0.20.0)

- A modal has 1 to 5 top-level components and **can't answer another modal's submit**; it must be the
  first answer, within 3 seconds. Closing one loses what was typed.
- Inside, a `Label` (label at most 45 characters, description at most 100) wraps one input: text (at
  most 4000 characters, placeholder 100), string select (25 options), radio group, checkbox group (10
  options; label and description 100 each), checkbox or file upload. A `Text Display` renders Markdown
  and takes one of the five places; all of a modal's displays share 4000 characters. Select options have
  at most 100 characters. disgo v0.20.0 has all of these.
- Attachment links are signed and expire. An ephemeral message can be edited for 15 minutes.
- The host drops interactions from outside the server (ADR 0003), so buttons in DMs don't work.

## Options

**A. Connecting the account.**

| | Fine-grained token, pasted | Classic token or OAuth app | GitHub App, user token |
|---|---|---|---|
| Can do, if stolen | what was ticked, in the chosen repositories: issues | write code wherever the account can push | issues of the installed repositories |
| Needs | the account in the organisation; an owner's approval | nothing more, or an app registered | an app registered and installed by an owner |
| Ends | within 366 days by default: paste a new one | when set or revoked | every 8 hours; its refresh token works once |
| Bot keeps | one token | one token | client secret, access and refresh token |

**B. Where the credential lives.** (1) A setting: copied into every audit row and shown by the form. (2)
Plain text in its own table: every backup holds it. (3) Encrypted, key from a new variable: needs the
host.  (4) **Encrypted, key derived from a secret the process already has.**

**C. Module.** (1) **Part of `github`.** (2) A module `issues`: it needs the issue index, which belongs
to `github` and would first have to become a shared service, and it couldn't add to `/issue`.

**D. The form in Discord.** (1) **Modal pages over a stored draft.** (2) A thread with questions one by
one: free text to parse. (3) A web page: members have no dashboard access.

**E. After an unclear answer from GitHub.** (1) Post again: duplicates. (2) Never again: lost reports.
(3) **Look for a mark in the body, then decide.**

## Decision

A fine-grained token, pasted; B4; C1; D1; E3.

**Why the pasted token.** It has the reach of a GitHub App's user token with one secret and no refresh.
The app loses the connection whenever an answer to its single-use refresh is lost. The price of the
token is membership and a yearly replacement, which the dashboard announces. Classic tokens are refused:
a stolen one could change code.

**Why in `github`.** The issue index, `/issue` and the GitHub client are there. The code is
`internal/github/filing`, with the pure half in `internal/github/issueform`.

### 1. Connecting

Page *GitHub → Setup*, card *Account*. Needs `github.connect`.

**Targets** are the repositories issues can be filed to: up to 10, public, of one owner. They are part
of the connection, stored with GitHub's numeric repository ID, not a setting; a form of any other
repository is refused. So staff who edit settings can't point the credential elsewhere, whatever the
token could reach. They needn't be in `github.repositories`.

The steps, shown on the card in this order:

1. **On GitHub, as an owner of the organisation**: invite the bot's account as a *Member*, accept as
   that account, and give it the role *Triage* on each target (or *Write*, §2).
2. **Targets**: enter them as `owner/name`.
3. **Create token**, a link with *Copy link*, opened in a window signed in as the bot's account:
   `https://github.com/settings/personal-access-tokens/new?name=…&target_name=<owner>&issues=write&expires_in=366`.
   There he picks *Only select repositories* and the same targets, which the URL can't carry.
4. **Approve**: as himself, under the organisation's *Settings → Personal access tokens → Pending
   requests*. The card links there. Not needed where the organisation doesn't ask for approval.
5. **Paste the token**, *Check*. `POST …/account/check` stores nothing and answers what §2's test finds.
6. The dialog *File issues as @login?* shows the avatar, login, numeric ID, expiry, each target with the
   account's role there, and `Permissions: not readable`; when the account differs from the one
   connected before, both. *Connect* sends the token with the confirmed account ID; the server checks
   again and stores account and targets only if the ID still matches (`409` otherwise).

Refused, each with its own message: anything but `github_pat_…`, the value of `GITHUB_TOKEN`, an account
that isn't a `User`, targets of different owners, a target that fails the check.

**What the check can't see**: a token with more permissions or repositories than asked for. The bot uses
it for the targets' issues only; if it were stolen, the account's role is the limit, which is why the
role is *Triage*. A target where the account can push shows `Write access`.

**Changing targets** runs the same check and dialog with the stored token. **Replace** is connect again.
If the pasted token equals the stored one, **nothing is revoked**. Otherwise the new one is stored, the
running send finishes, and the old one is revoked. **Disconnect** deletes the credential and, by a
checkbox that is on, revokes it. **Revoking** calls `/credentials/revoke`, then asks `GET /user` with
the old token until a `401`: `Revoked`. The stored copy is the only one, so revoking is asked for until
GitHub answers `202`, however long that lasts, and the token stays encrypted under its own name (§3)
through restarts. A token GitHub still accepts 10 minutes after the `202`: `Not revoked`, with a link to
the account's token page, and the copy is deleted. After 10 minutes without an answer the card says
`not revoked yet`: deleting the token on GitHub ends it too. A copy that no longer opens is
`unreadable`: it may be the token connected again. All three are health problems; `Not revoked` and
`unreadable` stay until *Dismiss*.

**States**: `none`, `ok`, `rejected` (a `401`: revoked or expired), `unreadable` (§3). In any but `ok`,
new filings are answered `Unavailable.`, those waiting stay queued, and the module is Degraded with the
reason. A target is `unavailable` while its ID, name, visibility or access differs; its forms aren't
offered. Account and targets are read hourly and after a `401`, a target also before each send. Expiry
comes from the `github-authentication-token-expiration` response header; 21, 7 and 1 days before, the
mod log gets a post and health is Degraded.

**Separate from `GITHUB_TOKEN`**: its own client instance, queue and rate limit, and its jobs run
without that variable; neither credential stands in for the other. **Without `GITHUB_TOKEN`** filing
works: `No token` in health then names the index alone and appears, as today, only while
`github.repositories` isn't empty, and the preview says that duplicates weren't checked (§7).

### 2. The test

*Test* runs the connect check on the stored credential and creates nothing:

| Row | How |
|---|---|
| Account | `GET /user`; the expiry header |
| Target | `GET /repos/{r}`: the stored ID, public, `has_issues`, not archived |
| Role | `permissions` in the same answer |
| Can open issues | `POST /repos/{r}/issues` with `{}`, which has no title and so can't create anything: `422` passes, `403` or `404` fails |
| Labels and types | by role; too low: `Labels: not set by GitHub` |
| Forms | the forms read, and each one that can't be offered, with the reason |

A failure to open issues names the usual causes: approval pending, the repository not chosen, or
*Issues: Read and write* not given. The
`POST` runs on *Check*, *Connect* and *Test* only, never on a schedule. No probe creates an issue.

**To verify in slice 1**, by hand against a test organisation:

- `{}` answers `422` with *Issues: write*, and `403` or `404` without it and while approval is pending.
  If GitHub reads the body first, the row is `Not checked` and the first real filing is the proof;
- the expiry header's name and format;
- `permissions` shows the account's role with a fine-grained token;
- *Triage* is enough for labels, assignees and type on a new issue. Else step 1 asks for *Write*, and a
  stolen token is limited by its own permissions alone;
- a revoked token answers `401`, and how soon.

### 3. Storing the credential

New shared package **`internal/secrets`**, table `secrets`:

- `Put(ctx, name, value, by)`, `Get(ctx, name)`, `Delete(ctx, name)`. Names start with the owning module
  (`github.filing`, `github.filing_old`).
- **AES-256-GCM**, a random 96-bit nonce per write, additional data `guild_id | name`, so a row can't be
  moved to another name or server.
- **Key**: HKDF-SHA256 over `DISCORD_TOKEN`, info `kei-kun secrets v1`. That token is always there, has
  the entropy and is in no dump. Each row stores a key ID (8 bytes of a second HKDF output) to tell
  another key from a damaged row.
- **A new Discord token makes the row unreadable**: state `unreadable`, health
  `Reconnect the GitHub account`, a mod-log post. `docs/operations.md` says so.
- **Never returned**: `Get` gives a `secrets.Value` that prints and marshals as `[redacted]`; only
  `Reveal` gives the text, called by the GitHub client alone (a test looks for other callers). No route
  returns any part of it. `internal/redact` also learns GitHub's token prefixes, for text no one
  wrapped.
- **Backups** hold the encrypted row; reading it needs the `.env` as well, and whoever has both can. A
  dump restored after a *Disconnect* brings the row back, which is why revoking is the default.

### 4. Forms

- **Read** with the connected credential every 10 minutes, on *Refresh* and by the test: each target's
  `.github/ISSUE_TEMPLATE` with its `ETag`, then only files whose `sha` changed, or the owner's
  `.github` repository where there is none, as GitHub does. At most 50 files of 64 KiB per repository.
  `.yml` and `.yaml`, not `config.yml`; Markdown templates aren't forms.
- **Kept** as text in `github_forms`; a failed read keeps the last copy. Parsed by `issueform` with
  `go.yaml.in/yaml/v3` (already in `go.sum`, now direct), with a bound on nodes.
- **Offered**: only forms switched on, of a target that is available. A new or renamed file starts off.
- **Can't be offered**, with the reason on the dashboard: invalid YAML, an element of unknown type, a
  required `upload`, a dropdown of more than 100 options, option texts over 4000 characters in one group,
  a label or default over 4000 characters, more than 40 elements or 10 pages. Nodes and text are
  counted with aliases followed (5000, 256 KiB), before any of it is searched.

**Mapping.**

| Element | In Discord | Written |
|---|---|---|
| title | a text input, always first, holding the form's `title`; 1 to 256 characters, not the prefix alone | the title |
| `input` | short text | the text, line ends removed |
| `textarea` | paragraph, holding `value`; at most 4000 characters | the text, or a fence longer than any in it when `render` is set |
| `dropdown`, up to 100 options | string selects of up to 25, all on one page, each labelled with its first and last option when there are several; `multiple` allows several; `default` preselected. An option over 100 characters is numbered, its full text in a text display above. **Never typed** | the options, joined by `, ` |
| `checkboxes` | checkbox groups of up to 10. An option over 100 characters or with a link is numbered, its full text in a text display above | `- [x]` or `- [ ]` per option |
| `markdown` | a text display, cut to 500 characters with a link to the form | nothing |
| `upload`, optional | nothing | `_No response_` |

- Labels are cut to 45 characters and descriptions to 100 as plain text; a longer description goes in a
  text display. A new page starts when inputs and displays would pass five places, or displays and
  labels together 4000 characters. Option texts are never cut.
- **An element whose label is only an HTML comment** (a footer, invisible on GitHub) isn't asked and
  keeps its default. **Boxes are never ticked for the member.**
- Discord enforces `required` for text, a dropdown in one select and groups where every box is required;
  the server checks everything on submit and marks an unmet page on the card. For a dropdown across
  several selects that is also how many were picked: exactly one, or none when it isn't required,
  unless it is `multiple`.

### 5. The flow

**`/issue new`** (`form`, autocompleted) and a **button** that staff post in a channel from the
dashboard (*Post button*). Both open the same thing, ephemerally: a form picker when more than one is
offered, then page 1. The steps are the form, its pages, likely duplicates when there are some, the
preview, done.

1. Each page's submit stores its answers in the draft and answers with the **card**: form, title, a row
   per page (`Done`, `2 missing`), *Continue*, a button per page, *Discard*.
2. When every page is complete, **only if there are any**: **Possible duplicates** (§7), at most 5, each
   with its link and *This one*, which ends the draft and gives the link. *File anyway* goes on.
3. **Preview**: title, repository, labels, the body as it will be written (the first 3000 characters,
   the whole as `issue.md` when longer), and always these lines: `Public on GitHub, posted by @login.`;
   `Your name: not shown.` or `Your name: shown as <username>.`; `Discord file links expire.` when the
   text holds one; and `Duplicates: not checked` where that is so (§7). A body over 65,536 characters,
   counted as it will be written, gets `Too long.` instead.
4. *Submit* → `Filed: #123`, or `Waiting.` (a limit or a pause), or `In review.` where review is on.
   The card is edited while its 15 minutes last.

**The preview is what is published.** *Submit*'s custom ID carries a hash over title, body, labels,
assignees, type, target ID, account ID and the name choice. The server renders again; a different hash
(a changed form, setting, target or account) shows the new preview instead. The filing stores that text,
and review and sending use only it: turning `show_reporter` on later adds no name to a waiting issue.
The mark and number of §6 are drawn at the first preview.

**Drafts**: one per member, kept 48 hours after the last change, at most 60,000 characters of answers
and 5000 per server; `Full.` beyond. Images aren't carried over: Discord's links expire, and GitHub has
no upload API. If the form changed, answers move to the new one by element `id`, else label, and the
card shows what is missing. Custom IDs carry the draft's random ID and are looked up with the presser's
own ID, so nobody opens another member's.

### 6. What is written

- **Body**: exactly the web form's (Context), checked by golden tests against bodies GitHub wrote. Line
  ends become `\n`.
- **Before the first heading**, so that no section's text changes for whatever parses it:

  ```
  <!-- filing:4f0c…(128 random bits) -->
  _Filed from Discord by `example` (F-1042)._
  ```

  ``by `<username>` `` stands there only with `show_reporter`; the username is untrusted too and stands in a code
   span, backticks removed, where nothing links.
- **`show_reporter` is off by default**: a name on a public page is indexed and outlives the member's
  stay, and `F-1042` leads staff to the member.
- **Labels, assignees and type** of the form are always sent. The answer shows what GitHub kept; what it
  dropped is stored on the filing and shown in health (`Labels not set: @login needs Triage`).

**Neutralising** (`issueform`, pure) runs on everything members typed, title included. *Break* means a
zero-width space inside it; members can't type one, since invisible and control characters are dropped.
In this order:

1. **What scripts search the raw text for, in code too**: `# ` followed by one of the form's labels,
   anywhere in a line and ignoring case; `<!-- filing:`; a line that is a bot's command (`/close`, not a
   path) or a workflow's (`::set-output`, `##[`). So no answer can pose as another section.
2. **Parse each answer and make it end in its section**: `github.com/yuin/goldmark` (new), for the three
   structures that may stay, fenced code, headings and links. It differs from GitHub's parser on the
   rest, so nothing depends on that. An open fence is closed. What parsers differ on about where one
   stands is settled first: an empty list item gets a gap for content, tabs before a line's text become
   spaces, and a fence outside lists and quotes loses its indentation. No HTML stays: every tag and
   comment shows as typed. Definitions of links and footnotes are broken: they reach into other
   sections. So is a heading whose text is one of the form's labels under any markup, and any underlined
   one with a link in it. This repeats until nothing is left to do.
3. **Outside fenced code and URLs**, break every character reference (after `&`, and after a following
   `#`), `@` before a name unless a letter or digit stands before it, `#` before a digit, `GH-1`,
   `/issues/1` and the like, and runs of 7 to 40 hexadecimal digits that don't follow a `/`. This also
   defuses `Fixes #1`. **Only a fenced block is code**: it is left alone, so logs stay intact. Code in
   backticks or by indentation gets the gaps too, since where it starts and ends is what parsers differ
   on most. Formulas aren't code: mentions work in a `math` block and in `` $`…`$ ``, which is broken.
4. **URLs** stay only with `http` or `https`, a real host and no user information; anything else, such
   as `https://@name` or a link to `/o/r/issues/1`, is text. So is one after an open `[`, where GitHub
   may not link it; an issue's is written anew there too, with gaps. They stay byte for byte, since
   automation compares them, except those that lead to an issue, pull request, discussion or commit on
   `github.com`; files and lists make no reference, and a comparison is only shortened
   (`7fd1a60...main`), which is formatting. For that test the destination is resolved (character
   references, backslashes, percent-encoding, case, `www.`, `http`). It is then written plainly with one
   letter of the path percent-encoded (`/iss%75es/1`): GitHub opens it but doesn't take it for a
   reference, and the host stays `github.com`, which automation may be ignoring. `..` stays in the path,
   since GitHub's search for references doesn't resolve it. An address on `github.com` with an issue's
   inside it (`/search?q=https://github.com/o/r/issues/1`) is text: GitHub shows the inner one instead.
5. **Parse again**, each answer as written and then the whole body. If anything is left to break in an
   answer, or a label is no heading, everything is broken, code included.

The tests render what is written with `cmark-gfm`, the parser GitHub uses: a second reading by goldmark
can't show where the two differ.

### 7. Duplicates

From `github`'s own index, for the target: open items and those closed in the last 90 days that share at
least half of the title's words (`simple` full-text search, words of 3 letters and more, ranked).
First come issues another member filed from Discord with the same title in the last 24 hours, which the
bot knows without the index. With none, the step isn't shown. A target that isn't in the index, or an
index without `GITHUB_TOKEN`: the preview reads `Duplicates: not checked` with a link to GitHub's search
for the title, and *Setup* shows `Duplicate search: off` with the reason.

*Amended 2026-12-24:* closed issues took the few places from the open ones, and a title that doesn't repeat
an open issue's words missed it though both are about one extension.

- **Closed issues are chosen per form**: `closed_within` of its record in `filing.forms`, 0 to 365 days in
  place of the fixed 90. 0, the default, shows open ones only. It holds as well for issues filed from Discord under the same
  title. Of an issue the bot closed or removed after what the index saw, the bot's word counts; else the index's.
- **Open ones come first**, whatever matches better.
- **Open issues about the same extension**, those whose title shares the most words first, come before the title's
  other matches when the form's field names the extension, and after them, in the places left, when only the title does: an everyday
  word may read as an extension's name, and would push out the real duplicate. Which extension: what the hints' matcher (ADR 0011 §8) finds in the answer of the repository's
  `form_fields`, else in the title; none, or three or more, count as none. Which issues: those the hints' map lists under it,
  so without `skip_labels`, and none while the repository's `match` is `off`. For this the map keeps the
  number of every open issue of an extension, not only their count.
- *File anyway* still holds for the title alone: with another extension in the answers but the same title the step isn't shown again.

### 8. Abuse

Issues are published at once by default. Against abuse stand the limits, blocking a person, the log
(§11) and staff closing an issue (§10); none of them slows someone reporting a problem in good faith.
Review is there for a server where that isn't enough.

Member checks run at *Submit*, in one transaction under an advisory lock, and before opening a form
where the answer is already known. Refusals name the limit and when it ends.

| Setting (`filing`) | Default | |
|---|---|---|
| `mode` | `off` | `off`: nothing is filed, also nothing waiting; `trusted`: only `github.filing_trusted`, to try it out; `on` |
| `forms` | none | at most 50 records with one field, `form` (`owner/name/file.yml`) |
| `review` | `off` | `off`, `new_members`, `everyone` |
| `trusted_after` | `3` | issues filed, and not removed by staff, before a member is no longer new to `review`; 1 to 20 |
| `review_channel` | none | where waiting issues are posted; none: dashboard only |
| `show_reporter` | `false` | §6 |
| `member_daily` | `5` | submitted per member in 24 hours, 1 to 20 |
| `server_hourly`, `server_daily` | `10`, `50` | **published** for everyone, 1 to 60 and 1 to 300: well under GitHub's limits |
| `account_age`, `member_age` | `1d`, `0` | least age of the Discord account and of the membership; `0` for none, since people often join because something is broken |

| Scope | Default | Editor |
|---|---|---|
| `github.filing_trusted`: no member limits, no review | Staff | `settings.filing` |
| `github.filing_only`: only these may file; empty: every member | none | `settings.filing` |

- **Server limits count when an issue is published**, so what review rejects doesn't use them up.
  Past one, filings wait and members see `Waiting.`; the mod log gets one post per limit and window, and
  health shows it.
- **Blocking a person**: from a filing or the member page, for 7 days, 30 days or for good, with a
  reason. It rejects that member's filings in review and in the queue. The member sees `Not allowed.`
- **Repeats across members**: a hash of title and answers, normalised. The same hash in the last 7 days
  is refused with the first one's link. The same title from another member in the last 24 hours isn't:
  the member sees that issue as a likely duplicate (§7) and decides.
- **Review**, when it is on: a waiting issue is a post in `review_channel` (member, form, title, the raw
  text in a code block, cut at 3000 characters, *Approve*, *Reject*, *Block*) and a row on the
  dashboard. The whole
  text is always attached as `issue.md`, and a cut one ends `… 12,300 more in issue.md`. The first
  decision wins; the other surface shows it. *Reject* asks for a reason, which the member gets.
  *Approve* makes the checks of §9 and is refused, naming the one that fails. At most 2 per member wait
  in review. Health warns when `@everyone` can see the channel and when the oldest has waited 24 hours.
- **What waits is bounded**: at most 200 filings per server in the queue and in review together; `Full.`
  beyond. After 14 days in either they expire.
- **GitHub's limits**: one writer, 2 seconds between writes. A `403` or `429` for a limit pauses all
  writes for `retry-after`, else 1 minute, doubling to 1 hour.

### 9. Filing exactly once

`github_filings.status`: `review` → `queued` → `sending` → `filed`; also `unclear`, `failed`,
`rejected`, `expired`.

1. *Submit* inserts the filing and deletes the draft in one transaction, unique by draft ID, so a double
   press files once. Job `filing` takes one `queued` row at a time and reads its target (§1).
2. **The transaction that commits `sending`**, with the attempt's time and account, checks again:

   | Found | Then |
   |---|---|
   | `mode` `off`, or `trusted` and the member isn't; account not `ok`; target unavailable; a server limit reached | stays `queued`, the reason shown |
   | the member blocked; not in the server any more (left, kicked, banned, account deleted), read from Discord; outside `github.filing_only` | `rejected`, the member told, by DM where that works |
   | Discord doesn't say whether the member is there | stays `queued`, asked again after a minute; holds no other |
   | the form switched off, the target removed, another account than it was queued for | `failed`, with *Retry* |

   A repository that is unavailable, or for which GitHub answers with an error, holds its own filings
   only; the mode, the account, a limit or no connection hold them all. The mode is staff's switch and may
   be turned back, so it holds; a block, a departure and the scope are about the member, whose issue would
   be a surprise days later, so they drop. The ages and `member_daily` held at *Submit* and aren't asked
   again.
3. **Then** it posts, with 30 seconds to answer.

   | Answer | Then |
   |---|---|
   | `201` with a readable body | `filed`, with number and URL |
   | `3xx` (the client follows none: renamed or moved) | nothing was created: `queued`, target `unavailable` |
   | `401`, or a limit | nothing was created: `queued`, account `rejected` or a pause |
   | `403`, `404`, `410` | nothing was created: `queued`, target `refused` until *Test* finds it well again (each repository by itself: one GitHub doesn't answer for keeps no other from being cleared), since the token or the repository changed, not the issue |
   | another `4xx` but `408` | nothing was created: `failed` with the reason and *Retry* |
   | `201` with an unreadable body, a timeout, `408`, a lost connection, `5xx`, or a row found in `sending` at start | `unclear` |

4. `unclear` is resolved by looking for the mark in
   `GET /repos/{r}/issues?creator=<login>&state=all&since=<attempt − 5 min>`, at 15 seconds, 1 minute
   and 5 minutes after the attempt. It counts only as the body's exact first line, on an issue no other
   filing has. Found: `filed`. Three successful reads without it: `queued` again, once; a second
   `unclear` that ends the same way is `failed`. A read that fails is repeated every 5 minutes and
   decides nothing.
5. *Retry* queues a filing again, for the account connected now, under step 2's checks. One that failed
   as unclear is searched for first, from its first attempt on: found, it is `filed`; if the search
   fails, so does *Retry*.

GitHub ends requests after 10 seconds, so one missing from the list 5 minutes later wasn't created; only
a list further behind would allow one duplicate. The repeat check doesn't apply to retries.

### 10. After filing

- **The reporter** gets the link on the card, or by DM when it came later (filed, rejected with the
  reason, failed, expired). A closed DM is noted, one that fails otherwise is sent again, ten times at
  most, with one nonce per outcome, so that a lost answer isn't a second message; **`/issue mine`** lists the member's filings, their
  state and links.
- **Staff**, on the dashboard: *Close* (not planned, an optional comment), *Remove text* (title and body
  replaced, then closed, the stored body dropped; GitHub keeps the edit history, and deleting needs an
  administrator there, to whom the page links), *Retry* (§9), *Block*. An issue's author may do both without write
  access.
- **Never an issue the bot didn't file**: a request names a filing, not an issue, and before a change the
  issue is read: in the target by its ID, opened by the connected account, no pull request, the
  filing's mark in its first line. Else it is refused. An issue already closed on GitHub is noted as
  closed and gets the comment.
- **The comment of *Close*** is `_Closed from Discord (F-1042):_` and the text, neutralised as §6, with
  **every line quoted**: automation runs comments that start with a command when their author is a
  member of the organisation, as this account is. The issue is closed first; a comment with an unclear
  answer is shown as such and not sent again.
- **Out of scope**: following replies and answering from Discord, filling forms in from extension data,
  classic tokens, attachments, editing a filed issue, other people's issues, Markdown templates.

### 11. Records

- **`github_filings`** is the log, with who decided and why. Rows are kept; the body is dropped 30 days
  after the filing ended, as GitHub has it. Every filed issue is posted to `shared.log_mod` with member
  and link.
- Migrations, owner `github`: `github_filing_account` (login, account ID, expiry, state, who and when),
  `github_filing_targets` (repository ID, name, role, state), `github_filing_revocation` (the last
  replaced or disconnected token's: login, state, when it started, was accepted and ended; it outlives
  the account's row, which *Disconnect* deletes), `github_forms`, `github_drafts`,
  `github_filings` (mark unique; repository ID and issue number unique), `github_filing_blocks`. Owner
  `secrets`: `secrets (guild_id, name, key_id, nonce, ciphertext, set_by, set_at)`, primary key
  `(guild_id, name)`.
- **Scale**: waiting bodies and drafts at their largest are about 320 MB on disk, never in memory
  together. Nothing runs on the message path; DMs and posts go out from the job and `logpost` (ADR
  0014).

### 12. Settings, modes, access

- **A second settings group, `filing`** (`Module: "github"`), for its own `settings.filing`. While it is
  invalid only filing is off (Degraded). A form of a repository that isn't a target is ignored and
  listed in health. Changes apply live.
- **Shadow**: no commands or components, and the queue stands still; connecting, the test and the forms
  work.

| Capability | Covers | Default | Flags |
|---|---|---|---|
| `github.connect` | §1 and §2 | Admins only | dangerous |
| `settings.filing` (generated) | everything in §8's table, its scopes, *Post button* | Staff | |
| `github.filing` | filings, their actions, blocks | Staff | sensitive |

**The person setting it up needs** `dashboard.use`, `settings.view`, `settings.filing` and
`github.filing`, which Staff have, and **`github.connect`**, which the owner or an Administrator grants
once on the Access page. That is all while `github` is On. **While it is Off or in Shadow**, turning it
on also takes `settings.modules`, `settings.protected` and, for *Restart*, `dashboard.setup` (ADR 0020
§6): an Administrator does it, once. Off hides the GitHub pages; in Shadow *Setup* works. Indexing a
target for duplicates takes `settings.github` (Staff). `/issue new`, `/issue mine` and their components
are `core.Public`; the checks are §8's.

### 13. The dashboard

Section `github` (*GitHub*), viewed with `dashboard.use`:

- **Issues**: tabs *Waiting*, *Filed*, *Failed*; filters by member, form and state; a filing's page with
  text, history and §10's actions.
- **Setup**: *Account* (§1, §2); *Forms* (each form's switch and problem); *Review*, *Limits*,
  *Reporter's name*; *Post button*; *Blocked members*. It replaces the generated page of `filing` and
  saves through the same `PATCH`.
- **Member page**: a panel *GitHub issues* with the member's filings and *Block*.
- **Health**, in the `github` row: account and expiry, a previous token not revoked, targets
  unavailable, forms not read or not offered, waiting
  and oldest, failed, labels dropped, a limit reached, a pause.

| Route under `/api/m/github` | Cap |
|---|---|
| `GET /account`, `GET /forms` | `settings.view` |
| `POST /account/check`, `POST /account`, `POST /account/targets`, `POST /account/test`, `POST /account/disconnect`, `POST /account/revocation/dismiss` | `github.connect` |
| `POST /forms/refresh`, `POST /button` | `settings.filing` |
| `GET /filings`, `GET /filings/{id}`, `GET /blocks` | `github.filing` |
| `POST /filings/{id}/approve`, `/reject`, `/retry`, `/close`, `/remove`; `POST /blocks`, `DELETE /blocks/{user}` | `github.filing` |

Audit summaries name the login and targets, never the token:
`connect GitHub account @login: owner/name`.

## Amendments to accepted ADRs

The dated entries in ADRs [0003](0003-module-architecture.md), [0004](0004-settings-in-database.md),
[0006](0006-dashboard-web-foundation.md), [0011](0011-github-issues-and-references.md),
[0018](0018-access-control.md), [0019](0019-dashboard-first.md) and [0020](0020-module-modes.md).

## Consequences

- Members without an account can report, and staff can trace each issue to its author. The project's
  account answers for the text.
- **Nobody reads an issue before it is public**, unless the server turns review on. The counterweight is
  the limits, blocking, the log, and staff closing what doesn't belong; the worst a server sees in a
  day is `server_daily` issues.
- The bot holds a credential that can write, and it must be replaced about once a year and after a new
  Discord token.
- `goldmark` is a new dependency.
- A GitHub change to the form schema (still in preview) shows as a form that can't be offered.

### Slices

Each with its dashboard half, docs, Vitest and screenshots.

1. **`filing-connect`**: `internal/secrets`, redaction, the filing client, targets, `issueform`'s
   parser, forms sync, group `filing` (`mode` `off` only, `forms`), `github.connect`, page *Setup* with
   *Account* and *Forms*, health, expiry posts. *Done*: another key, name or guild can't open a row; the
   token is in no response, log, audit row or error (a canary test); a different account ID at *Connect*
   is `409`; each refusal of §1; no settings change adds a target; a target with another ID is
   `unavailable`; the same token again revokes nothing, another one only after the running send; health
   without `GITHUB_TOKEN`; §2's live list, its results written into this ADR. Nothing can be filed.
2. **`filing-flow`**, built in three branches (`filing-text`: §6; `filing-flow`: §5, §7 to §9;
   `filing-staff`: the staff's side of §8 and §10, *Post button*, and the modes), a complete feature **open to every member**: §5 to §7, §8 without review, §9, §10,
   *Post button*, blocking a person, the member panel, *Issues* with *Filed* and *Failed*; `mode` gains
   `trusted` and `on`. *Done*: golden bodies per element type against text GitHub wrote; fuzzed paging
   stays in Discord's limits; **a hostile corpus** (every form in Context and §6; fences across answers
   and in lists, quotes and HTML) sent through `POST /markdown` once and kept as golden output, with no
   `user-mention`, `issue-link` or `commit-link`; other URLs and code byte for byte; a changed name
   setting, form or account shows the preview again; each row of §9's tables and a crash at each step
   give at most one issue against a fake GitHub; a forged mark resolves nothing; no line of a close
   comment starts with a command; limits under concurrent submits (`-race`);
   a form without likely duplicates goes from its last page straight to the preview; a block rejects
   queued filings and `off` holds them; closed DMs. Live, in a test repository: a rewritten URL leaves
   no backlink.
3. **`filing-review`**, the optional queue alone, built only if abuse shows that it is needed: `review`,
   `trusted_after` and `review_channel`, review on both surfaces, *Waiting*, DMs for decisions. *Done*:
   one winner between two surfaces; the post follows a dashboard decision; a cut text is marked and
   attached whole; `off` holds approved filings; a block rejects waiting ones; rejected ones use no
   server limit; expiry.

### Risks

- **A token broader than asked for** passes the check, which can't see it. The targets bound what the
  bot does, the account's role what a thief could.
- **`goldmark` and GitHub's parser** could disagree on what is code. The corpus narrows it; what is left
  is a mention or a backlink, not access.
- **Abuse is public until staff act**: without review they learn of it from the log. *Remove text* takes
  it off the page; it stays in the edit history until a GitHub administrator deletes the issue. If that
  happens often, slice 3 is the answer.
- **A stolen dashboard session** with `github.connect` can replace the account, not read the token.
