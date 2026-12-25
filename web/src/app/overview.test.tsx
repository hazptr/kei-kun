import { act, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Me, ModuleStatus, Status } from "@/api/gen/dashboard";
import {
  apiError,
  fakeApi,
  feature,
  host,
  me,
  moduleRow,
  problem,
  refetched,
  renderApp,
  status,
} from "@/test/app";
import { accessDoc } from "./access-fixtures";
import { type Api, ApiError } from "./api";
import { formatUptime } from "./format";
import { pollMs, statusKey } from "./query";
import type { Section } from "./sections";

const now = "2026-12-12T16:45:00Z";
const newTab = "(opens in a new tab)";
const invite = "https://discord.com/oauth2/authorize?client_id=1&permissions=8&guild_id=2";
const text = (value: string) => ({ text: value });
const figure = (
  label: string,
  value: ModuleStatus["groups"][number]["figures"][number]["value"],
) => ({
  label,
  value,
  headline: false,
  technical: false,
});
const headline = (label: string, value: Parameters<typeof figure>[1]) => ({
  ...figure(label, value),
  headline: true,
});
const group = (...figures: ReturnType<typeof figure>[]) => ({ title: null, state: "ok", figures });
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
const settingFix = (name: string, key: string, title: string) => ({
  invite: "",
  join: false,
  group: name,
  key,
  title,
});
const inviteFix = { invite, join: false, group: "", key: "", title: "" };

const settingsSection = { name: "settings", title: "Settings", cap: "settings.view" };
const tabbed = { tabs: [{ path: "list", label: "tags.title", page: () => <p>List</p> }] } as const;
const sections: Section[] = [
  { name: "antispam", ...tabbed },
  { name: "extlookup", tabs: [] },
  { name: "levels", tabs: [] },
  { name: "github", tabs: [] },
  {
    name: "settings",
    featureTab: () => null,
    routes: [{ path: ":group", element: <p>Group page</p> }],
  },
  { name: "tags", ...tabbed },
];
/** A viewer with the settings and the tags pages. */
const editor = () =>
  me({
    caps: ["dashboard.health", "dashboard.use", "settings.view"],
    sections: [settingsSection, { name: "tags", title: "Tags", cap: "dashboard.use" }],
    features: ["tags", "antispam", "levels", "github", "extlookup"].map((name) =>
      feature({ name }),
    ),
  });

/** The overview over `modules`, for `viewer`. */
function show(modules: ModuleStatus[], over: Partial<Status> = {}, viewer: Me = me()) {
  return renderApp(
    fakeApi({
      me: () => Promise.resolve(viewer),
      status: () => Promise.resolve(status({ modules, ...over })),
    }),
    { sections },
  );
}

const verdict = async () => (await screen.findAllByRole("heading", { level: 2 }))[0] as HTMLElement;
const items = (name: string) =>
  [...screen.getByRole("list", { name, hidden: true }).children] as HTMLElement[];
const problems = () => items("Needs attention");
const heading = (row: HTMLElement | undefined) =>
  within(row as HTMLElement).getByRole("heading", { level: 3, hidden: true }).textContent;
/** A feature's details button. */
const toggle = (module: string) =>
  within(screen.getByRole("list", { name: "Features" })).queryByRole("button", {
    name: `Details ${module}`,
  });

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse(now) });
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const down = moduleRow({
  module: "levels",
  label: "Levels",
  mode: "on",
  group: "levels",
  state: "down",
  problems: [
    problem({
      state: "down",
      text: "Announcement channel must be a text channel",
      fix: settingFix("levels", "announce_channel", "Levels"),
    }),
  ],
});
const busy = moduleRow({
  module: "antispam",
  label: "Anti-spam",
  mode: "on",
  group: "antispam",
  state: "degraded",
  problems: [problem({ subject: text("Actions"), text: "612 waiting" })],
  queues: [{ ...queue, label: "Actions", waiting: 612 }],
});
const github = moduleRow({
  module: "github",
  label: "GitHub",
  mode: "on",
  group: "github",
  state: "degraded",
  problems: [
    problem({
      subject: { text: "example-org/app", url: "https://github.com/example-org/app" },
      text: "HTTP 404",
      retry: "2026-12-12T16:57:00Z",
      fix: settingFix("github", "repositories", "GitHub"),
    }),
    problem({
      subject: text("example-org/plugins"),
      text: "HTTP 500",
      retry: "2026-12-12T16:44:00Z",
      fix: settingFix("github", "repositories", "GitHub"),
    }),
  ],
});
const missingText = "Missing: Kick Members. Turn on in Server Settings → Roles → Helper";
const permissions = moduleRow({
  module: "permissions",
  label: "Permissions",
  state: "degraded",
  problems: [problem({ text: missingText })],
});
const commands = moduleRow({
  module: "cmdsync",
  label: "Slash commands",
  state: "degraded",
  problems: [problem({ text: "Commands not registered", fix: inviteFix })],
});

