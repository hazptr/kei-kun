import { fireEvent, screen } from "@testing-library/react";
import { afterEach, describe, it, vi } from "vitest";
import "@/app/App"; // before a section, which the app's shell finds
import { CapMemberData } from "@/api/gen/dashboard";
import type { Cases } from "@/api/gen/mod";
import type { MemberEvent, Profile } from "@/api/gen/modlog";
import { section as modSection } from "@/sections/mod/routes";
import { section as modlogSection } from "@/sections/modlog/routes";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { fullTime } from "./list";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const ana = "1188000000000000472";
const mod = "1100000000000000001";

afterEach(() => {
  vi.useRealTimers();
});

function event(over: Partial<MemberEvent>): MemberEvent {
  return {
    id: 1,
    kind: "joined",
    at: "2026-12-01T10:00:00Z",
    names: { username: "ana", globalName: null, nick: null },
    before: null,
    moderatorId: null,
    reason: null,
    case: null,
    rejoin: false,
    bypass: false,
    pending: false,
    ...over,
  };
}

describe("member page in en-XA", () => {
  it("leaves no English in Delete data", async () => {
    renderApp(
      fakeApi({
        me: () => Promise.resolve({ ...me({}), caps: ["dashboard.use", CapMemberData] }),
        get: <T,>() => Promise.resolve({ items: [] } as T),
      }),
      { path: `/members/${ana}` },
    );
    fireEvent.click(await screen.findByRole("button", { name: pseudo("Delete data") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), [ana, "Helper", "Rowan"]);
  });

  it("leaves no English", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: new Date("2026-12-13T18:00:00Z") });
    const profile: Profile = {
      person: { id: ana, name: "ana", avatar: "", left: false },
      inServer: true,
      left: false,
      joinedAt: "2025-03-01T10:00:00Z",
      createdAt: "2019-07-01T10:00:00Z",
      events: {
        items: [
          event({ id: 5, kind: "banned", moderatorId: mod, reason: "spam", case: 42 }),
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
        next: "more",
      },
      people: { [mod]: { id: mod, name: "Rowan", avatar: "", left: false } },
    };
    const cases: Cases = { items: [], next: "", people: {} };
    renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(
            me({
              sections: [
                { name: "modlog", title: "Messages", cap: "dashboard.use" },
                { name: "mod", title: "Moderation", cap: "dashboard.use" },
              ],
            }),
          ),
        get: <T,>(path: string) => {
          if (path.endsWith("/channels")) {
            return Promise.resolve({ channels: [] } as T);
          }
          if (path.startsWith("/api/m/mod/cases")) {
            return Promise.resolve(cases as T);
          }
          if (path.startsWith("/api/m/mod/active/")) {
            return Promise.resolve({ items: [], next: "", total: 0, people: {} } as T);
          }
          if (path.startsWith("/api/m/modlog/messages")) {
            return Promise.resolve({
              items: [],
              next: "",
              people: {},
              from: "2026-12-06T18:00:00Z",
              threads: {},
            } as T);
          }
          return Promise.resolve(profile as T);
        },
      }),
      { path: `/members/${ana}`, sections: [modlogSection, modSection] },
    );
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
