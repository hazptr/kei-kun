# 0028. Text in images

- Status: Accepted (2026-12-22; the extension line added the same day; issue hints from images 2026-12-24)
- Date: 2026-12-22
- Deciders: the maintainer

## Context

In support channels members post a phone screenshot of an app's error ("HTTP error 403", "No pages
found") instead of typing it. Auto responses ([ADR 0023](0023-auto-responses.md)) read a message's
text only. They should be able to answer the text in its image too. And an answer, to typed text or an
image, should say which extension it is about, with its current version and open issues: today a
message a rule answers gets no support hint
([ADR 0011](0011-github-issues-and-references.md) §9), so its author never hears of them.

Constraints: the bot is one static binary (CGO off, distroless, amd64 and arm64), designed to hold
in 512 MiB. Images stay on the host: no cloud service. A wrong answer on a meme is worse than a
missed screenshot. A self-hoster who doesn't want this pays nothing.

### Measured

A spike, 2026-12-22, on a Ryzen 7 5800XT busy with other work, so times are on the high side. Each
engine ran in a container without network, under CPU and memory limits.

- **Set A**, 43 images: 30 with an error to answer (28 rendered phone screenshots in varied themes,
  layouts, font sizes and JPEG qualities, a cropped strip of one, and a real one; 22 English, 2 each
  in Portuguese, Spanish, Russian and Arabic) and 13 to stay silent on.
- **Set B**, 63 images: 21 of those errors again, small, heavily compressed, and as a tilted photo.
- **Set C**, 600 real images, half app screenshots, half other pictures. Two turned out to be real
  error screenshots.
- **Set D**, for extension names: 461 real screenshots from public bug reports, each report naming
  its extension. 106 show an error one of 13 draft rules matches.

17 rules, one per error text and language. *Right*: the right rule matched. *Wrong*: another did.
The first row is the final set-up, matched as in Decision 5. The others are an earlier cut of the
same steps, whose changes moved results by one image either way.

| Engine | A right (of 30) | B right (of 63) | Wrong, A + B | Median per image | Peak memory | Size added |
|---|---|---|---|---|---|---|
| **PP-OCRv6 tiny, GoMLX's Go backend with SIMD** | 26: all but Russian, Arabic | 50 | 0 | 0.34 s | 222 MiB | 29 MB binary, 6 MB models |
| PP-OCRv6 tiny, ONNX Runtime from Python | 26 | – | 0 | 0.18 s (2 CPUs) | 369 MiB | 35 MB library, 6 MB models |
| PP-OCRv6 tiny, RTen in WebAssembly (wazero) | 26 | – | 0 | 1.6 s | 266 MiB | 9 MB binary, 6 MB models |
| Tesseract 5.5, five languages | 28 | 54 | 0 | 0.68 s | 97 MiB | 189 MB image |

- **Set C** with the chosen engine: 2 of 600 images matched a rule, both the real error screenshots.
  **No wrong answer on the other 598.** 0.48 s at the median, 3.2 s at most (200 lines), 251 MiB at
  the peak. Tesseract missed one of the two, a toast; light toasts on a dark screen and photos are
  its weak spots.
- **ONNX Runtime side by side**, set A again at 1 CPU and 512 MiB: both 26 right and none wrong;
  161 ms without decoding, against GoMLX's 240 ms with it.
- **CPUs**: with 2 CPUs the Go engine is up to a third faster, but passed 512 MiB within 200 images
  of set C. On 1 CPU its memory stays flat.
- **Without AVX2** the median is 4.3 s and the slowest 19.5 s, on a fast desktop chip. Cheap mini
  PCs without it have slower cores too.
- **Hostile files** within the size limits of Decision 2: a 16-megapixel progressive JPEG with 400
  scans takes 8.5 s to decode, and 8 MB holds about 200,000 scans. A 125 KB four-component JPEG
  peaks at 415 MiB in a fresh process, and a warmed one was killed at 512 MiB on a run ending in two
  of those and a 16-bit PNG.
- **Matching**: comparing letters and digits only finds 50 in set B, the text rules' comparison 47.
- **Rules made for typed text misfire on images**: rules naming a site matched 2 of the 600. A name
  on a screen isn't a question about it.

**Extension names**, against a public index of 1,733 extensions with 1,834 names, by Decision 6:

| | Images | One extension named | Wrong |
|---|---|---|---|
| Set D, with an error | 106 | 60 | **0** |
| Set D, all | 461 | 207 | 4 |
| Set C, all | 600 | 52 | 14 |

