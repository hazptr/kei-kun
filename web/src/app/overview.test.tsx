import { screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ModuleStatus } from "@/api/gen/dashboard";
import { fakeApi, host, renderApp, status } from "@/test/app";
import { ApiError } from "./api";
import { formatUptime } from "./format";

const modules: ModuleStatus[] = [
  {
    module: "antispam",
    state: "ok",
    detail: "",
    shadow: true,
    fields: [{ name: "Shadow mode", value: "on" }],
    host: { ...host, handled: 9412 },
  },
  {
    module: "modlog",
    state: "degraded",
    detail: "queue full",
    shadow: false,
    fields: [],
    host: { ...host, handled: 3, errors: 2 },
  },
  {
    module: "tags",
    state: "down",
    detail: "invalid settings",
    shadow: false,
    fields: [],
    host,
  },
];

function rows() {
  return within(screen.getByRole("list", { name: "Modules" })).getAllByRole("listitem");
}

describe("overview", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("shows each module's state, detail, fields and counters", async () => {
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules })) }));
    await screen.findByRole("list", { name: "Modules" });
    const [spam, log, tags] = rows();
    expect(within(spam as HTMLElement).getByText("OK")).toBeDefined();
    expect(spam?.textContent).toContain("Shadow mode: on");
    expect(spam?.textContent).toContain(`Handled: ${(9412).toLocaleString()}`);
    expect(spam?.textContent).not.toContain("Errors");
    expect(within(log as HTMLElement).getByText("Degraded")).toBeDefined();
    expect(log?.textContent).toContain("queue full");
    expect(log?.textContent).toContain("Errors: 2");
    expect(within(tags as HTMLElement).getByText("Down")).toBeDefined();
  });

  it("raises banners for shadow mode and down modules", async () => {
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules })) }));
    await screen.findByRole("list", { name: "Modules" });
    const banners = screen.getAllByRole("status");
    expect(banners.map((b) => b.textContent)).toEqual([
      "antispam · Shadow mode: on",
      "tags · Downinvalid settings",
    ]);
  });

  it("takes shadow mode from the flag, not from the fields' text", async () => {
    const flagged: ModuleStatus[] = [
      { module: "a", state: "ok", detail: "", shadow: true, fields: [], host },
      {
        module: "b",
        state: "ok",
        detail: "",
        shadow: false,
        fields: [{ name: "Shadow mode", value: "on" }],
        host,
      },
    ];
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules: flagged })) }));
    await screen.findByRole("list", { name: "Modules" });
    expect(screen.getAllByRole("status").map((b) => b.textContent)).toEqual([
      "a · Shadow mode: on",
    ]);
  });

  it("shows the gateway, uptime, module count and version", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse("2026-12-12T16:45:00Z") });
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules })) }));
    await screen.findByText("Connected");
    expect(screen.getByText("Heartbeat: 42 ms")).toBeDefined();
    expect(screen.getByText("3d 4h")).toBeDefined();
    expect(screen.getByText("1 / 3 OK")).toBeDefined();
    expect(screen.getByText("Degraded: 1 · Down: 1")).toBeDefined();
    expect(screen.getByText("v1.2.3")).toBeDefined();
  });

  it("labels a gateway state it doesn't know as Unknown", async () => {
    const gateway = { state: "Sleeping", latencyMs: 0 };
    renderApp(fakeApi({ status: () => Promise.resolve(status({ gateway })) }));
    expect(await screen.findByText("Unknown")).toBeDefined();
  });

  it("names a gateway that isn't connected", async () => {
    const gateway = { state: "Disconnected", latencyMs: 0 };
    renderApp(fakeApi({ status: () => Promise.resolve(status({ gateway })) }));
    expect(await screen.findByText("Disconnected")).toBeDefined();
    expect(screen.queryByText(/Heartbeat/)).toBeNull();
  });

  it("says when there are no modules", async () => {
    renderApp(fakeApi());
    expect(await screen.findByText("No modules")).toBeDefined();
  });

  it("shows loading until the status arrives", async () => {
    renderApp(fakeApi({ status: () => new Promise(() => undefined) }));
    await screen.findByRole("heading", { name: "Overview" });
    expect(screen.getByRole("status").textContent).toBe("Loading");
  });

  it("shows the server's message on failure and retries", async () => {
    const statusFn = vi
      .fn()
      .mockRejectedValueOnce(
        new ApiError(500, {
          code: "internal",
          message: "Internal error",
          fields: [],
          requestId: "r-9",
        }),
      )
      .mockResolvedValue(status());
    const { user } = renderApp(fakeApi({ status: statusFn }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Internal error Request ID: r-9");
    await user.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No modules")).toBeDefined();
  });
});

describe("formatUptime", () => {
  const start = "2026-12-12T00:00:00Z";
  const at = (iso: string) => Date.parse(iso);
  it.each([
    ["2026-12-12T00:00:30Z", "0m"],
    ["2026-12-12T00:12:00Z", "12m"],
    ["2026-12-12T04:12:00Z", "4h 12m"],
    ["2026-12-15T04:12:00Z", "3d 4h"],
    ["2026-12-11T00:00:00Z", "0m"],
  ])("at %s is %s", (now, want) => {
    expect(formatUptime(start, at(now))).toBe(want);
  });

  it("is empty for an unreadable time", () => {
    expect(formatUptime("x", 0)).toBe("");
  });
});
