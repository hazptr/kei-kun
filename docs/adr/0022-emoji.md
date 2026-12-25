# 0022. Emoji: adding emoji from messages, links, 7TV and BTTV

- Status: Accepted (2026-12-21)
- Date: 2026-12-21
- Deciders: the maintainer

## Context

Staff want to add emoji to the server without the round trip through Discord's settings: an emoji
another server uses (seen in a message), an image, or an emote from 7TV or BetterTTV (BTTV). Today
the bot has no expression features: no emoji REST calls, no guild emoji cache (`cache.FlagGuilds`,
`FlagChannels`, `FlagRoles`, `FlagMembers`), no `GuildExpressions` intent. Modules declare slash
commands only: `core.Command.Create` is a `discord.SlashCommandCreate`, the host's `checkPath` and
`earlierMatch` (`internal/host/register.go`) match `ApplicationCommandTypeSlash` only, and command
paths (`Caps`, `CommandCap`, `Gates`, `interactionPath`) are `/<name>` strings with no type. The
recorder already wraps `MessageCommand` routes (ADR 0018 slice 2).

Architecture check: **needs this ADR**: a new feature module, an additive core contract for message
commands, a shared outbound HTTP client extracted from `modlog` and `extindex`, and a dashboard
section.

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
- disgo v0.20.0 retries a `429` inside `rest.Client.Do` up to the limiter's `MaxRetries` (10), each
  retry first waiting in the limiter's `Wait` for the bucket's reset.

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
  `cached/` endpoints and the CDN `https://cdn.betterttv.net/emote/<id>/<1x|2x|3x>[.webp|.png|.gif]`
  (no extension: the original type; `.gif` only for animated; Cloudflare, `max-age=15552000,
  immutable`). Example: an animated emote's `3x` is 98 KiB GIF or 80 KiB WebP. The CDN gives no size
  before the download.

## Options

**A. Image handling.** (1) **No transcoding**: pick a rendition that fits (7TV's listed sizes; BTTV
and Discord's CDN by downloading with a 256 KiB cap and stepping down a size), sniff the format by
magic bytes, refuse what doesn't fit. (2) Transcode in pure Go: the standard library encodes PNG,
JPEG and GIF and `golang.org/x/image` decodes static WebP only; there is no maintained pure-Go encoder
for animated WebP or AVIF, so animation would become GIF, the largest format, and every decode of
untrusted input is a decompression-bomb surface. (3) A cgo or external encoder (libwebp, ffmpeg):
breaks the single static binary (ADR 0001). The measured sizes make (1) enough: every source offers a
smaller rendition, and Discord's CDN resizes on request.

**B. Where the bot may fetch.** (1) **A fixed host list**: the 7TV API and CDN, BTTV's CDN, Discord's
two CDN hosts. Any other image reaches the bot as a file: a Discord attachment (`/emoji upload`, on
Discord's CDN) or the dashboard upload's request body. (2) Any `https` URL behind `addrfilter`: the
bot then fetches for anyone holding the capability from anywhere, for a convenience the uploads
already cover.

**C. The server's emoji and slots.** (1) **REST** `GET /guilds/{id}/emojis` when needed (the page,
each add), cached briefly; no intent or cache change. (2) The `GuildExpressions` intent and disgo's
emoji cache: live counts, but a process-wide gateway change for one staff feature whose every
write needs a fresh read anyway (other admins add emoji too).

**D. Previews on the dashboard.** (1) Widen the CSP's `img-src` to `cdn.7tv.app` and
`cdn.betterttv.net`: staff browsers then contact more third parties, against the code standard's
"the only outside origin is Discord's CDN". (2) **Proxy previews** through a dashboard route that
streams the smallest rendition through the module's fetcher.

**E. Mode.** (1) **Off and On**, like `mod` and `extlookup`: the module has no passive path, every
write is a staff request. (2) Off, Shadow, On with Shadow a dashboard dry run: ADR 0020's Shadow is
for modules that act on members or messages beside an old bot (`architecture.md`, adding a feature
slice, step 7); a dry run here tests nothing a staff member's first real add doesn't.

**F. Message commands in core.** (1) Make `Command.Create` a `discord.ApplicationCommandCreate`:
every module and test that reads `.Create.Name`, `.Options`, `.Contexts` or
`.DefaultMemberPermissions` (`github`, `extlookup`, `mod`, `tags`, `status`, `levels`, `host`,
`cmdsync`) needs a type assertion. (2) **An additive interface** `core.MessageCommander` beside
`Commander`: nothing existing changes.

**G. BTTV.** (1) Search through a deployment's BTTV token (a secret file, lifetime unknown). (2)
**Links only**: BTTV CDN and page links with a typed name; 7TV is the only search.

**Do nothing**: staff keep downloading emotes and uploading them in Discord's settings, one by one,
resizing by hand when a file is over 256 KiB.

## Decision

A1, B1, C1, D2, E1, F2, G2. A new feature module `emoji` (`internal/emoji`), default Off.

### 1. Message commands in core (ADR 0003 amendment)

Additive; `Command` and `Commander` are unchanged.

```go
// internal/core
// MessageCommander declares message context-menu commands.
type MessageCommander interface{ MessageCommands() []MessageCommand }

// MessageCommand is one message context-menu command. Its path is "/" + Create.Name.
type MessageCommand struct {
	// Create.Name is the English name, a code constant (the route path and Caps key);
	// NameLocalizations come from the catalog.
	Create  discord.MessageCommandCreate
	Timeout time.Duration // 0 means 30 s, as Command.Timeout
	Handle  handler.MessageCommandHandler
	Cap     CapID // a declared capability or Public
}
```

- **The host** mounts `Handle` itself at `/<name>` (no `Mount`, one path), checks it with
  `checkPath` and `earlierMatch` made **type-aware** (they take the command type:
  `ApplicationCommandTypeSlash` for `Command` paths, `ApplicationCommandTypeMessage` here), records
  `Cap` in the same path map as `Caps`, and lists the create in `Commands()`.
- **Name clash refused at `Register`**: paths stay untyped strings in `Caps`, `CommandCap`, `Gates`
  and `interactionPath`, so a message command whose `/<name>` equals a registered slash command's
  root (`/<name>`) is refused, in either order, across modules. Discord's slash names are lower
  case without spaces, so only a one-word lower-case message command can clash.
- **`cmdsync.Commands`** sets `default_member_permissions` on a `MessageCommandCreate` exactly as on
  a slash command (ADR 0018 §6): the `Required` permission of the capability gating its path.
- `interactionPath` already answers `command`, `/<name>` for a message command; the access gate and
  the error policy apply unchanged.

### 2. Module shape (ADR 0003)

`internal/emoji`, module `emoji`: `Commander` (`/emoji`), `MessageCommander` (*Add emoji*),
`Interactive` (the *Add* button, the modals), `Reporter`, `Permissioned`, `Capable`, `Limited`
(`Timeout` 5 minutes, §6), and `webapi.Provider` (section `emoji`). No `Listener`, chain step,
`Worker` job, `Drainer`, table or migration. Files: `emoji.go` the module and health; `add.go` the
add core; `parse.go` the input parser (pure); `pick.go` the rendition choice and the sniff (pure);
`seventv.go`, `bttv.go` the sources; `commands.go`, `section.go`, `access.go`, `settings.go`,
`messages.go`. Imports no feature; depguard lists it.

### 3. The add core (one core, three callers: ADR 0013 §11, ADR 0019 §1)

`Prepare(ctx, Actor, Input) (Prepared, core.Msg, error)` and `Prepared.Run(ctx) (Result, core.Msg,
error)`, called by the commands, the modal and button handlers and the dashboard routes. `Actor`
carries the user, the member and `Via` (`command`, `dashboard`).

**Everything the client sends is untrusted**: autocomplete values, button custom IDs, modal values,
the dashboard's `ref` and `name`. Every add runs the whole of Prepare, whichever surface started it;
no flag from a client (animated or static, a name, "already checked") is believed.

`Input` is one of:

| Kind | From | Default name |
|---|---|---|
| `discord` | `<:name:id>`, `<a:name:id>`, `cdn.discordapp.com/emojis/<id>.<ext>` | the emoji's, or the link's `?name=` (else required) |
| `attachment` | `/emoji upload`, the dashboard upload | required |
| `7tv` | `7tv:<id>` (autocomplete, button), `7tv.app/emotes/<id>`, `cdn.7tv.app/emote/<id>/…` | `defaultName` |
| `bttv` | `betterttv.com/emotes/<id>`, `cdn.betterttv.net/emote/<id>/…` | required (the anonymous API has no metadata) |

**Admission and budgets.** An add first takes one of **3 admission slots** (a weighted semaphore,
`TryAcquire`), held from before its download to the end of its Run; none free: `Busy.` (dashboard
`503` `busy`), nothing downloaded. So at most 3 downloaded images exist at once, one holding the
lock and at most 2 waiting. Each add's time is bounded by fixed per-step budgets, each also cut by
the caller's deadline: Prepare's reads and downloads share **15 s** (each request gets the smaller
of its own timeout, §8, and what is left of the 15 s); the wait for the lock **40 s** (2 waiters ×
the 20 s hold); the hold **20 s** (list 5 s, create 10 s, re-list 5 s). One add takes at most
**75 s**.

**Prepare**, no Discord write, no lock:

1. The name given, else the default with every character outside `[A-Za-z0-9_]` dropped; 2–32
   characters or refused (`Name: 2–32 letters, digits or _.`). The source switched on (§5).
2. The adds-paused backoff (step 6) not running, else `Rate limited until <time>.`.
3. For `7tv`, always one `emote(id)` read: deleted, private or NSFW refused (`Not available.`); its
   image list replaces anything the client sent.
4. A pre-check against the slot cache when it is under 60 s old: a name already in use, or no free
   slot of the kind the source's metadata suggests, refused before any download (the decision is
   step 6's).
5. **The download, before any lock**: the renditions in order (§4) until one is at most 256 KiB,
   at most 4 downloads. The **sniff** decides the format (PNG, JPEG, GIF, WebP, AVIF by magic bytes;
   anything else refused, whatever `Content-Type` said) and the **slot kind**: animated for GIF,
   WebP with an `ANIM` chunk, AVIF with the `avis` brand; static otherwise. A `discord` input's `a`
   prefix and 7TV's `flags.animated` choose which renditions to try, never the slot.

**Run**, holding the module's one-slot lock (`golang.org/x/sync/semaphore`, acquired within the
40 s wait budget) **only for the list, the create and the re-list**, at most 20 s. Every Discord call
under the lock goes through the **no-retry client** (step 7) with its own context, so none of them
waits on or retries a `429` while the lock is held:

