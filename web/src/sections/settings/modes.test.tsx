import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CodeRestartRefused, type Modules, PathModules, PathRestart } from "@/api/gen/dashboard";
import type { Group, Patch } from "@/api/gen/settingsapi";
import type { FieldError } from "@/api/gen/webapi";
import { ApiError } from "@/app/api";
import { deferred, fakeApi, me, problem, refetched, renderApp, settled } from "@/test/app";
import { group, modulesFixture, modulesGroupFixture } from "@/test/settings";
import { groupPath, groupsPath } from "./model";
import { section } from "./routes";

/** `g` with the modes `values` stored. */
function withModes(g: Group, values: Readonly<Record<string, unknown>>, version: number): Group {
  return {
    ...g,
    version,
    problems: [],
    sections: g.sections.map((s) => ({
      ...s,
      fields: s.fields.map((f) =>
        Object.hasOwn(values, f.key) ? { ...f, value: values[f.key] as string } : f,
      ),
    })),
  };
}

interface Opts {
  readonly readOnly?: boolean;
  readonly available?: boolean;
  readonly admin?: boolean;
  readonly modules?: Modules;
  /** The modules group's stored problems. */
  readonly problems?: FieldError[];
  /** POST /api/restart refused with 409. */
  readonly refuseRestart?: boolean;
  /** POST /api/restart brings up a new process at once (its startedAt), all modes applied. */
  readonly restartsAt?: string;
}

/** The settings section over the modules group, antispam's and /api/modules; records what is
 * sent. */
function modesApi({
  readOnly = false,
  available = true,
  admin = true,
  modules,
  problems = [],
  refuseRestart = false,
  restartsAt,
}: Opts = {}) {
  const sent: { method: string; path: string; body: unknown }[] = [];
  const gets: string[] = [];
  let mods = modules ?? modulesFixture(available);
  const groups: Group[] = [modulesGroupFixture(readOnly, { problems }), group({ restart: true })];
  /** What GET /api/settings/groups answers instead of the groups. */
  const control: { groups?: () => Promise<unknown> } = {};
  /** Another admin saves modes. */
  const elsewhere = (values: Record<string, string>) => {
    const g = groups[0] as Group;
    groups[0] = withModes(g, values, g.version + 1);
  };
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me(
          { sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] },
          { admin },
        ),
      ),
    get: <T,>(path: string) => {
      if (path === groupsPath) {
        return (control.groups?.() ?? Promise.resolve({ groups: [...groups] })) as Promise<T>;
      }
      if (path === PathModules) {
        gets.push(path);
        return Promise.resolve(mods as T);
      }
      return Promise.reject(new Error(`unexpected get ${path}`));
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      sent.push({ method, path, body });
      if (path === PathRestart) {
        if (refuseRestart) {
          return Promise.reject(
            new ApiError(409, {
              code: CodeRestartRefused,
              message: "the bot started under a minute ago",
              fields: [],
            }),
          );
        }
        if (restartsAt !== undefined) {
          mods = {
            ...mods,
            features: mods.features.map((f) => ({ ...f, running: f.stored })),
            restart: { ...mods.restart, startedAt: restartsAt },
          };
        }
        return Promise.resolve({} as T);
      }
      const p = body as Patch;
      mods = {
        ...mods,
        features: mods.features.map((f) =>
          Object.hasOwn(p.values, f.name) ? { ...f, stored: String(p.values[f.name]) } : f,
        ),
      };
      groups[0] = withModes(groups[0] as Group, p.values, 4);
      return Promise.resolve(groups[0] as T);
    },
  });
  return Object.assign(api, { sent, gets, control, elsewhere });
}

function featureRows() {
  return [...screen.getByRole("list", { name: "Features" }).children];
}

