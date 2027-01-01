import { describe, expect, it } from "vitest";
import { account, filingGroup, forms, none, target } from "./fixtures";
import {
  byRow,
  closedWithin,
  given,
  isRepository,
  newTokenUrl,
  ownerOf,
  pollAccount,
  pollForms,
  readingForms,
  repository,
  searchesExtension,
  switchedOn,
  typedWithin,
  withClosed,
  withForm,
  withSearch,
} from "./model";

describe("github model", () => {
  it("takes a pasted link as owner/name", () => {
    expect(repository(" https://github.com/example/app/ ")).toBe("example/app");
    expect(repository("https://github.com/example/app.git")).toBe("example/app");
    expect(repository("example/.github")).toBe("example/.github");
    expect(repository("app")).toBe("app");
  });

  it("names the owner of the first repository", () => {
    expect(ownerOf(["", "app", "example/app", "other/app"])).toBe("example");
    expect(ownerOf(["app"])).toBe("");
    expect(isRepository("example/app/x")).toBe(false);
    expect(isRepository("exa mple/app")).toBe(false);
  });

  it("fills in GitHub's token form", () => {
    const u = new URL(newTokenUrl("example"));
    expect(u.pathname).toBe("/settings/personal-access-tokens/new");
    expect(Object.fromEntries(u.searchParams)).toEqual({
      name: "Discord issues",
      target_name: "example",
      issues: "write",
      expires_in: "366",
    });
    expect(new URL(newTokenUrl("")).searchParams.has("target_name")).toBe(false);
  });

  it("puts a refusal at the row it is about, past the blank ones", () => {
    const { names, at } = given(["", "example/app", " ", "example/docs"]);
    expect(names).toEqual(["example/app", "example/docs"]);
    expect(byRow({ "targets.1": ["a"], token: ["b"], targets: ["c"] }, at)).toEqual({
      "targets.3": ["a"],
      token: ["b"],
      targets: ["c"],
    });
  });

  it("reads again sooner while an answer is on its way", () => {
    const unread = { ...forms(), readAt: null };
    expect(pollForms(account(), unread)).toBe(5000);
    expect(pollForms(account(), forms())).toBe(10_000);
    expect(readingForms(none, unread)).toBe(false);
    expect(readingForms(account({ state: "rejected" }), unread)).toBe(false);
    expect(readingForms(account({ targets: [target({ problem: "Private." })] }), unread)).toBe(
      false,
    );
    const failed = [{ target: "example/app", problem: "Access refused" }];
    expect(pollForms(account(), { ...unread, failed })).toBe(10_000);
    const revoking = (state: "running" | "late" | "not_revoked") =>
      pollAccount(account({ revocation: { login: "old-bot", state } }));
    expect([revoking("running"), revoking("late"), revoking("not_revoked")]).toEqual([
      5000, 5000, 10_000,
    ]);
  });

  it("switches a form on and off among the stored ones", () => {
    expect(switchedOn(undefined)).toEqual([]);
    const a = { form: "a", closed_within: "30d", other: 1 };
    const b = { form: "b" };
    expect(switchedOn(filingGroup([a, b]))).toEqual([a, b]);
    expect(withForm([a, b], "c", true)).toEqual([a, b, { form: "c" }]);
    expect(withForm([a, b], "b", false)).toEqual([a]);
    expect(withClosed([a, b], "b", "7d")).toEqual([a, { form: "b", closed_within: "7d" }]);
    expect(withClosed([a, b], "c", "7d")).toEqual([a, b]);
    expect([a, b].map(closedWithin)).toEqual(["30d", "0"]);
    expect(withSearch([a, b], "b", true)).toEqual([a, { form: "b", extension_search: true }]);
    expect(withSearch([a, b], "b", true).map(searchesExtension)).toEqual([false, true]);
    expect(["", " 90 ", "0", "2w", "x"].map(typedWithin)).toEqual(["0", "90d", "0", "2w", "x"]);
  });
});
