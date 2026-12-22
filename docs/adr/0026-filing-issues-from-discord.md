# 0026. Filing GitHub issues from Discord

- Status: Proposed
- Date: 2026-12-22
- Deciders: the maintainer

## Context

Members report problems in Discord and don't all have a GitHub account. The request: **any member can
file an issue from Discord; a GitHub user account the project already has creates it.** The person who
sets this up helps run the project and the server but has no access to the host, so connecting the
account, choosing repositories and forms, limits and review all happen on the dashboard, with no
environment variable, shell or restart.

It must work for any public repository with any issue forms. It was sized against a real one: six
forms of 3 to 10 elements, required acknowledgement lists of up to 7 long options with links, and a
workflow that closes issues by title and body patterns and compares URLs under named headings, for
issues that carry certain labels.

Decided by the operator on 2026-12-22:

- issues are filed as the project's existing GitHub **user** account; an app acting as itself is out;
- the person connecting may be signed in to GitHub as himself in the same browser, so the dashboard
  shows which account a credential belongs to and asks before using it;
- the review queue and showing the reporter's name are settings.

Assumed: he can sign in as that account, and he owns the GitHub organisation.

### GitHub facts (docs.github.com and live issues, 2026-12-22)

- **Creating an issue**: anyone who can read a repository can (`POST /repos/{o}/{r}/issues`). `labels`,
  `assignees`, `type` and `milestone` from an account without push access are **silently dropped**; the
  web form applies a form's labels for everyone. There is no idempotency key. `410`: issues disabled.
- **Fine-grained personal access tokens**: one resource owner, chosen repositories, chosen
  permissions; read access to every public repository is always included. An organisation can require
  approval (until then the token only reads public data) and by default limits the lifetime to 366
  days. They **can't write to a repository of an organisation the account isn't a member of**, even
  as a repository collaborator. A URL can prefill the creation page: `name`, `description`,
  `target_name` (the owner), `expires_in` and each permission (`issues=write`).
- **Classic tokens** work without membership. The narrowest scope that opens issues, `public_repo`,
  also writes code to every public repository the account can push to. An organisation can refuse them.
- **GitHub App user tokens** act as the user, marked with the app, limited to what both the user and
  the app may do, on repositories where an owner installed the app. They last 8 hours; the refresh
  token lasts 6 months and works **once**. Apps registered from 2027-01-05 can't turn expiry off.
  The manifest flow registers an app from a form but has no field for device flow, which must be
  ticked by hand.
- **OAuth apps** (device flow included) have the classic scopes, and an organisation can require
  approval.
- `POST /credentials/revoke`, unauthenticated, revokes personal access tokens.
- **Content limits**: about 80 creations a minute and 500 an hour, lower on some endpoints; one request
  at a time, at least a second between writes. GitHub ends a request after 10 seconds.
- **No API uploads images** to an issue.
- **Mentions** and references (`#1`, `GH-1`, `o/r#1`, issue URLs) work in issues made through the API; a
  reference leaves a backlink on its target. `redirect.github.com` URLs leave none.
- **What the web form writes**, read from live issues: per element `### <label>`, a blank line, the
  answer, a blank line. An empty answer is `_No response_`; an element with `render` is a fenced
  block with that language, and an empty one is an empty fence (```` ```txt ````, blank line,
  ```` ``` ````), not `_No response_`. A checkbox is `- [x] <label>` or `- [ ] <label>`. `markdown`
  elements write nothing.

### Discord facts (docs.discord.com, 2026-12-22; disgo v0.20.0)

- A modal has 1 to 5 top-level components, a title of at most 45 characters, and **can't answer
  another modal's submit**; it must be the first answer, within 3 seconds. Closing one loses what was
  typed.
- Inside, a `Label` (label at most 45 characters, description at most 100) wraps one input: text (at
  most 4000 characters, placeholder 100), string select (25 options), radio group, checkbox group (10
  options; label and description 100 each), checkbox or file upload. A `Text Display` renders Markdown
  and takes one of the five places. disgo v0.20.0 has all of these.
- Attachment links are signed and expire. An ephemeral message can be edited for 15 minutes.
- The host drops interactions from outside the server (ADR 0003), so buttons in DMs don't work.

## Options

**A. Connecting the account.**