describe("Features page", () => {
  it("opens from /modules and shows each module's modes, health and the services", async () => {
    const { user } = renderApp(modesApi(), { path: "/modules", sections: [section] });
    await screen.findByRole("heading", { level: 1, name: "Features" });
    const [spam, tags, modlog] = await waitFor(() => featureRows());
    expect(within(spam as HTMLElement).getAllByText("Shadow").length).toBe(2); // badge and toggle
    expect(spam?.textContent).toContain("On after restart");
    expect(spam?.textContent).toContain("Changed");
    expect(
      within(spam as HTMLElement).getByRole("link", { name: "Settings: Anti-spam" }),
    ).toBeDefined();
    expect(tags?.textContent).toContain("Degraded");
    expect(tags?.textContent).toContain("slow");
    expect(tags?.textContent).toContain("Issue hints: Shadow");
    expect(tags?.textContent).not.toContain("Answers prefix commands and /tag."); // shows Off
    await user.click(within(tags as HTMLElement).getByRole("radio", { name: "On" }));
    expect(tags?.textContent).toContain("Answers prefix commands and /tag.");
    await user.click(within(tags as HTMLElement).getByRole("radio", { name: "Off" }));
    expect(tags?.textContent).not.toContain("github.hints");
    expect(tags?.textContent).not.toContain("Posting");
    expect(modlog?.textContent).toContain("Posting: Messages, Moderation");
    expect(tags?.textContent).toContain("Off after restart");
    expect(screen.getByText("bogus is not a setting")).toBeDefined();
    const services = screen.getByRole("list", { name: "Services" });
    expect(services.textContent).toContain("Log posts");
  });

  it("shows a service's problems and where to fix them", async () => {
    const modules = {
      ...modulesFixture(true),
      services: [
        {
          name: "imagetext",
          label: "Image reader",
          state: "degraded",
          problems: [
            problem({
              text: "Not answering",
              fix: { invite: "", join: false, group: "imagetext", key: "", title: "Image reader" },
              part: "",
            }),
          ],
        },
      ],
    };
    renderApp(modesApi({ modules }), { path: "/modules", sections: [section] });
    const services = await screen.findByRole("list", { name: "Services" });
    expect(services.textContent).toContain("Degraded");
    expect(services.textContent).toContain("Not answering");
    expect(
      within(services).getByRole("link", { name: "Image reader settings" }).getAttribute("href"),
    ).toBe("/m/settings/imagetext");
  });

  it("shows Posting: off for modlog On with no log channel set", async () => {
    const base = modulesFixture(true);
    const modules = {
      ...base,
      features: base.features.map((f) => (f.name === "modlog" ? { ...f, posting: [] } : f)),
    };
    renderApp(modesApi({ modules }), { path: "/modules", sections: [section] });
    const [, , modlog] = await waitFor(() => featureRows());
    expect(modlog?.textContent).toContain("Posting: off");
  });

  it("restarts after a confirmation when the restart policy allows it", async () => {
    const api = modesApi();
    const { user } = renderApp(api, { path: "/m/settings/modules", sections: [section] });
    const banner = await screen.findByText("Restart required: Anti-spam, Tags");
    const alert = banner.closest("[role=status]") as HTMLElement;
    await user.click(within(alert).getByRole("button", { name: "Restart" }));
    await user.click(await screen.findByRole("button", { name: "Restart" }));
    await screen.findByText("Restarting");
    expect(api.sent).toEqual([{ method: "POST", path: PathRestart, body: {} }]);
  });

  it("asks for a container restart without a restart policy", async () => {
    renderApp(modesApi({ available: false }), { path: "/modules", sections: [section] });
    await screen.findByText("Restart required: Anti-spam, Tags");
    expect(screen.getByText("Restart the container to apply.")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Restart" })).toBeNull();
  });

  it("hides Restart from a viewer without dashboard.setup", async () => {
    renderApp(modesApi({ admin: false }), { path: "/modules", sections: [section] });
    await screen.findByText("Restart required: Anti-spam, Tags");
    expect(screen.queryByRole("button", { name: "Restart" })).toBeNull();
  });

  it("saves a mode through the modules group", async () => {
    const api = modesApi();
    const { user } = renderApp(api, { path: "/modules", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Tags" });
    await user.click(within(control).getByRole("radio", { name: "On" }));
    expect(screen.getByText("Unsaved changes: 1")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Saved");
    expect(api.sent).toEqual([
      {
        method: "PATCH",
        path: groupPath("modules"),
        body: { baseVersion: 3, values: { tags: "on" }, reset: [] },
      },
    ]);
  });

  const mode = (label: string) =>
    within(screen.getByRole("radiogroup", { name: `Mode: ${label}` }))
      .getAllByRole("radio")
      .find((r) => r.getAttribute("aria-checked") === "true")?.textContent;

  it("refuses to save over a mode another admin changed", async () => {
    const api = modesApi();
    const { user, queryClient } = renderApp(api, { path: "/modules", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Anti-spam" });
    await user.click(within(control).getByRole("radio", { name: "Shadow" }));
    api.elsewhere({ antispam: "off" });
    await refetched(queryClient, ["settings"]);
    const alert = await screen.findByText("Changed elsewhere");
    expect(mode("Anti-spam")).toBe("Shadow");
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
    expect(screen.getByRole("button", { name: "Save and restart" })).toHaveProperty(
      "disabled",
      true,
    );
    expect(alert).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Discard and reload" }));
    expect(mode("Anti-spam")).toBe("Off");
    expect(screen.queryByText("Changed elsewhere")).toBeNull();
    expect(api.sent).toEqual([]);
  });

  it("goes on from another admin's change on screen", async () => {
    const api = modesApi();
    const { user, queryClient } = renderApp(api, { path: "/modules", sections: [section] });
    const pick = async (label: string, name: string) =>
      user.click(
        within(await screen.findByRole("radiogroup", { name: `Mode: ${label}` })).getByRole(
          "radio",
          { name },
        ),
      );
    const before = await screen.findByRole("radiogroup", { name: "Mode: Tags" }).then(() => {
      const stored = mode("Tags");
      return stored === undefined ? "Off" : stored;
    });
    await pick("Anti-spam", "Shadow");
    api.elsewhere({ tags: before === "On" ? "off" : "on" });
    await refetched(queryClient, ["settings"]);
    await waitFor(() => expect(mode("Tags")).toBe(before === "On" ? "Off" : "On"));
    await pick("Tags", before);
    expect(mode("Tags")).toBe(before);
    expect(screen.queryByText("Changed elsewhere")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.sent).toHaveLength(1));
    expect(api.sent[0]?.body).toEqual({
      baseVersion: 4,
      values: { antispam: "shadow", tags: before.toLowerCase() },
      reset: [],
    });
  });

  it("saves against the new revision when another module's mode changed", async () => {
    const api = modesApi();
    const { user, queryClient } = renderApp(api, { path: "/modules", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Anti-spam" });
    await user.click(within(control).getByRole("radio", { name: "Shadow" }));
    api.elsewhere({ tags: "on" });
    await refetched(queryClient, ["settings"]);
    await waitFor(() => expect(mode("Tags")).toBe("On"));
    expect(screen.queryByText("Changed elsewhere")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.sent).toHaveLength(1));
    expect(api.sent[0]?.body).toEqual({
      baseVersion: 4,
      values: { antispam: "shadow" },
      reset: [],
    });
  });

  it("keeps a picked mode when a refetch fails", async () => {
    const api = modesApi();
    const { user, queryClient } = renderApp(api, { path: "/modules", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Tags" });
    await user.click(within(control).getByRole("radio", { name: "On" }));
    api.control.groups = () => Promise.reject(new Error("offline"));
    await refetched(queryClient, ["settings"]);
    expect(mode("Tags")).toBe("On");
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", false);
  });

  it("shows the saved mode, not one read before the save and answered after it", async () => {
    const api = modesApi();
    const { user, queryClient } = renderApp(api, { path: "/modules", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Tags" });
    await user.click(within(control).getByRole("radio", { name: "On" }));
    const late = deferred<unknown>();
    const old = { groups: [modulesGroupFixture(), group({ restart: true })] };
    api.control.groups = () => {
      delete api.control.groups;
      return late.promise;
    };
    void queryClient.refetchQueries({ queryKey: ["settings"] });
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Saved");
    late.resolve(old);
    await settled();
    expect(mode("Tags")).toBe("On");
  });

  it("saves and restarts after a confirmation", async () => {
    const api = modesApi();
    const { user } = renderApp(api, { path: "/modules", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Anti-spam" });
    await user.click(within(control).getByRole("radio", { name: "Off" }));
    await user.click(screen.getByRole("button", { name: "Save and restart" }));
    await user.click(await screen.findByRole("button", { name: "Save and restart" }));
    await waitFor(() => expect(api.sent.length).toBe(2));
    expect(api.sent.map((s) => `${s.method} ${s.path}`)).toEqual([
      `PATCH ${groupPath("modules")}`,
      `POST ${PathRestart}`,
    ]);
  });

  it("keeps a save when the restart after it is refused", async () => {
    const api = modesApi({ refuseRestart: true });
    const { user } = renderApp(api, { path: "/modules", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Tags" });
    await user.click(within(control).getByRole("radio", { name: "On" }));
    await user.click(screen.getByRole("button", { name: "Save and restart" }));
    await user.click(await screen.findByRole("button", { name: "Save and restart" }));
    await screen.findByText("Restart refused: the bot started under a minute ago");
    expect(screen.getByText("Saved")).toBeDefined();
    expect(screen.queryByText(/^Not saved/)).toBeNull();
    expect(screen.queryByText("Unsaved changes: 1")).toBeNull();
    expect(api.sent.map((s) => `${s.method} ${s.path}`)).toEqual([
      `PATCH ${groupPath("modules")}`,
      `POST ${PathRestart}`,
    ]);
  });

  it("polls while restarting and reloads once the bot is back", async () => {
    const api = modesApi({ restartsAt: "2026-12-20T12:00:00Z" });
    const { user } = renderApp(api, { path: "/modules", sections: [section] });
    const banner = await screen.findByText("Restart required: Anti-spam, Tags");
    const alert = banner.closest("[role=status]") as HTMLElement;
    const before = api.gets.length;
    await user.click(within(alert).getByRole("button", { name: "Restart" }));
    await user.click(await screen.findByRole("button", { name: "Restart" }));
    await waitFor(() => expect(screen.queryByText(/^Restart required/)).toBeNull());
    expect(screen.queryByText("Restarting")).toBeNull();
    expect(api.gets.length).toBeGreaterThan(before + 1); // the poll, then the reload
  });

  it("corrects the modules group's problems with the next save", async () => {
    const api = modesApi({
      problems: [
        { field: "tags", code: "invalid", message: "tags: not a mode" },
        { field: "bogus", code: "unknown_setting", message: "bogus is not a setting" },
      ],
    });
    const { user } = renderApp(api, { path: "/modules", sections: [section] });
    await screen.findByText("Unsaved changes: 2");
    expect(screen.queryByRole("button", { name: "Discard" })).toBeNull();
    const control = screen.getByRole("radiogroup", { name: "Mode: Anti-spam" });
    await user.click(within(control).getByRole("radio", { name: "Off" }));
    expect(screen.getByText("Unsaved changes: 3")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Saved");
    expect(api.sent).toEqual([
      {
        method: "PATCH",
        path: groupPath("modules"),
        body: { baseVersion: 3, values: { tags: "off", antispam: "off" }, reset: ["bogus"] },
      },
    ]);
  });

  it("offers Save without restart under no restart policy", async () => {
    const { user } = renderApp(modesApi({ available: false }), {
      path: "/modules",
      sections: [section],
    });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Tags" });
    await user.click(within(control).getByRole("radio", { name: "On" }));
    expect(screen.getByRole("button", { name: "Save" })).toBeDefined();
    expect(screen.queryByRole("button", { name: "Save and restart" })).toBeNull();
  });

  it("shows read-only controls without settings.protected", async () => {
    renderApp(modesApi({ readOnly: true }), { path: "/modules", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Anti-spam" });
    for (const radio of within(control).getAllByRole("radio")) {
      expect((radio as HTMLButtonElement).disabled).toBe(true);
    }
  });
});

describe("a feature module's settings page", () => {
  it("opens with its mode control and the restart banner", async () => {
    renderApp(modesApi(), { path: "/m/settings/antispam", sections: [section] });
    await screen.findByRole("heading", { level: 1, name: "Anti-spam" });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Anti-spam" });
    expect(within(control).getByRole("radio", { name: "On" }).getAttribute("aria-checked")).toBe(
      "true",
    );
    expect(screen.getByText("Restart required: Anti-spam")).toBeDefined();
    expect(screen.getByText("On after restart")).toBeDefined();
    expect(screen.queryByText("Read-only")).toBeNull();
  });

  it("shows the control read-only to a viewer with only settings.antispam", async () => {
    renderApp(modesApi({ readOnly: true }), { path: "/m/settings/antispam", sections: [section] });
    const control = await screen.findByRole("radiogroup", { name: "Mode: Anti-spam" });
    expect(
      within(control)
        .getAllByRole("radio")
        .every((r) => (r as HTMLButtonElement).disabled),
    ).toBe(true);
    expect(screen.getByText("Read-only")).toBeDefined();
  });

  it("lists no modules group page of its own in the navigation but the Features page", async () => {
    renderApp(modesApi(), { path: "/m/settings/antispam", sections: [section] });
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    const link = await within(nav).findByRole("link", { name: "Features" });
    expect(link.getAttribute("href")).toBe("/m/settings/modules");
  });
});
