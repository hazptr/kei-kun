import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Group, Patch } from "@/api/gen/settingsapi";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { channels, field, group, roles, scopesGroup } from "@/test/settings";
import { channelsPath, groupPath, groupsPath, rolesPath } from "./model";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

function render(g: Group, sent: Patch[] = []) {
  const data: Record<string, unknown> = {
    [groupsPath]: { groups: [g] },
    [channelsPath]: { channels },
    [rolesPath]: { roles },
  };
  return renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me({ sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] }),
        ),
      get: <T,>(p: string) => Promise.resolve(data[p] as T),
      send: <T,>(_method: string, path: string, body?: unknown) => {
        expect(path).toBe(groupPath(g.name));
        sent.push(body as Patch);
        return Promise.resolve({ ...g, version: g.version + 1 } as T);
      },
    }),
    { path: `/m/settings/${g.name}`, sections: [section] },
  );
}

const placeholder = "Ban: Banned on posting.\nSoftban: Removed on posting.";

/** Anti-spam with the honeypot notice's text: multi-line, with the default texts as placeholder. */
function noticeGroup(): Group {
  return group({
    updatedAt: null,
    version: 0,
    via: "",
    sections: [
      {
        title: "Honeypot",
        scopes: [],
        fields: [
          field({
            key: "honeypot_notice_text",
            kind: "string",
            label: "Notice text",
            help: "Empty: the default text.",
            value: "",
            default: "",
            optional: true,
            maxLen: 2000,
            multiline: true,
            placeholder,
          }),
        ],
      },
    ],
  });
}

// Data shown as it comes: the server's titles, labels, group names and keys, the viewer and the
// bot; longer first, as each is cut out in order.
const values = [
  "Anti-spam exempt",
  "antispam.exempt",
  "Settings",
  "Anti-spam",
  "antispam",
  "shadow",
  "Shadow mode",
  "Mode",
  "Exemptions",
  "Staff",
  "Trusted",
  "Rowan",
  "Helper", // the bot
  "R",
];

describe("multi-line text in en-XA", () => {
  it("shows the placeholder when empty and sends the text trimmed, not refused", async () => {
    const sent: Patch[] = [];
    const { user } = render(noticeGroup(), sent);
    await screen.findByRole("heading", { name: "Anti-spam", level: 1 });
    const text = screen.getByRole("textbox", { name: "Notice text" });
    expect(text.tagName).toBe("TEXTAREA");
    expect(text.getAttribute("placeholder")).toBe(placeholder);
    expectNoEnglish(renderedTexts(), [
      placeholder, // the server's, in the request's language
      "Empty: the default text.",
      "Notice text",
      "Honeypot",
      "Anti-spam",
      "Settings",
      "Rowan",
      "Helper",
      "R",
    ]);
    await user.type(text, "Keep out.{Enter}");
    await user.click(
      within(screen.getByRole("region", { name: pseudo("Changes") })).getByRole("button", {
        name: pseudo("Save"),
      }),
    );
    await waitFor(() => expect(sent[0]?.values).toEqual({ honeypot_notice_text: "Keep out." }));
    expect(text.getAttribute("aria-invalid")).toBeNull();
  });

  it("drops a trailing newline typed onto the value in use", async () => {
    const { user } = render(noticeGroup());
    await screen.findByRole("heading", { name: "Anti-spam", level: 1 });
    await user.type(screen.getByRole("textbox", { name: "Notice text" }), "{Enter}");
    expect(screen.queryByRole("region", { name: pseudo("Changes") })).toBeNull();
  });
});

describe("settings scope line in en-XA", () => {
  it("leaves no English, keys shown", async () => {
    const { user } = render(group({ ...scopesGroup(), updatedAt: null, version: 0, via: "" }));
    await screen.findByRole("heading", { name: "Anti-spam", level: 1 });
    await screen.findByText(pseudo("Read-only: set in Access"));
    await user.click(screen.getByRole("switch", { name: pseudo("Show keys") }));
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English with no groups and the default", async () => {
    const g = scopesGroup();
    const [mode, ex] = g.sections;
    if (mode === undefined || ex === undefined) {
      throw new Error("sections");
    }
    const line = {
      scope: "antispam.exempt",
      label: "Anti-spam exempt",
      groups: [],
      isDefault: true,
    };
    render({
      ...g,
      updatedAt: null,
      version: 0,
      via: "",
      sections: [mode, { ...ex, scopes: [line] }],
    });
    await screen.findByText(pseudo("No groups"));
    await screen.findByText(pseudo("Default"));
    expectNoEnglish(renderedTexts(), values);
  });
});