| | Fine-grained token, pasted | Classic token, pasted | OAuth app, device flow | GitHub App, user token |
|---|---|---|---|---|
| Can do, if stolen | issues of the chosen repositories | write code wherever the account can push | as classic | issues of the installed repositories |
| Needs | the account in the organisation; an owner's approval if required | nothing more | an app registered; approval if required | an app registered and installed by an owner |
| Ends | within 366 days by default: paste a new one | when set, or unused for a year | when revoked or unused for a year | every 8 hours; refreshed |
| Shows as | the account | the account | the account | the account, with the app's mark |
| Bot keeps | one token | one token | one token | client secret, access and refresh token |
| On the dashboard | open a prefilled page, paste | paste | register elsewhere, enter a code | register, install, authorise as the other account |

**B. Where the credential lives.** (1) A setting: copied into every audit row and shown by the form.
(2) Plain text in its own table: every backup holds it. (3) Encrypted, key from a new variable: needs
the host. (4) **Encrypted, key derived from a secret the process already has.** (5) A key file the bot
makes: its only volume is the optional one for attachment copies, and a file is one more thing to back
up.

**C. Module.** (1) **Part of `github`.** (2) A module `issues`: it needs the issue index, which belongs
to `github`, and a feature can't be handed another feature (ADR 0003's amendment of 2026-12-13), so
the index would first become a shared service. It couldn't add to `/issue` either, and being new it
would start Off and need a restart.

**D. The form in Discord.** (1) **Modal pages over a stored draft.** (2) A thread with questions one by
one: public or a channel per report, and free text to parse. (3) A web page: members have no
dashboard access.

**E. After an unclear answer from GitHub.** (1) Post again: duplicates. (2) Never again: lost reports.
(3) **Mark the body, look for the mark, then decide.**

**Do nothing**: members without an account ask others to file for them, or don't report.

## Decision

A fine-grained token, pasted; B4; C1; D1; E3.

**Why the pasted token.** It has the same reach as a GitHub App's user token (issues, chosen
repositories) with one secret and no refresh. The app costs three round trips, one of them as another
GitHub account in the same browser, and its single-use refresh token is lost if an answer is, which
disconnects the account at some random hour. The app wins only where the account can't join the
organisation. The price of the token is membership and a yearly replacement, which the dashboard
announces.

A **classic** token with exactly `public_repo` is accepted through the same field when the account
can't push to any repository in use: a deployment that files to someone else's repository has no other
way, and there the token opens issues and little else. It is refused when the account can push,
since a stolen one could then change code.

**Why in `github`.** Repositories, issue index, `/issue` and the GitHub client are there. The code is
its own package, `internal/github/filing`, with the pure half in `internal/github/issueform`; both
count as the `github` feature. Where `github` already runs, nothing restarts. Where it is Off, turning
it on takes the Modules page and its *Restart* (ADR 0020), once.

### 1. Connecting

Page *GitHub → Setup*, card *Account*. Needs `github.connect`.

