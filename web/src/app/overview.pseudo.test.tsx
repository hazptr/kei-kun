import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import type { ModuleStatus } from "@/api/gen/dashboard";
import { fakeApi, host, me, moduleRow, problem, renderApp, status } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { formatStarted } from "./format";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const modules: ModuleStatus[] = [
  moduleRow({ module: "antispam", mode: "shadow" }),
  moduleRow({
    module: "tags",
    mode: "on",
    state: "degraded",
    problems: [
      problem({
        text: "HTTP 404",
        fix: { invite: "", join: false, group: "tags", key: "", title: "Tags" },
      }),
      problem({
        text: "HTTP 404",
        fix: { invite: "https://example.com", join: false, group: "", key: "", title: "" },
      }),
    ],
    silent: [{ key: "tags.shadow", label: "Prefix: silent" }],
    queues: [
      {
        label: "Replies",
        waiting: 3,
        max: 9,
        bytes: 2000,
        oldestAt: "2026-12-09T12:31:00Z",
        dropped: 1,
        droppedProtected: 1,
        failed: 1,
        expired: 1,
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
    host: { ...host, handled: 3 },
  }),
  moduleRow({ module: "levels", mode: "off" }),
  moduleRow({ module: "router", state: "down", problems: [problem({ state: "down" })] }),
];

// Data shown as it comes: what the server renders of the report, the version,
// the bot and the viewer.
const values = [
  formatStarted("2026-12-09T12:31:00Z"),
  "Prefix: silent",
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
  it("leaves no English, modes and silent switches included", async () => {
    renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(
            me({ sections: [{ name: "settings", title: "Tags", cap: "dashboard.use" }] }),
          ),
        status: () => Promise.resolve(status({ modules })),
      }),
    );
    await screen.findByText(pseudo("{module} · Shadow", { module: "antispam" }));
    await screen.findByText(
      pseudo("{module} · {labels}", { module: "tags", labels: "Prefix: silent" }),
    );
    expectNoEnglish(renderedTexts(), values);
  });
});
