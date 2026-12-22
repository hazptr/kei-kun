import { screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ModuleStatus } from "@/api/gen/dashboard";
import { fakeApi, host, me, moduleRow, problem, renderApp, status } from "@/test/app";
import { ApiError } from "./api";
import { formatUptime } from "./format";

const queue = {
  waiting: 0,
  max: 1000,
  bytes: 0,
  oldestAt: null,
  dropped: 0,
  droppedProtected: 0,
  failed: 0,
  expired: 0,
};

const text = (value: string) => ({ text: value });

const modules: ModuleStatus[] = [
  moduleRow({
    module: "antispam",
    label: "Anti-spam",
    mode: "shadow",
    groups: [
      {
        title: null,
        state: "ok",
        figures: [
          { label: "Cases", value: text("4"), headline: true },
          { label: "Last case", value: { text: "", at: "2026-12-12T16:35:00Z" }, headline: false },
        ],
      },
      {
        title: { text: "owner/repo", url: "https://github.com/owner/repo" },
        state: "degraded",
        figures: [{ label: "Read", value: { text: "3 / 8", n: 3, of: 8 }, headline: false }],
      },
    ],
    queues: [
      { ...queue, label: "Actions" },
      {
        ...queue,
        label: "Images",
        waiting: 612,
        max: 1000,
        bytes: 2458,
        oldestAt: "2026-12-12T16:43:00Z",
        dropped: 7,
        failed: 2,
      },
    ],
    host: { ...host, handled: 9412 },
  }),
  moduleRow({
    module: "modlog",
    label: "Mod log",
    mode: "on",
    state: "degraded",
    problems: [problem({ text: "Queue full" })],
    host: {
      ...host,
      handled: 3,
      errors: 2,
      queuedBytes: 3 * 1048576 + 104858,
      droppedProtected: 4,
    },
  }),
  moduleRow({
    module: "tags",
    label: "Tags",
    mode: "on",
    state: "down",
    problems: [problem({ state: "down", text: "Invalid settings" })],
  }),
];

function rows() {
  return within(screen.getByRole("list", { name: "Modules" })).getAllByRole("listitem");
}