1. Pick the repositories (from `github.repositories`). The card shows **Create token**, a link and a
   *Copy link* button (to open it in a window signed in as the bot's account):
   `https://github.com/settings/personal-access-tokens/new?name=…&target_name=<owner>&issues=write&expires_in=366`.
   The repositories are chosen on GitHub; the URL can't carry them. One token has one owner, so the
   repositories in use must share one; another owner's are refused at the check.
2. Paste the token. `POST …/account/check` stores nothing and answers what §2's test finds, with the
   account's avatar, login and numeric ID.
3. The dialog *File issues as @login?* shows the avatar, the token's reach and expiry, and, when the
   account differs from the one connected before, both. *Connect* sends the token with the confirmed
   account ID; the server asks GitHub again and stores it only if the ID still matches (`409`
   otherwise).

Refused, each with its own message: not a personal access token (by prefix), the value of
`GITHUB_TOKEN`, a classic token with any other scope set or on an account with push access, an
account that isn't a `User`. So a broad token used elsewhere, such as in CI, is never stored.

**Disconnect** deletes the credential. *Revoke on GitHub* (a checkbox, on) also calls
`/credentials/revoke`; a failure there is shown with a link to the account's token page. **Replace** is
connect again: the old token stays in use until the new one is confirmed, then goes the same way.

**States**: `none`, `ok`, `rejected` (a `401`: revoked or expired), `unreadable` (§3). In any but `ok`,
new filings are answered `Unavailable.`, those waiting stay queued, and the module is Degraded with
the reason. The account is rechecked hourly and after a `401`. Expiry comes from the
`github-authentication-token-expiration` response header; 21, 7 and 1 days before, the mod log gets a
post and health is Degraded.

**Separate from `GITHUB_TOKEN`**: its own client instance, queue and rate limit. Everything this feature
asks GitHub uses the connected credential, everything else keeps `GITHUB_TOKEN`, and neither stands in
for the other. The module's jobs, today built only with `GITHUB_TOKEN`, add filing's regardless.

### 2. The test

*Test* runs the connect check on the stored credential and creates nothing:

| Row | How |
|---|---|
| Account | `GET /user` |
| Token | its kind, `x-oauth-scopes` for a classic one, expiry |
| Repository | `GET /repos/{r}`: public, `has_issues`, not archived |
| Can open issues | `POST /repos/{r}/issues` with `{}`, which has no title and so can't create anything: `422` passes, `403` or `404` fails |
| Labels and types | `permissions.push` in the repository's answer; without it: `Labels: not set by GitHub` |
| Forms | the forms read, and each one that can't be offered, with the reason |

A `403` for a fine-grained token names the two usual causes: approval pending, or the repository not
chosen. **To verify in slice 1**, against a test repository with a token that has *Issues* and one that
hasn't: that GitHub checks the permission before the body, and the expiry header's name. If the body
is checked first, the row reads `Not checked` and the first real filing is the proof; no other probe
is allowed to create an issue.

### 3. Storing the credential

New shared package **`internal/secrets`**, table `secrets`:

- `Put(ctx, name, value, by)`, `Get(ctx, name)`, `Delete(ctx, name)`. Names start with the owning module
  (`github.filing`).
- **AES-256-GCM**, a random 96-bit nonce per write, additional data `guild_id | name`, so a row can't be
  moved to another name or server.
- **Key**: HKDF-SHA256 over `DISCORD_TOKEN`, info `kei-kun secrets v1`. The bot can't run without that
  token, it has the entropy, and it is in no database or dump. Each row stores a key ID (8 bytes of a
  second HKDF output) to tell another key from a damaged row.
- **A new Discord token makes the row unreadable**: state `unreadable`, health `Reconnect the GitHub
  account`, a mod-log post. Nothing falls back. `docs/operations.md` says so next to the token.
- **Never returned**: `Get` gives a `secrets.Value` whose `String`, `LogValue` and `MarshalJSON` answer
  `[redacted]`; only `Reveal` gives the text, called by the GitHub client alone (a test looks for other
  callers). No route returns any part of it. Request bodies are never logged (ADR 0006 §11).
  `internal/redact` also learns GitHub's token prefixes, for text no one wrapped.
- **Backups** hold the encrypted row; reading it needs the `.env` as well. A dump restored after a
  *Disconnect* brings the row back, which is why revoking is the default.
- **What this doesn't stop**: whoever has both the host's environment and the database.

Capability **`github.connect`** (connect, replace, test, disconnect): dangerous, Administrators by
default. Grant it to one group.

### 4. Forms

- **Read** with the connected credential every 10 minutes, on *Refresh* and by the test:
  `GET /repos/{r}/contents/.github/ISSUE_TEMPLATE` with its `ETag`, then only files whose `sha`
  changed. A repository without that directory uses the owner's `.github` repository, as GitHub does.
  At most 50 files of 64 KiB per repository. `.yml` and `.yaml`, not `config.yml`; Markdown templates
  aren't forms.
- **Kept** as text in `github_forms`; a failed read keeps the last copy. Parsed by `issueform` with
  `go.yaml.in/yaml/v3` (already in `go.sum`, now direct), with a bound on nodes.
- **Offered**: only forms switched on. A new or renamed file starts off.
- **Can't be offered**, with the reason on the dashboard: invalid YAML, an element of unknown type, a
  required `upload`, more than 40 elements or 10 pages.

**Mapping.**

| Element | In Discord | Written |
|---|---|---|
| title | a text input, always first, holding the form's `title`; 1 to 256 characters, not the prefix alone | the title |
| `input` | short text | the text |
| `textarea` | paragraph, holding `value`; at most 4000 characters | the text, or a fence longer than any in it when `render` is set |
| `dropdown`, up to 25 options | string select; `multiple` allows several; `default` preselected | the options, joined by `, ` |
| `dropdown`, more | text that must match an option, ignoring case; several separated by `;` | as above |
| `checkboxes` | checkbox groups of up to 10. An option over 100 characters or with a link is numbered, its full text in a text display above | `- [x]` or `- [ ]` per option |
| `markdown` | a text display, cut to 1000 characters with a link to the form | nothing |
| `upload`, optional | nothing | `_No response_` |

- Labels are cut to 45 characters and descriptions to 100 as plain text; a longer description goes in a
  text display. `issueform` counts both the inputs and those displays against the five places and
  fills pages in order.
- **An element whose label is only an HTML comment** (a footer, invisible on GitHub) isn't asked and
  keeps its default.
- **Boxes are never ticked for the member.** They state things only the member knows.
- Discord enforces `required` for text, selects and groups where every box is required; the rest is
  checked on submit, with the server deciding in every case. An unmet page is marked on the card.
- For the repository it was sized against this gives 2 or 3 pages a form.

### 5. The flow

**`/issue new`** (`form`, autocompleted; `extension`, optional, §7) and a **button** that staff post in a
channel from the dashboard (*Post button*). Both open the same thing, ephemerally: a form picker when
more than one is offered, then page 1. The button's message holds no state and can be deleted by hand.

1. Each page's submit stores its answers in the draft and answers with the **card**: form, title, a row
   per page (`Done`, `2 missing`), *Continue*, a button per page, *Discard*.
2. When every page is complete: **Possible duplicates** (§7), at most 5, each with its link and *This
   one*, which ends the draft and gives the link. *None of these* goes on.
3. **Preview**: title, repository, labels, the body as it will be written (the first 3000 characters, the
   whole as `issue.md` when longer), and always these lines:
   `Public on GitHub, posted by @login.`; `Your name: not shown.` or `Your name: shown as <username>.`;
   and `Discord file links expire.` when the text holds one.
4. *Submit* → `Filed: #123`, or `In review.`, or `Waiting.` The card is edited while its 15 minutes
   last.

**Drafts**: one per member, so `/issue new` returns to an unfinished one (*Continue*, *Discard*). Kept 48
hours after the last change, at most 60,000 characters of answers and 5000 drafts per server; `Full.`
beyond. A draft keeps its form's `sha`; if the form changed, answers move to the new one by element
`id`, else label, and the card shows what is missing. Custom IDs carry the draft's random ID and are
looked up with the presser's own ID, so nobody opens another member's.

**Images aren't carried over.** Discord's links expire, GitHub has no upload API, committing files to a
repository needs write access to code, and serving members' files from the dashboard would publish
them. The text can hold links.

### 6. What is written

- **Body**: exactly the web form's (Context), checked by golden tests against bodies GitHub wrote. Line
  ends become `\n`; at most 65,536 characters.
- **Before the first heading**, so that no section's text changes for whatever parses it:

  ```
  <!-- filing:4f0c…(128 random bits) -->
  _Filed from Discord by example (F-1042)._
  ```

  In English, as the repository's language isn't known. `by <username>` only with `show_reporter`.
  `F-1042` is the filing's number, which staff can look up.
- **`show_reporter` is off by default.** A name on a public page is indexed and outlives the member's
  stay; `F-1042` leads staff to the member. On, triagers know whom to look for in the server. It is
  the username, never the ID, and the preview says so before *Submit*.
- **Labels, assignees and type** of the form are always sent. The answer shows what GitHub kept; what it
  dropped is stored on the filing and shown in health (`Labels not set: @login has no write access`).
  Automation that depends on them then doesn't run, so **the account should have write access** where
  a repository's automation reads labels. `projects` isn't in the API and is left out.
- **Neutralised in members' text**, title included, outside URLs: a zero-width space after `@` before a
  name, after `#` before a digit, and in `GH-1`; issue, pull request, discussion and commit URLs on
  `github.com` become `redirect.github.com`. This also defuses `Fixes #1` and `Duplicate of #1`. Other
  URLs stay byte for byte, since automation compares them. HTML and Markdown are GitHub's to
  sanitise, as for its own form.

### 7. Duplicates and prefill

- **Duplicates** come from `github`'s own index, for the target repository: open items and those closed
  in the last 90 days that share at least half of the title's words (`simple` full-text search, words
  of 3 letters and more, ranked), then the open issues of the chosen extension. No repository in the
  index: the step is skipped.
