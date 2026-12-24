import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CapFeatures, CodeRestartRefused, PathRestart } from "@/api/gen/dashboard";
import { apiError, refetched } from "@/test/app";
import { adminCaps, features, open, server, viewer } from "@/test/features";
import { modulesFixture } from "@/test/settings";

const page = "/m/antispam/settings";
const patchPath = "/api/m/settings/groups/modules";

const control = (module = "Anti-spam") =>
  screen.findByRole("radiogroup", { name: `Mode: ${module}` });

/** The switch's modes as read out: the running one checked, the waiting one "after restart". */
async function shown(module?: string) {
  return within(await control(module))
    .getAllByRole("radio")
    .map((r) => (r.getAttribute("aria-checked") === "true" ? `[${r.textContent}]` : r.textContent));
}

/** A server where nothing waits: anti-spam runs in Shadow. */
function settledServer() {
  const m = modulesFixture();
  return server({
    modules: { ...m, features: m.features.map((f) => ({ ...f, stored: f.running })) },
  });
}

const notice = () => screen.queryByText("Restart required")?.closest("[role=status]");
const modesSent = (sent: readonly { body: unknown }[]) => sent.map((s) => s.body);

describe("the mode switch", () => {
  it("shows what runs and what a restart brings", async () => {
    open(page);
    expect(await shown()).toEqual(["Off", "[Shadow]", "OnOn after restart"]);
    // What On does or Off leaves behind comes with it.
    expect(notice()?.textContent).toContain("Anti-spam: Shadow → On");
    expect(notice()?.textContent).toContain("Tags: On → Off");
  });

  it("saves a pick at once, and restarts nothing", async () => {
    const { user, sent } = open(page, settledServer());
    await user.click(within(await control()).getByRole("radio", { name: "Off" }));
    await waitFor(async () =>
      expect(await shown()).toEqual(["OffOff after restart", "[Shadow]", "On"]),
    );
    await waitFor(() => expect(notice()?.textContent).toContain("Anti-spam: Shadow → Off"));
    expect(notice()?.textContent).toContain("Off leaves the honeypot notice posted.");
    expect(sent).toEqual([
      {
        method: "PATCH",
        path: patchPath,
        body: { baseVersion: 3, values: { antispam: "off" }, reset: [] },
      },
    ]);
  });

  it("takes a pick back with the one that runs", async () => {
    const { user, sent } = open(page, settledServer());
    await user.click(within(await control()).getByRole("radio", { name: "On" }));
    await waitFor(() => expect(notice()).toBeTruthy());
    await user.click(within(await control()).getByRole("radio", { name: "Shadow" }));
    await waitFor(() => expect(notice()).toBeFalsy());
    expect(await shown()).toEqual(["Off", "[Shadow]", "On"]);
    expect(modesSent(sent)).toEqual([
      { baseVersion: 3, values: { antispam: "on" }, reset: [] },
      { baseVersion: 4, values: { antispam: "shadow" }, reset: [] },
    ]);
  });

  it("works from the keyboard", async () => {
    const { user, sent } = open(page, settledServer());
    within(await control())
      .getByRole("radio", { name: "Shadow" })
      .focus();
    await user.keyboard("{ArrowRight}{Enter}");
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(modesSent(sent)).toEqual([{ baseVersion: 3, values: { antispam: "on" }, reset: [] }]);
  });

  it("doesn't hold the page: nothing is unsaved", async () => {
    const { user, router } = open(page, settledServer());
    await user.click(within(await control()).getByRole("radio", { name: "On" }));
    await user.click(screen.getByRole("link", { name: "Audit" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/audit"));
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("goes on when only another feature's mode was saved meanwhile", async () => {
    const { user, save, sent } = open(page, settledServer());
    const off = within(await control()).getByRole("radio", { name: "Off" });
    save({ tags: "off" });
    await user.click(off);
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(modesSent(sent)[1]).toEqual({
      baseVersion: 4,
      values: { antispam: "off" },
      reset: [],
    });
    await waitFor(() => expect(notice()?.textContent).toContain("Tags: On → Off"));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("doesn't overwrite this feature's mode saved elsewhere, and shows it", async () => {
    const { user, save, sent } = open(page, settledServer());
    const off = within(await control()).getByRole("radio", { name: "Off" });
    save({ antispam: "on" });
    await user.click(off);
    expect((await screen.findByRole("alert")).textContent).toBe("Not saved: Changed elsewhere");
    expect(await shown()).toEqual(["Off", "[Shadow]", "OnOn after restart"]);
    expect(sent).toHaveLength(1);
  });

  it("says why a pick wasn't saved, and shows the mode as it is", async () => {
    const { user, state } = open(page, settledServer());
    state.refuse = apiError(403, "forbidden", "Forbidden.");
    await user.click(within(await control()).getByRole("radio", { name: "Off" }));
    expect((await screen.findByRole("alert")).textContent).toBe("Not saved: Forbidden.");
    expect(await shown()).toEqual(["Off", "[Shadow]", "On"]);
  });

  it("is only read without dashboard.features", async () => {
    const caps = adminCaps.filter((c) => c !== CapFeatures);
    open(page, server({ me: viewer(features({ antispam: "shadow" }), caps) }));
    await waitFor(() => expect(notice()).toBeTruthy());
    expect(screen.queryByRole("radiogroup", { name: /^Mode/ })).toBeNull();
    const head = screen.getByRole("heading", { level: 1 }).parentElement;
    expect(head?.textContent).toBe("Anti-spamShadowOnOn after restart");
    expect(screen.queryByRole("button", { name: "Restart" })).toBeNull();
  });

  it("is the running mode alone for who doesn't see the settings", async () => {
    const m = viewer(features({ antispam: "shadow" }), ["dashboard.use", "antispam.hits"]);
    const { queryClient } = open("/m/antispam", server({ me: m }));
    const head = (await screen.findByRole("heading", { level: 1 })).parentElement;
    await refetched(queryClient);
    expect(head?.textContent).toBe("Anti-spamShadow");
    expect(notice()).toBeFalsy();
  });
});

describe("a restart", () => {
  const ask = async (user: ReturnType<typeof open>["user"]) => {
    await user.click(await screen.findByRole("button", { name: "Restart" }));
    return within(await screen.findByRole("alertdialog", { name: "Restart the bot?" }));
  };

  it("is asked about first", async () => {
    const { user, sent } = open(page);
    await user.click((await ask(user)).getByRole("button", { name: "Cancel" }));
    expect(sent).toEqual([]);
    await user.click((await ask(user)).getByRole("button", { name: "Restart" }));
    await screen.findByText("Restarting");
    expect(sent).toEqual([{ method: "POST", path: PathRestart, body: {} }]);
    expect(screen.queryByRole("button", { name: "Restart" })).toBeNull();
  });

  it("reloads what is shown once the bot is back", async () => {
    const { user, state } = open(page, server({ restartsAt: "2026-12-20T12:00:00Z" }));
    const dialog = await ask(user);
    state.me = viewer(features());
    await user.click(dialog.getByRole("button", { name: "Restart" }));
    await waitFor(() => expect(screen.queryByText("Restarting")).toBeNull());
    await waitFor(() => expect(notice()).toBeFalsy());
    expect(await shown()).toEqual(["Off", "Shadow", "[On]"]);
  });

  it("says why it was refused", async () => {
    const restart = apiError(409, CodeRestartRefused, "Started under a minute ago.");
    const { user } = open(page, server({ restart }));
    await user.click((await ask(user)).getByRole("button", { name: "Restart" }));
    await screen.findByText("Restart refused: Started under a minute ago.");
    expect(notice()).toBeTruthy();
  });

  it("is asked of the container without a restart policy", async () => {
    open(page, server({ modules: modulesFixture(false) }));
    await screen.findByText("Restart the container to apply.");
    expect(screen.queryByRole("button", { name: "Restart" })).toBeNull();
  });
});

describe("All OK", () => {
  const settled = settledServer().state.modules;
  it.each([
    ["is said with nothing waiting", settled, 1],
    ["isn't while a mode waits", modulesFixture(), 0],
    [
      "isn't with a mode that doesn't read",
      { ...settled, problems: [{ key: "tags", text: "Tags: not a mode" }] },
      0,
    ],
    [
      "is with the mode of a feature this version doesn't have",
      { ...settled, problems: [{ key: "", text: "bogus is not a setting" }] },
      1,
    ],
  ])("%s", async (_, modules, times) => {
    const { queryClient } = open("/", server({ modules }));
    await screen.findByText("v1.2.3");
    await refetched(queryClient);
    expect(screen.queryAllByText("All OK")).toHaveLength(times);
  });
});

describe("saved modes that don't read", () => {
  const broken = () =>
    server({
      modules: {
        ...modulesFixture(),
        problems: [
          { key: "tags", text: "Tags: not a mode" },
          { key: "", text: "bogus is not a setting" },
        ],
      },
    });

  it("are on the Overview, with Reset", async () => {
    const { user, sent } = open("/", broken());
    const alert = (await screen.findByText("Problems: 1")).closest("[role=alert]") as HTMLElement;
    expect(within(alert).getByText("Tags: not a mode")).toBeDefined();
    // What is ignored needs nobody.
    expect(within(alert).queryByText("bogus is not a setting")).toBeNull();
    expect(screen.getByText("bogus is not a setting")).toBeDefined();
    await user.click(within(alert).getByRole("button", { name: "Reset" }));
    await waitFor(() => expect(screen.queryByText("Problems: 1")).toBeNull());
    expect(modesSent(sent)).toEqual([{ baseVersion: 3, values: {}, reset: ["tags"] }]);
  });

  it("are corrected by a pick, which is refused while they are there", async () => {
    const { user, sent } = open(page, broken());
    await user.click(within(await control()).getByRole("radio", { name: "Off" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(modesSent(sent)).toEqual([
      { baseVersion: 3, values: { antispam: "off" }, reset: ["tags"] },
    ]);
  });
});
