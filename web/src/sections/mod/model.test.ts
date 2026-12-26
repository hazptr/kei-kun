import { describe, expect, it } from "vitest";
import { caseFilters, caseNumber, shortQuery } from "./model";

describe("case filters", () => {
  it("reads sets, flags, days and the search from the URL, dropping what isn't valid", () => {
    const f = caseFilters.read(
      new URLSearchParams(
        "member=1&member=x&member=1&member=2&moderator=3&action=ban&action=nuke&action=kick" +
          "&source=antispam&source=web&active=true&from=2026-12-01&to=2026-02-30&q=%20spam%20",
      ),
    );
    expect(f).toEqual({
      member: ["1", "2"],
      moderator: ["3"],
      action: ["ban", "kick"],
      source: ["antispam"],
      active: true,
      from: "2026-12-01",
      to: "",
      q: "spam",
    });
    expect(caseFilters.read(new URLSearchParams(`q=${"a".repeat(101)}`)).q).toBe("");
    expect(caseFilters.read(new URLSearchParams(`q=${"a".repeat(100)}`)).q).toBe("a".repeat(100));
    expect(caseFilters.read(new URLSearchParams("active=1")).active).toBe(false);
  });

  it("keeps at most 25 people of each kind", () => {
    const ids = Array.from({ length: 30 }, (_, i) => String(i + 1));
    const p = new URLSearchParams();
    for (const id of ids) {
      p.append("member", id);
      p.append("moderator", id);
    }
    const f = caseFilters.read(p);
    expect(f.member).toEqual(ids.slice(0, 25));
    expect(f.moderator).toEqual(ids.slice(0, 25));
  });

  it("holds back a short search without a member or a range of 90 days at most", () => {
    const q = (over: Partial<typeof caseFilters.none>) =>
      shortQuery({ ...caseFilters.none, ...over });
    expect(q({})).toBe(false);
    expect(q({ q: "spam" })).toBe(false);
    expect(q({ q: "垃圾邮" })).toBe(false);
    expect(q({ q: "ab" })).toBe(true);
    expect(q({ q: "a b c" })).toBe(true);
    expect(q({ q: "---" })).toBe(true);
    expect(q({ q: "ab", member: ["1"] })).toBe(false);
    expect(q({ q: "ab", from: "2026-01-01" })).toBe(true);
    expect(q({ q: "ab", from: "2026-01-01", to: "2026-03-31" })).toBe(false);
    expect(q({ q: "ab", from: "2026-01-01", to: "2026-04-30" })).toBe(true);
  });

  it("takes only positive case numbers", () => {
    expect(caseNumber("42")).toBe(42);
    for (const s of [undefined, "", "0", "-1", "01", "1.5", "x", "99999999999"]) {
      expect(caseNumber(s)).toBeUndefined();
    }
  });
});