- **Prefill** is a mapping per form, off until set: which element takes the extension's name (with or
  without its version) and which its language. With one, `/issue new` accepts `extension` and page 1
  opens filled in. The data comes from `extindex`'s `Search` and `Row`, the shared service `github`
  already reads (ADR 0017); without it the option finds nothing and forms work as before.

### 8. Abuse

Checked at *Submit*, in one transaction under an advisory lock, and before opening a form where the
answer is already known. Refusals name the limit and when it ends.

| Setting (`filing`) | Default | |
|---|---|---|
| `mode` | `off` | `off`; `trusted`: only `github.filing_trusted`, to try it out; `on` |
| `forms` | none | at most 50 records: `form` (`owner/name/file.yml`, the key), `name_field`, `name_format` (`name`, `name_version`), `language_field` |
| `review` | `new_members` | `off`, `new_members`, `everyone` |
| `trusted_after` | `3` | issues filed, and not removed by staff, before a member is no longer new; 1 to 20 |
| `review_channel` | none | where waiting issues are posted; none: dashboard only |
| `show_reporter` | `false` | §6 |
| `member_daily` | `3` | per member in 24 hours, 1 to 20 |
| `server_hourly`, `server_daily` | `10`, `50` | for everyone, 1 to 60 and 1 to 300: well under GitHub's limits |
| `account_age`, `member_age` | `7d`, `1d` | least age of the Discord account and of the membership; `0` for none |

