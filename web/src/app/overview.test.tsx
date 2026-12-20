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
    mode: "shadow",
    silent: [],
    fields: [{ name: "Cases", value: "4" }],
    host: { ...host, handled: 9412 },
  },
  {
    module: "modlog",
    state: "degraded",
    detail: "queue full",
    mode: "on",
    silent: [],
    fields: [],
    host: {
      ...host,
      handled: 3,
      errors: 2,
      queuedBytes: 3 * 1048576 + 104858,
      droppedProtected: 4,
    },
  },
  {
    module: "tags",
    state: "down",
    detail: "invalid settings",
    mode: "on",
    silent: [],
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
    expect(within(spam as HTMLElement).getByText("Shadow")).toBeDefined();
    expect(spam?.textContent).toContain("Cases: 4");
    expect(spam?.textContent).toContain(`Handled: ${(9412).toLocaleString()}`);
    expect(spam?.textContent).not.toContain("Errors");
    expect(within(log as HTMLElement).getByText("Degraded")).toBeDefined();
    expect(log?.textContent).toContain("queue full");
    expect(log?.textContent).toContain("Errors: 2");
    expect(log?.textContent).toContain(`Queued size: ${(3.1).toLocaleString()} MiB`);
    expect(log?.textContent).toContain("Dropped protected: 4");
    expect(within(tags as HTMLElement).getByText("Down")).toBeDefined();
  });

  it("shows a small queue's bytes in KiB", async () => {
    const small: ModuleStatus[] = [
      {
        module: "a",
        state: "ok",
        detail: "",
        mode: "",
        silent: [],
        fields: [],
        host: { ...host, queued: 1, queuedBytes: 2458 },
      },
      {
        module: "b",
        state: "ok",
        detail: "",
        mode: "",
        silent: [],
        fields: [],
        host: { ...host, queued: 1, queuedBytes: 300 },
      },
      {
        module: "c",
        state: "ok",
        detail: "",
        mode: "",
        silent: [],
        fields: [],
        host: { ...host, queued: 9, queuedBytes: 1048575 },
      },
    ];
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules: small })) }));
    await screen.findByRole("list", { name: "Modules" });
    const [a, b, c] = rows();
    expect(a?.textContent).toContain(`Queued size: ${(2.4).toLocaleString()} KiB`);
    expect(b?.textContent).toContain(`Queued size: ${(0.3).toLocaleString()} KiB`);
    expect(c?.textContent).toContain(
      `Queued size: ${(1).toLocaleString(undefined, { minimumFractionDigits: 1 })} MiB`,
    );
  });

  it("raises banners for shadow mode, silent switches and down modules", async () => {
    const withSilent: ModuleStatus[] = [
      ...modules,
      {
        module: "levels",
        state: "ok",
        detail: "",
        mode: "on",
        silent: [{ key: "levels.shadow", label: "Roles and announcements: silent" }],
        fields: [],
        host,
      },
    ];
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules: withSilent })) }));
    await screen.findByRole("list", { name: "Modules" });
    const banners = screen.getAllByRole("status");
    expect(banners.map((b) => b.textContent)).toEqual([
      "antispam · Shadow",
      "levels · Roles and announcements: silent",
      "tags · Downinvalid settings",
    ]);
  });

  it("shows an Off module as Off alone, in no count or banner", async () => {
    const off: ModuleStatus[] = [
      { module: "a", state: "ok", detail: "", mode: "on", silent: [], fields: [], host },
      {
        module: "b",
        state: "down",
        detail: "Off",
        mode: "off",
        silent: [{ key: "b.x", label: "X: silent" }],
        fields: [],
        host,
      },
      { module: "core", state: "ok", detail: "", mode: "", silent: [], fields: [], host },
    ];
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules: off })) }));
    await screen.findByRole("list", { name: "Modules" });
    expect(screen.queryAllByRole("status")).toEqual([]);
    const [, b] = rows();
    expect(within(b as HTMLElement).getByText("Off")).toBeDefined();
    expect(b?.textContent).not.toContain("Down");
    expect(b?.textContent).not.toContain("silent");
    expect(screen.getByText("2 / 2 OK")).toBeDefined();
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

