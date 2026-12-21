# 0022. Emoji: adding emoji from messages, links, 7TV and BTTV

- Status: Proposed
- Date: 2026-12-21
- Deciders: the maintainer

## Context

Staff want to add emoji to the server without the round trip through Discord's settings: an emoji
another server uses (seen in a message), an image, or an emote from 7TV or BetterTTV (BTTV), found by
name. Today the bot has no expression features: no emoji REST calls, no guild emoji cache
(`cache.FlagGuilds`, `FlagChannels`, `FlagRoles`, `FlagMembers`), no `GuildExpressions` intent, and
`core.Command.Create` is a `discord.SlashCommandCreate`, so a module can't declare a message context
menu command although the host's recorder already wraps `MessageCommand` routes (ADR 0018 slice 2).

Architecture check: **needs this ADR**: a new feature module, a small core change (message commands in
`core.Command`), a new outbound HTTP client with its own host list, and a dashboard section.

### What Discord allows (docs, `discord/discord-api-docs` at 2026-12-21)

- `POST /guilds/{guild}/emojis` with `name`, `image` (a data URI) and `roles`; needs **Create
  Expressions** (`CREATE_GUILD_EXPRESSIONS`); supports `X-Audit-Log-Reason`; fires Guild Emojis
  Update. Modify and delete of emoji the bot didn't create need Manage Expressions.
