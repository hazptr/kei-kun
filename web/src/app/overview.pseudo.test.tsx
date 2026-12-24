import { screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, it, vi } from "vitest";
import type { ModuleStatus } from "@/api/gen/dashboard";
import {
  apiError,
  fakeApi,
  host,
  me,
  moduleRow,
  problem,
  refetched,
  renderApp,
  status,
} from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { accessDoc } from "./access-fixtures";
import { formatStarted } from "./format";
import { statusKey } from "./query";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const now = "2026-12-23T16:45:00Z";

const modules: ModuleStatus[] = [
  moduleRow({ module: "antispam", mode: "shadow" }),
  moduleRow({
    module: "tags",
    mode: "on",
    state: "degraded",
    problems: [
      problem({
        text: "HTTP 404",
        retry: "2026-12-09T12:31:00Z",
        fix: { invite: "", join: false, group: "tags", key: "", title: "Tags" },
        part: "",
      }),
      problem({
        text: "HTTP 404",
        fix: { invite: "https://example.com", join: false, group: "", key: "", title: "" },
        part: "",
      }),
    ],
    silent: [{ key: "github.hints", label: "Issue hints: Shadow" }],
    queues: [
      {
        label: "Replies",
        waiting: 3,
        max: 9,
        bytes: 2000,
        oldestAt: "2026-12-09T12:31:00Z",
        dropped: 71,
        droppedProtected: 72,
        failed: 73,
        expired: 74,
      },
      {
        label: "Replies",
        waiting: 0,
        max: 9,
        bytes: 0,
        oldestAt: null,
        dropped: 0,
        droppedProtected: 0,
        failed: 0,
        expired: 0,
      },
    ],
    host: { ...host, handled: 75 },
  }),
  moduleRow({ module: "levels", mode: "off" }),
  moduleRow({ module: "router", state: "down", problems: [problem({ state: "down" })] }),
];

// Data shown as it comes: what the server renders of the report, the version,
// the bot and the viewer.
const values = [
  formatStarted("2026-12-09T12:31:00Z"),
  formatStarted(now),
  // English until ADR 0007's catalogs (strings.ts, relativeTime).
  "2 weeks ago",
  "71",
  "72",
  "73",
  "74",
  "75",
  "Issue hints: Shadow",
  "HTTP 404",
  "Slow",
  "Replies",
  "Tags",
  "antispam",
  "levels",
  "router",
  "v1.2.3",
  "tags",
  "Helper",
  "Rowan",
];

describe("overview in en-XA", () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse(now) });
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  const app = (over: Parameters<typeof fakeApi>[0]) =>
    renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(
            me({ sections: [{ name: "settings", title: "Tags", cap: "dashboard.use" }] }),
          ),
        ...over,
      }),
    );

  it("leaves no English, details, modes and silent switches included", async () => {
    const gateway = { state: "Resuming", latencyMs: 0 };
    const doc = accessDoc();
    doc.groups = doc.groups.map((g) => (g.id === "moderators" ? { ...g, roles: [] } : g));
    const get = <T,>() => Promise.resolve(doc as T);
    const { user } = app({ get, status: () => Promise.resolve(status({ modules, gateway })) });
    await screen.findByText(pseudo("{count} problems", { count: 5 }));
    for (const b of screen.getAllByRole("button", { expanded: false })) {
      await user.click(b);
    }
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English when all is well, when answers stop and without health", async () => {
    let fail = false;
    const { queryClient, unmount } = app({
      status: () => (fail ? Promise.reject(apiError(0, "network")) : Promise.resolve(status())),
    });
    await screen.findByText(pseudo("All OK"));
    expectNoEnglish(renderedTexts(), values);
    fail = true;
    await refetched(queryClient, statusKey);
    await screen.findByText(pseudo("Server unreachable"));
    expectNoEnglish(renderedTexts(), values);
    unmount();
    app({ me: () => Promise.resolve(me({ caps: ["dashboard.use"] })) });
    await screen.findByText(pseudo("No health access"));
    expectNoEnglish(renderedTexts(), values);
  });
});
