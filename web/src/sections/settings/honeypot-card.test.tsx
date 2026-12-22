import { render as mount, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Notice } from "@/api/gen/antispam";
import type { Field } from "@/api/gen/settingsapi";
import type { Api } from "@/app/api";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { channels, field, group, roles } from "@/test/settings";
import { inline, noticePath, picturePath } from "./honeypot-card";
import { channelsPath, groupsPath, rolesPath } from "./model";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const notice: Notice = {
  heading: "KEEP OUT",
  textBan: "Posting here is **an immediate ban**.",
  textSoftban: "Posting here is **a kick**.",
  counter: "Bans: {n}",
  alt: "Honeypot",
  bans: 7,
};

/** The notice's settings as they start, `over` by key. */
function fields(over: Readonly<Record<string, Field["value"]>> = {}): Field[] {
  const string = (key: string, label: string) =>
    field({ key, kind: "string", label, value: "", default: "", optional: true, maxLen: 2000 });
  return [
    field({
      key: "honeypot_action",
      kind: "enum",
      label: "Action",
      value: "ban",
      default: "ban",
      choices: [
        { value: "ban", label: "Ban" },
        { value: "softban", label: "Softban" },
      ],
    }),
    field({ key: "honeypot_notice", kind: "bool", label: "Notice", value: true, default: true }),
    string("honeypot_notice_heading", "Heading"),
    string("honeypot_notice_text", "Text"),
    string("honeypot_notice_image", "Picture"),
    string("honeypot_notice_color", "Color"),
    field({
      key: "honeypot_notice_counter",
      kind: "bool",
      label: "Counter",
      value: true,
      default: true,
    }),
    field({
      key: "honeypot_notice_count_start",
      kind: "int",
      label: "Starting count",
      value: 0,
      default: 0,
    }),
  ].map((f) => (f.key in over ? { ...f, value: over[f.key] } : f));
}

function render(
  over?: Readonly<Record<string, Field["value"]>>,
  read: () => Promise<Notice> = () => Promise.resolve(notice),
) {
  const g = group({
    updatedAt: null,
    version: 0,
    via: "",
    sections: [{ title: "Honeypot", scopes: [], fields: fields(over) }],
  });
  const data: Record<string, unknown> = {
    [groupsPath]: { groups: [g] },
    [channelsPath]: { channels },
    [rolesPath]: { roles },
  };
  const get = vi.fn((p: string) => (p === noticePath ? read() : Promise.resolve(data[p])));
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({ sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] }),
      ),
    get: get as Api["get"],
  });
  return { get, ...renderApp(api, { path: "/m/settings/antispam", sections: [section] }) };
}

describe("the preview's markdown", () => {
  it.each([
    [
      "**bold** __under__ ~~strike~~ *star* _line_ `code`",
      "<strong>bold</strong> <u>under</u> <s>strike</s> <em>star</em> <em>line</em> <code>code</code>",
    ],
    ["some_file_name", "some_file_name"],
    [
      "https://x.example/a_b_c and https://x.example/_b_/*c*",
      "https://x.example/a_b_c and https://x.example/_b_/*c*",
    ],
    ["* one\n* two", "* one\n* two"],
    ["2 * 3 * 4", "2 * 3 * 4"],
    ["*two\nlines*", "<em>two\nlines</em>"],
    ["\\*escaped\\* and \\_this\\_", "*escaped* and _this_"],
    ["**a \\* b**", "<strong>a * b</strong>"],
    ["`a\\*b`", "<code>a\\*b</code>"],
    ["C:\\dir", "C:\\dir"],
  ])("%j", (text, html) => {
    const { container } = mount(inline(text));
    expect(container.innerHTML.replaceAll(/ class="[^"]*"/g, "")).toBe(html);
  });
});

const preview = () => screen.findByRole("figure", { name: pseudo("Preview") });

describe("honeypot notice preview", () => {
  it("shows the server's defaults, the bot's picture and the bans", async () => {
    render();
    const card = await preview();
    expect(card.textContent).toBe("KEEP OUTPosting here is an immediate ban.🍯Bans: 7");
    expect(within(card).getByText("an immediate ban").tagName).toBe("STRONG");
    expect(within(card).getByRole("img", { name: "Honeypot" }).getAttribute("src")).toBe(
      picturePath,
    );
    expect(card.style.borderLeftWidth).toBe("");
  });

  it("has the softban's default", async () => {
    render({ honeypot_action: "softban" });
    expect(within(await preview()).getByText("a kick")).toBeTruthy();
  });

  it("follows the form before it is saved", async () => {
    const { user, get } = render();
    const card = await preview();
    await user.type(screen.getByRole("textbox", { name: "Heading" }), "Stop");
    await user.type(screen.getByRole("textbox", { name: "Text" }), "No *posts* here.");
    await user.type(screen.getByRole("textbox", { name: "Color" }), "#ff0000");
    const start = screen.getByRole("textbox", { name: "Starting count" });
    await user.clear(start);
    await user.type(start, "100");
    expect(card.textContent).toBe("StopNo posts here.🍯Bans: 107");
    expect(card.style.borderLeftColor).toBe("rgb(255, 0, 0)");
    await user.click(screen.getByRole("switch", { name: "Counter" }));
    expect(card.textContent).toBe("StopNo posts here.");
    expect(get.mock.calls.filter(([p]) => p === noticePath)).toHaveLength(1);
  });

  it("loads a picture from Discord's CDN only", async () => {
    const cdn = "https://cdn.discordapp.com/emojis/1.png";
    const { user } = render({ honeypot_notice_image: cdn });
    const card = await preview();
    expect(within(card).getByRole("img").getAttribute("src")).toBe(cdn);
    const input = screen.getByRole("textbox", { name: "Picture" });
    await user.clear(input);
    await user.type(input, "https://example.com/pot.png");
    expect(within(card).queryByRole("img")).toBeNull();
    expect(within(card).getByText("https://example.com/pot.png")).toBeTruthy();
  });

  it("goes with the notice", async () => {
    const { user } = render();
    await preview();
    await user.click(screen.getByRole("switch", { name: "Notice" }));
    expect(screen.queryByRole("figure")).toBeNull();
  });

  it("asks for nothing while the notice is off", async () => {
    const { get } = render({ honeypot_notice: false });
    await screen.findByRole("switch", { name: "Notice" });
    expect(get.mock.calls.some(([p]) => p === noticePath)).toBe(false);
  });

  it("shows a failed read with a retry", async () => {
    const read = vi
      .fn<() => Promise<Notice>>()
      .mockRejectedValueOnce(new Error("down"))
      .mockResolvedValue(notice);
    const { user } = render({}, read);
    await user.click(await screen.findByRole("button", { name: pseudo("Retry") }));
    await waitFor(() => expect(screen.getByRole("figure").textContent).toContain("Bans: 7"));
  });

  it("leaves no English of its own", async () => {
    render();
    await preview();
    expectNoEnglish(renderedTexts(), [
      ...fields().map((f) => f.label),
      "KEEP OUT",
      "Posting here is an immediate ban.",
      "🍯",
      "Bans: 7",
      "Honeypot",
      "Softban",
      "Ban",
      "Anti-spam",
      "Settings",
      "Rowan",
      "Helper",
      "R",
    ]);
  });
});
