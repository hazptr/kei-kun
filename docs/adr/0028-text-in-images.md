# 0028. Text in images

- Status: Accepted
- Date: 2026-12-22
- Deciders: the maintainer

## Context

In support channels members post a screenshot of an app's error instead of typing it. Auto responses
([ADR 0023](0023-auto-responses.md)) and support hints ([ADR 0011](0011-github-issues-and-references.md) §9) should answer
such an image as they answer text, and an answer should say which extension it is about.

- Members' images stay on the host. No cloud service.
- The bot is one static binary meant for 512 MiB of memory. Who doesn't want this must pay nothing for it.
- A wrong answer on a joke is worse than a screenshot that was missed.

What the feature does and how to run it is in [imagetext.md](../imagetext.md), the matching in
[autoresp.md](../autoresp.md#images).

### Measured

On a desktop CPU in December 2026, one core, each engine in a container under limits:

| Engine | Errors found, of 30 | Small or bad images, of 63 | Median | Peak memory |
|---|---|---|---|---|
| **PP-OCRv6 tiny, GoMLX's Go backend** | 26, all but Cyrillic and Arabic | 50 | 0.34 s | 222 MiB |
| PP-OCRv6 tiny, ONNX Runtime (2 CPUs) | 26 | – | 0.18 s | 369 MiB |
| PP-OCRv6 tiny, WebAssembly | 26 | – | 1.6 s | 266 MiB |
| Tesseract, five languages | 28 | 54 | 0.68 s | 97 MiB |

- **No wrong answer** on 598 ordinary images with the chosen engine, and both real error screenshots among them found.
  Tesseract missed one of the two, a light pop-up on a dark screen.
- **Without AVX2** a read takes 4.3 s at the median and up to 19.5 s.
- **Hostile files** are the memory risk: small files of rare kinds passed 400 MiB.
- **Extension names**: on 106 real error screenshots, 60 named exactly one extension, none wrong. On all other pictures a
  name in capitals was mostly a logo or a credit. The rules were chosen on these images, so this is no independent test.

The error screenshots of the first two columns were mostly rendered for the test. Members' real uploads weren't measured.

## Options

- **Where the engine runs**: in the bot it would add its size to every image, over 200 MiB to the process, and a decoder of
  strangers' files next to the bot's token. Chosen: an optional container beside the bot.
- **The engine**: PP-OCRv6 tiny on GoMLX. It is the best on pop-ups and photos, and a static Go binary. Against it: it is
  young, written mostly by one person, and needs an experiment of the Go toolchain. ONNX Runtime with the same model is the
  first alternative, then Tesseract. The protocol says nothing about the engine, so only the container would change.
- **Scripts**: Cyrillic and Arabic models found three more errors and took ten times as long. Chosen: Latin only.
- **Forgiving a wrong letter in names**: about half of what it added was the wrong extension, since different sites have
  nearly the same names. Rejected.

## Decision

### 1. Parts

- **`ocr/`** is a Go module of its own, the **reader**. So its engine is no dependency of the bot, and its toolchain
  experiment can't break it. It is amd64 only and requires AVX2.
- **`internal/imagetext`** is a shared service: it picks the image, downloads it and asks the reader. It knows no feature;
  features offer to take an image's text.
- **`internal/cdnfetch`** is the one download of a file from Discord's servers, shared with logging: two hosts, no redirects,
  public addresses only, a size limit.
- **`internal/extissues`** holds the open issues per extension in memory. `github` publishes them; hints, `/ext` and auto
  responses read them, so none of these imports another.

### 2. The reader

It listens on a Unix socket in a volume it shares with the bot. The container has no network, so only who mounts the volume
can reach it, and there is no login.

- It reads one image at a time and answers busy otherwise.
- **Expensive files are refused from their header**, before decoding: too large, or a kind that takes far more memory.
  Decoding has a deadline of its own, because a file within the limits can be made slow.
- It keeps no file and logs no text.

### 3. The service

- **One step of the message chain**, near its end, asks each feature whether it wants the image, and queues one read for all
  that do. A step per feature would read an image twice, or have to join the two by message.
- **The features stand in a fixed list: auto responses, then hints.** The first that answers ends it. So neither timing nor
  the order in the chain decides who answers.
- **Only the first image** of a message, and never a spoiler: an answer would give it away.
- **It never becomes a backlog**: one worker, twenty waiting, one image per member in 15 seconds, and nothing that is older
  than a minute when it is done. By then the conversation has moved on.
- Reads go through the image test of the dashboard too, which waits for its turn.

### 4. Auto responses

- **A rule reads images only in channels picked for it**, none by default, so no existing rule starts to. The list is apart
  from the rule's other channels, which are for text.
- **A rule for a whole message can't read images**, since a screen always holds other text. A pattern needs eight letters
  or digits, since short words are on every screen.
- **Text goes first**, and the image isn't read when it was answered.
- *Delete message* never applies: a misread must not delete a member's message.
- **A rule that matches has answered**, also in its cooldown, so no hint follows. In Shadow it hasn't, and a hint may.

### 5. Matching

Pattern and text are both reduced to letters and digits, across lines, because a reader loses spaces, accents and line
breaks. A number must match whole. **No wrong letter is forgiven**: "not installed" would match "now installed". A regex sees
the lines as read.

### 6. The extension

An answer can end with a line that names the extension, its version and its newest open issue.

- **Exactly one extension, or no line.** None is ever picked as the likelier one.
- **In an image a whole line, or a whole part between its separators, must be the name.** Names of under four letters don't
  count, nor does one in capitals alone on its line unless the extension writes it so. Looking anywhere in the text, as for
  typed messages, takes titles and web addresses for names.
- **The line never says that there are no issues**: the list may be incomplete.
- Name, version and title are text from outside. They are shortened and can't link, ping or format.

Hints from images follow the same rule. Typed text may name two extensions.

### 7. The answer

It is always a reply to the image, with a small line that says it came from the image. If the image is gone, nothing is sent.

**Text in an image has passed no AutoMod and no anti-spam.** So the bot repeats only what a rule's captures ask for, each cut
to one line and 100 characters, and shows an extension's name from the index and never as read.

### 8. Stored and logged

No image and no text read from one is stored or logged, at any level. The shadow log records that an image led to an answer.

### 9. Without the reader

The reader is optional, so its absence is no fault of the service, and health shows it as a state. Auto responses are degraded
without it only while a rule needs it. Its state is asked once a minute, and channels can't be added to a rule without a
running reader but can be taken out.

Hints have no switch for images. Where they are on, they read images as soon as the reader runs.

### 10. The dashboard

A test takes an image and shows the lines the bot reads in it, with what the rule would answer. Without that nobody could write
a pattern for a reader's mistakes. Nothing is kept.

### 11. Deployment

One switch in `.env` starts the container. Off, nothing is pulled and nothing runs. The container is read-only, without
capabilities or network, with limits on memory and CPU. The memory limit comes from a test that feeds it the most expensive
images it accepts, over and over.

## Consequences

- The bot's image and memory stay as they are for who leaves this off.
- A Go upgrade can break the reader. The bot isn't affected.
- With hints on, every suitable image in their channels is read, not only those a rule wants. One worker is estimated to do;
  this was not measured.
- Known gaps: other scripts, a second image in a message, and a joke that quotes an error word for word.
- An extension can still be wrong: a screen that shows only another extension's name, or a typed message that mentions one in
  passing. A wrong hint also uses up the member's and the thread's limits.
- Anyone can open a public issue, and its title then stands in the line. The remedy is to close or rename the issue.
