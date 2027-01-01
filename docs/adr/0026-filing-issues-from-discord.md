# 0026. Filing GitHub issues from Discord

- Status: Accepted
- Date: 2026-12-22
- Deciders: the maintainer

## Context

Any member can file an issue from Discord, and a GitHub user account of the project creates it. The person who sets this up
has no access to the host, so all of it happens on the dashboard. It has to work for any public repository with any issue
forms.

- Filing must be easy: few steps, and no issue waits for staff.
- The bot gets a credential that can write, and publishes strangers' text under the project's name.
- GitHub has no way to send a creation twice safely. It drops labels silently when the account has no role in the repository.
- A Discord form takes five fields, and one form can't open the next.

How it works for members and staff is in [filing.md](../filing.md).

## Options

- **The credential.**
  - A classic token or an OAuth app can write code wherever the account may push.
  - A GitHub App needs a client secret, and its connection is lost whenever the answer to a refresh is, since a refresh token
    works once.
  - Chosen: a fine-grained token, pasted. If stolen it can touch the issues of the chosen repositories. The price is that the
    account must be in the organisation and the token is replaced about once a year.
- **Where it is stored**: as a setting it is copied into the history and shown by the form; in plain text it is in every
  backup; a key in a new variable needs the host. Chosen: encrypted, with a key derived from a secret the process has anyway.
- **Which module**: one of its own would need the issue index, which is `github`'s, and couldn't add to `/issue`. Chosen: a
  part of `github`.
- **The form in Discord**: a thread with questions leaves free text to parse; members have no access to a web page. Chosen:
  pages of a form over a stored draft.
- **After an unclear answer from GitHub**: sending again makes duplicates, never sending again loses reports. Chosen: look for
  a mark in the text, then decide.

## Decision

The code is `internal/github/filing`; the form's reading and writing is `internal/github/issueform`, which touches neither
the network nor Discord.

### 1. Connecting

- **The repositories are part of the connection, not a setting.** Issues go only to those, by GitHub's own ID. So staff who
  edit settings can't point the credential elsewhere, whatever the token could reach.
- **The dialog shows whose token it is** before it is stored, because the person may be signed in as himself. The server checks
  the account again when it stores it.
- Classic tokens are refused, and so is the token the bot reads GitHub with. The two never stand in for each other.
- **A replaced token is revoked**, and a disconnected one unless staff untick it. The bot asks until GitHub takes the
  request. Until then the old one stays encrypted, since that copy is the only one. A token that still works ten minutes
  later counts as not revoked, and health says so until staff dismiss it.
- **What the check can't see** is a token with more rights than asked for: GitHub tells nobody. The account's role is then
  the limit, so the steps ask for *Triage*, which can't push.

### 2. The check

It creates nothing. Whether the account may open issues is asked with an issue that has no title, which GitHub refuses in one
way to who may and in another to who may not. This runs only when staff ask for it.

### 3. Storing the credential

`internal/secrets` is a shared package for credentials connected at run time.

- AES-256-GCM, with a key derived from the Discord token and bound to the server and the secret's name, so a row can't be
  moved to another. The token is always there and is in no dump.
- **A new Discord token makes the row unreadable**: the account has to be connected again, and health says so.
- `Get` returns a value that prints as `[redacted]`. Only the GitHub client reads its text; a test looks for other callers. No
  route returns any part of it.
- Backups hold the encrypted row. A dump restored after a disconnect brings it back, which is why revoking is the default.

### 4. Forms

The forms are read from the repository, as GitHub's own page does, and offered only when staff have switched them on. A new
or renamed one starts off.

- **Nothing is cut silently and nothing answered for the member.** A long option is numbered with its full text above it. A
  group of boxes that all have to be ticked isn't asked: it is shown in full right above *Send*, which confirms it, and written
  ticked. The text is part of what the member agrees to (§5), and whether a group is asked depends on the form alone. Two things are
  added to what the member typed: the extension's name before the title, taken from the member's own answer and shown with the
  typed title, and the name of an extension the member picked, before what they typed for it (§5). A form that can't be shown whole within Discord's limits isn't offered, and the page says
  why.
- A hidden element, whose label is only a comment, isn't asked and keeps its default.
- What a form may contain is bounded before it is searched, since it comes from outside.

### 5. The member's way

A form, one message, done (amended 2027-01-01). It is for somebody who reads nothing, doesn't know GitHub and stops as soon as something
looks finished. So everything the bot works out stands in that one message and never is a step: which extension is meant, likely duplicates, what
*Send* confirms, and the report. A screen that isn't the end says in its first line that nothing is sent. Nothing optional holds *Send* up, and no press
loses what was typed.

**The extension is asked about only when the form's own field names none that is listed.** Typed by hand, a name is often one that no extension is found
by. The message offers the closest ones; a pick puts the name before what was typed, so no version is lost, and ignoring the list is fine. A field
that names several isn't asked about, since it may mean them all. It is a switch per form: on a request for something new, an unlisted name is the
normal case, and a near one would be wrong. An earlier design had the member search for the extension before the form. Most typed a name that is found
anyway, and had two screens more for it.

