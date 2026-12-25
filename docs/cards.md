# Cards

A card is a PNG image the bot draws itself: the rank card and the leaderboard of [Levels](levels.md#cards). What they show
is on that page; this one is about what every card shares, and features share the code
([ADR 0015](adr/0015-levels.md) §17):

- `internal/card` draws. It is pure: no Discord, database or network.
- `internal/msgtext` reads a message's text for a [quote](#quotes). It is pure too.
- `internal/avatars` fetches avatars and custom emoji.
- `internal/cardlook` keeps the server's look.

`main` builds one of each for all features, whatever their modes, so the limits below are the bot's, not a feature's.

## Appearance

Cards are 840 pixels wide for the ~400 Discord gives an image on a phone, where the smallest text is 12 pixels. They are
dark cards that read on both of Discord's themes, in shades of one accent color, which is lightened or darkened where it
wouldn't be legible.

- **Names**: Latin, Cyrillic, Greek, Arabic, Hebrew, Chinese, Japanese, Korean, Thai, Lao, the main
  Indic scripts, Burmese, Khmer, Georgian and Armenian, emoji in colour, maths letters and common
  symbols are drawn with embedded fonts, right to left where the script is. Han characters have
  their Japanese forms. A character no font has is drawn in its plain form (a circled letter as the
  letter) or left out; a name of which nothing is left is drawn as the username. Stacked accents
  are cut to three, and a name too long for its place ends in `…`.
  Characters that would turn it around are left out.
- **Contrast**: a built-in background is darkened, softly, wherever it is brighter than the texts allow, whatever the color:
  names, badges and the small grey texts have at least 4.5:1 on every pixel, the large level and the badges' icons 3:1 (WCAG AA), which a test holds. On an
  uploaded image a rank card has a dark panel for the same.
- **The look** is the server's: an accent color, and a built-in background or an uploaded image. It is set on Levels'
  [Cards page](levels.md#dashboard), while Levels is Off too. An uploaded
  background is decoded within its limits, cut to the cards' shape, darkened under the text when
  drawn, and stored as a new JPEG: nothing else of the file is kept.

The fonts (Inter, Noto and Twemoji, 8.5 MiB) are in the binary, with their licences and sources in
`internal/card/fonts`; `scripts/card-fonts.py` builds them.

## Quotes

A quote is a picture of what a member wrote, with their name, username and avatar under it. A name may lose a letter; the text
is drawn as it is or not at all. The username is always there in full.

| In the message | In the picture |
|---|---|
| Bold, italic, underline, headings, code, lists | the text without the signs; list items keep `•` or their number |
| <code>&#124;&#124;spoiler&#124;&#124;</code> | a solid bar, the same for all from 24 characters up |
| `~~struck~~`, or what is crossed out with combining lines | struck |
| `> quoted line` | grey, with a bar beside it |
| Mentions | `@name` or `#name`; `@unknown` without a name |
| `</name:id>`, `<t:…>`, `<id:…>` | `/name`; date and time in UTC; `#` and the page's name |
| `[text](link)`; a bare link | the text; the link as written. When the text is an address too, both |
| Custom emoji | the picture, for the first 20 different ones; `:name:` for others |
| Line breaks | kept, several blank lines as one |
| Characters nobody sees | left out, but for those a script or an emoji needs and those that set the direction |

- **Spoilers**: covered text never leaves `msgtext`, whose result says only that something is covered and about how long it
  is. Every `||` and backtick must find its partner, both in the
  text as a whole and in each line alone (a code block may have more lines, but not in a heading or a list); when one is left over, everything from the first `||` to the last is covered. The description for screen readers says `[spoiler]`.
- **Refused**: a text with a letter, digit, sign of maths or money, or mark that crosses a character out no font has, wherever
  it is, since it would say something else without it; and one of nothing but spoilers, blanks or ornaments without a font. Missing ornaments are left out.
- **Size**: 28 units for up to four lines, then 24, 20 and 16. A card is at most 410 units high; what doesn't fit is cut with
  `…`. Two or three lines are broken to be about as long as each other.
- **Direction**: a line goes by its first letter, and right-to-left ones are at the right edge. Within a line the order is
  that of Unicode's bidirectional algorithm, characters that set a direction included, so it is the one the message is read in.
- **Line breaks**: between words, in a word only when it is longer than a line. Thai, Lao, Khmer and Burmese, which have no
  spaces between words, break at spaces or between any two letters, never between a letter and its marks.

## Avatars and emoji

They come from `cdn.discordapp.com` (443, no redirects) as PNGs, the first frame of an
animated one: at most 512 KiB and 512 px each, 8 at once, kept decoded for an hour within 8 MiB. An avatar is cropped to
a square; an emoji is scaled to fit in one, with nothing around it.

A card waits 1.5 s for all of its pictures. An avatar that is missing, fails or is late is drawn as the
name's first letter on a colour of the member's own, and one that failed isn't asked for again
for a minute. Cards needing the same avatar at once share one download. A member without an avatar gets the letter too.

## Limits

Two cards are drawn at once, whichever features they are of; the others wait. Measured on a desktop processor (Ryzen 7 5800XT): 9 ms and 1.6 MB allocated for
a rank card (with badges 1.5 ms more), 26 ms and 6 MB for a full page; files of 50 to 180 KiB (a photo behind a page may
make it 500). A quote takes 15 to 35 ms and 2 to 6 MB; the worst 4,000 characters found, 70 ms and 28 MB. A rank card on a background not drawn lately takes 12 to 25 ms more (Plain 1); nine to eleven are kept (with and without
[badges](levels.md#badges) counts as two), 11 MiB at most with the leaderboard's.

The fonts are read when first needed: about 2 MiB for Latin and Cyrillic, 22 MiB with all of them. The rest of the memory is
in the [memory budget](architecture.md#memory-budget).

## Storage

Migration `00039_level_cards.sql` adds `level_cards (guild_id, accent, background, image, image_rev,
version)`, the look with the uploaded background in it; no row while the look is the default. `internal/cardlook` owns it.

## Changing the drawing

`TestPixels` holds the pixels of eleven cards, so a change to the shared code can't show on them unseen. After one that should:

1. Draw the samples with `CARD_SAMPLES=<directory> go test -run Samples ./internal/card` and look at them.
2. Put the sums the test prints in `internal/card/pixels_test.go`.
