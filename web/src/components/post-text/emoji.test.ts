import { expect, it } from "vitest";
import {
  type Emoji,
  emojiGroups,
  emojiNamed,
  readEmoji,
  recentEmoji,
  rememberEmoji,
  searchEmoji,
  serverEmoji,
} from "./emoji";
import { emojiData } from "./emoji-data";

const standard = readEmoji(emojiData);
const all = emojiGroups.map((g) => standard[g]);
const named = (name: string) => emojiNamed(all, name)?.text;

it("holds the standard emoji by their names in Discord, once each and without skin tones", () => {
  expect(named("thumbsup")).toBe("👍");
  expect(named("+1")).toBe("👍");
  expect(named("slight_smile")).toBe("🙂");
  expect(named("heart")).toBe("❤️");
  expect(named("flag_de")).toBe("🇩🇪");
  const texts = all.flat().map((e) => e.text);
  expect(texts.length).toBeGreaterThan(1800);
  expect(new Set(texts).size).toBe(texts.length);
  expect(texts.filter((t) => /[\u{1F3FB}-\u{1F3FF}]/u.test(t))).toEqual([]);
  const odd = all
    .flat()
    .filter((e) => e.names.length === 0 || e.names.some((n) => !/^[\w+-]+$/.test(n)));
  expect(odd).toEqual([]);
});

const e = (name: string): Emoji => ({ text: name, names: [name] });

it("lists the exact name, then what starts with the text, then what holds it, the server's first", () => {
  const server = [e("catsmile"), e("Smirk_cat"), e("smi")];
  const own = [e("smile"), e("heart_smile"), { text: "x", names: ["grin", "smiling"] }];
  const found = searchEmoji([server, own], "smi", 10).map((m) => m.name);
  expect(found).toEqual(["smi", "Smirk_cat", "smile", "smiling", "catsmile", "heart_smile"]);
  expect(searchEmoji([server, own], "SMI", 2)).toHaveLength(2);
  expect(searchEmoji([server, own], "heart smile", 2).map((m) => m.name)).toEqual(["heart_smile"]);
});

it("writes one of the server's as Discord does", () => {
  expect(serverEmoji({ id: "12", name: "wave", animated: false }).text).toBe("<:wave:12>");
  expect(serverEmoji({ id: "12", name: "wave", animated: true }).text).toBe("<a:wave:12>");
});

it("remembers the last sixteen, each once, and bears a spoilt store", () => {
  for (let i = 0; i < 20; i++) {
    rememberEmoji(`e${i}`);
  }
  rememberEmoji("e10");
  expect(recentEmoji()).toHaveLength(16);
  expect(recentEmoji().slice(0, 3)).toEqual(["e10", "e19", "e18"]);
  for (const bad of ["{", '{"a":1}', "[1,null]"]) {
    window.localStorage.setItem("kei-kun-emoji-recent", bad);
    expect(recentEmoji()).toEqual([]);
  }
});
