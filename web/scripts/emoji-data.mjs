// Writes src/components/post-text/emoji-data.ts, the standard emoji by group with their names as in
// Discord, from the emojibase-data package (MIT) at the version and checksum below:
//
//   pnpm run emoji-data
//
// To update: the new version's "dist.integrity" from https://registry.npmjs.org/emojibase-data/<version>.
// An emoji without a Discord name yet (joypixels.json) is left out, as are skin tones.
import { createHash } from "node:crypto";
import { writeFileSync } from "node:fs";
import { gunzipSync } from "node:zlib";

const version = "18.0.0";
const integrity =
  "TPPRRYv2zPd0jKI+pTpMquwWNZXYAsC3IVsCMeg2X8y8fEzKwOks4/5bz0YavF5r6d71aGPpb6oDnUEwSLLMoA==";

/** Our groups, in Discord's order, by the package's. */
const groups = [
  ["people", ["smileys-emotion", "people-body"]],
  ["nature", ["animals-nature"]],
  ["food", ["food-drink"]],
  ["activities", ["activities"]],
  ["travel", ["travel-places"]],
  ["objects", ["objects"]],
  ["symbols", ["symbols"]],
  ["flags", ["flags"]],
];

const url = `https://registry.npmjs.org/emojibase-data/-/emojibase-data-${version}.tgz`;
const res = await fetch(url);
if (!res.ok) {
  throw new Error(`${url}: ${res.status}`);
}
const tgz = Buffer.from(await res.arrayBuffer());
if (createHash("sha512").update(tgz).digest("base64") !== integrity) {
  throw new Error(`${url}: another checksum`);
}
const tar = gunzipSync(tgz);

/** The text of the file `name` in the package. */
function file(name) {
  for (let at = 0; at + 512 <= tar.length; ) {
    const text = (from, to) => tar.toString("utf8", at + from, at + to).replace(/\0.*$/s, "");
    const size = Number.parseInt(text(124, 136), 8) || 0;
    if (text(0, 100) === `package/${name}`) {
      return tar.toString("utf8", at + 512, at + 512 + size);
    }
    at += 512 + Math.ceil(size / 512) * 512;
  }
  throw new Error(`no ${name}`);
}

const names = JSON.parse(file("en/shortcodes/joypixels.json"));
const byId = JSON.parse(file("meta/groups.json")).groups;
const all = JSON.parse(file("en/data.json")).sort((a, b) => a.order - b.order);

/** A flag's country code alone, which Discord doesn't know: it knows flag_us, not us. */
const bare = (group, name) => group === "flags" && name.length === 2;

const out = groups.map(([id, theirs]) => {
  const lines = theirs.flatMap((g) =>
    all
      .filter((e) => byId[e.group] === g && names[e.hexcode] !== undefined)
      .map((e) => [e.emoji, ...[names[e.hexcode]].flat().filter((n) => !bare(id, n))].join(" ")),
  );
  return `  ${id}: \`\n${lines.join("\n")}\n\`,\n`;
});

const licence = file("LICENSE")
  .trim()
  .split("\n")
  .map((l) => ` * ${l}`.trimEnd())
  .join("\n");

writeFileSync(
  new URL("../src/components/post-text/emoji-data.ts", import.meta.url),
  `/*! The names and groups are from emojibase-data ${version}:
 *
${licence}
 */

// Written by scripts/emoji-data.mjs (pnpm run emoji-data); don't edit.

/** The standard emoji by group, one a line: the character, then its names. */
export const emojiData = {
${out.join("")}} as const;
`,
);