| Scope | Default | Editor |
|---|---|---|
| `github.filing_trusted`: no limits, no review | Staff | `settings.filing` |
| `github.filing_only`: only these may file; empty: every member | none | `settings.filing` |
| `github.filing_blocked`: may not file | none | `settings.filing` |

- **Blocking a person**: from a filing or the member page, for 7 days, 30 days or for good, with a
  reason. The member sees `Not allowed.`
- **Repeats across members**: a hash of title and answers, normalised. The same hash in the last 7 days
  is refused with the first one's link; the same title from another member in the last 24 hours goes to
  review whatever `review` says.
- **Review**: a waiting issue is a post in `review_channel` (member, form, title, text, *Approve*,
  *Reject*, *Block*) and a row on the dashboard. The first decision wins; the other surface shows it.
  *Reject* asks for a reason, which the member gets. Waiting issues expire after 14 days. At most 2 per
  member and 200 per server wait. Health warns when `@everyone` can see the channel and when the
  oldest has waited 24 hours.
- **Default `new_members`**: the project's account is answerable for the text, and most abuse comes from
  accounts nobody knows; a regular isn't held up.
- **GitHub's limits**: one writer, 2 seconds between writes. A `403` or `429` for a limit pauses all
  writes for `retry-after`, else 1 minute, doubling to 1 hour.

### 9. Filing exactly once

`github_filings.status`: `review` → `queued` → `sending` → `filed`; also `unclear`, `failed`,
`rejected`, `expired`.

1. *Submit* inserts the filing and deletes the draft in one transaction, unique by draft ID, so a double
   press files once. Job `filing` takes one `queued` row at a time.
2. It commits `sending` with the attempt's time and account, **then** posts, with 30 seconds to answer.
3. `201`: `filed`, with number and URL. Another `4xx`: nothing was created; `failed` with the reason and
   *Retry* on the dashboard, or a pause for `401` and limits. **A timeout, lost connection, `5xx` or a
   row found in `sending` at start: `unclear`.**
4. `unclear` is resolved by looking for the body's mark in
   `GET /repos/{r}/issues?creator=<login>&state=all&since=<attempt − 5 min>`, at 15 seconds, 1 minute
   and 5 minutes after the attempt. Found: `filed`. Three successful reads without it: `queued` again,
   once; a second `unclear` that ends the same way is `failed`, for staff to judge. A read that fails
   is repeated every 5 minutes and decides nothing.

GitHub ends requests after 10 seconds, so one missing from the list 5 minutes later wasn't created.
**What is left**: a list more than 5 minutes behind would allow one duplicate. The mark makes it easy
to find, and the hash check doesn't apply to retries.

### 10. After filing

- **The reporter** gets the link on the card, or by DM when it came later (approved, rejected with the
  reason, failed). A closed DM is noted; **`/issue mine`** lists the member's filings and their state.
