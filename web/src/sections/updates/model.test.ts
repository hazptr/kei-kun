import { describe, expect, it } from "vitest";
import { MaxPost, type Status } from "@/api/gen/updates";
import { beta, channels, draft, extension, update, uuid } from "./fixtures";
import {
  type Draft,
  draftOf,
  draftOk,
  extensionsPath,
  inputOf,
  isUpdateId,
  lacks,
  listOf,
  postDate,
  postLength,
  postProblem,
  postText,
  statePath,
  updatePath,
} from "./model";

const filled = draftOf(update());
const bare: Draft = { ...filled, extensions: [], names: [], short: "" };

describe("status update model", () => {
  it("builds the paths", () => {
    expect(updatePath("5")).toBe("/api/m/updates/updates/5");
    expect(statePath("draft")).toBe("/api/m/updates/updates?state=draft");
    expect(extensionsPath("")).toBe("/api/m/updates/extensions");
    expect(extensionsPath("a&b")).toBe("/api/m/updates/extensions?q=a%26b");
  });

  it.each<[Status, string]>([
    ["draft", "drafts"],
    ["up", "up"],
    ["not_confirmed", "up"],
    ["gone", "up"],
    ["removing", "ended"],
    ["ended", "ended"],
  ])("has one that is %s in the list %s", (status, want) => {
    expect(listOf(status)).toBe(`/m/updates/${want}`);
  });

  it.each([
    [uuid, true],
    [uuid.replaceAll("-", ""), false],
    ["new", false],
    [`${uuid}0`, false],
  ])("knows whether %j is an ID", (id, want) => {
    expect(isUpdateId(id)).toBe(want);
  });

  it("sends the extensions by package", () => {
    expect(inputOf(filled)).toEqual(update().input);
  });

  it.each<[string, Partial<Draft>, string | undefined]>([
    ["no title", { title: " " }, "Title missing."],
    ["no text", { text: "\n" }, "Text missing."],
    ["an extension without a short answer", { extensions: [beta] }, "Short answer missing."],
    ["a name without a short answer", { names: ["Gamma"] }, "Short answer missing."],
    ["a title and a text", {}, undefined],
    ["all of it", filled, undefined],
  ])("says what is missing with %s", (_, over, want) => {
    expect(lacks({ ...bare, ...over })).toBe(want);
    expect(draftOk({ ...bare, ...over }, 50)).toBe(want === undefined);
  });

  it("counts the post in UTF-16 units, with the room of three extensions", () => {
    const x = (n: number) => extension({ pkg: `x${n}`, room: 10 });
    const d = { ...bare, title: " 😀 ", text: "\nab\n", extensions: [x(1), x(2), x(3), x(4)] };
    expect(postLength(d, 50)).toBe(50 + 2 + 2 + 30);
  });

  it.each([true, false])("keeps the post within its limit (at it: %s)", (fits) => {
    const room = MaxPost - 50 - bare.title.length;
    expect(draftOk({ ...bare, text: "x".repeat(fits ? room : room + 1) }, 50)).toBe(fits);
  });

  it.each<[string, Partial<Draft>, boolean]>([
    ["100 characters of title", { title: "😀".repeat(100) }, true],
    ["101 characters of title", { title: "x".repeat(101) }, false],
    ["300 characters of short answer", { short: "😀".repeat(300) }, true],
    ["301 characters of short answer", { short: "x".repeat(301) }, false],
  ])("checks %s", (_, over, want) => {
    expect(draftOk({ ...bare, ...over }, 50)).toBe(want);
  });

  it("says why nothing can be posted", () => {
    expect(postProblem(undefined)).toBeUndefined();
    expect(postProblem(channels())).toBeUndefined();
    expect(postProblem(channels({ target: null }))).toBe("No channel set.");
    const target = { name: "news", news: true, missing: ["View Channels", "Send Messages"] };
    expect(postProblem(channels({ target }))).toBe("Missing: View Channels, Send Messages.");
  });

  it("makes the post, the first three extensions with their versions in its last line", () => {
    const unknown = extension({ pkg: "x", name: "Delta", version: "", shown: "" });
    const fourth = extension({ pkg: "y", name: "Epsilon" });
    // The name escaped and cut as the server does.
    const marked = { ...beta, name: "B*et*a", shown: "B\\*et\\*a 1.4.3" };
    const d = { ...filled, extensions: [extension(), unknown, marked, fourth] };
    expect(postText(d, "Updated", "1970-01-01T00:01:40Z")).toBe(
      "## Alpha is down\nThe site is moving.\n-# Updated <t:100:D> · Alpha 1.4.10 · B\\*et\\*a 1.4.3",
    );
  });

  it("dates the post", () => {
    const now = "2026-12-20T00:00:00Z";
    expect(postDate(update(), now)).toBe(update().editedAt);
    expect(postDate(update({ editedAt: null }), now)).toBe(update().postedAt);
    expect(postDate(update({ editedAt: "2026-12-01T00:00:00Z" }), now)).toBe(update().postedAt);
    expect(postDate(draft(), now)).toBe(now);
  });
});