**What was shown is what is published.** *Send* carries a hash of everything that will be sent and of the name choice. If
anything has changed since, the message says that the report was not sent and shows it as it is now. What is stored then is that text, so a setting
changed later changes no waiting issue.

**The title is asked first, before the member has described anything**, and often doesn't say which extension it is about. So
the extension's name is put before it when the form's own field names exactly one and the title doesn't. No word of the
member's is replaced or removed. The message, the issue and
the checks for the same title and text use the title that is filed. The search for likely duplicates uses the typed one: it
takes issues that share half of a title's words, and those of the name would count.

A member has one draft, kept for 48 hours. One that isn't sent is shown to whoever starts another, with a button that deletes it. Its buttons are looked up with the presser's own ID, so nobody opens another's.

### 6. What is written

The title is the member's, with the extension's name before it where §5 adds it; a form with a title of its own keeps that
untouched. The body is exactly what GitHub's own form writes, so that the project's automation reads it the same way. Before
the first heading stand the filing's mark, 128 random bits in a comment, and its number.

- **The reporter's name is left out by default**: on a public page it is indexed and outlives their stay. The number leads
  staff to the member. A server that shows it shows all that finds the member again: the server's name for them, the
  username, the ID, which outlives a rename, and a link to the profile. The message says so before *Send*.
- **What members type is made harmless** with a zero-width space where something would act: mentions, references to issues
  and commits, commands to bots and workflows, and text that poses as another section of the form or as a filing's mark,
  which the search for an unclear one relies on (§9). A fenced code block is left alone but for commands and section
  headings, so that logs stay intact.
- GitHub's Markdown and the bot's parser differ in corners. So only structures they agree on stay, each answer must end in its
  own section, and the whole is read once more at the end. If anything is left, all of it is written flat. The tests render
  the result with GitHub's own parser.

### 7. Duplicates

From the index `github` has anyway. Open issues come first, whatever matches better. Issues about the extension the form
names come before matches of the title alone, but after them when only the title names it, because an everyday word may read as
an extension. Closed ones are shown only for a form that asks for them: they would take the few places from open ones.

They stand in the one message, at most five. An open one has a button with which the member says it is theirs; that ends the way but keeps the
report, as it may have been pressed by mistake. A closed one is a link only: it may be fixed, or come back.

If the repository isn't in the index, staff see that on the dashboard. The member isn't told, as they can't do anything about it.

### 8. Abuse

Issues are published at once. Against abuse stand the limits, blocking a person, the log and staff closing an issue; none of
them slows someone who reports a problem in good faith.

- Limits for a member count what they submit. Limits for the server count what is published, and past one, issues wait.
- Two scopes: who may file while filing is limited to selected members, and whom a member's limits don't touch.
- The same text again is refused with the first one's link. The same title isn't: the member sees that issue as a likely
  duplicate and decides.
- What waits is bounded in number and in time.

A queue where staff approve each issue was considered and isn't built.

### 9. Filing exactly once

- The filing is stored in the transaction that drops the draft, so a second press files nothing.
- **It is committed as `sending` before the request leaves.** Whatever keeps the answer from being stored, a crash included,
  leaves it unclear.
- **An unclear one is looked for before anything is sent again**: by its mark, in the repository's issues by that account, up
  to five minutes after the request. GitHub ends a request after ten seconds, so an issue still missing wasn't created. Then
  it is sent once more; unclear again and still missing, it has failed. A search that fails decides nothing.
- **What the server allows is asked again right before sending**, as an issue may have waited for days. The mode, the
  account's state and the server's limits hold it. A form switched off, a repository removed or another account connected
  fails it, with *Retry*. A block, having left the server or no longer being allowed to file ends it: the issue would be a
  surprise by then. The member's own limits count at *Send* only.
- What holds one issue holds no other, unless it concerns them all.

### 10. After filing

- The member gets the link on the card, or by DM when it comes later.
- Staff can close an issue, replace its text, or retry a failed one. **Never an issue the bot didn't file**: a request names a
  filing, not an issue. Before each change the issue is read, and must be in that repository, by that account, with the
  filing's mark.
- Every line of a closing comment is quoted, because automation runs comments that start with a command when their author is a
  member of the organisation.

### 11. Records

Every filing is kept, without its text 30 days after it ended, since GitHub has it. Each filed issue is posted to the mod log
with the member and the link.

### 12. Settings, modes, access

- Filing has a settings group of its own, `filing`, with its own capability. While it is invalid only filing is off.
- In Shadow the account can be connected and the forms read; nothing is filed and nothing sent.
- `github.connect` is dangerous and nobody but the owner and Administrators has it at first. `github.filing` reads what
  members filed and acts on it; it is sensitive and goes to Staff.

### 13. The dashboard

The GitHub page has the filed issues, the setup and the blocks, and the member page has a member's filings. The audit trail
names the account and the repositories, never the token.

## Consequences

- Members without a GitHub account can report, and staff can trace each issue to its author. The project's account answers for
  the text.
- **Nobody reads an issue before it is public.** The worst a server sees in a day is its own daily limit. Replaced text stays
  in GitHub's edit history until an administrator there deletes the issue.
- A stolen dashboard session with `github.connect` can replace the account, not read the token.
- If GitHub's list of issues lagged more than five minutes, an issue could be filed twice.
