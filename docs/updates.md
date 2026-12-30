# Status updates

Package `internal/updates` ([ADR 0044](adr/0044-status-updates.md)). Staff keep posts about what is broken, in one channel:
each is written once, changed in place and taken down when it is over. Off by default.

- **Who**: holders of `updates.manage` (Staff by default; [access.md](access.md)). It reaches the one channel only.
- **Where**: the text or announcement channel under *Channel* in the settings ([configuration.md](configuration.md#status-updates)).
  Another channel is for new posts; those that are up stay and can still be edited.
- **What**: a title, a text, the extensions it is about, other names, a short answer, and whether it is published.

| Field | Limit |
|---|---|
| Title | 1 to 100 characters |
| Text | with the title and the last line at most 2000 UTF-16 units, Discord's limit |
| Extensions | at most 30, of those listed ([extensions.md](extensions.md)) |
| Other names | at most 10, for what isn't listed, up to 100 characters each. A listed extension's name is refused, and one too short to be searched for |
| Short answer | at most 300 characters; needed with an extension or a name |
| Publish | on by default; only an announcement channel's posts can be published |

At most 50 updates are up and 50 are drafts. Drafts and ended updates stay until a draft is discarded or posted.

## The post

A text that pings nobody: the title as a heading, the text, and a last line of the bot's, such as `Updated December 13, 2026 · Alpha 1.4.10`.

- **The date** is of the post or of the last change by staff.
- **The versions** are of the first three extensions, each once every repository lists the same one. Until they agree again after a
  new version, the one shown stays. A new version changes neither the date nor the update, and nor does an extension's new
  name; one the post has no room for waits until it has. Room for longer versions is kept free, so the form's count is
  above the post's length.
- **Changes** are made in the post itself, so links to it hold. The change is stored first; a post that doesn't show it yet is
  marked **Not updated yet** and brought in line later.
- **Publishing** sends the post to the servers that follow the channel. Discord takes 10 an hour in a channel; until it did, the
  update is marked **Not published yet**. A published post can't be unpublished, so its box stays ticked.
- **What Discord refuses** or doesn't answer is tried again: after 10 seconds, then twice as long each time up to 10
  minutes; a refusal after 10 minutes; a missing permission after a minute; a rate limit when Discord says.

## Dashboard

The Status updates section, all of it under `updates.manage`:

- **Up**, **Drafts** and **Ended** (`/m/updates/up`, `/drafts`, `/ended`): the updates, the one changed last first.
- **New update** (`/m/updates/new`): every field and a preview. *Save draft* opens the draft.
- **An update** (`/m/updates/<id>`): the same fields, its link, who wrote, edited and ended it, and what can be done with it.
  *Post*, *End* and the like wait until what was typed is saved.

| Status | What it is | What can be done |
|---|---|---|
| Draft | Not posted | *Post*, *Discard* |
| Up | Its post is in the channel | *End* |
| Not confirmed | Discord gave no answer to the post, so it may be there | *Send if missing*, *End* |
| Post gone | The post, or its channel, was deleted in Discord | *Post again*, *End* |
| Removing | Ended, its post not deleted yet | |
| Ended | Its post is deleted, the text stays | *Post again* |

**End** asks first, and names the drafts and updates whose text or short answer links to the post. **Post again** makes a new message. A post
Discord refuses leaves the update as it was, with its text.

An extension that is no longer listed stays, marked *Not listed*. A typed name an extension has by now is named under the field.

### Not confirmed

A post is stored before it is sent, so pressing **Post** twice sends it once. The bot looks for one without an answer by
itself, among the first 100 messages since it was sent, but never sends it again by itself. **Send if missing** looks once more, and
sends it only if it isn't there. When Discord refuses that, the update stays *Not confirmed*, with the reason. **End** removes
the post if it is found.

### API

| Route | What |
|---|---|
| `GET /api/m/updates/updates` | A list: `{"items": [row…], "next"}`, with `?state=` (`up`, the default, `draft` or `ended`), `?before=` (the `next` of the page before) and `?limit=`. A row is `id`, `title`, `names` (extensions and other names), `status`, `unpublished`, `outdated` and `updatedAt`. |
| `POST /api/m/updates/updates` | Writes a draft and answers it: `{"id", "update"}`. `id` is a UUID the form makes; the same request again answers that draft, one with other fields is refused. `update` is `title`, `text`, `extensions` (packages), `names`, `short` and `publish`. |
| `GET /api/m/updates/updates/{id}` | The update: `id`, `input` (those fields), `extensions` (`pkg`, `name`, `lang`, `version`, `listed`, `shown`, `room`), `listedNames`, `status`, `unpublished`, `outdated`, `news` (its post is in an announcement channel), `published`, `problem`, `url`, `linked` (`id` and `title` of what links to its post), `createdAt`, `createdBy`, `editedAt`, `editedBy`, `postedAt`, `endedAt`, `endedBy`, `updatedAt` and `people`. |
| `PATCH /api/m/updates/updates/{id}` | Edits it, and its post: `{"update", "baseUpdatedAt"}`, `baseUpdatedAt` the `updatedAt` the editor started from. |
| `DELETE /api/m/updates/updates/{id}` | Discards a draft: `{"id"}`. |
| `POST /api/m/updates/updates/{id}/post` | *Post* and *Post again*: `{"baseUpdatedAt"}`. One that is up is answered as it is. |
| `POST /api/m/updates/updates/{id}/send` | *Send if missing*; a confirmed one is answered as it is. |
| `POST /api/m/updates/updates/{id}/end` | Ends it. |
| `GET /api/m/updates/extensions` | The listed extensions `?q=` finds, at most 25; the first ones without it. |
| `GET /api/m/updates/channels` | `channels`, those the viewer sees, threads aside; `target`, where updates are posted (`name`, `news`, `missing`; `null` without one); `room`, what a post has besides its texts, and `updated`, its last line's first word. |

The CLI has the same ([cli.md](cli.md)); `end` asks for `--yes`.

Errors: `403` `missing_capability` without `updates.manage`; `404` `not_found`; `409` `conflict` when it changed since
`baseUpdatedAt`, `feature_off` while the feature is Off, `removing` while the old post isn't deleted yet, `already_written` when the `id`
was written before with other fields (`data.id` is that update); `422` `validation` with each
refused field in `fields` (what is wrong with the channel, a full list and Discord's own reason have none); `503`
`discord_unavailable` while the server isn't cached, for *Post*, *Send if missing* and turning *Publish* on. Other changes are stored,
and the post follows once it is.

Every change is in the [audit trail](dashboard.md#audit-trail), for example `status update Alpha is down: post`.

## Modes

Off or On (`modules` `updates`; [architecture.md](architecture.md#module-modes)). There is no Shadow: a post goes out only when someone
presses a button. While it is Off nothing is posted, edited, published or deleted, and the posts stay up. Drafts can be written, changed
and discarded; the rest is for reading. What changed meanwhile is made up for at the next start with it On.

## Permissions

In the channel: View Channels, Send Messages and Read Message History, the last to look for a post. Publishing its own posts and
editing and deleting them needs no more.

## Health

How many updates are up and how many drafts there are. Degraded: no channel, a deleted one or missing permissions there; each post that
isn't confirmed or is gone; and each one Discord refused to change, with its reason and the next try.

## Privacy

Who wrote, last changed and last ended an update is kept with it, as is everything staff did ([ADR 0036](adr/0036-privacy-page.md)). Nothing about
members is stored.

## In the code

`post.go` makes the Discord calls and the look, `change.go` is what a person does (write, edit, post, send again, end, discard), `job.go`
finishes what is left. The row says what should be and what was sent, so the job needs no queue: it compares the two each minute and
after each change. One change is made at a time, a request's or the job's.