- **Replies and closing** (slice 4): every 2 minutes, one conditional
  `GET /repos/{r}/issues?creator=<login>&state=all&since=…` per repository with followed issues. For
  each that changed, its new comments. The reporter gets a DM for a comment by an `OWNER`, `MEMBER` or
  `COLLABORATOR`, and for the issue closing or reopening, with the last comment by a bot made within a
  minute of the close (automation explains itself there). **Comments by anyone else aren't sent**:
  they would let strangers write to members through the bot. Text is cut to 500 characters, links
  don't open, at most 5 DMs a day per issue. Following is on; *Stop* is in `/issue mine`. It ends 30
  days after the close.
- **Answering**: *Reply* in `/issue mine` (buttons in a DM never reach the bot) opens a modal of up to
  2000 characters. It passes the member checks, `review` and a limit of 5 a day, and is written as
  `_Reply from the reporter (F-1042):_` and the text as a quote. **Every line is quoted** because
  automation can run commands from comments that start with one, with the account's rights.
  Neutralised as §6, sent and resolved as §9.
- **Staff afterwards**, on the dashboard: *Close* (not planned, an optional comment), *Remove text* (title
  and body replaced, then closed; GitHub keeps the edit history, and deleting needs an administrator
  there, to whom the page links), *Block*. An issue's author may do both without write access.
- **Left out**: attachments, editing a filed issue, other people's issues, Markdown templates, reactions.

### 11. Records

- **`github_filings`** is the log: number, member, form, title, body, labels sent and dropped, status and
  times, who decided and why, GitHub's number and URL. Rows are kept; the body is dropped 30 days after
  the filing ended, as GitHub has it. Every filing is posted to `shared.log_mod` with member and link.
- Migrations, owner `github`: `github_filing_account` (login, account ID, token kind, expiry, state, who
  and when), `github_forms`, `github_drafts`, `github_filings`, `github_filing_replies`,
  `github_filing_blocks`. Owner `secrets`: `secrets (guild_id, name, key_id, nonce, ciphertext, set_by,
  set_at)`, primary key `(guild_id, name)`.
- **Scale**: 200 waiting bodies and 5000 drafts at their largest are about 320 MB on disk and never in
  memory together; parsed forms are at most a few MB. Nothing runs on the message path. DMs, review
  posts and log posts go out from the job and `logpost` (ADR 0014).

### 12. Settings, modes, access

- **A second settings group, `filing`** (`Module: "github"`), so that `settings.filing` exists apart from
  `settings.github`. While it is invalid only filing is off (Degraded); `github` runs. A form naming a
  repository that isn't in `github.repositories` is ignored and listed in health. Changes apply live.
- **Shadow**: no commands or components, so no filings; connecting, the test and the forms work; the
  queue stands still.

| Capability | Covers | Default | Flags |
|---|---|---|---|
| `github.connect` | connect, replace, test, disconnect | Admins only | dangerous |
| `settings.filing` (generated) | everything in §8's table, its scopes, *Post button* | Staff | |
| `github.filing` | the queue, filed issues, approve, reject, retry, close, remove text, block | Staff | sensitive |

**The person setting it up needs** `dashboard.use`, `settings.view`, `settings.filing` and
`github.filing`, which Staff have, and **`github.connect`**, which the owner or an Administrator grants
once on the Access page. Adding a repository to `github.repositories` takes `settings.github` (Staff).
Nothing else: not `settings.protected`, `dashboard.setup` or `access.manage`. `/issue new`, `/issue
mine` and their components are `core.Public`; the checks are §8's.

### 13. The dashboard

Section `github` (*GitHub*), viewed with `dashboard.use`:

- **Issues**: tabs *Waiting*, *Filed*, *Failed*; filters by member, form and state; a filing's page with
  text, history and §10's actions.