- **How far this goes**: the matcher's rules were chosen on set D, so it isn't an independent test. 0 of
  60 is compatible with up to about 5% wrong. All reports are from one project and one app family, and
  people reporting bugs show more of the screen than members may.
- **Where names stand**: after the status on a series page, or alone on a line, as in a source's title
  bar; about half each.
- **The other 46**: 41 show no name (mostly the reader and cropped toasts), or one that is cut off,
  misread, under 4 letters or not in the index; in 3 two extensions share the name; 2 show two names.
- **The 18 wrong ones** show no error, so no rule answers them: credits, watermarks and lettering on
  comic pages and covers (11); groups in lists, labels on web pages and series titles that wrap after
  their first word (7).
- **Finding a name anywhere in the text**, as the support hints do, also takes titles and web addresses
  on covers, so it isn't used on images. On what members typed in 173 reports with an error text it
  named one extension in 73, 3 of them wrong: another one mentioned in passing. Accepted.
- **Spelling**: of 1,493 public bug reports, the source field of 1,237 (83%) holds a name exactly. The
  spelling rules of Decision 6 leave the counts above as they are.
- No error screenshot showed the installed version; one of the 461 did.

**Names in capitals** (2026-12-24, with hints from images). The counts above rest on a rule matching an
error first; a hint needs none, so the wrong names count. `Screen` run again over the saved text of both
sets, repeated uploads counted, without and with Decision 6's rule for capitals:

| | Images | One extension named | With the rule | Wrong, before | Wrong, with it |
|---|---|---|---|---|---|
| Set D, with an error, no repeats | 106 | 60 | 60 | 0 | **0** |
| Set D, all uploads | 492 | 214 | 206 | 7 | 8 |
| Set C, all | 600 | 52 | 43 | 14 | **5** |

- *Wrong* in set D is an extension other than the report's; 18 of those reports name none, and count as right. The 4 of the
  table above were judged by eye; those images are deleted, so this compares names only.
- Set D loses 9 right names, all lettering in a website's logo and none beside an error, and gains one wrong
  one: a screen that named two extensions, one of them in capitals, now names the other.
- Set C loses 9, all wrong: credits, publishers and lettering.
- *Wrong* in set C was judged by eye when the set was first read; now only what changed was looked at again. The
  rule was chosen on these sets, so this is no independent test.

How many error screenshots a rule finds rests on the rendered images: nobody has gone through set D for
errors that were missed. Not measured: the digit boundary and regexes of Decision 5, arm64 (it
builds), the production CPU, real members' uploads.

## Options

**Where the engine runs**

1. **In the bot**, natively or in WebAssembly. It adds the binary to everyone's image, over 200 MiB
   to a 512 MiB process, and a decoder of strangers' files next to the bot's token.
2. **An optional container beside the bot.** Chosen: nothing for who leaves it off, its own memory
   and CPU limits, and no network.

**Which engine**

1. **PP-OCRv6 tiny on GoMLX's Go backend.** Chosen: Apache-2.0, best on toasts and photos, and a
   static Go binary on the bot's own toolchain. Against: maintenance. One person wrote most of it,
   its compute library dates from April 2026, and Go's SIMD package is an experiment outside Go's
   compatibility promise.
2. **ONNX Runtime**: the same models and accuracy, at least as fast, and mature. It needs CGO and
   glibc, which matters little in a container of its own; its Linux builds have telemetry on, which
   can't send without a network. The first alternative.
3. **Tesseract**: Apache-2.0, 20 years of use, a third of the memory. Misses toasts.

The protocol says nothing about the engine, so replacing it changes the container only. If GoMLX
stops building or the CPU has no AVX2, 2 and 3 are measured on that machine; neither was timed
without AVX2.

**Which scripts**: **Latin only**. Cyrillic and Arabic models found 3 of the 4 other errors in set A,
but took 3.4 s at the median and 20.8 s at most on images of set C, and need an unreleased GoMLX.

**Typo correction in names**: rejected. Allowing one wrong letter adds 41 of the 1,493 reports, about
half of them the wrong extension (sorted by eye), because removed or different sites have
near-identical names.

## Decision

### 1. Parts

