import { describe, expect, it } from "vitest";
import { ApiError, CodeBadResponse, CodeNetwork } from "./api";
import { errorText } from "./states";

const err = (status: number, code: string, message = "", requestId?: string) =>
  new ApiError(status, { code, message, fields: [], ...(requestId ? { requestId } : {}) });

describe("errorText", () => {
  it.each([
    ["a network failure", err(0, CodeNetwork), "Server unreachable"],
    ["a response that isn't JSON", err(200, CodeBadResponse), "Unexpected response: 200"],
    ["a proxy's 502", err(502, "internal"), "Server unreachable"],
    ["a proxy's 503", err(503, "internal"), "Server unreachable"],
    ["a proxy's 504", err(504, "internal"), "Server unreachable"],
    ["a 500 without the envelope", err(500, "internal"), "Unexpected response: 500"],
    [
      "the server's own 503",
      err(503, "discord_unavailable", "Discord is down."),
      "Discord is down.",
    ],
    ["the server's message", err(409, "conflict", "Changed since."), "Changed since."],
    [
      "an internal error",
      err(500, "internal", "Internal error.", "r-1"),
      "Internal error. Request ID: r-1",
    ],
    ["an exception", new Error("secret detail"), "Error."],
  ])("words %s", (_, e, want) => {
    expect(errorText(e)).toBe(want);
  });
});
