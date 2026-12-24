import { screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Person } from "@/api/gen/people";
import type { ImportReport, Roles, Tag, Tags } from "@/api/gen/tags";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { tagFills } from "@/components/fill-ins";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const sora = "1188000000000000101";
const rowan = "1100000000000000001";
const now = new Date(2026, 11, 13, 18, 0);
const created = new Date(2026, 11, 1, 10, 0).toISOString();
const updated = new Date(2026, 11, 12, 9, 0).toISOString();
const helper = "1188000000000000600";
const gone = "1188000000000000699";
const people: Record<string, Person> = {
  [sora]: { id: sora, name: "sora", avatar: "", left: false },
  [rowan]: { id: rowan, name: "Rowan", avatar: "", left: false },
};

const list: Tags = {
  items: [
    {
      id: 5,
      name: "faq",
      aliases: ["questions"],
      preview: "read the pins",
      ownerId: sora,
      uses: 1234,
      updatedAt: updated,
      review: true,
      allowedRoles: [helper, gone],
      deleteCall: true,
      embed: true,
    },
  ],
  next: "c1",
  people,
};

const tag: Tag = {
  id: 5,
  name: "faq",
  aliases: ["questions"],
  content: "read the pins",
  embed: {
    title: "Pins",
    description: "two pins",
    fields: [{ name: "Where", value: "here", inline: true }],
    footer: { text: "by staff" },
    image: { url: "https://example.com/a.png" },
  },
  reviewNotes: ["{random}: random choice"],
  ownerId: sora,
  uses: 1234,
  createdAt: created,
  updatedAt: updated,
  updatedBy: rowan,
  review: true,
  allowedRoles: [helper, gone],
  deleteCall: true,
  people,
};

const roles: Roles = { roles: [{ id: helper, name: "Helper", color: 0, position: 1 }] };

function render(path: string) {
  return renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(me({ sections: [{ name: "tags", title: "Tags", cap: "dashboard.use" }] })),
      get: <T,>(p: string) =>
        Promise.resolve((p.endsWith("/5") ? tag : p.endsWith("/roles") ? roles : list) as T),
    }),
    { path, sections: [section] },
  );
}

// Data shown as it comes: the server's section title, names, the body, numbers, times.
const values = [
  "Tags",
  "Rowan",
  "Helper",
  "sora",
  "faq",
  "questions",
  "read the pins",
  "Pins",
  "two pins",
  "||",
  "Where",
  "here",
  "by staff",
  "https://example.com/a.png",
  "tags.json",
  "dry.json",
  "guide",
  "{delete}: Delete command message",
  "{random}: random choice",
  "entry 3: no name, skipped",
  (1234).toLocaleString(),
  relativeTime(created, now.getTime()),
  relativeTime(updated, now.getTime()),
  fullTime(created),
  fullTime(updated),
];

afterEach(() => {
  vi.useRealTimers();
});

describe("tags section in en-XA", () => {
  it("leaves no English in the list", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    render("/m/tags");
    await screen.findByRole("heading", { name: pseudo("Tags"), level: 1 });
    await screen.findByText("read the pins");
    await waitFor(() => expect(document.body.textContent).toContain("Helper"));
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English on the tag page", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const { user } = render("/m/tags/5");
    await screen.findByRole("heading", { name: "faq", level: 1 });
    await user.click(screen.getByRole("button", { name: pseudo("Add alias") }));
    await waitFor(() => expect(document.body.textContent).toContain("Helper"));
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Edit") }));
    await screen.findByRole("checkbox", { name: pseudo("Delete command message") });
    await user.click(screen.getByRole("button", { name: pseudo("Add role") }));
    await screen.findByRole("option", { name: "Helper" });
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the new tag form", async () => {
    const { user } = render("/m/tags/new");
    await screen.findByRole("heading", { name: pseudo("New tag"), level: 1 });
    await user.click(screen.getByRole("button", { name: pseudo("Add embed") }));
    for (const part of ["Color", "Author", "Fields", "Images", "Footer"]) {
      await user.click(screen.getByRole("button", { name: pseudo(part) }));
    }
    await user.click(screen.getByRole("button", { name: pseudo("Add field") }));
    await user.type(screen.getByRole("textbox", { name: pseudo("Text") }), "||");
    await user.paste("Pins|| two pins");
    await screen.findByRole("button", { name: pseudo("Spoiler") });
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getAllByRole("button", { name: pseudo("Placeholders") })[0] as Element);
    await screen.findByRole("listbox", { name: pseudo("Placeholders") });
    const abouts = tagFills.map((f) => f.about());
    expectNoEnglish(tagFills.map((f) => f.plain?.about() ?? f.about()));
    expectNoEnglish(abouts);
    for (const about of abouts) {
      screen.getAllByText(about);
    }
  });

  it("leaves no English in the import report", async () => {
    const report: ImportReport = {
      dryRun: true,
      lines: [
        {
          action: "created",
          name: "guide",
          detail: "",
          translated: ["{delete}: Delete command message"],
          review: [],
        },
        {
          action: "conflict",
          name: "faq",
          detail: "",
          translated: [],
          review: ["{random}: random choice"],
        },
      ],
      warnings: ["entry 3: no name, skipped"],
      created: 1,
      replaced: 0,
      unchanged: 0,
      conflicts: 1,
      skipped: 0,
      aliases: 0,
    };
    const { user } = renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(
            me({
              caps: ["dashboard.use", "tags.manage", "tags.import"],
              sections: [{ name: "tags", title: "Tags", cap: "dashboard.use" }],
            }),
          ),
        send: <T,>() => Promise.resolve(report as T),
      }),
      { path: "/m/tags/import", sections: [section] },
    );
    await screen.findByRole("heading", { name: pseudo("Import tags"), level: 1 });
    await user.upload(
      screen.getByLabelText(pseudo("File")),
      new File(["{}"], "dry.json", { type: "application/json" }),
    );
    await user.click(screen.getByRole("button", { name: pseudo("Preview") }));
    await screen.findByText("entry 3: no name, skipped");
    expectNoEnglish(renderedTexts(), values);
  });
});