| Part | What it is |
|---|---|
| `ocr/` | A Go module of its own (`ocr/go.mod`, tagged GoMLX releases only), so the bot's dependencies don't change: `kei-kun-ocr`, the **reader**. Built with a pinned toolchain, `GOEXPERIMENT=simd`, CGO off; image `ghcr.io/hazptr/kei-kun-ocr`, distroless static, released with the bot under the same version. The model is in the image, fetched at build by URL and SHA-256. |
| `internal/imagetext` | The shared service, a core service as `extindex` is: asks the features which images they want, downloads them, asks the reader. Imports no feature, has no settings. Registered as the module `imagetext` for its chain step, job and health. |
| `internal/cdnfetch` | `modlog`'s attachment download (`attachfetch.go`: the two CDN hosts, no redirect, public addresses, size cap), moved without a change in behaviour and with its timeout and retry as options; `modlog` and `imagetext` use it. |
| `internal/extmatch` | Its matcher gains `Screen` (Decision 6), beside `Find` for free text. `github`'s `skipText`, the text hints read, moves here. |
| `internal/extissues` | A shared service in memory: one immutable snapshot, swapped whole, with the matcher (`hint_ignore` applied), each extension's display name, count of open issues and newest 3, and whether an issue index exists. The issue types live here. `github` publishes each build and its hints read the same snapshot; `/ext` and `autoresp` read it. Empty until the first build, and with `github` Off or without a token: then no extension line. No table, no settings. |
| `internal/autoresp` | The first user, a *taker* (Decision 3). |
| `internal/github` | The second: support hints from images ([ADR 0011](0011-github-issues-and-references.md) §9). Neither user sees the other. |

On amd64 the reader **requires AVX2**. The image is amd64 only until CI runs the reader's test set on
an arm64 runner.

### 2. The reader

HTTP on a Unix socket, `/run/ocr/ocr.sock`, in a volume shared with the bot. No port, no address,
`network_mode: none`: only who mounts the volume can reach it, so it has no login.

- `POST /v1/read`: the image as the body. `200` `{"lines": [{"text", "confidence"}]}`, lines in
  reading order, those under 0.6 left out. One read at a time, `503` when busy.
- **Refused from the header, before decoding**: `413` over 8 MiB or 16 megapixels; `415` anything
  but a PNG, JPEG or WebP, a JPEG with four components, a PNG with 16 bits a channel.
- **Decode deadline**: the decoder reads through a reader that fails once the request's context has
  ended or 5 s have passed, and hands over at most 512 bytes at a time, since a decoder works
  through what it holds before it asks for more. Then `422`.
- After decoding it stops between lines when the caller has gone, and after 200 lines.
- `GET /healthz`: `200` with its version once the model is loaded. On amd64 without AVX2 it loads
  nothing and answers `503` `no_avx2`, reads too.

How it reads: the image scaled to at most 960 px and padded to 480, 736 or 960 by 960 (or the same
on its side) to find the lines; each line cut from the original with a margin, at 48 px high, padded
to 320, 640 or 1,600 px wide. The engine keeps a compiled graph per shape, so the shapes are few and
fixed. It sets `GOMAXPROCS` to 1 itself. A panic is a `500` and the process goes on. It keeps no
file and logs no text.

### 3. The service

```go
type Text struct { Lines []Line } // Line: Text, Confidence
// Taker may want the text in a message's image.
type Taker interface {
	// TakeImage returns what to call with the text, nil when msg's image isn't wanted. That reports
	// whether it answered; then no later taker is asked.
	TakeImage(msg *core.Message) func(ctx context.Context, text Text) (answered bool)
}
// SetTakers sets who may want an image's text, in the order they get it.
func (s *Service) SetTakers(takers ...Taker)
// Read reads img now, for a request a person waits on.
func (s *Service) Read(ctx context.Context, img []byte) (Text, error)
```

- **A step of the message chain**, after `github` and before `levels`, always in it, always `Pass`. With a
  running reader, a message no step claimed and an eligible image, it asks each taker, and queues one job with
  those that want the image. The worker hands them the text in the takers' order until one answers. After an
  error none is called; it is counted and logged here.
- **The takers** are one list, set in `buildHost` before the start: **auto responses, then hints**. A module
  that isn't built isn't in it. Which step ran first or how goroutines are scheduled plays no part.
- **Why a step and not a submit per feature**: a second submit for one message would meet its author's 15 s
  wait. Joining them by message ID would need the text kept for one that comes late, as `github`'s step may
  wait 2 s on the database.