- **Setup**: *Account* (§1, §2); *Repositories and forms* (each form's switch, problem and prefill);
  *Review*, *Limits*, *Reporter's name*; *Post button*; *Blocked members*. It replaces the generated
  settings page of `filing` and saves through the same settings `PATCH`, as the Modules page does.
- **Member page**: a panel *GitHub issues* with the member's filings and *Block*.
- **Health**, in the `github` row: account and expiry, forms not offered, waiting and oldest, failed,
  labels dropped, a pause.

| Route under `/api/m/github` | Cap |
|---|---|
| `GET /account`, `GET /forms` | `settings.view` |
| `POST /account/check`, `POST /account`, `POST /account/test`, `POST /account/disconnect` | `github.connect` |
| `POST /forms/refresh`, `POST /button` | `settings.filing` |
| `GET /filings`, `GET /filings/{id}`, `GET /blocks` | `github.filing` |
| `POST /filings/{id}/approve`, `/reject`, `/retry`, `/close`, `/remove`; `POST /blocks`, `DELETE /blocks/{user}` | `github.filing` |

Audit summaries name the login, never the token: `connect GitHub account @login`.

## Amendments to accepted ADRs

They take effect when this ADR is accepted; each ADR's own Amendments carry the dated entry.

- **[0003](0003-module-architecture.md)** §4: `secrets` joins the shared packages.
- **[0004](0004-settings-in-database.md)** §7: "Env keeps … later secrets" holds for what the process
  needs to start. A credential an administrator connects at run time is stored by `internal/secrets`,
  encrypted, and is never a setting.
- **[0006](0006-dashboard-web-foundation.md)** §10: "No session, signing or sealing key is configured"
  stays true; the sealing key of `internal/secrets` is derived from `DISCORD_TOKEN`.
- **[0011](0011-github-issues-and-references.md)**: "writing to GitHub" is no longer out of scope, for
  this feature only. §3 stands for `GITHUB_TOKEN`; the connected account is a second credential with
  its own client. §7 gains `/issue new` and `/issue mine`. §11's "No section of its own" ends.
- **[0018](0018-access-control.md)** §11: two capabilities, the generated `settings.filing` and three
  scopes.
- **[0019](0019-dashboard-first.md)** §2: "Secrets stay in env files" excepts credentials connected from
  the dashboard. The listed variables stay where they are.
- **[0020](0020-module-modes.md)** §2: `github`'s row: Shadow files nothing; connecting and testing work.

## Consequences

- Reports reach GitHub in the project's own format, from members without an account, and staff can trace
  each to its author.
- The bot holds a credential that can write. Its reach is the issues of the chosen repositories.
- The project's account answers for members' text; review, limits and the trace are the counterweight.
- The token must be replaced about once a year, and after a new Discord token.
- A GitHub change to form rendering or the schema (still in preview) shows as a form that can't be
  offered, or as a golden test to update.

### Slices

One or two commits each, every one with its dashboard half, docs, Vitest and screenshots.

1. **`filing-connect`**: `internal/secrets`, the redaction prefixes, the filing client, `issueform`'s
   parser, forms sync, group `filing` (`mode` `off` only, `forms`), `github.connect`, page *Setup* with
   *Account* and *Repositories and forms*, health, expiry posts; amendments 0003, 0004, 0006, 0019.
   *Done*: another key, name or guild can't open a row; the token is in no response, log, audit row or
   error (a test with a canary); a different account ID at *Connect* is `409`; each refusal of §1;
   the test never sends a title; §2's two checks against a real test repository. Nothing can be filed.
2. **`filing-flow`**: pages, drafts, `/issue new`, prefill, duplicates, preview, writing, §8's limits,
   scopes, blocks and repeats, §9, `/issue mine` as a list, *Issues* with *Filed* and *Failed*, retry,
   close, remove text; `mode` gains `trusted`. *Done*: golden bodies per element type against text
   GitHub wrote; fuzzed paging never exceeds Discord's limits; neutralising leaves other URLs byte for
   byte; a crash, timeout or `5xx` at each step of §9 against a fake GitHub gives one issue; limits
   under concurrent submits (`-race`).
3. **`filing-review`**: review with its channel and dashboard halves, *Waiting*, *Post button*, the
   member panel, DMs for decisions; `mode` gains `on`. *Done*: one winner between two surfaces, the
   post follows a dashboard decision, expiry, closed DMs. **Open to members from here.**
4. **`filing-replies`**: §10's following, DMs and *Reply*. *Done*: a stranger's comment sends nothing; a
   reply whose text is a command has no line that starts with it; quiet repositories cost a `304`.

### Risks

- **The account isn't a member of the organisation**: a fine-grained token can't be used until it is
  invited. Membership can give it more rights in the organisation's automation; §10's quoting is for
  that.
- **The probe of §2** relies on the order of GitHub's checks; verified in slice 1.
- **Abuse that passes review** is public until staff remove it, and stays in the edit history until a
  GitHub administrator deletes the issue.
- **A stolen dashboard session** with `github.connect` can replace the account but not read the token.
