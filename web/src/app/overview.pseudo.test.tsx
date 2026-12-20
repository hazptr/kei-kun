import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import type { ModuleStatus } from "@/api/gen/dashboard";
import { fakeApi, host, renderApp, status } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { formatStarted } from "./format";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const modules: ModuleStatus[] = [
  { module: "antispam", mode: "shadow", state: "ok", detail: "", silent: [], fields: [], host },
  {
    module: "tags",
    mode: "on",
    state: "degraded",
    detail: "",
    silent: [{ key: "tags.shadow", label: "Prefix: silent" }],
    fields: [],
    host: { ...host, handled: 3 },
  },
  { module: "levels", mode: "off", state: "ok", detail: "", silent: [], fields: [], host },
  { module: "router", mode: "", state: "down", detail: "", silent: [], fields: [], host },
];

// Data shown as it comes: module names, silent labels (rendered by the server), the version,
// the bot and the viewer.
const values = [
  formatStarted("2026-12-09T12:31:00Z"),
  "Prefix: silent",
  "antispam",
  "levels",
  "router",
  "v1.2.3",
  "tags",
  "Helper",
  "Rowan",
  "R",
];

describe("overview in en-XA", () => {
  it("leaves no English, modes and silent switches included", async () => {
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules })) }));
    await screen.findByText(pseudo("{module} · Shadow", { module: "antispam" }));
    await screen.findByText(
      pseudo("{module} · {labels}", { module: "tags", labels: "Prefix: silent" }),
    );
    expectNoEnglish(renderedTexts(), values);
  });
});
