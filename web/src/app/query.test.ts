import { describe, expect, it } from "vitest";
import { apiError } from "@/test/app";
import { ApiError, CodeNetwork } from "./api";
import { maxRetries, shouldRetry } from "./query";

describe("shouldRetry", () => {
  it.each([
    ["a network failure", new ApiError(0, { code: CodeNetwork, message: "", fields: [] }), true],
    ["401", apiError(401, "unauthenticated"), false],
    ["422", apiError(422, "validation"), false],
    ["500", apiError(500, "internal"), true],
    ["503 discord_unavailable", apiError(503, "discord_unavailable"), false],
    ["503 timeout", apiError(503, "timeout"), true],
    ["an exception", new Error("boom"), false],
  ])("after %s: %s", (_, err, want) => {
    expect(shouldRetry(0, err)).toBe(want);
  });

  it(`stops after ${maxRetries} retries`, () => {
    const err = apiError(500, "internal");
    expect(Array.from({ length: maxRetries + 2 }, (_, n) => shouldRetry(n, err))).toEqual([
      true,
      true,
      false,
      false,
    ]);
  });
});