describe("the verdict", () => {
  it("is All OK with nothing wrong, an Off module left out", async () => {
    show([
      moduleRow({ module: "tags", label: "Tags", mode: "on" }),
      moduleRow({ ...down, mode: "off" }),
      moduleRow({ module: "access" }),
    ]);
    expect((await verdict()).textContent).toBe("All OK");
    expect(screen.queryByRole("list", { name: "Needs attention" })).toBeNull();
    expect(screen.queryByText("Down")).toBeNull();
  });

  it("counts what needs someone, Down first, then invite fixes, then the report's order", async () => {
    show([busy, github, down, commands]);
    expect((await verdict()).textContent).toBe("4 need attention");
    expect(problems().map(heading)).toEqual(["Levels", "Slash commands", "Anti-spam", "GitHub"]);
    const lines = (row: HTMLElement | undefined) =>
      within(row as HTMLElement)
        .getAllByRole("listitem")
        .map((l) => l.textContent);
    const [levels, cmds, , gh] = problems();
    expect(levels?.textContent).toContain("Down");
    expect(lines(levels)).toEqual(["Announcement channel must be a text channel"]);
    expect(lines(cmds)).toEqual(["Commands not registered"]);
    expect(lines(gh)).toEqual([
      `example-org/app ${newTab}: HTTP 404, next try in 12 minutes`,
      "example-org/plugins: HTTP 500, next try now",
    ]);
  });

  it("says so for one", async () => {
    show([permissions]);
    expect((await verdict()).textContent).toBe("1 needs attention");
  });

  it("links each settings group once, at the setting", async () => {
    show([busy, github, down], {}, editor());
    await verdict();
    const links = screen.getAllByRole("link", { name: / settings$/ });
    expect(links.map((l) => [l.textContent, l.getAttribute("href")])).toEqual([
      ["Levels settings", "/m/levels/settings#announce_channel"],
      ["GitHub settings", "/m/github/settings#repositories"],
    ]);
  });

  it("links the Access page for its problems", async () => {
    const access = moduleRow({
      module: "access",
      label: "Access",
      state: "degraded",
      problems: [problem({ fix: settingFix("access", "grants", "Access") })],
    });
    show([access], {}, editor());
    const link = await screen.findByRole("link", { name: "Access settings" });
    expect(link.getAttribute("href")).toBe("/access");
  });

  it("opens the details where the viewer has no settings or there is no fix", async () => {
    const { user } = show([busy, down]);
    await verdict();
    expect(screen.queryByRole("link", { name: / settings$/ })).toBeNull();
    const [, spam] = problems();
    await user.click(
      within(spam as HTMLElement).getByRole("button", { name: "Details Anti-spam" }),
    );
    const row = items("Features")[0] as HTMLElement;
    const button = within(row).getByRole("button", { name: "Details Anti-spam" });
    expect(button.getAttribute("aria-expanded")).toBe("true");
    expect(document.activeElement).toBe(button);
    expect(row.textContent).toContain("612 / 1,000");
  });

  it("opens the services for a service's details", async () => {
    const posts = moduleRow({
      module: "logpost",
      label: "Log posts",
      state: "degraded",
      problems: [problem()],
    });
    vi.spyOn(window, "innerWidth", "get").mockReturnValue(390);
    const { user } = show([posts]);
    await verdict();
    const services = screen.getByRole("button", { name: "Services 0 / 1 OK" });
    expect(services.getAttribute("aria-expanded")).toBe("false");
    const [row] = problems();
    await user.click(within(row as HTMLElement).getByRole("button", { name: "Details Log posts" }));
    expect(services.getAttribute("aria-expanded")).toBe("true");
    expect(document.activeElement?.id).toBe("details-of-logpost");
  });

  it("names the role for a missing permission, without a link, until it is turned on", async () => {
    let modules = [permissions];
    renderApp(fakeApi({ status: () => Promise.resolve(status({ modules })) }), { sections });
    await verdict();
    const [row] = problems();
    expect(within(row as HTMLElement).getByText(missingText)).toBeDefined();
    expect(within(row as HTMLElement).queryByRole("link")).toBeNull();
    modules = [moduleRow({ module: "permissions", label: "Permissions" })];
    await act(() => vi.advanceTimersByTimeAsync(pollMs));
    expect((await verdict()).textContent).toBe("All OK");
  });

  it("authorizes the commands by the invite link and copies it", async () => {
    const { user } = show([commands]);
    const link = await screen.findByRole("link", {
      name: `Authorize ${newTab} Slash commands`,
    });
    expect(link.getAttribute("href")).toBe(invite);
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toBe("noopener noreferrer");
    await user.click(screen.getByRole("button", { name: "Copy link Slash commands" }));
    expect(await navigator.clipboard.readText()).toBe(invite);
    expect((await screen.findByText("Copied")).getAttribute("aria-live")).toBe("polite");
    expect(document.body.textContent).not.toContain("discord.com");
  });

  it("says when the copy fails", async () => {
    const { user } = show([commands]);
    const copy = await screen.findByRole("button", { name: /^Copy link/ });
    vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("denied"));
    await user.click(copy);
    expect(await screen.findByText("Copy failed")).toBeDefined();
  });

  it("has no copy button without a clipboard", async () => {
    show([commands]);
    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
    expect(await screen.findByRole("link", { name: /^Authorize/ })).toBeDefined();
    expect(screen.queryByRole("button", { name: /^Copy link/ })).toBeNull();
  });

  it("adds the bot to the server when it isn't in it", async () => {
    const out = [problem({ text: "Not in the server", fix: { ...inviteFix, join: true } })];
    show([{ ...permissions, problems: out }]);
    expect(await screen.findByRole("link", { name: /^Add to server/ })).toBeDefined();
    expect(screen.queryByRole("link", { name: /^Authorize/ })).toBeNull();
  });

  it.each([
    ["Disconnected", "Disconnected", "Down"],
    ["Resuming", "Resuming", ""],
    ["Sleeping", "Unknown", ""],
  ])("has a row for a gateway that is %s", async (state, label, badge) => {
    show([], { gateway: { state, latencyMs: 0 } });
    expect((await verdict()).textContent).toBe("1 needs attention");
    const [row] = problems();
    expect(heading(row)).toBe("Discord");
    expect(row?.textContent).toContain(label);
    expect(row?.textContent).toContain(badge);
    expect(within(row as HTMLElement).queryByRole("button")).toBeNull();
  });

  it("has a row for a Moderators group without roles", async () => {
    const doc = accessDoc();
    doc.groups = doc.groups.map((g) => (g.id === "moderators" ? { ...g, roles: [] } : g));
    const get = <T,>() => Promise.resolve(doc as T);
    renderApp(fakeApi({ get }));
    expect(await screen.findByText("1 needs attention")).toBeDefined();
    expect(problems()[0]?.textContent).toContain("Moderators has no roles");
    expect(screen.getByRole("link", { name: "Open Access" }).getAttribute("href")).toBe("/access");
  });
});