- `TakeImage` reads memory only. What it returns runs on the worker and may read the database under `db.Bound`.
- **Eligible**: the message's **first** PNG, JPEG or WebP attachment, at most 8 MiB and 16
  megapixels and at least 200 px on its shorter side, by Discord's own fields. **Not spoilers** (the
  attachment's flag or the `SPOILER_` file name): an answer would reveal them. Not embeds, links,
  stickers, GIFs or forwards.
- **Queue**: 20 waiting, one worker. Full: not taken, counted. An author gets one read per 15 s, so
  one person can't fill it; the map of authors holds 1,000, and a new one isn't taken when it is
  full. No retry.
- **Age**: an image not started 30 s after it was posted is skipped, and a result later than 60 s
  after is thrown away. Counted. By then the conversation has moved on.
- **The reader's turn** is taken only with the whole image in memory (at most 8 MiB), so a slow
  download or upload never holds the reader.
- **Budgets**: 10 s for the download, 25 s for the read. A response over 256 KiB is an error.
- **Shutdown**: waiting and running reads are dropped. No share of the shutdown budget.
- **Read** shares the reader with the worker: it waits up to 10 s for its turn, then `busy`.

### 4. A rule

A new field, **Read images in** (`image_channel_ids`): up to 25 channels, **empty by default, which
is off**, for existing rules too. It is separate from *Only in*, so turning it on doesn't narrow
where the rule answers text. A thread or forum post counts as its parent.

- Allowed for `word`, `contains` and `regex`. `exact` and `starts_with` are refused with it: a
  screenshot always holds other text. A `word` or `contains` pattern needs 8 letters or digits then:
  short names are on every screen.
- *Not for roles*, the scope `autoresp.exempt`, the cooldown and *enabled* apply as for text. *Only
  in* and *Not in* are for text.
- *Delete message* never applies to an image match: a misread must not delete a member's message.
- **Show extension** (`show_extension`), off by default, for existing and imported rules too: an answer
  ends with the line of Decision 6. It needs no image channel. A switch, not a placeholder: a response
  written around `{extension}` would read broken in the answers that have none.

**The step.** Text first, as before. A message no text rule matches passes. The module then wants its image
(Decision 3) when the author isn't exempt and an enabled rule reads images in this
channel for this member. A message whose text a later step answers (`#123`, a support hint) can therefore get two
answers when its image matches too. In Shadow a message whose text matched a rule was logged, so its image isn't
wanted.

On the result, the current rules are tried in their usual order, those that read images there only.
The first match takes its cooldown and queues its response on the module's queue. A match has **answered** the
image, so no hint follows, also in the cooldown, in a paused channel and with nothing to send: such a message with
typed text is claimed too. In Shadow nothing is answered, whatever matched, and a hint may follow.

### 5. Matching

The read lines are joined by a newline. The text rules' matcher doesn't change.

- **`word`, `contains`**: pattern and text are both reduced to letters and digits: NFKD, marks
  dropped, upper case, everything else removed. So lost spaces, accents and punctuation, and a
  phrase wrapped over two lines, still match. No wrong letter is tolerated: "not installed" would be
  "now installed".
- The reduced text keeps each character's place in the read text. A match that starts or ends with a
  digit must not touch another digit there, so `HTTP error 40` isn't in "HTTP error 403", and a page
  number on the next line doesn't break one. `word` asks the same of letters, digits and `_`.
- **`regex`**: on the joined text as read, first 4,000 characters, in NFC, always ignoring case. `.`
  stops at the end of a line. `HTTP error (\d+)` answers every code with one rule. There is no
  minimum length, so `40\d` matches "Chapter 403"; the docs say so.

### 6. The extension

**Which one.** The names are the index's: each extension's and its sources' (`extmatch.Names`), less
those in `hint_ignore`. **Exactly one extension**, or no line: several, or a name two extensions share,
give none, and none is picked as the likelier one. The matcher forgives two spellings, for hints and
issue titles as well (ADR 0011 §8): a final `s` too many or missing (`Example Scan`), and a version
glued to the name (`Examplescans1.4.24`).

- **Images** (`Screen`): each read line is split at `•` and `·`. A part names an extension when the
  **whole part** is one of its names, compared as `extmatch` does (case, accents, spaces and
  punctuation aside), a bracket or a version at its end left out: `Ongoing • Example Scans (EN)`. Names under 4
  letters or digits don't count. **A name in capitals** on a line without a separator names nothing, unless the
  extension's own name is written in capitals (of names that differ only in case, the first): there it is lettering, a
  logo or a credit (Measured). The bracket or version after it plays no part. A name beside a separator counts,
  and so does one in a script without case.
