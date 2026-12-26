import { fireEvent, screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import "@/app/App"; // before a section, which the app's shell finds
import { CapMemberData } from "@/api/gen/dashboard";
import { section as modSection } from "@/sections/mod/routes";
import { event, profile } from "@/sections/modlog/fixtures";
import { section as modlogSection } from "@/sections/modlog/routes";
import { ana, answering, me, renderApp, rowan, sectionOf, staff } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { fullTime } from "./list";

describe("member page in en-XA", () => {
  it("leaves no English in Delete data", async () => {
    const { api } = answering(me({ caps: ["dashboard.use", CapMemberData] }), () => ({
      items: [],
    }));
    renderApp(api, { path: `/members/${ana}` });
    fireEvent.click(await screen.findByRole("button", { name: pseudo("Delete data") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), [ana, "Helper", "Rowan"]);
  });

  it("leaves no English", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: new Date("2026-12-13T18:00:00Z") });
    const shown = profile(
      [
        event({ id: 5, kind: "banned", moderatorId: rowan, reason: "spam", case: 42 }),
        event({ id: 4, kind: "unbanned" }),
        event({ id: 3, kind: "kicked" }),
        event({
          id: 2,
          kind: "renamed",
          names: { username: "ana", globalName: null, nick: "anabel" },
          before: { username: "ana", globalName: null, nick: null },
        }),
        event({ id: 1, kind: "joined", rejoin: true, bypass: true, pending: true }),
        event({ id: 0, kind: "left" }),
      ],
      "more",
    );
    const empty = { items: [], next: "", total: 0, people: {} };
    const reads: [start: string, answer: unknown][] = [
      ["/api/m/modlog/channels", { channels: [] }],
      ["/api/m/mod/", empty],
      ["/api/m/modlog/messages", { ...empty, from: "2026-12-06T18:00:00Z", threads: {} }],
      ["", shown],
    ];
    const { api } = answering(
      staff([sectionOf("modlog", "Messages"), sectionOf("mod", "Moderation")]),
      (path) => reads.find(([start]) => path.startsWith(start))?.[1],
    );
    renderApp(api, { path: `/members/${ana}`, sections: [modlogSection, modSection] });
    await screen.findByRole("heading", { name: "ana", level: 1 });
    await screen.findByText(pseudo("Rejoin"));
    await screen.findAllByText(pseudo("No results."));
    await screen.findByText(pseudo("Nothing active"));
    // Data shown as it comes: the server's section titles, names, IDs, the reason; relative
    // times are Intl's (English until ADR 0007's catalogs, as on every page).
    expectNoEnglish(renderedTexts(), [
      "2 years ago",
      "7 years ago",
      "2 weeks ago",
      ...["2025-03-01T10:00:00Z", "2019-07-01T10:00:00Z", "2026-12-01T10:00:00Z"].map(fullTime),
      "Messages",
      "Moderation",
      "Rowan",
      "Helper",
      "ana",
      ana,
      "spam",
    ]);
  });
});