describe("overview", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("shows each module's state, figures, queues and counters", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse("2026-12-12T16:45:00Z") });
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules })) }));
    await screen.findByRole("list", { name: "Modules" });
    const [spam, log, tags] = rows();
    expect(within(spam as HTMLElement).getByText("OK")).toBeDefined();
    expect(within(spam as HTMLElement).getByText("Shadow")).toBeDefined();
    expect(spam?.textContent).toContain("Cases: 4");
    expect(spam?.textContent).toContain("Last case: 10 minutes ago");
    expect(
      within(spam as HTMLElement)
        .getByRole("link", { name: "owner/repo (opens in a new tab)" })
        .getAttribute("href"),
    ).toBe("https://github.com/owner/repo");
    expect(spam?.textContent).toContain("Read: 3 / 8");
    expect(spam?.textContent).toContain("Actions: Idle");
    expect(spam?.textContent).toContain(
      `Images: 612 / ${(1000).toLocaleString()}Oldest: 2 minutes agoQueued size: ${(2.4).toLocaleString()} KiBDropped: 7Failed: 2`,
    );
    expect(spam?.textContent).not.toContain("Expired");
    expect(spam?.textContent).toContain(`Handled: ${(9412).toLocaleString()}`);
    expect(spam?.textContent).not.toContain("Errors");
    expect(within(log as HTMLElement).getByText("Degraded")).toBeDefined();
    expect(log?.textContent).toContain("Errors: 2");
    expect(log?.textContent).toContain(`Queued size: ${(3.1).toLocaleString()} MiB`);
    expect(log?.textContent).toContain("Dropped protected: 4");
    expect(within(tags as HTMLElement).getByText("Down")).toBeDefined();
  });

  it("shows a small queue's bytes in KiB", async () => {
    const small: ModuleStatus[] = [
      moduleRow({ module: "a", host: { ...host, queued: 1, queuedBytes: 2458 } }),
      moduleRow({ module: "b", host: { ...host, queued: 1, queuedBytes: 300 } }),
      moduleRow({ module: "c", host: { ...host, queued: 9, queuedBytes: 1048575 } }),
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

  it("raises banners for problems, worst first, Shadow and silent switches", async () => {
    const withSilent: ModuleStatus[] = [
      ...modules,
      moduleRow({
        module: "levels",
        label: "Levels",
        mode: "on",
        silent: [{ key: "levels.shadow", label: "Roles and announcements: silent" }],
      }),
    ];
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules: withSilent })) }));
    await screen.findByRole("list", { name: "Modules" });
    const banners = screen.getAllByRole("status");
    expect(banners.map((b) => b.textContent)).toEqual([
      "Tags · DownInvalid settings",
      "Mod log · DegradedQueue full",
      "Anti-spam · Shadow",
      "Levels · Roles and announcements: silent",
    ]);
  });

  it("shows an Off module as Off alone, in no count or banner", async () => {
    const off: ModuleStatus[] = [
      moduleRow({ module: "a", mode: "on" }),
      moduleRow({
        module: "b",
        mode: "off",
        state: "down",
        problems: [problem({ state: "down" })],
        silent: [{ key: "b.x", label: "X: silent" }],
      }),
      moduleRow({ module: "core" }),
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

describe("overview fixes", () => {
  const invite =
    "https://discord.com/oauth2/authorize?client_id=1&scope=bot+applications.commands&permissions=8&guild_id=2&disable_guild_select=true";
  const newTab = "(opens in a new tab)";
  const grantFix = { invite, join: false, group: "", key: "", title: "" };
  const permissions = moduleRow({
    module: "permissions",
    label: "Permissions",
    state: "degraded",
    problems: [problem({ text: "Missing: Kick Members, Ban Members", fix: grantFix })],
  });
  const commands = moduleRow({
    module: "cmdsync",
    label: "Slash commands",
    state: "degraded",
    problems: [problem({ text: "Commands not registered", fix: grantFix })],
  });
  const show = (...rows: ModuleStatus[]) =>
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules: rows })) }));

  function banner(title: string): HTMLElement {
    return screen
      .getByText(title, { selector: "[data-slot=alert-title]" })
      .closest("[data-slot=alert]") as HTMLElement;
  }

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("links the invite and copies it", async () => {
    const { user } = show(permissions);
    await screen.findByText("Missing: Kick Members, Ban Members");
    const b = banner("Permissions · Degraded");
    const grant = within(b).getByRole("link", {
      name: `Grant permissions ${newTab} Permissions · Degraded`,
    });
    expect(grant.getAttribute("href")).toBe(invite);
    expect(grant.getAttribute("target")).toBe("_blank");
    expect(grant.getAttribute("rel")).toBe("noopener noreferrer");

    await user.click(within(b).getByRole("button", { name: "Copy link Permissions · Degraded" }));
    expect(await navigator.clipboard.readText()).toBe(invite);
    const said = await within(b).findByText("Copied");
    expect(said.getAttribute("aria-live")).toBe("polite");
    expect(screen.getAllByText("Copied")).toHaveLength(1);
    expect(document.body.textContent).not.toContain("discord.com");
  });

  it("says when the copy fails", async () => {
    const { user } = show(permissions);
    await screen.findByText("Permissions · Degraded");
    vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("denied"));
    await user.click(screen.getByRole("button", { name: /^Copy link/ }));
    expect(await screen.findByText("Copy failed")).toBeDefined();
  });

  it("has no copy button without a clipboard", async () => {
    show(permissions);
    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
    await screen.findByText("Permissions · Degraded");
    expect(screen.getByRole("link", { name: /^Grant permissions/ })).toBeDefined();
    expect(screen.queryByRole("button", { name: /^Copy link/ })).toBeNull();
  });

  it("adds the bot to the server when it isn't in it", async () => {
    show(
      moduleRow({
        module: "permissions",
        label: "Permissions",
        state: "down",
        problems: [
          problem({ state: "down", text: "Not in the server", fix: { ...grantFix, join: true } }),
        ],
      }),
    );
    expect(await screen.findByRole("link", { name: /^Add to server/ })).toBeDefined();
    expect(screen.queryByRole("link", { name: /^Grant permissions/ })).toBeNull();
  });

  it("gives two banners' controls distinct names", async () => {
    show(permissions, commands);
    await screen.findByText("Permissions · Degraded");
    const names = [/^Grant permissions .* Permissions/, /^Grant permissions .* Slash commands/];
    for (const name of names) {
      expect(screen.getByRole("link", { name })).toBeDefined();
    }
    expect(screen.getAllByRole("button", { name: /^Copy link/ })).toHaveLength(2);
  });

  it("shows no fix for a problem without one", async () => {
    show(moduleRow({ module: "x", label: "X", state: "degraded", problems: [problem()] }));
    await screen.findByText("X · Degraded");
    expect(within(banner("X · Degraded")).queryByRole("link")).toBeNull();
    expect(within(banner("X · Degraded")).queryByRole("button")).toBeNull();
  });

  const setting = (group: string, key: string, title: string) => ({
    invite: "",
    join: false,
    group,
    key,
    title,
  });
  const extensions = moduleRow({
    module: "extensions",
    label: "Extension index",
    state: "degraded",
    problems: [
      problem({
        subject: { text: "Main", url: "https://example.com/index.json" },
        text: "HTTP 404",
        retry: "2026-12-12T16:50:00Z",
        fix: setting("extensions", "repositories", "Extensions"),
      }),
      problem({
        subject: text("Beta"),
        text: "HTTP 500",
        fix: setting("extensions", "repositories", "Extensions"),
      }),
      problem({ text: "Invalid", fix: setting("access", "groups", "Access") }),
    ],
  });
  const settingsSection = { name: "settings", title: "Settings", cap: "settings.view" };

  it("names what a problem is about, its next try and the settings that fix it, once", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse("2026-12-12T16:45:00Z") });
    renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(
            me({ caps: ["dashboard.use", "settings.view"], sections: [settingsSection] }),
          ),
        status: () => Promise.resolve(status({ modules: [extensions] })),
      }),
    );
    await screen.findByText("Extension index · Degraded");
    const b = banner("Extension index · Degraded");
    expect(
      within(b)
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual([`Main ${newTab}: HTTP 404 · Retry: in 5 minutes`, "Beta: HTTP 500", "Invalid"]);
    const links = within(b)
      .getAllByRole("link")
      .map((l) => [l.textContent, l.getAttribute("href")]);
    expect(links.slice(1)).toEqual([
      ["Extensions settings", "/m/settings/extensions"],
      ["Access settings", "/access"],
    ]);
  });

  it("links no settings for a viewer without them", async () => {
    show(extensions);
    await screen.findByText("Extension index · Degraded");
    expect(screen.queryByRole("link", { name: /settings$/ })).toBeNull();
  });
});
