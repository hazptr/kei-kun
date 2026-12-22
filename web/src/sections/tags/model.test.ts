import { describe, expect, it } from "vitest";
import { searchOf, searchParams } from "@/app/search";
import {
  aliasesPath,
  aliasPath,
  bodyOk,
  colorHex,
  contentLength,
  contentOk,
  embedOk,
  importBody,
  nameLength,
  nameOk,
  parseColor,
  roleNameOf,
  rolesOk,
  rolesPath,
  tagId,
  tagPage,
  tagPath,
  tagsQuery,
  trimEmbed,
} from "./model";

describe("searchOf", () => {
  it("reads q trimmed", () => {
    expect(searchOf(new URLSearchParams("q=%20faq%20"))).toBe("faq");
    expect(searchOf(new URLSearchParams(""))).toBe("");
  });

  it("drops a search over 100 characters", () => {
    expect(searchOf(new URLSearchParams({ q: "é".repeat(100) }))).toBe("é".repeat(100));
    expect(searchOf(new URLSearchParams({ q: "a".repeat(101) }))).toBe("");
  });
});

describe("paths", () => {
  it("builds the list query", () => {
    expect(tagsQuery("")).toBe("/api/m/tags/tags");
    expect(tagsQuery("rules & faq")).toBe("/api/m/tags/tags?q=rules+%26+faq");
    expect(searchParams("").toString()).toBe("");
  });

  it("builds a tag's paths, the alias name as one segment", () => {
    expect(tagPath(7)).toBe("/api/m/tags/tags/7");
    expect(aliasesPath(7)).toBe("/api/m/tags/tags/7/aliases");
    expect(aliasPath(7, "a/b c?")).toBe("/api/m/tags/tags/7/aliases/a%2Fb%20c%3F");
    expect(tagPage(7)).toBe("/m/tags/7");
  });
});

describe("tagId", () => {
  it.each([
    ["1", 1],
    ["9007199254740991", 9007199254740991],
  ])("takes %s", (s, want) => {
    expect(tagId(s)).toBe(want);
  });

  it.each([undefined, "", "0", "01", "-1", "1.5", "new", "9007199254740993", "12345678901234567"])(
    "refuses %s",
    (s) => {
      expect(tagId(s)).toBeUndefined();
    },
  );
});

describe("limits", () => {
  it("counts names in characters and bodies in UTF-16 units", () => {
    expect(nameLength("😀é")).toBe(2);
    expect(contentLength("😀é")).toBe(3);
  });

  it("takes a name of 1 to 32 characters once trimmed", () => {
    expect(nameOk("  ")).toBe(false);
    expect(nameOk(` ${"😀".repeat(32)} `)).toBe(true);
    expect(nameOk("a".repeat(33))).toBe(false);
  });

  it("takes a body that isn't blank, at most 2000 UTF-16 units", () => {
    expect(contentOk(" \n")).toBe(false);
    expect(contentOk("a".repeat(2000))).toBe(true);
    expect(contentOk("😀".repeat(1001))).toBe(false);
  });
});

describe("allowed roles", () => {
  it("takes at most 25 roles", () => {
    expect(rolesOk([])).toBe(true);
    expect(rolesOk(Array.from({ length: 25 }, (_, i) => String(i + 1)))).toBe(true);
    expect(rolesOk(Array.from({ length: 26 }, (_, i) => String(i + 1)))).toBe(false);
  });

  it("names a role from the list, undefined for one it lacks", () => {
    const roles = [{ id: "1", name: "Helper" }];
    expect(roleNameOf(roles, "1")).toBe("Helper");
    expect(roleNameOf(roles, "2")).toBeUndefined();
  });

  it("asks the section's roles", () => {
    expect(rolesPath).toBe("/api/m/tags/roles");
  });
});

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

  it("lets the body be blank only with an embed that shows", () => {
    expect(bodyOk(" ", null)).toBe(false);
    expect(bodyOk(" ", {})).toBe(false);
    expect(bodyOk("", { title: "t" })).toBe(true);
    expect(bodyOk("x", { title: "x".repeat(300) })).toBe(false);
    expect(bodyOk("x".repeat(2001), { title: "t" })).toBe(false);
  });

  it("reads and writes colors", () => {
    expect(parseColor("")).toBe(0);
    expect(parseColor("#5865F2")).toBe(0x5865f2);
    expect(parseColor("f00")).toBe(0xff0000);
    expect(parseColor("#12345")).toBeUndefined();
    expect(parseColor("red")).toBeUndefined();
    expect(colorHex(0)).toBe("");
    expect(colorHex(undefined)).toBe("");
    expect(colorHex(0xff)).toBe("#0000ff");
  });

  it("builds the import form", () => {
    const f = importBody(new File(["{}"], "t.json"), "kei", true, false);
    expect([
      f.get("format"),
      f.get("dryRun"),
      f.get("replace"),
      (f.get("file") as File).name,
    ]).toEqual(["kei", "true", "false", "t.json"]);
  });
});