describe("a status that stops coming", () => {
  /** The overview, whose next answers a test sets. */
  function changing(first: ModuleStatus[]) {
    const answer = { now: () => Promise.resolve(status({ modules: first })) };
    const view = renderApp(fakeApi({ status: () => answer.now() }), { sections });
    return { ...view, answer };
  }
  const tags = moduleRow({
    module: "tags",
    label: "Tags",
    mode: "on",
    groups: [group(figure("Prefix", text("?")))],
  });

  it("is the error with the last answer's time, never All OK, over the same rows", async () => {
    const { queryClient, answer, user } = changing([tags]);
    await screen.findByText("All OK");
    answer.now = () => Promise.reject(apiError(500, "internal", "Internal error"));
    await act(() => vi.advanceTimersByTimeAsync(5 * 60_000));
    await refetched(queryClient, statusKey);
    expect((await verdict()).textContent).toBe("Internal error");
    expect(screen.queryByText("All OK")).toBeNull();
    expect(screen.getByText("Last update: 5 minutes ago")).toBeDefined();
    expect(items("Features").map(heading)).toEqual(["Tags"]);
    // The uptime is the last answer's.
    expect(screen.getByText("3d 4h")).toBeDefined();

    answer.now = () => Promise.resolve(status({ modules: [tags] }));
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("All OK")).toBeDefined();
    expect(screen.queryByText(/^Last update/)).toBeNull();
    // The button that had the focus is gone.
    expect(document.activeElement).toBe(await verdict());
  });

  it("keeps the problems it knew", async () => {
    const { queryClient, answer } = changing([permissions]);
    await screen.findByText("1 needs attention");
    answer.now = () => Promise.reject(apiError(0, "network", ""));
    await refetched(queryClient, statusKey);
    expect((await verdict()).textContent).toBe("Server unreachable");
    expect(problems().map(heading)).toEqual(["Permissions"]);
  });

  it("says so once answers are overdue", async () => {
    const { queryClient } = changing([tags]);
    await screen.findByText("All OK");
    queryClient.setQueryData(statusKey, status({ modules: [tags] }), {
      updatedAt: Date.parse(now) - 120_000,
    });
    expect(await screen.findByText("Not updating")).toBeDefined();
    expect(screen.getByText("Last update: 2 minutes ago")).toBeDefined();
  });

  it("doesn't trust an old answer while the next is on its way", async () => {
    const { queryClient, answer } = changing([tags]);
    await screen.findByText("All OK");
    answer.now = () => new Promise(() => undefined);
    act(() => void queryClient.refetchQueries({ queryKey: statusKey }));
    await act(() => vi.advanceTimersByTimeAsync(60 * 60_000));
    expect(queryClient.getQueryState(statusKey)?.fetchStatus).toBe("fetching");
    expect((await verdict()).textContent).toBe("Not updating");
  });

  it("announces a lasting error once, its request ID beside it", async () => {
    const { queryClient, answer } = changing([tags]);
    await screen.findByText("All OK");
    for (const id of ["r1", "r2"]) {
      answer.now = () =>
        Promise.reject(
          new ApiError(500, {
            code: "internal",
            message: "Internal error",
            fields: [],
            requestId: id,
          }),
        );
      await refetched(queryClient, statusKey);
      expect(await screen.findByText(new RegExp(`Request ID: ${id}$`))).toBeDefined();
      expect((await verdict()).textContent).toBe("Internal error");
    }
  });

  it("gives up on an answer that doesn't come", async () => {
    const timeout = new AbortController();
    vi.spyOn(AbortSignal, "timeout").mockReturnValue(timeout.signal);
    const hang: Api["status"] = (signal) =>
      new Promise((_, reject) => {
        signal?.addEventListener("abort", () => reject(new Error("aborted")));
      });
    renderApp(fakeApi({ status: hang }));
    await screen.findByRole("status");
    act(() => timeout.abort());
    expect(await screen.findByText("Server unreachable")).toBeDefined();
  });

  it("shows loading until the first, and an error with Retry without one", async () => {
    let fail: (err: unknown) => void = () => undefined;
    const statusFn = vi
      .fn()
      .mockReturnValueOnce(
        new Promise((_, reject) => {
          fail = reject;
        }),
      )
      .mockResolvedValue(status());
    const { user } = renderApp(fakeApi({ status: statusFn }));
    await screen.findByRole("heading", { level: 1, name: "Overview" });
    expect(screen.getByRole("status").textContent).toBe("Loading");
    fail(apiError(500, "internal", "Internal error"));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Internal error");
    await user.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No features")).toBeDefined();
  });
});