6. The backoff checked again; the bot's Create Expressions from the cache (`core.EffectivePermissions`
   on the bot member; missing: `Missing permission: Create Expressions.`, no call). `GET
   /guilds/{id}/emojis` through the no-retry client with its own 5 s (refreshes the slot cache); a
   `429` or the limiter's `DeadlineExceeded` sets the backoff as for the create (the table below)
   and releases the lock, any other failure answers `Discord unavailable.`. Refused: the name in use, compared
   case-insensitively (`Name in use: <:name:id>.`); no free slot of the sniffed kind (`No free
   animated slots.`). Slots count non-managed emoji by `animated`; the maximum is the tier table,
   `MORE_EMOJI` raising the base to 200 (an estimate: Discord's `30008`/`30018` is the final word).
7. `CreateEmoji` with the data URI, `rest.WithReason` (`<user> (<id>) via <via>: <source> <ref>`, cut
   to 512) and a context of its own 10 s inside the caller's, through the **no-retry client**: a
   `rest.Client` built in `main` on the shared HTTP client and token, whose rate limiter is the
   process's `restlimit.Limiter` behind a wrapper reporting `MaxRetries() == 1`, so disgo returns
   the first `429` as a `rest.Error` instead of waiting and sending again (buckets and the global
   reset stay shared; a `restlimit.NoRetry(l)` helper of a few lines). A bucket already waiting past
   the 10 s comes back as `context.DeadlineExceeded` at once (the limiter's rule), unsent.

   | Answer | Result |
   |---|---|
   | `201` | the emoji |
   | `429` | the backoff set from `Retry-After` (the body's `retry_after` when the header is missing; at least 5 s, at most 1 h), `Rate limited until <time>.`; adds refused until it passes (step 2), as ADR 0013's lookups back off |
   | limiter `DeadlineExceeded` with the caller's context live | the same backoff, 30 s |
   | `30008`, `30018` | `No free animated slots.` (or static) |
   | `50045`, `50138` | `Over 256 KiB.` (no second attempt: the add's budget has no room for one) |
   | `50035`, `50046` | `Image refused.` |
   | `50001`, `50013` | `Missing permission: Create Expressions.` |
   | `ServerError`, `Network`, `Timeout` (ambiguous) | the **detached re-list**, still under the lock: `GET /guilds/{id}/emojis` through the no-retry client on `context.WithoutCancel(ctx)` with its own 5 s (as ADR 0013's detached lookups), so a caller's cut deadline doesn't skip it; an emoji with the name created by the bot (the `user` field, sent with Create Expressions) that the step 6 list lacked is the result, else `Not added.` |

8. On success: the slot cache updated, one `logpost` post to `shared.log_mod` (`ForServer`):
   `Emoji added: <:name:id> name · <source> · by <@user> (Dashboard)`, pinging nobody; no case
   (cases are about members). The dashboard writes its audit summary (`emoji <name>: add
   (<source>)`). Discord's audit log has the create with the reason.

Several emoji in one call (`/emoji add`, the multi-select) run one after another, each its own
admission, Prepare and Run, at most 10; one line each in the answer. The next add starts only with
at least 75 s of the interaction's timeout left; the rest answer `Not added: out of time.`.

### 4. Renditions (`pick.go`, pure)

Always the largest rendition that fits 256 KiB. Candidates are ordered by pixel size, largest first
(never above 128 px), and within a size by format: animated WebP → AVIF → GIF; static WebP → PNG →
AVIF.

- `7tv`: the images from the `emote(id)` read with their sizes; over 256 KiB skipped without a
  download. For an animated emote the `_static` variants are never used.
- `bttv`: `3x`, `2x`, `1x`, each `.webp`, then the original (`.gif`, else extension-less).
- `discord`: `cdn.discordapp.com/emojis/<id>.webp?size=128` (`&animated=true` when the input says
  animated), then `size=96`, then `64`; Discord resizes.
- `attachment`: the file as sent, refused over 256 KiB **by the attachment's resolved `Size` before
  any download** (the dashboard: by the body limit); never resized.

No image is decoded or transcoded; the module reads headers only.

### 5. Settings (ADR 0004)

Group `emoji`: `seventv` (bool, default on), `bttv` (bool, default on). Live, read per use. A source
switched off answers `Off.` to its subcommand and autocomplete, hides 7TV search on the dashboard
and refuses its links. No protected key.

### 6. Commands and components

All ephemeral (`ForInteraction`), all under `emoji.add`. One timeout for the whole module:
`core.Limits.Timeout` 5 minutes, and the same 5 minutes as `Command.Timeout` and
`MessageCommand.Timeout` (4 adds at their 75 s worst, far more at their usual few seconds; §3 stops a
batch before an add that couldn't finish); autocomplete keeps the host's 2 s. The interaction token
lasts 15 minutes.

- **`/emoji add emoji:<text> [name]`**: up to 10 custom emoji, or one link of §3's hosts. `name`
  only with one. Deferred, then added.
- **`/emoji upload file:<attachment> name:<text>`**: the size refused before the defer when over
  256 KiB, then deferred and added.
- **`/emoji 7tv emote:<autocomplete> [name]`**: autocomplete searches 7TV (§8), 25 choices
  `name · animated` valued `7tv:<id>`. Always deferred (Prepare reads `emote(id)`; a typed value that
  isn't a choice is searched first and its first result used). The answer is a preview (the
  chosen rendition's CDN URL as the embed image, name, size, slot kind) with an *Add* button
  (`/emoji/add/7tv/<id>/<name>`, ≤ 100 characters). *Add* answers with a **deferred update** before
  anything else, runs the core, and edits the message to the result.
- **Message command *Add emoji*** (`Create.Name` `Add emoji`): the custom emoji in the target
  message's content and its forwarded snapshots (stickers and reactions not read), distinct by ID, at
  most 25. None: `No custom emoji.` One: a modal with *Name* prefilled (custom ID
  `/emoji/steal/<a|s>/<id>`). Several: a modal with a multi-select, `max_values` 10 (labels are
  names, `animated` as the description; options carry no emoji object, since Discord refuses emoji
  the bot can't use), valued `<a|s>:<id>:<name>`, names kept. The modal is the command's first
  response; its **submit defers** before any download. The `a|s` flag only picks Discord CDN
  renditions (§4); the slot comes from the sniff. Everything rides in custom IDs and values, so a
  modal or button survives a restart.

### 7. Dashboard (ADR 0019): the Emoji page

Section `emoji` (`webapi.Provider`, view capability `dashboard.use`), nav entry *Emoji*:

| Route | Cap | What |
|---|---|---|
| `GET /api/m/emoji` | `dashboard.use` | the server's emoji (ID, name, animated, available, creator when Discord sends it), slots used and maximum per kind, the sources on, a running adds backoff, whether the viewer may add |
| `GET /api/m/emoji/search?q=&page=` | `emoji.add` | 7TV results, 24 a page: ID, name, animated, the chosen rendition's px and bytes, `fits` |
| `GET /api/m/emoji/preview/{source}/{id}` | `emoji.add` | `Raw`, `Files`: the smallest rendition (7TV `1x`, BTTV `1x`) streamed through the fetcher, capped at 64 KiB, served with the sniffed type, `nosniff` and `Cache-Control: private, max-age=86400` (IDs are immutable) |
| `POST /api/m/emoji/resolve` | `emoji.add` | `{text}` → the candidates `/emoji add` would see (kind, ID, default name, preview path); a 7TV link costs its `emote(id)` read, nothing is downloaded |
| `POST /api/m/emoji` | `emoji.add` | `Raw` JSON `{source, ref, name}`, timeout 90 s → `201` the emoji; `409` `refused` with the core's message; `503` `source_unavailable`, `busy` |
| `POST /api/m/emoji/upload` | `emoji.add` | `Raw` multipart `{file, name}`, body limit 300 KiB, timeout 90 s |

Both adds are `Raw` routes because the typed `Post`'s 15 s request timeout can't hold an add's 75 s
worst case (§3); 90 s leaves the response its margin. The handler decodes with the JSON rules of
`webapi` (`encoding/json/v2`, unknown members refused) as the typed routes do.

The page: a header line `Static: 37/50 · Animated: 12/50`; the server's emoji as a grid (Discord's
CDN, already in `img-src`); *Add* with three tabs: **Search** (7TV; query, result grid of proxied
previews, a name field prefilled per pick, *Add*), **Paste** (a text box for emoji or links, resolved
into rows with editable names, *Add* per row) and **Upload** (file, name; a `data:` preview). Results
refresh the grid and the counts; a running backoff shows as a notice with its end. Without
`emoji.add` the page is read-only. The module's settings are its generic settings page with ADR
0020's mode control. The CSP is unchanged.

### 8. Outbound HTTP

**A shared fetcher, extracted now**: `internal/outbound`, from `modlog`'s attachment fetch and
`extindex`'s client. Each caller's behaviour stays as today; what they share is the construction:
`outbound.NewClient(outbound.Options{…})` gives an `http.Client` with `https` only, no user info, no
proxy, `DisableCompression`, the transport's timeouts, and the options:

| Option | Meaning | `extindex` | `modlog` attachments | `emoji` |
|---|---|---|---|---|
| `Hosts` | allowed hosts, checked per request and per redirect; nil: any host | nil (admin-configured repositories) | the two Discord CDN hosts | §8's five |
| `Port443` | refuse any other port | off | on | on |
| `Filter` | the `addrfilter.Filter` (its `AllowPrivate`, `RefuseMapped`) | `AllowPrivate` on its opt-in | `RefuseMapped` | default |
| `ResolveFirst` | resolve, filter every address, dial IPv4 first, then the `Control` check again at the socket (`modlog`'s dialer); off: the `Control` check only (`extindex`'s) | off | on | on |
| `CheckRedirect` | nil: every redirect refused | its same-path rule | nil | nil |

The shared package keeps both dialers, chosen by `ResolveFirst`; every dial ends in the filter's
`Control`, so neither can reach an address the filter refuses. Bodies are read through
`httpbody.Open`, so a cap counts **decompressed** bytes; `httpbody.Gzipped` refuses any encoding but
one gzip, and image bodies refuse every encoding. A leaf over `addrfilter` and `httpbody`
(depguard).

The emoji module's client: hosts exactly `7tv.io`, `cdn.7tv.app`, `cdn.betterttv.net`,
`cdn.discordapp.com`, `media.discordapp.net`; paths checked per source (`/v4/gql`, `/emote/<id>/…`,
`/emojis/<id>.<ext>`, `/attachments/…`); no redirects. Caps: 256 KiB per image (one byte more
refuses it), 64 KiB per preview, 1 MiB per JSON answer decompressed. Timeouts: 5 s per API call
(1.5 s inside autocomplete), 10 s per image, each also cut by what is left of the add's 15 s
download budget (§3), so an add tries at most as many renditions as fit in it; at most 4 requests
at once (a weighted semaphore; previews and searches share it with adds).

**Search cache**: per `(folded query, page)`, 10 minutes, 256 entries, least recently used out
(~2 MiB at 25 results). Concurrent identical searches share one request
(`golang.org/x/sync/singleflight`).

**7TV budget and backoff**: the module reads `x-ratelimit-search-remaining` and `-reset` and stops
searching (cache only, autocomplete empty, dashboard `503` `source_busy`) when 10 or fewer remain
until the reset; a `429` (its `Retry-After`), `5xx`, timeout or connection failure starts a backoff
of 30 s doubling to 10 minutes, cleared by the next success. Emote reads by ID and image downloads
aren't held by a search pause, only by the backoff. BTTV's CDN failures answer `BTTV unavailable.`
per add, without a backoff (one request per add, no API).

### 9. Access (ADR 0018) and permissions (ADR 0009)

- **`emoji.add`**: every command, component and write route above, the search and preview routes.
  Default **Staff + hand**, Permission **Create Expressions, required** (§4 P1, §14 Q3: a grant never
  lets a member make the bot do what Discord wouldn't let them do by hand). So Discord's picker shows
  `/emoji` and *Add emoji* only to members holding Create Expressions (`cmdsync`), and a holder of
  the capability without the permission is refused `Missing: Create Expressions.`. Not dangerous
  (an emoji is one click to delete), not sensitive.
- **The bot** declares **Create Expressions** (`Permissioned`), in the invite union; the host's
  permissions row reports it missing. Not Manage Expressions: the module never edits or deletes an
  emoji.
- Settings: `settings.emoji` (Staff), as every group.

### 10. Modes (ADR 0020)

`emoji` offers **off and on**; `staticModules()` gains it with `Feature` and without `Shadow` (as
`mod` and `extlookup`; ADR 0020 §1 lets a module declare no Shadow, and adding a feature slice's
step 7 asks for one only from modules acting on members or messages). Off: the stand-in keeps
`emoji.add` and Create Expressions, no command, the page hidden. On: everything. No `Resumer`: nothing
is kept between runs.

### 11. Health

`Reporter`, OK unless below. Degraded: `7TV: unreachable` while its backoff runs (with since when and
the last error class); `7TV: search paused` while the rate-limit reserve holds it for more than a
minute. Fields: `Slots` (`static 37/50, animated 12/50`, from the last list with its age, absent
before the first), `Adds paused until` (while the create backoff runs). A missing Create Expressions
is the host's permissions row. Out of slots is a field value, not Degraded: it is the server's state,
not the bot's fault; the Emoji page shows it as a notice.

### Hard cases

- **Outage**: 7TV down: search and 7TV links fail fast in backoff (`7TV unavailable.`), pasted
  Discord emoji, BTTV links and uploads still work. Discord down: the create's `discorderr` class
  decides (the table in §3), a global rate limit holds the create within its 10 s, else the backoff.
- **Restart mid-add**: nothing is persisted; the interaction or request dies with the process (the
  host and the HTTP server drain within their budgets, ADR 0014 §6). The emoji is either created or
  not. **An emoji created but not confirmed gets no mod-log line and no dashboard audit row**;
  Discord's audit log has it, with the reason naming the actor. A retry finds the name in use and
  answers with the existing emoji, so no duplicate.
- **A create cut by its deadline**: the detached re-list (5 s, its own context) decides between the
  emoji and `Not added.`; it runs even when the caller's context is gone.
- **Two adds for the last slot**: the lock runs one list-and-create at a time, so the second
  sees the first's emoji. An admin adding in Discord meanwhile is caught by Discord (`30008`/`30018`).
- **Same name twice**: the same list check under the lock; the bot doesn't rely on Discord to
  refuse a duplicate name.
- **Emoji rate limits**: the lock is held for one list, one create and at most one re-list, all
  through the no-retry client, so at most 20 s; disgo never retries any of them (`MaxRetries() ==
  1`), so a `429` on the list or the create comes back at once, sets the module's backoff from
  `Retry-After` and releases the lock. While it runs, adds are refused in Prepare
  with the time it ends, before any download; nobody waits on Discord's per-guild limit inside the
  hold. A command with 10 emoji stops at the first `429` and reports the rest not added.
- **Forged input**: a button, autocomplete value, modal value or dashboard `ref` naming an NSFW,
  private or deleted 7TV emote is refused by Prepare's `emote(id)` read; an `a|s` flag that lies only
  changes which Discord renditions are tried, never the slot, which the bytes decide; names are
  checked as typed ones.
- **Hostile input**: emoji text and links parsed by fixed patterns; unknown hosts never fetched;
  every byte count capped, JSON after decompression; no image decoded; the mod-log line escapes the
  name and pings nobody; previews served with the sniffed type and `nosniff`.
- **Scale** (50 000 members, the 1536 MiB container): no per-message or per-member path. Memory:
  the search cache ≤ ~2 MiB; downloaded images are held from the download to the end of Run, so
  they are bounded by the 3 admission slots, not the fetcher: ≤ 3 × 256 KiB, plus ~350 KiB of base64
  for the one create in flight, < 1.2 MiB; previews stream (≤ 64 KiB each through the fetcher's 4
  requests). A fourth concurrent add is refused `Busy.` before downloading. Autocomplete is staff-only (Discord hides the command), cached and budgeted.

## Consequences

- Staff add emoji from a message, a link, an upload or a 7TV search, in Discord or on the
  dashboard, with the same checks, mod-log line and audit reason.
- New: `core.MessageCommander` and `core.MessageCommand` (ADR 0003 amendment), type-aware command
  path checks and the slash/message name-clash refusal in the host, `cmdsync` for message commands;
  `internal/outbound` (`modlog` and `extindex` moved onto it); `restlimit.NoRetry`; module `emoji`
  (default Off), group `emoji`, capability `emoji.add`, the Emoji page; rows in `architecture.md`
  (packages, memory budget), `docs/emoji.md`, `configuration.md`, `access.md`'s catalog (ADR 0018
  §11 gains `emoji.add`), `README.md`; `tygo.yaml` lists `internal/emoji`. No migration, no new
  intent, no CSP change.
- The invite asks for Create Expressions; servers that don't run the module can untick it.
- Follow-ups, not in this ADR: BTTV search (needs a BTTV token), stickers (a separate endpoint:
  multipart, 512 KiB, PNG/APNG/GIF/Lottie, separate slots), renaming and deleting emoji (Manage
  Expressions), restricting an emoji to roles.

### Slices

Each ships its tests and docs together, and its dashboard half where it has one (ADR 0019 §1).

1. **`message-commands`** (core, no feature): §1. `core.MessageCommander`/`MessageCommand`, the
   host's type-aware `checkPath`/`earlierMatch`, mounting, the name-clash refusal, `Commands()`,
   `cmdsync`'s `default_member_permissions`. *Done*: registration tests (a message command
   registers and routes; a clash with a slash root refused in both orders and across modules; an
   unknown `Cap` refused; a message route an earlier route shadows refused); the gate refuses a
   member without the capability; `TestCommandPickerVisibility` and the `cmdsync` test cover a
   message command with a `Required` capability; `architecture.md` and `development.md` (writing a
   module). No dashboard half: nothing an admin configures.
2. **`emoji-steal`**: two commits. First `internal/outbound`, with `modlog` and `extindex` moved
   onto it (their tests unchanged and green; new tests: a host outside the list, a redirect, a
   private address, a gzipped JSON body over the cap after decompression, an encoded image body,
   all refused). Then the module: settings, access, permissions, mode (off, on), health,
   `restlimit.NoRetry`, the add core, Discord inputs and uploads; `/emoji add`, `/emoji upload`,
   *Add emoji*; the Emoji page with the grid, slots, Paste and Upload; `GET /api/m/emoji`, `POST
   /api/m/emoji/resolve`, `POST /api/m/emoji`, `POST /api/m/emoji/upload`. *Done*: unit tests for
   `parse.go` (every input form, hostile text) and `pick.go` (order, sniff: a lying `a|s` flag and a
   lying `Content-Type` corrected by the bytes); the core against `discordtest.Rest`: name taken, no
   slot, each Discord code, **a create `429` and a list `429` each set the backoff from
   `Retry-After` without a second request or a wait and release the lock, and the next add is
   refused before downloading**, **a fourth concurrent add refused `Busy.` with nothing downloaded**,
   **a slow source cut by the 15 s download budget**, **a create timeout leads to
   the detached re-list** (found and not found, the caller's context already cancelled), two
   concurrent Runs for the last slot, an upload refused by `Size` before any download; route
   refusals and `TestEveryRouteGated`; Vitest in `en-XA`; phone and desktop screenshots; **one real
   create on the test server for each upload format (PNG, GIF, animated WebP, AVIF) before merge**,
   recorded in the branch description; `docs/emoji.md`, `configuration.md`, `access.md`,
   `architecture.md`.
3. **`emoji-7tv`**: `seventv` and `bttv`; the 7TV client (search, `emote(id)`), the search cache,
   singleflight, budget and backoff; `/emoji 7tv` with autocomplete, preview and *Add*; 7TV and BTTV
   links in `/emoji add` and Paste; the Search tab, `GET /api/m/emoji/search`, `GET
   /api/m/emoji/preview/…`. *Done*: recorded 7TV answers as fixtures (search, emote, a `429` with
   headers); **a forged *Add* button and a forged autocomplete value naming an NSFW, a private and a
   deleted emote each refused**; budget and backoff tests on a test clock; the size choice on the
   probe's real size lists; BTTV links with and without a name; health rows; Vitest; screenshots;
   docs.

## Amendment (2026-12-22): 7TV's rate limit

7TV answers its rate limit with HTTP `200`, not `429`: a GraphQL error with `extensions.code`
`RATE_LIMIT_EXCEEDED` and `extensions.status` `429`, its `extensions.headers` carrying
`x-ratelimit-search-remaining` (`-1`) and `x-ratelimit-search-reset` (seconds); that HTTP answer
has no search budget headers of its own (recorded 2026-12-21 as `testdata/7tv/search-ratelimited`).
On a search it is the budget spent: searching pauses until that reset (at most 10 minutes), the
cache still serves, emote reads go on, and nothing backs off. On an emote read (which the search
budget doesn't count) it fails that read as 7TV unavailable and pauses nothing. A real HTTP `429`
still starts the §8 backoff with its `Retry-After`.

## Amendment (2026-12-22): hot emotes

Status: Accepted (2026-12-22).

Operator (2026-12-22): with no query, the Search tab and `/emoji 7tv`'s autocomplete show what is
hot on 7TV instead of nothing. One slice, **`emoji-hot`**, one commit.

**What 7TV gives (probed 2026-12-22 through a VPN exit, no account).** v4's `SortBy` enum
(introspection answers) is `TRENDING_DAILY`, `TRENDING_WEEKLY`, `TRENDING_MONTHLY`, `TOP_DAILY`,
`TOP_WEEKLY`, `TOP_MONTHLY`, `TOP_ALL_TIME`, `NAME_ALPHABETICAL`, `UPLOAD_DATE`; there is no
`TRENDING_ALL_TIME`. `search(query: "")` answers under every sort with the whole directory in that
order: `TRENDING_DAILY` 373 emotes (75 pages of 5), `TRENDING_WEEKLY` 1218, `TRENDING_MONTHLY`
9691, `TOP_ALL_TIME` 1.4 M (`pageCount` stops at 100 for the last three). The trending sorts rank
by recent growth (weekly: catKISS, happie, huh, Clap, Sadge; monthly's first page is recent
uploads, by their IDs); the `TOP_<window>` sorts rank by adds within the window and lean to long-standing emotes
(Prayge, Listening), so they say less about what is new. Every empty-query search costs one of the
100 searches a minute (`x-ratelimit-search-remaining` fell by one per request, whatever the sort).
A trending sort with a query ranks loosely ("cat" weekly returns happie and huh second and third),
so typed searches keep `TOP_ALL_TIME`. `sortBy` takes a GraphQL variable of type `SortBy!`.

**Periods.** Four, with the sort each sends: `day` `TRENDING_DAILY` (*Today*), `week`
`TRENDING_WEEKLY` (*This week*), `month` `TRENDING_MONTHLY` (*This month*), `all` `TOP_ALL_TIME`
(*All time*). **Default `week`**: daily is a short list (373) that swings within the day, monthly
is mostly new uploads, weekly is the established favourites plus what is rising. A query never
takes a period.

**The search, extended (§8).** `sevenTV.search` gains the sort; `searchDoc` takes `$sort: SortBy!`
instead of the inline `TOP_ALL_TIME`, `filters: {nsfw: false}` and the `available()` filter
unchanged. The cache key becomes `<sort>/<page>/<perPage>/<folded query>` and an entry carries its
own lifetime: **at most 1 hour for an empty query** (`hotCacheTTL`; the lists move over hours),
10 minutes for a typed one as before (`searchCacheTTL`). "Empty" is the folded query
(`foldQuery`): whitespace is empty. Same LRU (256 entries, ~2 MiB), same singleflight, **lazily
filled**: nothing is fetched at start or on a timer, the first look in an hour pays one ~230 ms
search. The hour is an upper bound, not a promise: the hot keys alone can reach 401 (4 periods ×
100 pages at 24, plus autocomplete's `week` page at 25) against 256 entries shared with typed
searches, so a page paged deep or pushed out by typing is dropped early and fetched again; in use
(page 1–3 of a period or two) that costs a few searches an hour. Hot searches are searches: they count
against the budget, stop at its reserve and serve the cache while it pauses or 7TV backs off. The
shown set keeps 10 minutes: `shownTTL` is pinned to `searchCacheTTL` (the typed lifetime) by
name, its comment saying "10 minutes from the last time the dashboard was handed the emote", not
"as long as a search page is cached", which a 1 h hot entry would make false. `getSearch` marks
every item it serves, cached or not, so previews of a hot page work exactly as for a typed one.

**Route.** The existing route gains a parameter, no new route:
`GET /api/m/emoji/search?q=&page=&period=`. `q` empty once folded (or absent): the hot list for
`period` (`day`, `week`, `month`, `all`; absent: `week`). `q` non-empty once folded: a `period` is
`400` `bad_request`, as is an unknown one. Pages and their limits as
before (1–100; `Pages` from 7TV's `pageCount`, so *Today* shows about 16 pages of 24). Exported for
the web: `type Period`, `Periods`, `DefaultPeriod` (`tygo`). `Periods`, with its labels, lives in
`web/src/sections/emoji/model.ts`: tygo can't export a Go slice.

**Autocomplete.** An empty `emote` value searches the `week` list (page 1, 25), within the same
1.5 s budget, from the cache when it holds it; a cold cache runs on and fills it for the next
keystroke, as a typed search does. No period choice in Discord. *Add*, the preview and the button
are unchanged: every add still runs the whole of Prepare with its `emote(id)` read. A submitted
`emote` value that folds to empty (whitespace only; Discord requires the option, not a visible
character) is not searched: `No results.`, where today it would take `TOP_ALL_TIME`'s first emote.

**The Search tab.** On open, and whenever the submitted query is empty, the panel shows **Hot on
7TV** with a single-choice `ToggleGroup` (*Today*, *This week*, *This month*, *All time*;
`variant="outline"`, `size="sm"`, `flex-wrap justify-start` as the mod-case filters, so on a phone
the four wrap to two rows) above the same `ResultGrid` and pager. Changing the period goes to page
1 and keeps a picked emote's row. A non-empty submitted query hides the heading and the selector;
submitting an empty one shows them again with the period last chosen. `searchKey` gains the period;
`searchPath` sends `period` only when the trimmed query is empty (the server refuses it with a
query); `staleTime` stays 10 minutes (the shown set's, so a page the browser keeps never
outlives its previews).

**Strings.** Web: `emoji.hot` (*Hot on 7TV*), `emoji.period` (the group's label, *Period*),
`emoji.periodDay` (*Today*), `emoji.periodWeek` (*This week*), `emoji.periodMonth` (*This month*),
`emoji.periodAll` (*All time*). Go: none; the refusals (`7TV search busy.`, `7TV unavailable.`,
`No results.`) are the search's.

**Health.** Nothing new: a hot search is a search, so the existing `7TV: search paused` and
`7TV: unreachable` rows cover it.

*Done*: a recorded hot answer (`testdata/7tv/search-hot-week`, headers and body, through a VPN exit)
with an NSFW and a private item spliced in and left out; cache tests on a test clock (an empty-query
page fresh at 59 minutes and gone at 60, a typed page gone at 10; each period its own key; a paused
budget and a running backoff serving a cached hot page and refusing an uncached one); the route
(`period` defaulting to `week`, each period's sort sent, `period` with `q` and an unknown period
`400`, a whitespace-only `q` served as the hot list and with a `period` accepted, a hot item
previewable through the shown set and refused after 10 minutes though its page is still cached);
autocomplete with an empty value offering the `week` list; a whitespace-only `/emoji 7tv` value
answered `No results.` with no request; Vitest in `en-XA` (hot on open, the selector changing the request, a query hiding it,
an empty query bringing it back, `period` absent from a query's request); phone (360 px) and desktop screenshots; `docs/emoji.md`
(`/emoji 7tv`, the 7TV section's sort and cache, the Search tab, the route row).

## Amendment (2026-12-22): managing the server's emoji

Status: Accepted (2026-12-22).

Operator (2026-12-22): "allow full management of emoji from here too — deletion, etc." One slice,
**`emoji-manage`**, after `emoji-hot` and independent of it. It reverses §9's "never edits or
deletes an emoji" and moves "renaming and deleting emoji" and "restricting an emoji to roles" out of
the Consequences' follow-ups.

**Scope.** Rename, delete (one or several) and the roles allowed to use an emoji (`roles`), on the
dashboard and, for rename and delete, in Discord. Plus an *Open image* link per emoji on the grid
(Discord's CDN URL at `size=128`, `animated=true` for an animated one; the browser fetches it, the
bot does nothing). Out: stickers (own endpoints, limits and slots: still a follow-up), a bulk ZIP
export (a follow-up if asked for), managed emoji (an integration's: Discord refuses edits, the bot
refuses them first, `Managed by an integration.`), and application emoji.

**What Discord allows** (`discord-api-docs` `emoji.mdx`, 2026-12-22). `PATCH
/guilds/{guild}/emojis/{id}` with `name` and `roles` (an array, `null` or empty: everyone) returns
the emoji; `DELETE` returns `204`; both take `X-Audit-Log-Reason` and fire Guild Emojis Update.
Both need **Manage Expressions, or Create Expressions for an emoji the caller created**. An emoji
can't mix subscription roles (the guild subscription integration's) with others. Unknown emoji:
`10014`.

**Access (§9).** New capability **`emoji.manage`**: every manage command, component and route.
Default **Staff + hand**, Permission **Manage Expressions, required** (ADR 0018 Q3, no exception),
**dangerous** (a deleted emoji is gone with its image: the Access page confirms grants, never
`@everyone`), not sensitive. **Not modelled: "own emoji"**. Create Expressions lets a member edit
the emoji *they* created, but every emoji added through the bot is created by the bot (Discord's
`user` is the bot), so the member's ownership would need a table the module doesn't have, for a
narrow gain; a Create-Expressions-only member keeps doing that by hand. **The bot** declares
**Manage Expressions** besides Create Expressions (`Permissions`, the invite union, the host's
permissions row) and needs it for every management write, its own creations included: without it
(from the cache, `core.EffectivePermissions`) the core refuses `Missing permission: Manage
Expressions.` before any call, as Discord's `50013` does. No fallback to Create Expressions for the
bot's own emoji: one rule, the one the permissions row shows.

**The manage core** (`manage.go`, beside the add core; ADR 0013 §11, ADR 0019 §1: one core, both
surfaces). `PrepareManage(ctx, Actor, Change) (*Managed, Refusal, error)` and `Managed.Run(ctx)`.
`Change` is exactly one of `rename{id, name}`, `roles{id, roleIDs}`, `delete{id}`: one change, one
Discord call. Everything the client sends is untrusted; the emoji is always found again in a list
(below).

**Admission and budgets.** Management has **its own admission slot** (a one-slot semaphore,
`TryAcquire`; taken: `Busy.`), held from before Prepare to the end of the last Run, a batch's
included; so one management operation at a time, and it never takes one of the 3 add slots (nothing
is downloaded). It then waits for §3's one-slot lock like an add. **`lockWait` stays 40 s**: with
the manage slot, up to 3 holds of 20 s may now precede a waiter, so a wait can run out (`Busy.`)
where before it couldn't; it never runs longer, and an add's worst case stays §3's 75 s.

**Prepare**, no lock: the name rule (§3 step 1), the writes backoff, and the roles rule:

- **Roles the emoji already holds round-trip** whatever they are (a subscription role on a premium
  emoji, a role the cache lost): keeping them is never refused.
- **A role added** must be in the cache and not `@everyone`, nor a subscription role
  (`tags.subscription_listing_id`, or the guild subscription integration's), an integration's role
  (`tags.integration_id`) or a bot's role (`tags.bot_id`). **The Server Booster role**
  (`tags.premium_subscriber`) **is allowed**, as are every other plain role.
- At most 25 roles in the result, or as many as the emoji already holds when that is more. Mixing a
  subscription role with others is left to Discord (`50035`: `Roles refused.`).

**Run**, holding the lock at most 20 s, every Discord call through the no-retry client with its own
context:

1. **The list**: the slot cache when under a minute old (as `GET /emoji`), else `GET` (5 s; a
   `429` sets the backoff), refreshing the cache. The emoji by ID, else `Emoji not found.`;
   managed: `Managed by an integration.`; the bot's Manage Expressions. Rename: the new name used by
   **another** emoji (case-insensitive) refused `Name in use: <:n:id>.`; **the same name, compared
   exactly** (so a case-only rename goes through): `Unchanged.`, no call. Roles: the same set:
   `Unchanged.`, no call. A stale cache is safe: Discord is the final word (`10014`, `50035`, and a
   name clash it doesn't refuse is the admin's own doing since the read, a minute at most).
2. **One `PATCH` or `DELETE`** (10 s), reason `<user> (<id>) via <command|dashboard>: rename <old>
   → <new>` / `roles` / `delete`, cut to 512.

   | Answer | Result |
   |---|---|
   | `200`, `204` | done |
   | `10014` | delete: done (the emoji is gone either way; no log line, the cache entry dropped); rename, roles: `Emoji not found.` |
   | `429`, limiter `DeadlineExceeded` | §3's backoff and its message, lock released |
   | `50013`, `50001` | `Missing permission: Manage Expressions.` |
   | `50035` | `Name: 2–32 letters, digits or _.` (rename), `Roles refused.` (roles) |
   | ambiguous (`ServerError`, `Network`, `Timeout`) | the detached re-list (5 s, `WithoutCancel`): delete done when the emoji is gone; rename and roles done when the emoji shows the new name or set; else `Not changed.` |

3. Done: the slot cache updated in place (the emoji replaced by the answer, or dropped); one
   `logpost` line to the mod log, pinging nobody: `Emoji renamed: <:new:id> old → new · by <@u>`,
   `Emoji roles: <:name:id> · @a, @b · by <@u>` (`everyone` when cleared; role mentions don't
   ping), `Emoji deleted: name (id) · by <@u>` (no image: the emoji is gone), each with
   ` (Dashboard)` as the add's; dashboard audit summaries `emoji <name>: rename (<old>)`,
   `emoji <name>: roles`, `emoji <name>: delete`.

The hold is the list (5 s, skipped on a fresh cache), the write (10 s) and the detached re-list
(5 s): **at most 20 s**, as §3's.

**One pause for every emoji write.** The adds' backoff (§3) becomes the module's emoji-writes
backoff: a `429` on any list, create, edit or delete stops every write until it passes (Discord's
emoji buckets are per guild and undocumented; one pause is the safe reading). Health's
`Adds paused until` becomes `Writes paused until`; the messages don't change.

**Several deletes.** Up to **25 distinct IDs** per request (a repeat: `400`), one after another,
each its own Prepare and Run under the one admission slot. **Each item's lock wait is cut to what
is left of the request's deadline minus the 20 s hold minus a 5 s margin** (and never over
`lockWait`); with no room left the item and the rest answer §3's out-of-time message without
waiting. The hold's 20 s include the detached re-list, so the batch always answers inside the
route's 90 s, which is also every write's deadline. The first `429` stops the batch: the rest
answer `Not deleted.`. A 25-emoji batch from a fresh cache is 25 `DELETE`s and no list. One
dashboard audit row for the batch, `emoji delete: <names done> (<n> of <m>)`, none when nothing was
deleted; one mod-log line per emoji deleted.

**One out-of-time message.** §3's `msgOutOfTime` becomes `Out of time.` and serves the adds and the
deletes alike (each line already names its emoji); the `docs/emoji.md` table row changes with it.

**Discord.** A separate root command, **`/emoji-manage`**, because `cmdsync` sets
`default_member_permissions` only when every path of a root agrees on one required permission:
subcommands under `/emoji` gated on Manage Expressions would make `/emoji` visible to everyone.
- **`/emoji-manage rename emoji:<autocomplete> name:<text>`**: deferred, then the result.
- **`/emoji-manage delete emoji:<autocomplete>`**: an ephemeral confirmation (the emoji, its name,
  `Delete <:n:id>? This can't be undone.`) with a danger **Delete** button
  (`/emoji-manage/delete/<id>`, under `emoji.manage`): deferred update, the core, the message
  edited to the result. Only the ID rides in the button; nothing is kept, so it survives a restart.
- The **autocomplete** offers the server's non-managed emoji from the slot cache (refreshed by one
  list read when over a minute old and no pause runs, within 1.5 s; as `GET /emoji` does): prefix
  matches first, then substring, case-insensitive, 25 choices `name · animated` valued by ID. A
  typed value that isn't a choice is taken as a name, matched case-insensitively: one match is that
  emoji; none, `Emoji not found.`; **several (names differing only in case), refused `Several emoji
  named <name>: pick one from the list.`** for rename and delete alike.
- Roles stay on the dashboard (a 25-role pick doesn't fit a slash option).

**Dashboard (§7).** `GET /api/m/emoji` gains each emoji's `roles` and `List.canManage`. New routes,
all `Raw` with §7's 90 s timeout (a lock wait plus a hold doesn't fit the typed 15 s) and the
`webapi` JSON rules:

| Route | Cap | What |
|---|---|---|
| `PATCH /api/m/emoji/{id}` | `emoji.manage` | exactly one of `{name}` or `{roles}` (`[]` for everyone; both or neither: `400`) → `200` the emoji, also when `Unchanged.`; `404` `not_found`; `409` `refused` with the core's message; `503` `paused`, `busy`, `unavailable` |
| `POST /api/m/emoji/delete` | `emoji.manage` | `{ids}` (1–25, distinct; else `400`) → `200` `{results: [{id, done, msg}]}`; `503` `busy` when another management operation runs |
| `GET /api/m/emoji/roles` | `emoji.manage` | the roles a pick may add, by the roles rule above (cached, not `@everyone`, no subscription, integration or bot role; the Booster role in), highest first (as `tags`' `/roles`, since `settings.view` isn't implied) |

The page, for holders of `emoji.manage`: each grid tile gets a menu (*Rename*, *Roles*, *Open
image*, *Delete*); *Rename* edits the name in place (Enter saves, Escape cancels); *Roles* opens a
sheet with the role picker over `/roles`, the emoji's held roles shown and kept checked even when
the route doesn't offer them (a held role the cache lost shows its ID); *Delete* asks in an
`AlertDialog` (`Delete <name>? This can't be undone.`). *Select* switches the grid to checkboxes
with a bar (`3 selected`, *Delete*, *Cancel*; at most 25), its dialog naming the count; results come
back per emoji, failures listed. A tile shows a role badge (`2 roles`) when restricted; managed emoji
show no menu. On a phone the menu is the tile's tap target and the bar sticks to the bottom. After
every write the list query is invalidated. Without `emoji.manage` the grid is as today.

**Modes (§10).** Off: the stand-in keeps `emoji.manage` and Manage Expressions; no command, page
hidden. No `Shadow`, no `Resumer`.

**Hard cases.**
- **An emoji in use**: Discord deletes it anyway; messages show `:name:`. The confirmation says it
  can't be undone; nothing else checks use (the bot can't see it).
- **Changed meanwhile**: a rename's name check runs on a list at most a minute old under the lock; a
  rename or roles edit racing an admin in Discord is last-writer-wins, as in Discord's own settings.
  Deleted meanwhile: done (delete) or `Emoji not found.`.
- **Rate limits**: one emoji write per lock hold, never retried; a `429` pauses all writes with its
  end shown, a batch stops there. A batch never holds the lock across emoji, and its per-item wait
  is cut so it answers within its deadline.
- **Forged input**: an ID from a button, autocomplete or request is checked against the list
  (unknown, managed, another guild's: refused); added roles against the cache and the rule; names as
  typed ones.
- **Restart mid-write**: as the add: either Discord did it or not; an unconfirmed write has no log
  line and no audit row; Discord's audit log has it with the reason.

**Strings.** Go (`messages_gen.go`): the capability label and help, the three log lines, the
reason, `Emoji not found.`, `Unchanged.`, `Not changed.`, `Not deleted.`, `Out of time.` (replacing
`Not added: out of time.`), `Managed by an integration.`, `Roles refused.`, `Several emoji named
<name>: pick one from the list.`, `Missing permission: Manage Expressions.`, the delete confirmation
and button, `Renamed to <:n:id>.`, `Deleted <name>.`, the batch audit summary, the command and
option descriptions. Web: the menu items, rename, roles sheet, select bar and dialogs
(`emoji.rename`, `emoji.roles`, `emoji.openImage`, `emoji.delete`, `emoji.deleteOne`,
`emoji.deleteMany`, `emoji.select`, `emoji.selected`, `emoji.rolesCount`, `emoji.everyone`,
`emoji.cantUndo`).

**As built (2026-12-22).**
- The host prefixes a module's component IDs with its name: the button is
  `/emoji/manage/delete/<id>`.
- Discord's emoji buckets, measured with raw REST on a test server: create in a bucket of 1000 (no
  per-guild limit seen over 6 creates in a row); `PATCH` (rename, roles, roles cleared) one bucket
  of 10 per 20 s; `DELETE` a separate bucket of 10 per 20 s; a second `DELETE` of a gone emoji
  `404` `10014`; a roles `PATCH` returns the roles, `[]` clears them.
- So a write's call waits in the limiter for a known bucket's reset, up to 20 s, its time cut to
  the deadline minus the re-list and the margin; a reset past that cut is `Out of time.` with no
  pause, and a real `429` still pauses. A 25-delete batch runs through two resets in about 40 s.
  The lock is held through the wait: an item's hold is at most 40 s (list 5, bucket 20, write 10,
  re-list 5), and an add arriving mid-batch waits for the item in flight, then goes before the
  next.
- A batch item stopped by the pause answers `Rate limited.` (the page shows until when); failed
  items stay selected. Mod-log lines are queued without the caller's cancel, and every recorded
  write stops an older list read from replacing the slot cache.

*Done*: the core against `discordtest.Rest`: rename (taken by another, a case-only rename sent,
unchanged with no call, done), roles (a held subscription role and a held uncached role kept, an
added `@everyone`, subscription, integration and bot role refused, the Booster role accepted,
cleared, unchanged), delete, each `10014` (delete done), `50013`, the bot without Manage Expressions
refused before any call (its own creations too), a `429` on the list and on the write setting the
shared backoff with no second request and refusing the next add and edit, the ambiguous write
settled by the re-list (both ways, the caller's context cancelled); the manage slot (`Busy.` for a
second operation, adds unaffected); a 25-delete batch from a fresh cache sending no list, stopping
at a `429`, and on a test clock answering before 90 s with the lock held by others (items past the
cut answer `Out of time.` without waiting); duplicate batch IDs and a two-field `PATCH` `400`; the
batch audit row (names, `n of m`, none at 0); a typed name matching two emoji refused; a forged
button and autocomplete ID refused; `TestEveryRouteGated`, `TestCommandPickerVisibility` (the new
root on Manage Expressions, `/emoji` unchanged), the permissions union; Vitest in `en-XA` (menu,
rename, roles with held roles, single and multi delete with their dialogs, per-emoji failures);
phone and desktop screenshots; **on the test server before merge: one real rename, roles change and
delete, and one batch delete of at least 5**, recording any `429` or limiter wait, in the branch
description; `docs/emoji.md` (a Managing section, the routes, the log lines, `Out of time.`),
`access.md`'s catalog (`emoji.manage`), `configuration.md` (the invite's Manage Expressions),
`architecture.md` if the package list changes.

## Open questions for the maintainer

1. **Who adds.** As written, `emoji.add` requires Create Expressions (ADR 0018 Q3), so staff without
   it can't add through the bot either. Letting Staff add without the permission would be the first
   exception to Q3.

## Amendments

- 2026-12-22, [ADR 0029](0029-live-dashboard.md) (live dashboard): **`PATCH /emoji/{id}` carries its base** (§7): `baseName` with
  `name`, `baseRoles` with `roles`. An emoji that no longer has them is `409` `conflict`, judged under
  the lock on a list read for it, not on the slot cache. On the dashboard this replaces *Changed
  meanwhile*'s last-writer-wins, up to the moment between that read and the write. `/emoji-manage`
  sends no base.
- 2026-12-25, **emoji sent as links** (§3, §6): modified clients send emoji the account can't use as
  Discord CDN links, `[name](https://cdn.discordapp.com/emojis/<id>.webp?size=48&name=<name>…)`.
  *Add emoji* reads them, and in `/emoji add` and Paste a link with a name counts as a custom emoji.
  The name is input like any other: cleaned, and dropped when nothing valid is left.