- **Upload formats: JPEG, PNG, GIF, WebP and AVIF** (the emoji resource page; the generic "Image
  Data" section still lists only JPEG, GIF and PNG). Animated WebP and AVIF are accepted; Discord
  serves every emoji as WebP (`cdn.discordapp.com/emojis/<id>.webp`, `?animated=true` for animated,
  `?size=` to resize).
- **256 KiB per emoji image**; above it `400` without a JSON code, or `50138` "Failed to resize asset
  below the maximum size: 262144", `50045` file too large, `50046` invalid file.
- Slots: `30008` maximum emojis, `30018` maximum animated emojis, `30056` premium (subscription-role)
  emojis (25). The per-tier numbers are not in the API docs; Discord's help centre gives static and
  animated 50 / 100 / 150 / 250 at boost levels 0–3, and the `MORE_EMOJI` guild feature raises the
  base. The guild object carries `premium_tier` and `features` (the bot's guild cache has both).
- Emoji routes "are specifically limited on a per-guild basis … you may encounter 429s" that the
  bucket headers don't predict.
- Names: 2–32 characters of `[A-Za-z0-9_]`.

### What 7TV and BTTV offer (probed 2026-12-21 through a VPN exit, no account)

- **7TV v4 GraphQL**, `POST https://7tv.io/v4/gql` (also `api.7tv.app/v4/gql`), anonymous:
  `emotes { search(query, page, perPage ≤ 250, sort: {sortBy: TOP_ALL_TIME, order: DESCENDING},
  filters: {animated, nsfw, exactMatch, …}) { totalCount pageCount items { id defaultName
  flags { animated nsfw private publicListed } images { url mime size width height frameCount
  scale } } } }` and `emotes { emote(id) { … deleted … } }`. `sort` is required. Each image lists
  its byte `size`, so the rendition that fits 256 KiB is known before any download. Renditions:
  `1x`–`4x` (32–128 px) as `webp`, `avif`, `gif` (animated) or `png` (static), plus `_static`
  first-frame variants of animated emotes. Search answers in ~230 ms.
- **7TV rate limits** (response headers, per client IP): `x-ratelimit-search-limit: 100` per
  `x-ratelimit-search-reset` (60 s window) and `x-ratelimit-global-limit: 5000` per minute. v3 GQL
  (`7tv.io/v3/gql`) and v3 REST (`7tv.io/v3/emotes/<id>`) still answer and share the search bucket.
- **7TV CDN** `https://cdn.7tv.app/emote/<id>/<scale>.<fmt>`, `server: SevenTV`, `cache-control:
  public, max-age=31536000, immutable`, no redirect.
- **Sizes against 256 KiB**, top 100 animated non-NSFW 7TV emotes for three queries (all-time
  top, "cat", "pepe"): `4x.webp` is over 256 KiB for 15–29 %, `4x.gif` for 21–70 %, `4x.avif` for
  6–21 %. Taking the largest rendition that fits, by scale then WebP → AVIF → GIF, every one of the
  300 had a fitting rendition; 71–85 % of them `4x.webp`.
- **BTTV** (`https://api.betterttv.net/3/`): `emotes/shared/search`, `emotes/shared/top`,
  `emotes/shared/trending` and `emotes/<id>` answer **`401`/`403` `{"message":"unauthorized"}`
  without a signed-in BTTV token** (the site sends `Authorization: Bearer <token>` after a Twitch
  login), from four VPN exits and with a browser TLS fingerprint and `Origin`. Anonymous still: the
  `cached/` endpoints (`cached/emotes/global`, `cached/users/twitch/<id>` with a channel's emotes)
  and the CDN `https://cdn.betterttv.net/emote/<id>/<1x|2x|3x>[.webp|.png|.gif]` (no extension: the
  original type; `.gif` only for animated; Cloudflare, `max-age=15552000, immutable`). Example: an
  animated emote's `3x` is 98 KiB GIF or 80 KiB WebP. The CDN gives no size before the download.

## Options

**A. Image handling.** (1) **No transcoding**: pick a rendition that fits (7TV's listed sizes; BTTV
and Discord's CDN by downloading with a 256 KiB cap and stepping down a size), sniff the format by
magic bytes, refuse what doesn't fit. (2) Transcode in pure Go: the standard library encodes PNG,
JPEG and GIF and `golang.org/x/image` decodes static WebP only; there is no maintained pure-Go encoder
for animated WebP or AVIF, so animation would become GIF, the largest format, and every decode of
untrusted input is a decompression-bomb surface. (3) A cgo or external encoder (libwebp, ffmpeg):
breaks the single static binary (ADR 0001). The measured sizes make (1) enough: every source offers a
smaller rendition, and Discord's CDN resizes on request.

**B. Where the bot may fetch.** (1) **A fixed host list**: the 7TV and BTTV APIs and CDNs, Discord's
two CDN hosts; any other image arrives as a Discord attachment (`/emoji upload`, the dashboard's
upload), which is on Discord's CDN. (2) Any `https` URL behind `addrfilter`: the bot then fetches
for anyone holding the capability from anywhere, for a convenience the upload already covers.

**C. The server's emoji and slots.** (1) **REST** `GET /guilds/{id}/emojis` when needed (the page,
each add), cached briefly; no intent or cache change. (2) The `GuildExpressions` intent and disgo's
emoji cache: live counts, but a process-wide gateway change for one staff feature whose every
write needs a fresh read anyway (other admins add emoji too).

**D. Previews on the dashboard.** (1) Widen the CSP's `img-src` to `cdn.7tv.app` and
`cdn.betterttv.net`: staff browsers then contact two more third parties, against the code
standard's "the only outside origin is Discord's CDN". (2) **Proxy previews** through a
dashboard route that streams the smallest rendition through the module's fetcher.

**E. Mode.** (1) Off and On, like `mod` and `extlookup` (no passive path). (2) **Off, Shadow, On**,
Shadow a dry run: the dashboard runs every step but the create.

**Do nothing**: staff keep downloading emotes and uploading them in Discord's settings, one by one,
resizing by hand when a file is over 256 KiB.

## Decision

A1, B1, C1, D2, E2. A new feature module `emoji` (`internal/emoji`), default Off.

### 1. Module shape (ADR 0003)

`internal/emoji`, module `emoji`: `Commander` (`/emoji` and the message command *Add emoji*),
`Interactive` (the add button, the modals), `Reporter` (health), `Permissioned`, `Capable`,
`Shadowable`, and `webapi.Provider` (section `emoji`). No `Listener`, no chain step, no `Worker` job,
no `Drainer`, no table, no migration. Files: `emoji.go` the module and health; `add.go` the add core;
`parse.go` the input parser (pure); `pick.go` the rendition choice (pure); `fetch.go` the HTTP
client; `seventv.go`, `bttv.go` the sources; `commands.go`, `section.go`, `access.go`,
`settings.go`, `messages.go`. Imports no feature; depguard lists it.

**Core change (ADR 0003 amendment):** `core.Command.Create` becomes a
`discord.ApplicationCommandCreate`, either a `SlashCommandCreate` (as today) or a
`MessageCommandCreate`. `host.commandPaths` gives a message command one path `/<name>`; `Caps` gates
it like any path; `cmdsync.Commands` sets `default_member_permissions` on a message command the same
way it does on a slash command (ADR 0018 §6). The name is a catalog message with
`NameLocalizations`, as command descriptions are today. Every existing module keeps its
`SlashCommandCreate` literal; nothing else in core changes.

### 2. The add core (one core, three callers: ADR 0013 §11, ADR 0019 §1)

`Prepare(ctx, Actor, Input) (Prepared, core.Msg, error)` and `Prepared.Run(ctx) (Result, core.Msg,
error)`, called by the commands, the modal and button handlers and the dashboard routes. `Actor`
carries the user, the member and `Via` (`command`, `dashboard`). `Input` is one of:

| Kind | From | Name | Animated |
|---|---|---|---|
| `discord` | `<:name:id>`, `<a:name:id>`, `cdn.discordapp.com/emojis/<id>.<ext>` | the emoji's (a link: required) | the `a` prefix; a link: `?animated=true` or `.gif` |
| `attachment` | `/emoji upload`, the dashboard upload | required | sniffed: GIF, WebP with `ANIM`, AVIF `avis` |
| `7tv` | an autocomplete choice `7tv:<id>`, `7tv.app/emotes/<id>`, `cdn.7tv.app/emote/<id>/…` | `defaultName` | `flags.animated` |
| `bttv` | `betterttv.com/emotes/<id>`, `cdn.betterttv.net/emote/<id>/…`, a search choice (§5) | required for a link (the anonymous API has no metadata), `code` from search | the original's type (`image/gif`) |

**Prepare** (no Discord write): the name given, else the source's with every character outside
`[A-Za-z0-9_]` dropped; 2–32 characters or refused (`Name: 2–32 letters, digits or _.`); the
source switched on (§4); for `7tv` one `emote(id)` read when the input wasn't a search result
(deleted, private or NSFW refused); the rendition list (`pick.go`).

**Run**, under the module's one-slot semaphore (`golang.org/x/sync/semaphore`, acquired with the
caller's context), so two adds never race for the last slot or the same name:

1. `GET /guilds/{id}/emojis` (refreshes the slot cache, §6). Refused before any download: a name
   already in use, compared case-insensitively (`Name in use: <:name:id>.`); no free slot of the
   input's kind when known (`No free animated slots.`). Slots count non-managed emoji by `animated`;
   the maximum is the tier table, `MORE_EMOJI` raising the base to 200 (an estimate: Discord's
   `30008`/`30018` is the final word).
2. The image: the renditions in order (§3) until one is at most 256 KiB, at most 4 downloads; its
   magic bytes must be PNG, JPEG, GIF, WebP or AVIF and agree with the `Content-Type` family.
3. In Shadow: stop, log `would add emoji` (name, source, size), answer `Shadow: not added.` (the
   dashboard `409` `module_shadow`, ADR 0020 §1's code, first used here).
4. `CreateEmoji` with the data URI and `rest.WithReason` (`<user> (<id>) via <via>: <source> <ref>`,
   cut to 512). Failures by `discorderr`: `30008`/`30018` → no free slots; `50045`/`50138` → the
   next smaller rendition once, else `Over 256 KiB.`; `50035`/`50046` → `Image refused.`;
   `50001`/`50013` → `Missing permission: Create Expressions.` (and health); a rate limit past the
   context → `Rate limited.`; an **ambiguous outcome** (`ServerError`, `Network`, `Timeout`) → one
   more list: an emoji with the name, created by the bot (the `user` field, present with Create
   Expressions) since step 1, is the result; else `Not added.`.
5. On success: the slot cache updated, one `logpost` post to `shared.log_mod` (`ForServer`):
   `Emoji added: <:name:id> name · <source> · by <@user> (Dashboard)`, pinging nobody; no case
   (cases are about members). The dashboard also writes its audit summary
   (`emoji <name>: add (<source>)`). Discord's audit log has the create with the reason.

Several emoji in one `/emoji add` run one after another, each its own Prepare and Run, at most 10;
one line each in the answer.

### 3. Renditions (`pick.go`, pure)

The setting `image_size` (128, 96 or 64 px; default 128) caps the size. Candidates are ordered by
pixel size, largest first, and within a size by format: animated WebP → AVIF → GIF; static WebP →
PNG → AVIF.

- `7tv`: the listed images with their sizes; over 256 KiB skipped without a download. For an animated
  emote the `_static` variants are never used (they would take a static slot for an animated emote).
- `bttv`: `3x` (112 px), `2x`, `1x` (capped by `image_size`), `.webp`, then the original
  (`.gif` for animated, extension-less for static).
- `discord`: `cdn.discordapp.com/emojis/<id>.webp?size=<px>` (`&animated=true` when animated) for
  `px` = `image_size`, then the smaller of 96 and 64; Discord resizes.
- `attachment`: the file as sent; over 256 KiB refused (`Over 256 KiB.`), never resized.

No image is decoded or transcoded; the module reads headers only.

### 4. Settings (ADR 0004)

Group `emoji`: `seventv` (bool, default on), `bttv` (bool, default on), `image_size` (enum 128, 96,
64; default 128). Live, read per use. A source switched off answers `Off.` to its subcommand and
autocomplete, hides its search on the dashboard and refuses its links. No protected key.

### 5. Commands and components

All ephemeral (`ForInteraction`), all under `emoji.add`:

- **`/emoji add emoji:<text> [name]`**: up to 10 custom emoji, or one link of §2's hosts. `name`
  only with one. Deferred; added directly (the member pasted what they want).
- **`/emoji upload file:<attachment> name:<text>`**.
- **`/emoji 7tv emote:<autocomplete> [name]`** and **`/emoji bttv emote:<autocomplete> [name]`**:
  autocomplete searches the source (§7), 25 choices `name · animated` valued `7tv:<id>` /
  `bttv:<id>:<code>`; a typed value that isn't a choice is searched and its first result used. The
  answer is a preview (the emote's CDN URL as the embed image, name, size, slot kind) with an *Add*
  button (`/emoji/add/<src>/<id>/<name>`, ≤ 100 characters); *Add* runs the core and edits the
  message to the result.
- **Message command *Add emoji***: the custom emoji in the target message's content and its
  forwarded snapshots (stickers and reactions not read), distinct by ID, at most 25. None: `No
  custom emoji.` One: a modal with *Name* prefilled (custom ID `/emoji/steal/<a|s>/<id>`). Several:
  a modal with a multi-select (labels are names, `animated` as the description; options carry no
  emoji object, since Discord refuses emoji the bot can't use) valued `<a|s>:<id>:<name>`, names kept.
  The modal is the command's first response (no defer). Everything rides in custom IDs and values,
  so a modal or button survives a restart.

`Timeout` 2 minutes for `/emoji add` and the multi-select modal (10 creates), 30 s for the rest;
autocomplete keeps the host's 2 s.

### 6. Dashboard (ADR 0019): the Emoji page

Section `emoji` (`webapi.Provider`, view capability `dashboard.use`), nav entry *Emoji*:

| Route | Cap | What |
|---|---|---|
| `GET /api/m/emoji` | `dashboard.use` | the server's emoji (ID, name, animated, available, creator when Discord sends it), slots used and maximum per kind, the sources on, the mode, whether the viewer may add |
| `GET /api/m/emoji/search?source=&q=&page=` | `emoji.add` | 7TV or BTTV results, 24 a page: ID, name, animated, chosen rendition's px and bytes (7TV), `fits` |
| `GET /api/m/emoji/preview/{source}/{id}` | `emoji.add` | `Raw`, `Files`: the smallest rendition streamed through the fetcher, capped at 64 KiB, `Cache-Control: private, max-age=86400` (IDs are immutable) |
| `POST /api/m/emoji/resolve` | `emoji.add` | `{text}` → the candidates `/emoji add` would see (kind, ID, name, animated, preview path), no download but a 7TV `emote(id)` |
| `POST /api/m/emoji` | `emoji.add` | `{source, ref, name}` → `201` the emoji; `409` `refused` with the core's message; `409` `module_shadow` |
| `POST /api/m/emoji/upload` | `emoji.add` | `Raw` multipart `{file, name}`, body limit 300 KiB, 30 s |

The page: a header line `Static: 37/50 · Animated: 12/50`; the server's emoji as a grid (Discord's
CDN, already in `img-src`); *Add* with three tabs: **Search** (source picker, query, result grid of
proxied previews, a name field prefilled per pick, *Add*), **Paste** (a text box for emoji or links,
resolved into rows with editable names, *Add* per row) and **Upload** (file, name; a `data:` preview).
Results refresh the grid and the counts. Without `emoji.add` the page is read-only. The module's
settings are its generic settings page with ADR 0020's mode control. The CSP is unchanged.

### 7. Outbound HTTP (`fetch.go`)

One `http.Client` for the module, built as `modlog`'s attachment fetch and `extindex`'s are: `https`
only, port 443, no proxy, no redirects, every dialled address through `addrfilter`, no
`Content-Encoding` on images. Hosts, exactly: `7tv.io`, `cdn.7tv.app`, `api.betterttv.net`,
`cdn.betterttv.net`, `cdn.discordapp.com`, `media.discordapp.net`; paths checked per source
(`/v4/gql`, `/emote/<id>/…`, `/3/cached/…`, `/emojis/<id>.<ext>`, `/attachments/…`). Caps: 256 KiB
per image (one byte more refuses it), 64 KiB per preview, 1 MiB per JSON answer. Timeouts: 5 s per
API call (1.5 s inside autocomplete), 10 s per image; at most 4 requests at once (a weighted
semaphore). A shared fetch package across the three fetchers is left for a later ADR.

**Search cache**: per `(source, folded query, page)`, 10 minutes, 256 entries, least recently used
out (~2 MiB at 25 results). Concurrent identical searches share one request
(`golang.org/x/sync/singleflight`).

**7TV budget and backoff**: the module reads `x-ratelimit-search-remaining` and `-reset` and stops
searching (cache only, autocomplete empty, dashboard `503` `source_busy`) when 10 or fewer remain
until the reset; a `429` (its `Retry-After`), `5xx`, timeout or connection failure starts a backoff
of 30 s doubling to 10 minutes, cleared by the next success. Emote reads by ID and image downloads
aren't held by a search pause, only by the backoff. BTTV
likewise without the headers.

### 8. Access (ADR 0018) and permissions (ADR 0009)

- **`emoji.add`**: add emoji, every command, component and write route above, the search and
  preview routes. Default **Staff + hand**, Permission **Create Expressions, required** (§4 P1, §14
  Q3: a grant never lets a member make the bot do what Discord wouldn't let them do by hand). So
  Discord's picker shows `/emoji` and *Add emoji* only to members holding Create Expressions
  (`cmdsync`), and a holder of the capability without the permission is refused
  `Missing: Create Expressions.`. Not dangerous (an emoji is one click to delete), not sensitive.
- **The bot** declares **Create Expressions** (`Permissioned`), in the invite union. Not Manage
  Expressions: the module never edits or deletes an emoji.
- Settings: `settings.emoji` (Staff), as every group.

### 9. Modes (ADR 0020)

`emoji` offers off, shadow and on; `staticModules()` gains it with `Feature` and `Shadow`.

| Mode | Commands | Dashboard | Discord writes |
|---|---|---|---|
| Off | none | page hidden | none (stand-in keeps `emoji.add` and Create Expressions) |
| Shadow | none (ADR 0020 C2) | page, search, previews and resolve work; *Add* runs §2 to step 3 and answers `409` `module_shadow` | none: the core stops before the create, and `ShadowREST` refuses `POST` anyway; the mod-log post isn't sent |
| On | all | all | the create, the mod-log post |

No `Resumer`: nothing is kept between runs.

### 10. Health

`Reporter`, OK unless below. Degraded: `Missing permission: Create Expressions` (the bot's
permissions from the cache, `core.EffectivePermissions`); `7TV: unreachable` or `BTTV: unreachable`
while its backoff runs (with since when and the last error class); `7TV: search paused` while the
rate-limit reserve holds it for more than a minute. Fields: `Slots` (`static 37/50, animated 12/50`,
from the last list with its age, absent before the first), `Added` (since start), `Shadow: would
add` (count, in Shadow), `Search cache` (entries). Out of slots is a field value, not Degraded: it is
the server's state, not the bot's fault; the Emoji page shows it as a notice.

### Hard cases

- **Outage**: 7TV or BTTV down: search and their links fail fast in backoff (`7TV unavailable.`),
  pasted Discord emoji and uploads still work. Discord down: the create's `discorderr` class
  decides; a global rate limit holds the call through `restlimit` up to the request's deadline.
- **Restart mid-add**: nothing is persisted; the interaction or request dies with the process (the
  host and the HTTP server drain within their budgets, ADR 0014 §6). The emoji is either created
  or not; a retry finds the name in use and answers with the existing emoji, so no duplicate.
- **Two adds for the last slot**: the semaphore runs one Run at a time, and step 1's list sees the
  previous add. An admin adding in Discord meanwhile is caught by Discord (`30008`/`30018`).
- **Same name twice**: the same list check under the semaphore; the bot doesn't rely on Discord to
  refuse a duplicate name.
- **Emoji rate limits**: Discord's per-guild emoji limits answer `429`; the call waits within the
  context (disgo's bucket, `restlimit`), else `Rate limited.`. Ten adds in one command are the most
  one caller can queue, and a second caller waits on the semaphore within their own deadline.
- **Hostile input**: emoji text and links parsed by fixed patterns; unknown hosts never fetched;
  every byte count capped; no image decoded; names from sources sanitised; the mod-log line escapes
  the name and pings nobody; previews served with the sniffed type and `nosniff`.
- **Scale** (50 000 members, the 1536 MiB container): no per-message or per-member path. Memory:
  the search cache ≤ ~2 MiB; one add at a time holds ≤ 256 KiB of image and ~350 KiB of base64;
  previews stream. Autocomplete is staff-only (Discord hides the command), cached and budgeted.

## Consequences

- Staff add emoji from a message, a link, an upload or a 7TV/BTTV search, in Discord or on the
  dashboard, with the same checks, mod-log line and audit reason.
- New: module `emoji` (default Off), group `emoji`, capability `emoji.add`, the `module_shadow` error
  code, `core.Command.Create` as `ApplicationCommandCreate` (ADR 0003 amendment), the Emoji page,
  rows in `architecture.md` (package, memory budget), `docs/emoji.md`, `configuration.md`,
  `access.md`'s catalog (ADR 0018 §11 gains `emoji.add`), `README.md`; `tygo.yaml` lists
  `internal/emoji`. No migration, no new intent, no CSP change.
- The invite asks for Create Expressions; servers that don't run the module can untick it.
- BTTV search depends on a token (open question 1); without one, BTTV is links only.
- Follow-ups, not in this ADR: stickers (a separate endpoint: multipart, 512 KiB, PNG/APNG/GIF/Lottie,
  separate slots), renaming and deleting emoji (Manage Expressions), restricting an emoji to roles,
  a shared outbound fetch package.

### Slices

Each ships backend, dashboard, tests and docs together (ADR 0019 §1).

1. **`emoji-steal`**: the core change (message commands); the module with settings `image_size`,
   access, permissions, modes and health; `fetch.go` with Discord's hosts only; the add core;
   `/emoji add` (custom emoji and Discord CDN links), `/emoji upload`, *Add emoji*; the Emoji page
   with the grid, slots, Paste and Upload; `GET /api/m/emoji`, `POST /api/m/emoji/resolve`, `POST
   /api/m/emoji`, `POST /api/m/emoji/upload`. *Done*: unit tests for `parse.go` (every input form,
   hostile text) and `pick.go`; the core against `discordtest.Rest` (name taken, no slot, each
   Discord code, the ambiguous outcome found and not found, two concurrent Runs for the last slot);
   Shadow makes no write (through `buildHost`, `shadow_test.go`); the fetcher refuses other hosts,
   redirects, private addresses and oversize bodies (httptest + `addrfilter`); the message command
   registered with its `default_member_permissions` (`TestCommandPickerVisibility`); route refusals
   and `TestEveryRouteGated`; Vitest in `en-XA`; phone and desktop screenshots; **one real create on
   the test server for each upload format (PNG, GIF, animated WebP, AVIF) before merge**, recorded in
   the branch description; `docs/emoji.md`, `configuration.md`, `access.md`, `architecture.md`.
2. **`emoji-7tv`**: `seventv`; the 7TV client (search, `emote(id)`), the search cache, singleflight,
   budget and backoff; `/emoji 7tv` with autocomplete, preview and *Add*; 7TV links in `/emoji add`
   and Paste; the Search tab and `GET /api/m/emoji/search`, `GET /api/m/emoji/preview/…`. *Done*:
   recorded 7TV answers as fixtures (search, emote, a `429` with headers); budget and backoff tests
   on a test clock; the size choice on the probe's real size lists; health rows; Vitest; screenshots;
   docs.
3. **`emoji-bttv`**: `bttv`; BTTV links (CDN only, name required) in `/emoji add` and Paste, and,
   per question 1, search through the token (`/emoji bttv`, the Search tab's BTTV source).
   *Done*: as slice 2 for BTTV.

## Open questions for the maintainer

1. **BTTV search needs a BTTV login.** Every search endpoint answers `unauthorized` without a
   bearer token from a Twitch sign-in to betterttv.com. Either the deployment provides one
   (`BTTV_TOKEN_FILE`, a secret per ADR 0019 §2; its lifetime is unknown until one exists, so the
   health row would say when it's refused), or BTTV ships as links only (paste
   `betterttv.com/emotes/<id>`, name typed) and 7TV is the only search.
2. **Who adds.** As written, `emoji.add` requires Create Expressions (ADR 0018 Q3), so staff without
   it can't add through the bot either. Letting Staff add without the permission would be the first
   exception to Q3.