describe("the title line", () => {
  it("has the gateway's latency, the uptime and the version", async () => {
    show([]);
    const line = (await screen.findByText("Discord")).closest("div");
    expect(line?.textContent).toBe("Discord 42 msUp 3d 4hVersion v1.2.3");
  });

  it("says Connected before the first heartbeat", async () => {
    show([], { gateway: { state: "Ready", latencyMs: 0 } });
    expect(await screen.findByText("Connected")).toBeDefined();
  });
});

describe("the features", () => {
  it("link to their pages, a service to its settings", async () => {
    show(
      [
        moduleRow({ module: "tags", label: "Tags", mode: "on", group: "tags" }),
        moduleRow({ module: "antispam", label: "Anti-spam", mode: "on", group: "antispam" }),
        moduleRow({ module: "extlookup", label: "Extension lookup", mode: "on" }),
        moduleRow({ module: "extensions", label: "Extension list", group: "extensions" }),
        moduleRow({ module: "router", label: "Command handling" }),
      ],
      {},
      editor(),
    );
    await verdict();
    const href = (row: HTMLElement) => row.querySelector("a")?.getAttribute("href");
    expect(items("Features").map(href)).toEqual(["/m/tags", "/m/antispam", "/m/extlookup"]);
    expect(items("Services").map(href)).toEqual(["/m/settings/extensions", undefined]);
  });

  it("link nowhere for a viewer without the pages", async () => {
    show([
      moduleRow({ module: "tags", label: "Tags", mode: "on", group: "tags" }),
      moduleRow({ module: "extlookup", label: "Extension lookup", mode: "on" }),
    ]);
    await verdict();
    expect(within(screen.getByRole("list", { name: "Features" })).queryByRole("link")).toBeNull();
  });

  it("show mode, state, silent switches, headlines and what the queues lost", async () => {
    show([
      moduleRow({
        module: "antispam",
        label: "Anti-spam",
        mode: "shadow",
        silent: [{ key: "antispam.x", name: "Notice", label: "Notice: silent" }],
        groups: [
          group(
            headline("Cases", text("4")),
            headline("Last", { text: "", at: "2026-12-12T16:44:40Z" }),
            figure("Tracked", text("0")),
          ),
        ],
        queues: [
          { ...queue, label: "Actions", dropped: 3, failed: 1 },
          { ...queue, label: "Images", dropped: 4 },
        ],
      }),
      moduleRow({ ...busy, mode: "off", silent: [{ key: "a.b", name: "X", label: "X: silent" }] }),
    ]);
    await verdict();
    const [spam, off] = items("Features");
    expect(spam?.textContent).toBe(
      "Anti-spamShadowOKNotice: silentCases 4Last just nowDropped 7Failed 1Details",
    );
    expect(off?.textContent).toBe("Anti-spamOff");
  });

  it("show no losses at zero and no details with nothing more to say", async () => {
    show([
      moduleRow({
        module: "emoji",
        label: "Emoji",
        mode: "on",
        groups: [group(headline("Static", text("4")))],
      }),
    ]);
    await verdict();
    expect(items("Features")[0]?.textContent).toBe("EmojiOKStatic 4");
    expect(toggle("Emoji")).toBeNull();
  });
});

