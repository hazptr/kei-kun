import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { type Access, PathAccess } from "@/api/gen/accessapi";
import type { Group, Patch } from "@/api/gen/settingsapi";
import { accessDoc } from "@/app/access-fixtures";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { channels, field, group, quiet, roles, scopesGroup } from "@/test/settings";
import { channelsPath, groupPath, groupsPath, rolesPath } from "./model";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

function render(g: Group, sent: Patch[] = [], access?: Access) {
  const data: Record<string, unknown> = {
    ...quiet,
    [groupsPath]: { groups: [g] },
    [channelsPath]: { channels },
    [rolesPath]: { roles },
    [PathAccess]: access,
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
  "No anti-spam for",
  "Moderators",
  "antispam.exempt",
  "Settings",
  "Anti-spam",
  "antispam",
  "shadow",
  "Shadow mode",
  "Mode",
  "Exceptions",
  "Staff",
  "Helpers",
  "Mods",
  "Reaches @everyone",
  "Rowan",
  "Helper", // the bot
];

describe("multi-line text in en-XA", () => {
  it("shows the placeholder when empty and sends the text trimmed, not refused", async () => {
    const sent: Patch[] = [];
    const { user } = render(noticeGroup(), sent);
    await screen.findByRole("form", { name: "Anti-spam" });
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
    await screen.findByRole("form", { name: "Anti-spam" });
    await user.type(screen.getByRole("textbox", { name: "Notice text" }), "{Enter}");
    expect(screen.queryByRole("region", { name: pseudo("Changes") })).toBeNull();
  });
});

describe("settings list of members in en-XA", () => {
  it("leaves no English: changed, reset, its reason and the keys shown", async () => {
    const doc = accessDoc();
    const [scope] = doc.declarers[0]?.scopes ?? [];
    if (scope === undefined) {
      throw new Error("no list");
    }
    const exempt = { ...scope, id: "antispam.exempt", label: "No anti-spam for" };
    const scopes = [{ ...exempt, ignored: "Reaches @everyone" }];
    doc.declarers = [{ name: "antispam", title: "Anti-spam", caps: [], scopes }];
    const { user } = render(
      group({ ...scopesGroup(), updatedAt: null, version: 0, via: "" }),
      [],
      doc,
    );
    await user.click(await screen.findByRole("button", { name: pseudo("Add role or group") }));
    await user.click(await screen.findByRole("option", { name: "Mods" }));
    expectNoEnglish(renderedTexts(), values);
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("switch", { name: pseudo("Show setting IDs") }));
    await screen.findByText("antispam.exempt");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English where it can't be changed, with nobody in it", async () => {
    const doc = accessDoc();
    const [scope] = doc.declarers[0]?.scopes ?? [];
    if (scope === undefined) {
      throw new Error("no list");
    }
    const members = { groups: [], roles: [] };
    const scopes = [{ ...scope, id: "antispam.exempt", members, changed: true, editable: false }];
    doc.declarers = [{ name: "antispam", title: "Anti-spam", caps: [], scopes }];
    render(group({ ...scopesGroup(), updatedAt: null, version: 0, via: "" }), [], doc);
    await screen.findByText(pseudo("Nobody"));
    expectNoEnglish(renderedTexts(), values);
  });
});
