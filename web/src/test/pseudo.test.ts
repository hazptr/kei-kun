import { describe, expect, it } from "vitest";
import pseudoGo from "../../../internal/i18n/pseudo.go?raw";
import leftoverCases from "../../../internal/i18n/testdata/leftover.json?raw";
import {
  accentedLower,
  accentedUpper,
  argEnd,
  argStart,
  leftover,
  nestedEnd,
  nestedStart,
  pseudo,
} from "./pseudo";

/** A Go string or rune constant's value in pseudo.go. */
function goConst(name: string): string {
  const m = new RegExp(`\\b${name}\\s*=\\s*["']([^"']*)["']`).exec(pseudoGo);
  if (m === null) {
    throw new Error(`${name} not in pseudo.go`);
  }
  return m[1] ?? "";
}

describe("en-XA helper", () => {
  it("has pseudo.go's accent tables and marks", () => {
    expect(accentedLower).toBe(goConst("accentedLower"));
    expect(accentedUpper).toBe(goConst("accentedUpper"));
    expect(argStart).toBe(goConst("ArgStart"));
    expect(argEnd).toBe(goConst("ArgEnd"));
    expect(nestedStart).toBe(goConst("NestedStart"));
    expect(nestedEnd).toBe(goConst("NestedEnd"));
  });

  const cases = JSON.parse(leftoverCases) as { name: string; text: string; want: string[] }[];
  it.each(cases.map((c) => [c.name, c] as const))("leftover: %s", (_, c) => {
    expect(leftover(c.text)).toEqual(c.want);
  });

  it("renders a pattern accented, its arguments marked and numbers formatted", () => {
    expect(pseudo("Ping: {ms} ms", { ms: 1500 })).toBe(
      `⟦Þîñĝ: ${argStart}${(1500).toLocaleString()}${argEnd} ɱŝ⟧`,
    );
    expect(leftover(pseudo("Case {n}: not_found <t:{at}:R>", { n: 3, at: 1 }))).toEqual([]);
    expect(leftover(pseudo("Missing: {permissions}", { permissions: "Ban Members" }))).toEqual([]);
  });
});
