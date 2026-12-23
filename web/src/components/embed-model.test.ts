import { describe, expect, it } from "vitest";
import { badColor, colorHex, embedOk, missingTexts, parseColor, trimEmbed } from "./embed-model";

describe("embeds", () => {
  it("trims blank parts, and is null when nothing shows", () => {
    expect(trimEmbed({})).toBeNull();
    expect(trimEmbed({ color: 0xff0000, title: " ", author: { name: "" } })).toBeNull();
    expect(
      trimEmbed({
        title: "t",
        color: 0xff0000,
        fields: [
          { name: "", value: "" },
          { name: "n", value: "v" },
        ],
        footer: { text: "" },
        image: { url: "" },
        thumbnail: { url: "{avatar}" },
      }),
    ).toEqual({
      title: "t",
      color: 0xff0000,
      fields: [{ name: "n", value: "v" }],
      thumbnail: { url: "{avatar}" },
    });
  });

  it("checks Discord's limits and half-filled fields", () => {
    expect(embedOk({ title: "x".repeat(256) })).toBe(true);
    expect(embedOk({ title: "x".repeat(257) })).toBe(false);
    expect(embedOk({ fields: [{ name: "n", value: "" }] })).toBe(false);
    expect(embedOk({ fields: [{ name: "", value: "" }] })).toBe(true);
    expect(embedOk({ fields: Array.from({ length: 26 }, () => ({ name: "n", value: "v" })) })).toBe(
      false,
    );
    expect(
      embedOk({
        description: "x".repeat(4096),
        fields: [{ name: "n", value: "x".repeat(1024) }],
        footer: { text: "x".repeat(900) },
      }),
    ).toBe(false);
    expect(embedOk({ title: "t", color: 0x1000000 })).toBe(false);
  });

  it("refuses what a save would drop: an icon alone, a link or color alone, an unread color", () => {
    const missing = (e: Parameters<typeof embedOk>[0]) => {
      expect(embedOk(e)).toBe(missingTexts(e).size === 0);
      return [...missingTexts(e)];
    };
    const icon_url = "https://example.org/i.png";
    expect(missing({ title: "t", author: { name: " ", icon_url } })).toEqual(["author"]);
    expect(missing({ title: "t", footer: { text: "", icon_url } })).toEqual(["footer"]);
    expect(missing({ url: "https://example.org" })).toEqual(["title"]);
    expect(missing({ color: 1, title: " " })).toEqual(["title"]);
    expect(missing({ color: 1, description: "d", url: "https://example.org" })).toEqual([]);
    expect(missing({ author: { name: "a", icon_url }, footer: { text: "f" } })).toEqual([]);
    expect(missing({})).toEqual([]);
    expect(embedOk({ title: "t", color: badColor })).toBe(false);
  });

  it("reads and writes colors", () => {
    expect(parseColor("")).toBe(0);
    expect(parseColor("#5865F2")).toBe(0x5865f2);
    expect(parseColor("f00")).toBe(0xff0000);
    expect(parseColor("#12345")).toBeUndefined();
    expect(parseColor("red")).toBeUndefined();
    expect(colorHex(0)).toBe("");
    expect(colorHex(undefined)).toBe("");
    expect(colorHex(badColor)).toBe("");
    expect(colorHex(0xff)).toBe("#0000ff");
  });
});
