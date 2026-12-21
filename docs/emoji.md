# Emoji

Package `internal/emoji` ([ADR 0022](adr/0022-emoji.md)). Staff add emoji to the server without
going through Discord's settings: a custom emoji seen in a message or pasted, its link on Discord's
CDN, or an image file. Every way runs the same checks, writes the same mod-log line and leaves the
same reason in Discord's audit log. The module is Off by default and has no Shadow mode
([configuration.md](configuration.md#modules)).

## Adding

All answers are ephemeral and ping nobody; everything needs `emoji.add` ([access](#access)).

- **`/emoji add emoji:<text> [name]`**: up to 10 custom emoji (`<:name:id>`, `<a:name:id>`, the way
  Discord writes them in a message; copy a message's text to get them) or one link to a custom
  emoji on Discord's CDN (`https://cdn.discordapp.com/emojis/<id>.webp`, `.png`, `.gif`; also
  `media.discordapp.net`). Each emoji keeps its own name; `name` renames it and is allowed only
  with one emoji. A link has no name: `name` is required for it. The answer comes after the adds,
  one line per emoji when there are several.
- **`/emoji upload file:<attachment> name:<text>`**: a PNG, JPEG, GIF, WebP or AVIF file of at most
  256 KiB. A larger file is refused at once, before anything is downloaded.
- **Add emoji** (right-click a message → Apps): the custom emoji in the message and in a forwarded
  message's text (not stickers or reactions). None: `No custom emoji.` One: a form with its name to
  edit. Several (at most 25 offered): a form to pick up to 10, added under their own names. The
  form works after a restart: everything it needs rides in it.
- **The dashboard's Emoji page** ([below](#dashboard)).

Names are 2–32 letters, digits or `_`; a default name drops every other character. A name already
in use on the server, in any case, is refused (`Name in use: <emoji>.`), so a repeated add never
makes a duplicate.

### Formats, sizes and slots

No image is converted. A custom emoji is downloaded from Discord's CDN as WebP at 128 px, then 96
and 64 when a size is over 256 KiB (Discord resizes on request); a file is taken as sent. The bytes
decide the format (PNG, JPEG, GIF, WebP or AVIF; anything else `Not a PNG, JPEG, GIF, WebP or AVIF
image.`, whatever its name or type said) and the slot: animated for a GIF, a WebP with an animation
chunk and an AVIF image sequence, static otherwise. An emoji's `a` prefix only picks which image is
downloaded.

Each server has 50 static and 50 animated slots, 100 / 150 / 250 at boost levels 1–3, at least 200
with Discord's `MORE_EMOJI` feature. The bot's count is an estimate; Discord's own refusal is the
final word (`No free static slots.`, `No free animated slots.`). Emoji from integrations (Twitch
subscriber emoji) take no slot.

### What happens on an add

1. The name, and the rate-limit pause below, are checked; with the server's emoji read in the last
   minute, a name in use or a full kind is refused here, before any download.
2. The image is downloaded, within 15 s in all, from Discord's CDN only. At most 3 adds run at once,
   each holding its image; a fourth is refused `Busy.` before it downloads anything.
3. One add at a time: the server's emoji are read again, the name and the free slot checked, and the
   emoji created, with the reason `<user> (<id>) via <command|dashboard>: <source> <ref>` in
   Discord's audit log. This step takes at most 20 s.
4. The mod log gets `Emoji added: <emoji> name · <source> · by <@user>`, with `(Dashboard)` for a
   dashboard add; the dashboard's audit trail gets `emoji <name>: add (<source>)`.

Several emoji in one command are added one after another. Each needs up to 75 s at worst, so one
starts only while the command has that much of its 5 minutes left; the rest answer
`Not added: out of time.`.

### Refusals

| Answer | Why |
|---|---|
| `Name: 2–32 letters, digits or _.` | The name given, or the default, isn't valid (a link needs a name). |
| `Name in use: <emoji>.` | The server has an emoji of that name. |
| `No free static slots.`, `No free animated slots.` | The kind the image needs is full. |
| `Over 256 KiB.` | Every size of the emoji, or the file, is over Discord's limit. |
| `Not a PNG, JPEG, GIF, WebP or AVIF image.` | The bytes aren't an image Discord takes. |
| `Image refused.` | Discord refused the image. |
| `Image not found.` | The emoji or file is gone from Discord's CDN. |
| `Download failed.` | Discord's CDN didn't answer. |
| `Missing permission: Create Expressions.` | The bot lacks Create Expressions. |
| `Rate limited until <time>.` | Discord rate-limited emoji creation (below). |
| `Busy.` | Three adds are running; try again in a moment. |
| `Discord unavailable.` | Reading the server's emoji failed. |
| `Not added.` | The create failed and Discord shows no new emoji, or an earlier emoji of the same command was rate-limited. |
| `Not added: out of time.` | No time was left in the command for this emoji. |
| `Nothing to add.`, `Not an emoji or emoji link: "…"`, `One link at a time.`, `Over 10 emoji.`, `A name only with one emoji.` | The text or form didn't name emoji the bot takes. |

### Rate limits

Discord limits emoji creation per server, beyond what its rate-limit headers announce. The bot never
waits on or retries a `429` while it holds the add step: its emoji calls go through a REST client
that hands the first `429` back. The `Retry-After` (at least 5 s, at most an hour) then pauses
every add, which is refused at once with the time the pause ends, before any download; a command
with several emoji stops at the first `429` and answers the rest `Not added.`. A call the bot's own
rate limiter can't send within its time pauses adds for 30 s. A command or request already over
when its add would run, or ending while the server's emoji are read, is answered `Not added: out of
time.`. The pause is in health
(`Adds paused until`) and on the Emoji page.

### A create that may have landed

When the create fails without a clear answer (a server error, a timeout, the network), the bot
reads the server's emoji once more, even if the command or request is already gone: a new emoji of
the name created by the bot is the result; otherwise `Not added.` (a `429` on that read pauses
adds like any other). A restart in the middle loses the
add's answer, mod-log line and audit row; Discord's audit log still has the create with its reason,
and a retry finds the name in use.

## Dashboard

Section "Emoji" (`emoji`), viewed under `dashboard.use`:

- the header `Static: 37/50 · Animated: 12/50`, and a notice while adds are rate-limited, with when
  the pause ends;
- the server's emoji as a grid (from Discord's CDN), with who added each when Discord says;
- for holders of `emoji.add`, **Add** with two tabs: **Paste** (emoji or links, read into rows with
  an editable name each and **Add** per row) and **Upload** (a file, a name, a preview). Without
  `emoji.add` the page is read-only. Search (7TV) comes with a later slice.

| Route | Capability | What |
|---|---|---|
| `GET /api/m/emoji/emoji` | `dashboard.use` | The server's emoji (ID, name, animated, available, managed, creator), the slots used and their maximum per kind, the pause's end, whether the viewer may add. Read from Discord at most once a minute, and not at all while adds are paused; a failed read, or the pause, with an older list answers the older list; the pause without one is `503` `paused` with `data` `{"pausedUntil"}` (apart from the viewer's own `429` `rate_limited`). |
| `POST /api/m/emoji/emoji/resolve` | `emoji.add` | `{text}` → the emoji `/emoji add` would see (`ref`, ID, animated, default name, preview URL). Nothing is downloaded. |
| `POST /api/m/emoji/emoji` | `emoji.add` | `{source: "discord", ref, name}` (`ref` from resolve; `name` empty for the default) → `201` `{emoji}`. Timeout 90 s. |
| `POST /api/m/emoji/emoji/upload` | `emoji.add` | Multipart `name` and `file` → `201` `{emoji}`. Body limit 300 KiB, timeout 90 s. The one route whose CSRF check takes `multipart/form-data` (`RawOpts.Multipart`); the origin and token checks apply as everywhere. |

Every value the page sends is checked again as if typed: `ref` is parsed like a form's value, and
the add runs every check above. Refusals are `409` `refused` with the message (rate limited:
`data` `{"pausedUntil": "<RFC 3339>"}`), `503` `busy`, `503` `discord_unavailable`; a malformed body
`400` `bad_request`, an upload past 300 KiB `413` `too_large`.

## Access

| Capability | Default | Discord permission |
|---|---|---|
| `emoji.add` | Staff, and by hand | Create Expressions, required |

Every command, form and dashboard change of the module needs `emoji.add`, and with it the member's
own Create Expressions: a grant never lets a member make the bot do what Discord wouldn't let them
do by hand. Discord's picker shows `/emoji` and *Add emoji* only to members holding Create
Expressions. See [access.md](access.md).

The bot needs **Create Expressions** (in the invite). Not Manage Expressions: it never edits or
deletes an emoji.

## Settings and modes

`modules` `emoji`: `off` (default) or `on`; no Shadow, since every add is a staff request. Off: no
command, no page. The module reads `shared` for the mod-log channel and the server's language (the
log line and the audit reason); with `shared` invalid it is Down. It has no settings group of its
own yet: the 7TV and BTTV switches come with those sources.

## Health

OK. Fields: `Slots` (`static 37/50, animated 12/50`, from the last read with its age; absent
before the first) and `Adds paused until` while the pause runs. A full server is a field value,
not a fault. A missing Create Expressions shows in the host's permissions row.

## Outbound requests

The module downloads only from `cdn.discordapp.com` and `media.discordapp.net`, on port 443, the
emoji and attachment paths, through `internal/outbound`: https only, no redirects, private and
reserved addresses refused at resolve and at the socket, at most 4 downloads at once, 10 s and
256 KiB per image, no encoded body. The client's host list also names `7tv.io`, `cdn.7tv.app` and
`cdn.betterttv.net` for the later 7TV and BTTV sources.
