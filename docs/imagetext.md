# Text in images

The bot can read the text in members' images, so a feature can answer a screenshot as it answers a
message ([ADR 0028](adr/0028-text-in-images.md)). A small container beside the bot, the **reader**,
does the reading, on the host, without a cloud service. It is optional and off by default. Two features use it:

- [Auto responses](autoresp.md#images), in the channels their rules name.
- [Support hints](github.md#from-images), in every channel under *Issue hint channels*, as soon as the reader runs.

An image is read once for both. A rule that matches it goes first; then there is no hint.

## Turn it on

The reader needs an amd64 CPU with AVX2; this prints a number above 0 on one:

```sh
grep -c avx2 /proc/cpuinfo
```

1. In `.env`: `COMPOSE_PROFILES=ocr`, or `tunnel,ocr` with the dashboard's tunnel.
2. `docker compose pull && docker compose up -d` (from source: `up -d --build`). With support hints on, they
   answer screenshots from here on; there is no switch for that alone. To watch first, set *Issue hints* to Shadow,
   which holds back typed hints as well.
3. The dashboard's Overview shows *Image reader* with `Reader: Running` within a minute.

To turn it off, take `ocr` out of `.env` and run `docker compose rm -sf ocr`.

It takes 640 MiB of memory at most, and one CPU core while it reads. Compose sets the bot's
`OCR_SOCKET` ([configuration.md](configuration.md#process)) whether the reader runs or not.

## What is read

A message's **first** attachment that is a PNG, JPEG or WebP, at most 8 MiB and 16 megapixels, and at
least 200 px on its shorter side.

- **Not read**: spoilers, animated images, embeds, links, stickers, forwarded images, CMYK JPEGs and
  PNGs with 16 bits a channel.
- **Latin script only.** Other scripts are missed or come out as nonsense.
- **Not perfect**: small text, heavy compression and photos of a screen lose letters. A line much
  longer than it is high (over 33 times) is read up to there.
- Only images a feature wants: not those of a message whose text was answered, for one.
- One image per member in 15 seconds, and 20 waiting. An image that hasn't been started 30 seconds
  after it was posted, or isn't done after 60, is skipped.

Images and their text are never stored or logged. The log names the member, the time it took, the
number of lines and an error.

## Health

The *Image reader* row on the dashboard's Overview, and in `/status`:

| Reader | Meaning |
|---|---|
| `Running` | Ready. |
| `Not running` | Nothing answers on the socket: the container is off, starting or stopped (`docker compose logs ocr`), or `OCR_SOCKET` is unset. Checked once a minute. |
| `CPU without AVX2` | It can't run on this machine. |

None of these is a fault of the bot's, so the row stays OK. It is Degraded, `Slow: too many images take
too long to read`, while more than 5 of the last 50 images came too late. Its figures count since the
start; the dashboard has *Median time*, *Too late* and *Several images* under *Technical*:

| Figure | Counts |
|---|---|
| Images read | Images read, with or without text. |
| Median time | The reader's, over the last 50 images. |
| Too late | Too old before or after reading. |
| Several images | Messages with more images than the one read. |
| Images (the queue) | Waiting now; *Dropped*: not taken, because too many were waiting; *Failed*: the download or the reader failed, or the reader refused the image. |
| Reader version | The container's, while it runs. |

## The reader

`ocr/` is a Go module of its own, so its engine never reaches the bot's binary: PP-OCRv6 tiny run by
[GoMLX](https://github.com/gomlx/gomlx), in a static binary. The image is
`ghcr.io/hazptr/kei-kun-ocr`, released with the bot under the same version, amd64 only, 42 MB.

Strangers' files are decoded there and not next to the bot's token. The container has no network, no
capabilities and a read-only filesystem; the bot reaches it through a Unix socket in a volume the two
share, 1 MiB in memory and read-only for the bot. `/run/ocr` belongs to uid 65532, the user of both
images; a bind mount in its place must be made so (`chown 65532:65532`). The bot takes nothing the reader
answers on trust: a version or error code that isn't one is dropped, control characters go from the
text, and it stops after 200 lines.

| Request | Answer |
|---|---|
| `POST /v1/read`, the image as the body | `200` `{"lines":[{"text":"HTTP error 403","confidence":0.98}]}`, in reading order; lines it is under 0.6 sure of are left out, and it stops after 200. |
| `GET /healthz` | `200` `{"version":"…"}`. It listens once the model is loaded, about 2 seconds after its start. |

An error is `{"error":"<code>"}`:

| Status | Code | When |
|---|---|---|
| `413` | `too_large` | Over 8 MiB or 16 megapixels. |
| `415` | `unsupported` | Not a PNG, JPEG or WebP, one of the kinds above, or damaged. |
| `422` | `timeout` | Decoding took over 5 seconds: a file made to be slow. |
| `503` | `busy` | It reads one image at a time. |
| `503` | `no_avx2` | On every request, on a CPU without AVX2. |
| `500` | `internal` | A bug; the process goes on. |

**Measured** on a Ryzen 7 5800XT busy with other work, one core, 2026-12-22:

| | |
|---|---|
| 600 ordinary images | median 0.5 s, 95% under 1.4 s, longest 3.4 s |
| 16 megapixels full of text | 3 to 6 s |
| Memory after ordinary images | about 220 to 260 MiB |
| Memory, the most expensive images it accepts | 460 MiB |

`mem_limit` is set from the last row, which the reader's `TestWorstCaseMemory` holds below 512 MiB.

## Working on it

[development.md](development.md#the-image-reader).

## Licences

The image holds each licence under `/licenses`.

| Part | Licence |
|---|---|
| PP-OCRv6 tiny models (PaddlePaddle), GoMLX (`gomlx`, `compute`, `onnx-gomlx`, `compute-onnx`, `exceptions`), `logr`, `klog` | Apache-2.0 |
| Go, `golang.org/x/…`, `protobuf`, `uuid` | BSD-3-Clause |
| `pkg/errors` | BSD-2-Clause |