describe("overview invite banners", () => {
  const invite =
    "https://discord.com/oauth2/authorize?client_id=1&scope=bot+applications.commands&permissions=8&guild_id=2&disable_guild_select=true";
  const permissions = {
    inServer: true,
    checked: true,
    missing: ["Kick Members", "Ban Members"],
    inviteUrl: invite,
    channels: [],
  };
  const missingTitle = "Missing: Kick Members, Ban Members";
  const newTab = "(opens in a new tab)";

  function banner(title: string): HTMLElement {
    return screen
      .getByText(title, { selector: "[data-slot=alert-title]" })
      .closest("[data-slot=alert]") as HTMLElement;
  }

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("names the missing permissions with Grant permissions and a copy button", async () => {
    const { user } = renderApp(fakeApi({ status: () => Promise.resolve(status({ permissions })) }));
    await screen.findByText(missingTitle);
    const b = banner(missingTitle);
    const grant = within(b).getByRole("link", {
      name: `Grant permissions ${newTab} ${missingTitle}`,
    });
    expect(grant.getAttribute("href")).toBe(invite);
    expect(grant.getAttribute("target")).toBe("_blank");
    expect(grant.getAttribute("rel")).toBe("noopener noreferrer");

    await user.click(within(b).getByRole("button", { name: `Copy link ${missingTitle}` }));
    expect(await navigator.clipboard.readText()).toBe(invite);
    const said = await within(b).findByText("Copied");
    expect(said.getAttribute("aria-live")).toBe("polite");
    expect(screen.getAllByText("Copied")).toHaveLength(1);
    expect(document.body.textContent).not.toContain("discord.com");
  });

  it("says when the copy fails", async () => {
    const { user } = renderApp(fakeApi({ status: () => Promise.resolve(status({ permissions })) }));
    await screen.findByText(missingTitle);
    vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("denied"));
    await user.click(screen.getByRole("button", { name: /^Copy link/ }));
    expect(await screen.findByText("Copy failed")).toBeDefined();
  });

  it("has no copy button without a clipboard", async () => {
    renderApp(fakeApi({ status: () => Promise.resolve(status({ permissions })) }));
    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
    await screen.findByText(missingTitle);
    expect(screen.getByRole("link", { name: /^Grant permissions/ })).toBeDefined();
    expect(screen.queryByRole("button", { name: /^Copy link/ })).toBeNull();
  });

  it("shows the Missing banner alone when there is no link", async () => {
    renderApp(
      fakeApi({
        status: () => Promise.resolve(status({ permissions: { ...permissions, inviteUrl: "" } })),
      }),
    );
    await screen.findByText(missingTitle);
    expect(screen.queryByRole("link", { name: /^Grant permissions/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Copy link/ })).toBeNull();
  });

  it("raises Commands not registered with Grant permissions when Discord refused", async () => {
    renderApp(
      fakeApi({
        status: () =>
          Promise.resolve(
            status({
              permissions: { ...permissions, missing: [] },
              commands: { pending: true, refused: true },
            }),
          ),
      }),
    );
    await screen.findByText("Commands not registered", { selector: "[data-slot=alert-title]" });
    const b = banner("Commands not registered");
    const link = within(b).getByRole("link", {
      name: `Grant permissions ${newTab} Commands not registered`,
    });
    expect(link.getAttribute("href")).toBe(invite);
    expect(
      within(b).getByRole("button", { name: "Copy link Commands not registered" }),
    ).toBeDefined();
    expect(screen.queryByText(/^Missing:/)).toBeNull();
  });

  it("labels the commands banner Add to server when the bot isn't in the server", async () => {
    renderApp(
      fakeApi({
        status: () =>
          Promise.resolve(
            status({
              permissions: { ...permissions, inServer: false, checked: false, missing: [] },
              commands: { pending: true, refused: true },
            }),
          ),
      }),
    );
    expect(
      await screen.findByRole("link", { name: `Add to server ${newTab} Commands not registered` }),
    ).toBeDefined();
    expect(screen.queryByRole("link", { name: /^Grant permissions/ })).toBeNull();
  });

  it("raises Commands not registered without the button when the invite won't fix it", async () => {
    renderApp(
      fakeApi({
        status: () =>
          Promise.resolve(
            status({
              permissions: { ...permissions, missing: [] },
              commands: { pending: true, refused: false },
            }),
          ),
      }),
    );
    expect(
      await screen.findByText("Commands not registered", { selector: "[data-slot=alert-title]" }),
    ).toBeDefined();
    expect(screen.queryByRole("link", { name: /^Grant permissions/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Copy link/ })).toBeNull();
  });

  it("gives two banners' controls distinct names and never prints the link", async () => {
    renderApp(
      fakeApi({
        status: () =>
          Promise.resolve(status({ permissions, commands: { pending: true, refused: true } })),
      }),
    );
    await screen.findByText(missingTitle);
    const links = screen.getAllByRole("link", { name: /^Grant permissions/ });
    const buttons = screen.getAllByRole("button", { name: /^Copy link/ });
    expect(links).toHaveLength(2);
    expect(new Set(links.map((l) => l.getAttribute("aria-labelledby"))).size).toBe(2);
    expect(
      screen.getByRole("link", { name: `Grant permissions ${newTab} ${missingTitle}` }),
    ).toBeDefined();
    expect(
      screen.getByRole("link", { name: `Grant permissions ${newTab} Commands not registered` }),
    ).toBeDefined();
    expect(buttons).toHaveLength(2);
    expect(document.body.textContent).not.toContain("discord.com");
  });

  it("shows no banner with nothing missing and the commands registered", async () => {
    renderApp(
      fakeApi({
        status: () => Promise.resolve(status({ permissions: { ...permissions, missing: [] } })),
      }),
    );
    await screen.findByText("No modules");
    expect(screen.queryByRole("link", { name: /^Grant permissions/ })).toBeNull();
    expect(screen.queryByText("Commands not registered")).toBeNull();
  });
});