- **Typed messages** (`Find`): on the text hints read, with code, quotes, spoilers, links and mentions
  removed. When a text rule answers, the image isn't read, also not for the name. Hint limits, *Dismiss*
  and `github.hint_exempt` don't apply; the rule's cooldown does. The answered message is claimed, so it
  gets no hint: one reply, not two.

**The line**, under the response:

> **Example Scans** 1.6.12 · [#123](https://github.com/example/extensions/issues/123) No pages found · 2 more

- **Name and version** from `extindex` (`Exact`, by package), read in the queued send, never in the
  chain step, with its display filters: an extension the server hides, or one removed since, gets no
  line. No version when repositories list different ones.
- **Issues** from the snapshot: the one updated last, and how many more. With none, or without an issue
  index, name and version only. It never says there are none: the index may be half filled or stale,
  and an issue that misspells the name isn't counted.
- **Outside text**: name, version and title go through `discordfmt.Inline`, cut to 60, 30 and 60
  characters; the link through `SafeLink`, written `[#123](<url>)`, so it shows no preview and the
  response's own previews stay. `Defuse` learns to break bare invites (`discord.gg/x`), which it leaves
  whole today: this line is message content, where hints and `/ext` use embeds.
- A failed read of the index leaves the line out and is logged; the response goes out.

**Hints** from images need exactly one extension too, where typed text may name two (ADR 0011 §9).

### 7. The answer

The response as for text, always as a reply to the image without a ping, whatever *Send as reply*
says; if the message is gone, nothing is sent. Under it the extension line, if any, then a fixed small
line, a catalog message:

> `-# From the image`

An answer to typed text gets the extension line too, but not the small one, and is otherwise as today.
The response is cut to make room for the lines.

Text in an image has passed no AutoMod and no anti-spam, so the bot repeats only what the rule's
response asks for: `{0}`, `{1}` and named groups, each cut to its first line and 100 characters. The
extension's name is the index's, never the text read.
Embeds and mentions follow ADR 0023, with captures treated as the member's text.

### 8. Stored and logged

No image and no read text is stored, anywhere, or logged at any level. The shadow log keeps the message's typed text
and that an image led to the answer. Logged: rule, channel, user,
milliseconds, number of lines, the extension's package, error. In memory: the queue's URLs and typed texts, one image a
read, and the counts health shows.

### 9. Off, Shadow, health

- **The reader's state is always shown**, on the Modules page (`imagetext`) and beside the field and
  the image test: `Image reader: running`, `not running` or `CPU without AVX2`. `healthz` is asked
  once a minute. In the last two states no channel can be added to the field, the test is disabled,
  rules keep their stored channels, and nothing is read. Channels can still be taken out, or
  `autoresp` would stay Degraded with no way to clear it.
- **Without a running reader, `imagetext` isn't Degraded**: it is optional. `autoresp` is, with the
  same line, while an enabled rule reads images.
- **`imagetext` health**: fields *Images read*, *Median time*, *Waiting*, *Skipped: full*, *Skipped:
  late*, *Failed*, *Several images* (messages with more than the one read), *Reader version*.
  Degraded `Image reader: slow` while late skips are over a tenth of the last 50. Never Down: text
  answers don't depend on it.
- **Hints** have no setting of their own for images: where they run they read images while the reader runs, and
  without it nothing changes and `github` isn't Degraded. Their health has one figure, *From images*. In Shadow
  the would-be hint is logged with `source=image`.
- **`autoresp` Off** isn't among the takers. **Shadow** reads images and logs `would answer` with
  `source=image`, and answers nothing. The log names the extension, for typed text too.

### 10. Dashboard

- **Rule page**: the channel picker *Read images in* and the switch *Show extension*, always shown. The
  list shows an image mark on rules that read images.
- **Test** takes an image beside the sample message: `POST /api/m/autoresp/test-image`, multipart
  (`rule`, `file`), `autoresp.manage`, at most 8 MiB, 4 at a time. Answers `matches`, `captures`,
  `response`, `extension` (the line) and `lines` (text and confidence), so staff see what the bot reads
  and can pick a pattern. The text test returns `extension` too. Nothing is kept. `409` `refused` when busy, not running or not an image it reads.
- An import leaves both off.

### 11. Deployment

```yaml
  ocr:
    image: ghcr.io/hazptr/kei-kun-ocr:${KEIKUN_VERSION:-latest}
    profiles: [ocr]
    network_mode: none
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 640m # from the worst-case run: 460 MiB
    cpus: 1
    pids_limit: 100
    environment: { GOMEMLIMIT: 128MiB, GOGC: "50" }
    volumes: ["ocr:/run/ocr"]
    restart: unless-stopped
```

- **One switch**: `COMPOSE_PROFILES=ocr` in `.env` (`tunnel,ocr` with the tunnel). Compose always
  sets the bot's `OCR_SOCKET=/run/ocr/ocr.sock`, as it does `MODLOG_ATTACHMENT_DIR`; unset, the
  state is `not running`.
- Off, the default: the image isn't pulled, nothing runs, the bot's image and memory are as before;
  compose makes one empty volume, a tmpfs of 1 MiB.
- **`mem_limit`** comes from a run in the reader's tests: every shape compiled, then the most
  expensive images it accepts, over and over.
- The bot mounts `ocr` too, read-only; the volume belongs to uid 65532, the user of both images. The reader removes a stale socket when it starts. The bot starts without waiting for it.

## Consequences

- **Three slices**, 1 and 3 with their dashboard half. **1 and 2 can be built in parallel**; 3
  needs both:
  1. *Reader and service*: `ocr/`, its image and release job, the compose profile,
     `internal/cdnfetch`, `internal/imagetext`, its state and health on the Modules page, and
     `docs/imagetext.md`. The reader's tests hold right and wrong counts on a small set of images
     rendered for the repo, the many-scans JPEG against the deadline, the refused kinds and the
     worst-case memory run.
  2. *Open issues*, small: `internal/extissues`, `github` publishing to it, hints and `/ext` reading it,
     `skipText` moved, the matcher's two spelling rules, and the hint title that names the extension (ADR 0011's amendment). It ends the
     `/ext` exception of [ADR 0017](0017-extension-index-service.md) §1, struck from ADR 0003 too. It
     doesn't grow into a service owning GitHub's tables.
  3. *Auto responses*: migration (`image_channel_ids BIGINT[] NOT NULL DEFAULT '{}'`, `show_extension
     BOOLEAN NOT NULL DEFAULT false`), the step, the image matcher, `Screen`, the extension line for images
     and typed text, bare invites in `Defuse`, the small line, Shadow, the picker, the switch and both
     tests.