describe("the details", () => {
  const full = moduleRow({
    module: "github",
    label: "GitHub",
    mode: "on",
    problems: [problem({ text: "Token rejected" })],
    state: "degraded",
    groups: [
      group(
        headline("Issues and PRs", text("22,396")),
        headline("Calls left", { text: "3,120 / 5,000", n: 3120, of: 5000 }),
        headline("Notice", { text: "Posted", url: "https://discord.com/channels/1/2/3" }),
        figure("Resets", { text: "", at: "2026-12-12T17:07:00Z" }),
        { ...figure("Member roles unknown", text("3")), technical: true },
      ),
      {
        title: { text: "example-org/app", url: "https://github.com/example-org/app" },
        state: "degraded",
        figures: [figure("Error", text("HTTP 404"))],
      },
    ],
    queues: [
      { ...queue, label: "Role changes" },
      {
        ...queue,
        label: "Announcements",
        waiting: 612,
        bytes: 2458,
        oldestAt: "2026-12-12T16:43:00Z",
        dropped: 7,
        droppedProtected: 2,
      },
      { ...queue, label: "Posts", waiting: 5, max: 0 },
    ],
    host: { ...host, handled: 0, errors: 2, queuedBytes: 3 * 1048576 + 104858 },
  });
  const lines = (row: HTMLElement) =>
    [...row.querySelectorAll("dl > div")].map(
      (d) => `${d.querySelector("dt")?.textContent}: ${d.querySelector("dd")?.textContent}`,
    );

  it("are lines of figures and queues, then what is technical, folded", async () => {
    const { user } = show([full]);
    await verdict();
    await user.click(toggle("GitHub") as HTMLElement);
    const row = items("Features")[0] as HTMLElement;
    expect(lines(row)).toEqual([
      "Calls left: 3,120 / 5,000",
      `Notice: Posted ${newTab}`,
      "Resets: in 22 minutes",
      "Error: HTTP 404",
      "Role changes: Idle",
      "Announcements: 612 / 1,000",
      "Oldest: 2 minutes ago",
      "Size: 2.4 KiB",
      "Dropped: 7",
      "Dropped protected: 2",
      "Posts: 5",
      "Member roles unknown: 3",
      "Errors: 2",
      "Queued size: 3.1 MiB",
    ]);
    expect(
      within(row)
        .getAllByRole("heading", { level: 4 })
        .map((h) => h.textContent),
    ).toEqual([`example-org/app ${newTab}Needs attention`, "Queues"]);
    const fold = within(row).getByText("Technical").closest("details");
    expect(fold?.open).toBe(false);
    expect([...(fold?.querySelectorAll("dt") ?? [])].map((d) => d.textContent)).toEqual([
      "Member roles unknown",
      "Errors",
      "Queued size",
    ]);
    expect(within(row).getByText("Token rejected")).toBeDefined();
  });

  it("stay open, and the focus stays, while answers come in", async () => {
    let modules = [full];
    const { user, queryClient } = renderApp(
      fakeApi({ status: () => Promise.resolve(status({ modules })) }),
    );
    await verdict();
    await user.click(toggle("GitHub") as HTMLElement);
    modules = [{ ...full, host: { ...full.host, handled: 12 } }, down];
    await refetched(queryClient, statusKey);
    expect(problems()).toHaveLength(2);
    expect(toggle("GitHub")?.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("Handled").parentElement?.textContent).toBe("Handled12");
    expect(document.activeElement).toBe(toggle("GitHub"));
  });
});

describe("the services", () => {
  const services = [moduleRow({ module: "access", label: "Access" }), permissions];

  it("are counted and open on a wide screen", async () => {
    show(services);
    await verdict();
    const head = screen.getByRole("button", { name: "Services 1 / 2 OK" });
    expect(head.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByRole("list", { name: "Services" })).toBeDefined();
  });

  it("are closed at first on a phone, and stay as they were put", async () => {
    vi.spyOn(window, "innerWidth", "get").mockReturnValue(390);
    const { user, queryClient } = show(services);
    await verdict();
    expect(screen.queryByRole("list", { name: "Services" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Services 1 / 2 OK" }));
    await refetched(queryClient, statusKey);
    expect(screen.getByRole("list", { name: "Services" })).toBeDefined();
  });
});

describe("a viewer without health", () => {
  it("isn't told All OK, and asks nothing", async () => {
    const statusFn = vi.fn();
    renderApp(
      fakeApi({ me: () => Promise.resolve(me({ caps: ["dashboard.use"] })), status: statusFn }),
    );
    expect(await screen.findByRole("heading", { level: 1, name: "Overview" })).toBeDefined();
    expect(screen.queryByText("All OK")).toBeNull();
    expect(statusFn).not.toHaveBeenCalled();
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