- `make lint`, `make test`, CI and Dependabot gain the second Go module, with `GOEXPERIMENT=simd`
  there only. A Go upgrade can break it; the bot isn't affected.
- No new Discord permission, intent or capability. Rows in `architecture.md`, `configuration.md`.
- **Existing text rules don't start reading images.** Rules for the error texts have to be written,
  or given channels, one by one.
- **With hints on, every eligible image in their channels is read** from the start of the reader, not only where a
  rule reads images. One worker is enough. Assumed, not measured: if 5% of 100,000 messages a day carry such an
  image and a tenth of those come in the busiest hour, that is about 500 an hour, and a worker does about 5,000 at
  0.7 s each, download included. A full queue is about 14 s, inside the 30 s limit.
- A member's second image within 15 s isn't read, also when only a hint wanted the first.
- **A wrong hint** costs more than a wrong line: it takes the member's and thread's limits. About 5 of 43 names read
  on ordinary images are wrong (Measured). Accepted: a hint also needs an issue for that extension, and a hint
  channel. Asking for an error text would hold image hints to more than typed ones, and taking only names beside a
  separator would lose over half of the right ones.
- Known gaps: other scripts than Latin aren't supported; a second image in a message isn't read; a
  meme that quotes an error's exact text is answered.
- The extension line can still be wrong. On images: an error over a page whose own source isn't shown or
  isn't in the index, with another extension's name alone on a line, such as a group in a chapter list.
  None of the 106 was. In typed text: an extension mentioned in passing, 3 in 73. Error screenshots of
  the reader rarely show a name.
- Anyone can open or bump a public issue, and its title, slurs included, then stands in the line, as it
  does in hints; AutoMod doesn't check the bot's own posts. The remedy is to close or retitle the issue.
- Before switching on for members: a week in Shadow on the real host, checking *Median time*,
  *Several images* and the `would answer` lines with their extensions. It is the real test of how many
  are found.
