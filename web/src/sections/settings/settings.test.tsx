import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Field, Group, Patch } from "@/api/gen/settingsapi";
import type { ErrorBody, FieldError } from "@/api/gen/webapi";
import { type Api, ApiError } from "@/app/api";
import { deferred, fakeApi, me, refetched, renderApp, settled } from "@/test/app";
import {
  channels,
  field,
  group,
  kindsGroup,
  recordsGroup,
  roles,
  savedCommandsGroup,
  scopesGroup,
} from "@/test/settings";
import { channelsPath, groupPath, groupsPath, rolesPath } from "./model";
import { section } from "./routes";

type SendFn = (body: Patch) => Promise<Group>;

/**
 * A fake API serving `groups` (a list, or a function read on every GET) and the pickers; PATCH
 * answers through `send`.
 */
function settingsApi(
  groups: Group[] | (() => Group[]),
  send: SendFn = () => Promise.reject(new Error("unexpected send")),
  admin = true,
): Api & { sent: Patch[] } {
  const list = typeof groups === "function" ? groups : () => groups;
  const sent: Patch[] = [];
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
        return Promise.resolve({ groups: list() } as T);
      }
      const data: Record<string, unknown> = {
        [channelsPath]: { channels },
        [rolesPath]: { roles },
      };
      return path in data
        ? Promise.resolve(data[path] as T)
        : Promise.reject(new Error(`unexpected get ${path}`));
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      expect(method).toBe("PATCH");
      const p = body as Patch;
      expect(list().some((g) => groupPath(g.name) === path)).toBe(true);
      sent.push(p);
      return send(p) as Promise<T>;
    },
  });
  return Object.assign(api, { sent });
}

function apiErr(status: number, body: Partial<ErrorBody> & { code: string }): ApiError {
  return new ApiError(status, { message: body.code, fields: [], ...body });
}

function render(api: Api, path = "/m/settings/antispam") {
  return renderApp(api, { path, sections: [section] });
}

/** The form of the group `name`, once it is there. */
async function form(name: string) {
  return screen.findByRole("form", { name });
}

/** The save bar's Save button. */
function saveButton() {
  return within(screen.getByRole("region", { name: "Changes" })).getByRole("button", {
    name: "Save",
  });
}

/** `g` with field `key` replaced by `over` applied to it. */
function withField(g: Group, key: string, over: Partial<Field>): Group {
  return {
    ...g,
    sections: g.sections.map((s) => ({
      ...s,
      fields: s.fields.map((f) => (f.key === key ? { ...f, ...over } : f)),
    })),
  };
}

/** The ID in `el`'s aria-describedby that names a problem. */
function errorText(el: HTMLElement): string | undefined {
  const id = (el.getAttribute("aria-describedby") ?? "")
    .split(" ")
    .find((x) => x.endsWith("-error"));
  return id === undefined ? undefined : (document.getElementById(id)?.textContent ?? undefined);
}

describe("a link to a setting", () => {
  it("focuses its name, not its control", async () => {
    render(settingsApi([kindsGroup()]), "/m/settings/antispam#honeypot_channel");
    await form("Anti-spam");
    expect(document.activeElement?.id).toBe("setting-honeypot_channel-label");
  });

  it("does so where it can't be changed", async () => {
    const g = withField(kindsGroup(), "honeypot_channel", { readOnly: true });
    render(settingsApi([g]), "/m/settings/antispam#honeypot_channel");
    await form("Anti-spam");
    expect(document.activeElement?.id).toBe("setting-honeypot_channel-label");
  });

  it("is ignored for a setting the group doesn't have", async () => {
    render(settingsApi([kindsGroup()]), "/m/settings/antispam#gone");
    await form("Anti-spam");
    expect(document.activeElement).toBe(document.body);
  });
});

describe("a setting another one leaves unused", () => {
  const scope = { selected: "Selected", all: "All channels" };
  const github = (value: keyof typeof scope, version = 6) =>
    group({
      name: "github",
      module: "github",
      title: "GitHub",
      version,
      sections: [
        {
          title: "Issue links",
          scopes: [],
          fields: [
            field({
              key: "reference_scope",
              kind: "enum",
              label: "Post issue links in",
              value,
              default: "selected",
              choices: Object.entries(scope).map(([v, label]) => ({ value: v, label })),
            }),
            field({
              key: "reference_channels",
              kind: "channels",
              label: "Issue link channels",
              value: ["201"],
              default: [],
              optional: true,
              channelTypes: [0],
              when: { key: "reference_scope", values: ["selected"] },
            }),
          ],
        },
      ],
    });
  const picker = () => screen.queryByRole("group", { name: "Issue link channels" });

  it("is hidden while it is, and its value kept", async () => {
    const api = settingsApi([github("selected")], () => Promise.resolve(github("all", 7)));
    const { user } = render(api, "/m/settings/github");
    await form("GitHub");
    expect(picker()).not.toBeNull();
    const choice = screen.getByRole("combobox", { name: "Post issue links in" });
    await user.selectOptions(choice, "all");
    expect(picker()).toBeNull();
    await user.selectOptions(choice, "selected");
    expect(picker()).not.toBeNull();
    await user.selectOptions(choice, "all");
    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(1));
    expect(api.sent[0]).toEqual({ baseVersion: 6, values: { reference_scope: "all" }, reset: [] });
    expect(await screen.findAllByText("Saved")).not.toHaveLength(0);
    expect(picker()).toBeNull();
  });

  it("stays in view with an unsaved change", async () => {
    const { user } = render(settingsApi([github("selected")]), "/m/settings/github");
    await form("GitHub");
    const channelsField = picker() as HTMLElement;
    await user.click(await within(channelsField).findByRole("button", { name: "Remove honeypot" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Post issue links in" }), "all");
    expect(picker()).not.toBeNull();
  });

  it("stays in view with a reset queued", async () => {
    const g = withField(github("selected"), "reference_channels", { isDefault: false });
    const { user } = render(settingsApi([g]), "/m/settings/github");
    await form("GitHub");
    await user.click(screen.getByRole("button", { name: "Reset Issue link channels" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Post issue links in" }), "all");
    expect(picker()).not.toBeNull();
  });

  it("stays in view with another writer's value to choose from", async () => {
    const theirs = withField(github("all", 7), "reference_channels", { value: ["202"] });
    const api = settingsApi([github("selected")], () =>
      Promise.reject(apiErr(409, { code: "conflict", message: "Conflict.", data: theirs })),
    );
    const { user } = render(api, "/m/settings/github");
    await form("GitHub");
    const channelsField = picker() as HTMLElement;
    await user.click(await within(channelsField).findByRole("button", { name: "Remove honeypot" }));
    await user.click(saveButton());
    await user.click(await screen.findByRole("button", { name: "Reload" }));
    expect(await screen.findByText(/^Changed elsewhere/)).toBeDefined();
    expect(screen.getByRole("combobox", { name: "Post issue links in" })).toHaveProperty(
      "value",
      "all",
    );
    expect(picker()).not.toBeNull();
    await user.click(screen.getByRole("button", { name: "Use theirs for Issue link channels" }));
    expect(picker()).toBeNull();
  });

  it("stays in view with a problem", async () => {
    const g = {
      ...github("all"),
      problems: [{ field: "reference_channels", code: "x", message: "At most 25." }],
    };
    render(settingsApi([g]), "/m/settings/github");
    await form("GitHub");
    expect(picker()).not.toBeNull();
    expect(screen.getByText("At most 25.")).toBeDefined();
  });
});

describe("General", () => {
  it("has a tab per group and opens the first from /m/settings", async () => {
    const two = [kindsGroup(), recordsGroup()];
    const { router } = render(settingsApi(two), "/m/settings");
    await form("Anti-spam");
    expect(router.state.location.pathname).toBe("/m/settings/antispam");
    const links = within(screen.getByRole("navigation", { name: "General" })).getAllByRole("link");
    expect(links.map((a) => [a.textContent, a.getAttribute("aria-current")])).toEqual([
      ["Anti-spam", "page"],
      ["Extension list", null],
    ]);
  });

  it("follows a group link", async () => {
    const { user } = render(settingsApi([kindsGroup(), recordsGroup()]));
    await form("Anti-spam");
    const nav = screen.getByRole("navigation", { name: "General" });
    await user.click(within(nav).getByRole("link", { name: "Extension list" }));
    await form("Extension list");
  });

  it("shows Not found for a group the API doesn't have", async () => {
    render(settingsApi([kindsGroup()]), "/m/settings/nope");
    await screen.findByRole("heading", { level: 1, name: "Not found" });
  });
});

describe("unsaved changes guard", () => {
  /** Anti-spam with Shadow mode changed, and Extensions asked for. */
  async function leaving(send?: SendFn) {
    const api = settingsApi([kindsGroup(), recordsGroup()], send);
    const view = render(api);
    await form("Anti-spam");
    await view.user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    const nav = screen.getByRole("navigation", { name: "General" });
    const leave = async () => {
      await view.user.click(within(nav).getByRole("link", { name: "Extension list" }));
      return within(await screen.findByRole("alertdialog", { name: "Unsaved changes" }));
    };
    return { ...view, api, leave, dialog: await leave() };
  }
  const stays = async (path: () => string) => {
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(path()).toBe("/m/settings/antispam");
    expect(screen.getByText("Unsaved changes: 1")).toBeDefined();
  };

  it("asks before switching groups: Stay keeps the changes, Discard drops them", async () => {
    const { user, router, api, leave, dialog } = await leaving();
    await user.click(dialog.getByRole("button", { name: "Stay" }));
    await stays(() => router.state.location.pathname);

    const again = await leave();
    await user.click(again.getByRole("button", { name: "Discard" }));
    await form("Extension list");
    expect(api.sent).toEqual([]);
  });

  it("saves, then leaves", async () => {
    const saved = deferred<Group>();
    const { user, router, api, dialog } = await leaving(() => saved.promise);
    await user.click(dialog.getByRole("button", { name: "Save" }));
    expect(api.sent).toEqual([{ baseVersion: 6, values: { shadow: false }, reset: [] }]);
    expect(router.state.location.pathname).toBe("/m/settings/antispam");
    expect(dialog.getByRole("button", { name: "Saving" })).toHaveProperty("disabled", true);
    expect(dialog.getByRole("button", { name: "Discard" })).toHaveProperty("disabled", true);
    const errors = vi.spyOn(console, "error");
    saved.resolve(withField(kindsGroup({ version: 7 }), "shadow", { value: false }));
    await form("Extension list");
    await settled();
    // Leaving twice throws.
    expect(errors).not.toHaveBeenCalled();
  });

  it("stays on a refused save, at the first problem", async () => {
    const fields: FieldError[] = [{ field: "note", code: "x", message: "Too long." }];
    const { user, router, dialog } = await leaving(() =>
      Promise.reject(apiErr(422, { code: "validation", fields })),
    );
    await user.click(dialog.getByRole("button", { name: "Save" }));
    await stays(() => router.state.location.pathname);
    expect(screen.getByText("Too long.")).toBeDefined();
    await waitFor(() => expect(document.activeElement?.id).toBe("setting-note"));
  });

  it.each(["Stay", "Escape"])("gives the focus back after %s", async (how) => {
    const { user, router, dialog } = await leaving();
    await (how === "Escape"
      ? user.keyboard("{Escape}")
      : user.click(dialog.getByRole("button", { name: how })));
    await stays(() => router.state.location.pathname);
    const nav = screen.getByRole("navigation", { name: "General" });
    await waitFor(() =>
      expect(document.activeElement).toBe(
        within(nav).getByRole("link", { name: "Extension list" }),
      ),
    );
  });

  it("gives the focus to the save bar when what had it is gone", async () => {
    const { user, router } = await leaving();
    await user.keyboard("{Escape}");
    await stays(() => router.state.location.pathname);
    (document.activeElement as HTMLElement).blur();
    await act(() => router.navigate("/m/settings/extensions"));
    await screen.findByRole("alertdialog", { name: "Unsaved changes" });
    await user.keyboard("{Escape}");
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByRole("region", { name: "Changes" })),
    );
  });

  describe("signing out", () => {
    async function signingOut(send?: SendFn) {
      const logout = vi.fn(() => Promise.resolve());
      const view = render({ ...settingsApi([kindsGroup()], send), logout });
      await form("Anti-spam");
      await view.user.click(screen.getByRole("switch", { name: "Shadow mode" }));
      const signOut = async () => {
        await view.user.click(screen.getByRole("button", { name: "Sign out" }));
        return within(await screen.findByRole("alertdialog", { name: "Unsaved changes" }));
      };
      return { ...view, logout, signOut };
    }
    const gone = () => screen.findByRole("link", { name: "Sign in with Discord" });

    it("asks first: Stay keeps the changes, Discard signs out", async () => {
      const { user, router, logout, signOut } = await signingOut();
      await user.click((await signOut()).getByRole("button", { name: "Stay" }));
      await stays(() => router.state.location.pathname);
      expect(logout).not.toHaveBeenCalled();
      await user.click((await signOut()).getByRole("button", { name: "Discard" }));
      await gone();
      expect(logout).toHaveBeenCalledOnce();
    });

    it("waits for a save", async () => {
      const saved = deferred<Group>();
      const { user, logout, signOut } = await signingOut(() => saved.promise);
      await user.click((await signOut()).getByRole("button", { name: "Save" }));
      expect(logout).not.toHaveBeenCalled();
      saved.resolve(withField(kindsGroup({ version: 7 }), "shadow", { value: false }));
      await gone();
      expect(logout).toHaveBeenCalledOnce();
    });

    it("doesn't happen when the save is refused", async () => {
      const { user, router, logout, signOut } = await signingOut(() =>
        Promise.reject(new Error("offline")),
      );
      await user.click((await signOut()).getByRole("button", { name: "Save" }));
      await stays(() => router.state.location.pathname);
      expect(logout).not.toHaveBeenCalled();
    });
  });

  it("stays when the group changed elsewhere, and then saves only after Reload", async () => {
    const theirs = kindsGroup({ version: 7 });
    const { user, router, leave, dialog } = await leaving(() =>
      Promise.reject(
        apiErr(409, { code: "conflict", data: withField(theirs, "note", { value: "x" }) }),
      ),
    );
    await user.click(dialog.getByRole("button", { name: "Save" }));
    await stays(() => router.state.location.pathname);
    const why = "Conflict: revision 7 saved elsewhere";
    const notice = screen.getByRole("button", { name: "Reload" }).closest("[role=alert]");
    expect(notice?.textContent).toContain(why);
    await waitFor(() => expect(document.activeElement).toBe(notice));
    expect(screen.getByRole("region", { name: "Changes" }).textContent).toContain(why);
    const again = await leave();
    expect(again.getByText(why)).toBeDefined();
    expect(again.getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
    await user.click(again.getByRole("button", { name: "Discard" }));
    await form("Extension list");
  });

  it("stays when a save fails", async () => {
    const { user, router, dialog } = await leaving(() => Promise.reject(new Error("offline")));
    await user.click(dialog.getByRole("button", { name: "Save" }));
    await stays(() => router.state.location.pathname);
    const why = screen.getByText("Not saved");
    await waitFor(() => expect(document.activeElement?.contains(why)).toBe(true));
    expect(document.activeElement).not.toBe(document.body);
  });

  it("doesn't ask without changes", async () => {
    const { user } = render(settingsApi([kindsGroup(), recordsGroup()]));
    await form("Anti-spam");
    const nav = screen.getByRole("navigation", { name: "General" });
    await user.click(within(nav).getByRole("link", { name: "Extension list" }));
    await form("Extension list");
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("holds the tab's unload while there are changes", async () => {
    const { user } = render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    const unload = () => {
      const e = new Event("beforeunload", { cancelable: true });
      window.dispatchEvent(e);
      return e.defaultPrevented;
    };
    expect(unload()).toBe(false);
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    expect(unload()).toBe(true);
    await user.click(screen.getByRole("button", { name: "Discard" }));
    expect(unload()).toBe(false);
  });
});

describe("settings form", () => {
  it("renders sections, with keys hidden until Show setting IDs", async () => {
    const { user } = render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    expect(screen.getByRole("heading", { level: 2, name: "Mode" })).toBeDefined();
    expect(screen.getByRole("heading", { level: 2, name: "Honeypot" })).toBeDefined();
    expect(screen.queryByText("honeypot_action")).toBeNull();
    await user.click(screen.getByRole("switch", { name: "Show setting IDs" }));
    expect(screen.getByText("honeypot_action")).toBeDefined();
    expect(window.localStorage.getItem("kei-kun.settings.showKeys")).toBe("1");
  });

  it("works without local storage", async () => {
    const get = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    const set = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("denied");
    });
    try {
      const { user } = render(settingsApi([kindsGroup()]));
      await form("Anti-spam");
      await user.click(screen.getByRole("switch", { name: "Show setting IDs" }));
      expect(screen.getByText("honeypot_action")).toBeDefined();
    } finally {
      get.mockRestore();
      set.mockRestore();
    }
  });

  it("gives each kind its input, labelled, with help as its description", async () => {
    render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    const shadow = screen.getByRole("switch", { name: "Shadow mode" });
    expect(shadow.getAttribute("aria-checked")).toBe("true");
    expect(shadow.getAttribute("aria-describedby")).toBe("setting-shadow-help");
    expect(screen.getByRole("combobox", { name: "Action" })).toHaveProperty("value", "ban");
    const dur = screen.getByRole("textbox", { name: "Delete messages" });
    expect(dur).toHaveProperty("value", "1h");
    // The duration's units are always there, and the full hint is read with the field.
    expect(dur.getAttribute("aria-describedby")).toContain("setting-honeypot_delete_messages-hint");
    expect(document.getElementById("setting-honeypot_delete_messages-hint")?.textContent).toBe(
      "e.g. 30s, 5m, 1h, 2d, 1w",
    );
    expect(screen.getAllByText("s/m/h/d/w")).not.toHaveLength(0);
    expect(screen.getByRole("textbox", { name: "Channels" })).toHaveProperty("value", "3");
    const note = screen.getByRole("textbox", { name: "Note" });
    expect(note).toHaveProperty("value", "");
    // The limit shows in the help; a longer value is the server's to refuse (422).
    expect(note.getAttribute("maxlength")).toBeNull();
    expect(screen.getByText("Max: 100 characters")).toBeDefined();
    // Pickers name their value once the lists load; a channel the viewer can't see is its ID.
    expect(await screen.findByRole("button", { name: "Channel honeypot" })).toBeDefined();
    expect(await screen.findByRole("button", { name: "Alert role Moderator" })).toBeDefined();
    const ping = screen.getByRole("group", { name: "Ping roles" });
    expect(within(ping).getByRole("button", { name: "Remove Trusted" })).toBeDefined();
    const ignored = screen.getByRole("group", { name: "Ignored channels" });
    expect(within(ignored).getByText("general")).toBeDefined();
    expect(within(ignored).getByText("999")).toBeDefined();
  });

  it("shows Loading in pickers until their lists arrive, never a bare ID", async () => {
    const lists = deferred<unknown>();
    const api = settingsApi([kindsGroup()]);
    const get = api.get.bind(api);
    api.get = <T,>(path: string, signal?: AbortSignal) =>
      path === groupsPath ? get<T>(path, signal) : (lists.promise as Promise<T>);
    render(api);
    await form("Anti-spam");
    expect(screen.getByRole("button", { name: "Channel Loading" })).toBeDefined();
    expect(screen.queryByText("201")).toBeNull();
  });

  it("shows state lines: Unsaved (was …) and Default: …", async () => {
    const { user } = render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    await user.selectOptions(screen.getByRole("combobox", { name: "Action" }), "softban");
    expect(screen.getByText("Unsaved (was Ban)")).toBeDefined();
    expect(screen.getAllByText("Default: Ban")).not.toHaveLength(0);
    expect(screen.getByText("Default: On")).toBeDefined();
  });

  it("sends each kind's JSON value with the base version", async () => {
    const api = settingsApi([kindsGroup()], () => Promise.resolve(kindsGroup({ version: 7 })));
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Action" }), "softban");
    const dur = screen.getByRole("textbox", { name: "Delete messages" });
    await user.clear(dur);
    await user.type(dur, " 2d ");
    const num = screen.getByRole("textbox", { name: "Channels" });
    await user.clear(num);
    await user.type(num, "5");
    await user.type(screen.getByRole("textbox", { name: "Note" }), "hi");
    // Single pickers: choose from the list; clear.
    await user.click(await screen.findByRole("button", { name: "Channel honeypot" }));
    expect(screen.queryByRole("option", { name: "voice" })).toBeNull(); // not a text or forum
    await user.click(screen.getByRole("option", { name: "help-forum" }));
    await user.click(screen.getByRole("button", { name: "Clear Alert role" }));
    // List pickers: add from the list, remove a chip.
    await user.click(screen.getByRole("button", { name: "Add role" }));
    await user.click(screen.getByRole("option", { name: "Helper" }));
    await user.keyboard("{Escape}");
    const ignored = screen.getByRole("group", { name: "Ignored channels" });
    await user.click(within(ignored).getByRole("button", { name: "Remove general" }));

    expect(screen.getByText("Unsaved changes: 9")).toBeDefined();
    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(1));
    expect(api.sent[0]).toEqual({
      baseVersion: 6,
      values: {
        shadow: false,
        honeypot_action: "softban",
        honeypot_delete_messages: "2d",
        dup_channels: 5,
        note: "hi",
        honeypot_channel: "204",
        alert_role: null,
        ping_roles: ["302", "303"],
        ignored_channels: ["999"],
      },
      reset: [],
    });
    expect(await screen.findAllByText("Saved")).not.toHaveLength(0);
  });

  it.each([
    ["3x", "3x"],
    ["", ""],
    ["9007199254740993", "9007199254740993"],
    ["-4", -4],
  ])("sends int %j as %j", async (typed, want) => {
    const api = settingsApi([kindsGroup()], () => Promise.resolve(kindsGroup()));
    const { user } = render(api);
    await form("Anti-spam");
    const num = screen.getByRole("textbox", { name: "Channels" });
    await user.clear(num);
    if (typed !== "") {
      await user.type(num, typed);
    }
    await user.click(saveButton());
    await waitFor(() => expect(api.sent[0]?.values).toEqual({ dup_channels: want }));
  });

  it("sends an emptied string as empty", async () => {
    const g = withField(kindsGroup(), "note", { value: "hello", isDefault: false });
    const api = settingsApi([g], () => Promise.resolve(g));
    const { user } = render(api);
    await form("Anti-spam");
    await user.clear(screen.getByRole("textbox", { name: "Note" }));
    await user.click(saveButton());
    await waitFor(() => expect(api.sent[0]?.values).toEqual({ note: "" }));
  });

  it("drops a change typed back to the value in use", async () => {
    const { user } = render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    const dur = screen.getByRole("textbox", { name: "Delete messages" });
    await user.type(dur, "x");
    expect(screen.getByText("Unsaved changes: 1")).toBeDefined();
    await user.type(dur, "{Backspace}");
    expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  });

  it("reads Off for an unset channel whose feature it turns off, and Not set for the rest", async () => {
    const logs = group({
      name: "shared",
      title: "General",
      sections: [
        {
          title: "Logs",
          scopes: [],
          fields: [
            field({
              key: "log_mod",
              kind: "channel",
              label: "Moderation",
              optional: true,
              unsetOff: true,
            }),
            field({ key: "alert", kind: "channel", label: "Alerts", optional: true }),
          ],
        },
      ],
    });
    render(settingsApi([logs]), "/m/settings/shared");
    await form("General");
    expect(screen.getByRole("button", { name: "Moderation Off" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Alerts Not set" })).toBeDefined();
  });

  it("resets a field through reset, not by sending the default", async () => {
    const api = settingsApi([kindsGroup()], () => Promise.resolve(kindsGroup({ version: 7 })));
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("button", { name: "Reset Alert role" }));
    expect(screen.getByText("Unsaved: reset to default")).toBeDefined();
    expect(screen.getByRole("button", { name: /^Alert role/ }).textContent).toContain("Not set");
    await user.click(saveButton());
    await waitFor(() =>
      expect(api.sent[0]).toEqual({ baseVersion: 6, values: {}, reset: ["alert_role"] }),
    );
  });

  it("offers Reset only where the value isn't the default", async () => {
    render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    // Shadow mode is stored at its default; Channel isn't the default.
    expect(screen.queryByRole("button", { name: "Reset Shadow mode" })).toBeNull();
    expect(screen.getByRole("button", { name: "Reset Channel" })).toBeDefined();
  });

  it("says No changes when the save changed nothing", async () => {
    const api = settingsApi([kindsGroup()], () => Promise.resolve(kindsGroup()));
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("button", { name: "Reset Channel" }));
    await user.click(saveButton());
    expect(await screen.findAllByText("No changes")).not.toHaveLength(0);
  });

  it("discards changes", async () => {
    const { user } = render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await user.click(screen.getByRole("button", { name: "Discard" }));
    expect(screen.getByRole("switch", { name: "Shadow mode" }).getAttribute("aria-checked")).toBe(
      "true",
    );
    expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  });
});

describe("pickers by keyboard", () => {
  it("opens from the trigger, moves with arrows and picks with Enter", async () => {
    const api = settingsApi([kindsGroup()], () => Promise.resolve(kindsGroup()));
    const { user } = render(api);
    await form("Anti-spam");
    const trigger = await screen.findByRole("button", { name: "Channel honeypot" });
    expect(trigger.getAttribute("aria-haspopup")).toBe("listbox");
    trigger.focus();
    await user.keyboard("{Enter}");
    const search = await screen.findByRole("combobox", { name: "Search channels" });
    await waitFor(() => expect(document.activeElement).toBe(search));
    const listbox = screen.getByRole("listbox", { name: "Channel" });
    expect(search.getAttribute("aria-controls")).toBe(listbox.id);
    // Text and forum channels: general (top level), then Moderation's honeypot, help-forum.
    const options = within(listbox).getAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual(["general", "honeypot", "help-forum"]);
    // It opens on the selected option.
    expect(search.getAttribute("aria-activedescendant")).toBe(options[1]?.id);
    await user.keyboard("{ArrowDown}");
    expect(search.getAttribute("aria-activedescendant")).toBe(options[2]?.id);
    await user.keyboard("{ArrowDown}");
    expect(search.getAttribute("aria-activedescendant")).toBe(options[0]?.id);
    await user.keyboard("{End}{Enter}");
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(screen.getByRole("button", { name: "Channel help-forum" })).toBeDefined();
  });

  it("filters by name and category", async () => {
    const { user } = render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    await user.click(await screen.findByRole("button", { name: "Channel honeypot" }));
    const search = await screen.findByRole("combobox", { name: "Search channels" });
    expect(search.getAttribute("placeholder")).toBe("Search channels");
    await user.type(search, "moder");
    const listbox = screen.getByRole("listbox");
    expect(
      within(listbox)
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual(["honeypot", "help-forum"]);
    await user.clear(search);
    await user.type(search, "gen");
    expect(
      within(listbox)
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual(["general"]);
  });

  it("toggles list options with Enter and keeps the list open", async () => {
    const api = settingsApi([kindsGroup()], () => Promise.resolve(kindsGroup()));
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(await screen.findByRole("button", { name: "Add role" }));
    const search = await screen.findByRole("combobox", { name: "Search roles" });
    const listbox = screen.getByRole("listbox", { name: "Ping roles" });
    expect(listbox.getAttribute("aria-multiselectable")).toBe("true");
    await user.type(search, "help");
    await user.keyboard("{Enter}");
    expect(
      within(listbox).getByRole("option", { name: "Helper" }).getAttribute("aria-selected"),
    ).toBe("true");
    await user.keyboard("{Enter}");
    expect(
      within(listbox).getByRole("option", { name: "Helper" }).getAttribute("aria-selected"),
    ).toBe("false");
  });

  it("returns focus to the trigger after Clear", async () => {
    const { user } = render(settingsApi([kindsGroup()]));
    await form("Anti-spam");
    await screen.findByRole("button", { name: "Alert role Moderator" });
    await user.click(screen.getByRole("button", { name: "Clear Alert role" }));
    const trigger = screen.getByRole("button", { name: "Alert role Not set" });
    expect(document.activeElement).toBe(trigger);
  });
});

describe("protected fields", () => {
  const shared = () =>
    group({
      name: "shared",
      title: "Staff & logging",
      sections: [
        {
          title: "Staff",
          scopes: [],
          fields: [
            field({
              key: "staff_roles",
              kind: "roles",
              label: "Staff roles",
              value: ["301"],
              default: [],
              isDefault: false,
              protected: true,
              readOnly: true,
            }),
          ],
        },
      ],
    });

  it("shows them read-only as chips with the reason, without input or Reset", async () => {
    const g = shared();
    const other = field({ key: "zone", kind: "bool", label: "Zone", value: true });
    const sections = [...g.sections, { title: "Time", scopes: [], fields: [other] }];
    render(settingsApi([{ ...g, sections }], undefined, false), "/m/settings/shared");
    await form("Staff & logging");
    expect(screen.getByText("Protected")).toBeDefined();
    const box = screen.getByRole("group", { name: "Staff roles" });
    expect(box.getAttribute("aria-describedby")).toBe("setting-staff_roles-readonly");
    expect(screen.getByText("Read-only")).toBeDefined();
    expect(await within(box).findByText("Moderator")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Add role" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Reset/ })).toBeNull();
  });

  it("say so once over a form that has nothing else", async () => {
    render(settingsApi([shared()], undefined, false), "/m/settings/shared");
    await form("Staff & logging");
    expect(screen.getAllByText("Read-only")).toHaveLength(1);
    expect(screen.queryByText("Protected")).toBeNull();
  });

  it("are editable with the capabilities", async () => {
    const g = withField(shared(), "staff_roles", { readOnly: false });
    render(settingsApi([g]), "/m/settings/shared");
    await form("Staff & logging");
    expect(screen.getByRole("button", { name: "Add role" })).toBeDefined();
    expect(screen.queryByText("Protected")).toBeNull();
    expect(screen.queryByText("Read-only")).toBeNull();
  });
});

describe("scope lines", () => {
  it("show the groups read-only under their section, with no role list or input", async () => {
    render(settingsApi([scopesGroup()]));
    await form("Anti-spam");
    expect(screen.getByRole("heading", { level: 2, name: "Exceptions" })).toBeDefined();
    const box = screen.getByRole("group", { name: "No anti-spam for" });
    expect(within(box).getByText("Staff")).toBeDefined();
    expect(within(box).getByText("Trusted")).toBeDefined();
    expect(box.getAttribute("aria-describedby")).toBe("scope-antispam-exempt-note");
    expect(screen.getByRole("link", { name: "Change in Access" }).getAttribute("href")).toBe(
      "/access#antispam",
    );
    expect(screen.getByText("Exception")).toBeDefined();
    // Not the default: no Default marker.
    expect(screen.queryByText("Default")).toBeNull();
    // The role list the scope replaced is gone: nothing to pick, reset or save.
    expect(screen.queryByRole("button", { name: "Add role" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Reset/ })).toBeNull();
    expect(screen.queryByText(/Exempt roles/)).toBeNull();
  });

  it("show No groups and the Default marker, and the scope ID with the keys", async () => {
    const g = scopesGroup();
    const sec = g.sections[1];
    if (sec === undefined) {
      throw new Error("no Exemptions section");
    }
    const line = {
      scope: "antispam.exempt",
      label: "No anti-spam for",
      groups: [],
      isDefault: true,
    };
    const one = { ...g, sections: [g.sections[0], { ...sec, scopes: [line] }] } as Group;
    const { user } = render(settingsApi([one]));
    await form("Anti-spam");
    const box = screen.getByRole("group", { name: "No anti-spam for" });
    expect(within(box).getByText("No groups")).toBeDefined();
    expect(screen.getByText("Default")).toBeDefined();
    expect(screen.queryByText("antispam.exempt")).toBeNull();
    await user.click(screen.getByRole("switch", { name: "Show setting IDs" }));
    expect(screen.getByText("antispam.exempt")).toBeDefined();
  });
});

describe("records", () => {
  it("edits, adds, moves and removes items, and sends the list", async () => {
    const api = settingsApi([recordsGroup()], () => Promise.resolve(recordsGroup()));
    const { user } = render(api, "/m/settings/extensions");
    await form("Extension list");
    expect(screen.getByText("Items: 2 / 3")).toBeDefined();
    const url2 = screen.getByRole("textbox", { name: "URL, item 2" });
    await user.clear(url2);
    await user.type(url2, "https://c.example/i.json");
    await user.selectOptions(screen.getByRole("combobox", { name: "Action, item 1" }), "silent");

    await user.click(screen.getByRole("button", { name: "Move item 2 up" }));
    // Focus follows the moved item, onto the control still enabled.
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Move item 1 down" }));
    expect(screen.getByRole("textbox", { name: "URL, item 1" })).toHaveProperty(
      "value",
      "https://c.example/i.json",
    );

    await user.click(screen.getByRole("button", { name: "Add item" }));
    expect(document.activeElement).toBe(screen.getByRole("textbox", { name: "URL, item 3" }));
    expect(screen.getByText("Items: 3 / 3")).toBeDefined();
    expect(screen.getByRole("button", { name: "Add item" })).toHaveProperty("disabled", true);
    await user.type(screen.getByRole("textbox", { name: "URL, item 3" }), "https://d.example");
    await user.click(screen.getByRole("button", { name: "Channel, item 3 Not set" }));
    await user.click(screen.getByRole("option", { name: "general" }));

    await user.click(screen.getByRole("button", { name: "Remove item 2" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Remove item 2" }));
    expect(screen.getByRole("button", { name: "Add item" })).toHaveProperty("disabled", false);

    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(1));
    expect(api.sent[0]?.values).toEqual({
      sources: [
        { url: "https://c.example/i.json", channel: null, action: "silent", every: "1d" },
        { url: "https://d.example", channel: "202", action: "post", every: "0" },
      ],
    });
  });

  it("picks an item's roles, adds and removes items with them", async () => {
    const api = settingsApi([savedCommandsGroup()], () => Promise.resolve(savedCommandsGroup()));
    const { user } = render(api, "/m/settings/mod");
    await form("Moderation");
    const first = within(screen.getByRole("group", { name: "Roles, item 1" }));
    expect(await first.findByText("Helper")).toBeDefined();
    await user.click(first.getByRole("button", { name: "Remove Trusted" }));

    await user.click(screen.getByRole("button", { name: "Add item" }));
    await user.type(screen.getByRole("textbox", { name: "Name, item 2" }), "quiet");
    const second = within(screen.getByRole("group", { name: "Roles, item 2" }));
    await user.click(second.getByRole("button", { name: "Add role" }));
    await user.click(await screen.findByRole("option", { name: "Moderator" }));
    await user.keyboard("{Escape}");

    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(1));
    expect(api.sent[0]?.values).toEqual({
      saved_commands: [
        {
          name: "calm",
          command: "timeout",
          duration: "1h",
          roles: ["303"],
          reason: "See <#202>",
        },
        { name: "quiet", command: "warn", duration: "0", roles: ["301"], reason: "" },
      ],
    });
  });

  it("removes an item with roles, and takes the change back", async () => {
    const { user } = render(settingsApi([savedCommandsGroup()]), "/m/settings/mod");
    await form("Moderation");
    await user.click(screen.getByRole("button", { name: "Remove item 1" }));
    expect(screen.queryByRole("group", { name: "Roles, item 1" })).toBeNull();
    expect(saveButton()).toHaveProperty("disabled", false);
    await user.click(screen.getByRole("button", { name: "Discard" }));
    expect(screen.getByRole("group", { name: "Roles, item 1" })).toBeDefined();
  });

  it("asks for a length for a timeout alone, and starts an item as Warn", async () => {
    const { user } = render(settingsApi([savedCommandsGroup()]), "/m/settings/mod");
    await form("Moderation");
    const length = (n: number) => screen.queryByRole("textbox", { name: `Length, item ${n}` });
    const command = (n: number) => screen.getByRole("combobox", { name: `Command, item ${n}` });
    expect(length(1)).not.toBeNull();
    await user.click(screen.getByRole("button", { name: "Add item" }));
    expect(command(2)).toHaveProperty("value", "warn");
    expect(length(2)).toBeNull();
    await user.selectOptions(command(2), "Timeout");
    expect(length(2)).not.toBeNull();
    await user.selectOptions(command(2), "Kick");
    expect(length(2)).toBeNull();
    await user.selectOptions(command(1), "Kick");
    expect(length(1)).toBeNull();
  });

  it.each([1280, 390])(
    "completes a channel in an item's reason at %i px, and sends one line, trimmed",
    async (width) => {
      window.innerWidth = width;
      const api = settingsApi([savedCommandsGroup()], () => Promise.resolve(savedCommandsGroup()));
      const { user } = render(api, "/m/settings/mod");
      await form("Moderation");
      const reason = screen.getByRole("textbox", { name: "Reason, item 1" });
      expect(reason.tagName).toBe("TEXTAREA");
      await user.clear(reason);
      await user.type(reason, "Read #gen");
      await screen.findByRole("option", { name: "general" });
      await user.keyboard("{Enter}");
      expect(reason).toHaveProperty("value", "Read <#202>");
      await user.keyboard("{Enter}first.{Enter}");
      expect(reason).toHaveProperty("value", "Read <#202> first. ");
      await user.click(saveButton());
      await waitFor(() => expect(api.sent).toHaveLength(1));
      expect(api.sent[0]?.values).toMatchObject({
        saved_commands: [{ name: "calm", reason: "Read <#202> first." }],
      });
    },
  );

  it("shows roles refused at their item", async () => {
    const refused: FieldError = {
      field: "saved_commands.1.roles",
      code: "core.at_most_items",
      message: "Roles in item 1 must have at most 25 items.",
    };
    const api = settingsApi([savedCommandsGroup()], () =>
      Promise.reject(apiErr(422, { code: "validation", fields: [refused] })),
    );
    const { user } = render(api, "/m/settings/mod");
    await form("Moderation");
    await user.type(screen.getByRole("textbox", { name: "Reason, item 1" }), "!");
    await user.click(saveButton());
    expect(await screen.findByText(refused.message)).toBeDefined();
    const roles1 = within(screen.getByRole("group", { name: "Roles, item 1" }));
    expect(errorText(roles1.getByRole("button", { name: "Add role" }))).toBe(refused.message);
  });

  it("offers nothing to change without the permission", async () => {
    const g = savedCommandsGroup({ readOnly: true });
    render(settingsApi([g]), "/m/settings/mod");
    await form("Moderation");
    expect(screen.getByText("Items: 1")).toBeDefined();
    for (const name of ["Add item", "Remove item 1", "Add role"]) {
      expect(screen.queryByRole("button", { name })).toBeNull();
    }
    expect(screen.queryByRole("textbox", { name: "Reason, item 1" })).toBeNull();
  });

  it("works from the keyboard", async () => {
    const { user } = render(settingsApi([recordsGroup()]), "/m/settings/extensions");
    await form("Extension list");
    screen.getByRole("button", { name: "Move item 1 down" }).focus();
    await user.keyboard("{Enter}");
    expect(screen.getByRole("textbox", { name: "URL, item 2" })).toHaveProperty(
      "value",
      "https://a.example/index.json",
    );
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Move item 2 up" }));
    await user.keyboard(" ");
    expect(screen.getByRole("textbox", { name: "URL, item 1" })).toHaveProperty(
      "value",
      "https://a.example/index.json",
    );
  });

  it("names item fields once in a header: help, Unique, Optional, length limit", async () => {
    const g = recordsGroup();
    const f = g.sections[0]?.fields[0];
    const items = f?.items.map((it) =>
      it.key === "url" ? { ...it, help: "The index file." } : it,
    );
    const withNote = recordsGroup({
      items: [
        ...(items ?? []),
        {
          key: "note",
          kind: "string",
          label: "Note",
          help: "",
          choices: [],
          optional: true,
          maxLen: 40,
          channelTypes: [],
          naturalKey: false,
          when: null,
        },
      ],
      value: [{ url: "u", channel: null, action: "post", every: "1h", note: "" }],
    });
    render(settingsApi([withNote]), "/m/settings/extensions");
    await form("Extension list");
    // The header (wide screens) holds each field's notes once, under an ID its inputs cite.
    const urlNotes = document.getElementById("setting-sources-items-url-help");
    expect(urlNotes?.textContent).toBe("UniqueMax: 200 charactersThe index file.");
    const noteNotes = document.getElementById("setting-sources-items-note-help");
    expect(noteNotes?.textContent).toBe("OptionalMax: 40 characters");
    expect(document.querySelectorAll("[id='setting-sources-items-url-help']")).toHaveLength(1);
    const note = screen.getByRole("textbox", { name: "Note, item 1" });
    expect(note.getAttribute("maxlength")).toBeNull();
    expect(note.getAttribute("aria-required")).toBeNull();
    expect(note.getAttribute("aria-describedby")).toContain("setting-sources-items-note-help");
    const url = screen.getByRole("textbox", { name: "URL, item 1" });
    expect(url.getAttribute("maxlength")).toBeNull();
    expect(url.getAttribute("aria-required")).toBe("true");
    expect(url.getAttribute("aria-describedby")).toContain("setting-sources-items-url-help");
  });

  it("removes the last item, focusing Add item", async () => {
    const one = recordsGroup({
      value: [{ url: "https://a.example", channel: null, action: "post", every: "1h" }],
    });
    const { user } = render(settingsApi([one]), "/m/settings/extensions");
    await form("Extension list");
    await user.click(screen.getByRole("button", { name: "Remove item 1" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Add item" }));
    expect(screen.getByText("Items: 0 / 3")).toBeDefined();
  });

  it("moves stored problems with their items and drops a removed item's", async () => {
    const g = {
      ...recordsGroup(),
      problems: [
        { field: "sources.2.every", code: "x", message: "Interval too short." },
        { field: "sources.1", code: "y", message: "Item 1 is odd." },
      ],
    };
    const { user } = render(settingsApi([g]), "/m/settings/extensions");
    await form("Extension list");
    const every2 = screen.getByRole("textbox", { name: "Interval, item 2" });
    expect(errorText(every2)).toBe("Interval too short.");

    await user.click(screen.getByRole("button", { name: "Move item 2 up" }));
    expect(errorText(screen.getByRole("textbox", { name: "Interval, item 1" }))).toBe(
      "Interval too short.",
    );
    expect(
      screen.getByRole("textbox", { name: "Interval, item 2" }).getAttribute("aria-invalid"),
    ).toBe("true"); // item 2 is now the old item 1, with its own problem
    expect(screen.getByText("Item 1 is odd.").closest("li")?.getAttribute("aria-label")).toBe(
      "Item 2",
    );

    await user.click(screen.getByRole("button", { name: "Remove item 1" }));
    expect(screen.queryByText("Interval too short.")).toBeNull();
    expect(screen.getByText("Item 1 is odd.").closest("li")?.getAttribute("aria-label")).toBe(
      "Item 1",
    );
  });
});

describe("saving", () => {
  it("keeps changes made while a save is in flight", async () => {
    const pending = deferred<Group>();
    const api = settingsApi([kindsGroup()], () => pending.promise);
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    const dur = screen.getByRole("textbox", { name: "Delete messages" });
    await user.clear(dur);
    await user.type(dur, "2h");
    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(1));
    expect(screen.getByRole("button", { name: "Saving" })).toHaveProperty("disabled", true);
    // While it is in flight: change a field not sent, and one that was.
    await user.selectOptions(screen.getByRole("combobox", { name: "Action" }), "softban");
    await user.clear(dur);
    await user.type(dur, "3h");

    const saved = withField(
      withField(kindsGroup({ version: 7 }), "shadow", { value: false, isDefault: false }),
      "honeypot_delete_messages",
      { value: "2h", isDefault: false },
    );
    await act(async () => pending.resolve(saved));
    expect(await screen.findByText("Unsaved changes: 2")).toBeDefined();
    expect(screen.getByRole("combobox", { name: "Action" })).toHaveProperty("value", "softban");
    expect(screen.getByRole("textbox", { name: "Delete messages" })).toHaveProperty("value", "3h");
    expect(screen.getByText("Unsaved (was 2h)")).toBeDefined();

    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(2));
    expect(api.sent[1]).toEqual({
      baseVersion: 7,
      values: { honeypot_action: "softban", honeypot_delete_messages: "3h" },
      reset: [],
    });
  });

  it("keeps a change taken back while its save is in flight, and Discard waits", async () => {
    const pending = deferred<Group>();
    const api = settingsApi([kindsGroup()], () => pending.promise);
    const { user } = render(api);
    await form("Anti-spam");
    const shadow = () => screen.getByRole("switch", { name: "Shadow mode" });
    await user.click(shadow());
    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(1));
    expect(screen.getByRole("button", { name: "Discard" })).toHaveProperty("disabled", true);
    // Taken back while the save of "off" is in flight.
    await user.click(shadow());

    const saved = withField(kindsGroup({ version: 7 }), "shadow", {
      value: false,
      isDefault: false,
    });
    await act(async () => pending.resolve(saved));
    expect(await screen.findByText("Unsaved changes: 1")).toBeDefined();
    expect(shadow().getAttribute("aria-checked")).toBe("true");
    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(2));
    expect(api.sent[1]).toEqual({ baseVersion: 7, values: { shadow: true }, reset: [] });
  });

  it("brings the stored problems back when a change is taken back", async () => {
    const g = {
      ...kindsGroup(),
      problems: [{ field: "dup_channels", code: "x", message: "Too few channels." }],
    };
    const { user } = render(settingsApi([g]));
    await form("Anti-spam");
    const input = screen.getByRole("textbox", { name: "Channels" });
    expect(errorText(input)).toBe("Too few channels.");
    await user.clear(input);
    await user.type(input, "4");
    expect(errorText(input)).toBeUndefined();
    await user.clear(input);
    await user.type(input, "3");
    expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
    expect(errorText(input)).toBe("Too few channels.");
    expect(screen.getByText("Invalid: not in use")).toBeDefined();
  });

  it("freezes moving and removing items while a save is in flight", async () => {
    const pending = deferred<Group>();
    const api = settingsApi([recordsGroup()], () => pending.promise);
    const { user } = render(api, "/m/settings/extensions");
    await form("Extension list");
    const url = screen.getByRole("textbox", { name: "URL, item 1" });
    await user.type(url, "x");
    expect(screen.getByText("Unsaved")).toBeDefined(); // records: no "(was …)"
    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(1));
    const frozen = ["Move item 2 up", "Move item 1 down", "Remove item 1", "Remove item 2"];
    for (const name of frozen) {
      expect(screen.getByRole("button", { name })).toHaveProperty("disabled", true);
    }
    await act(async () => pending.resolve({ ...recordsGroup(), version: 3 }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Remove item 1" })).toHaveProperty(
        "disabled",
        false,
      ),
    );
  });

  it("shows a 422's problems at their fields, records paths included, and focuses the first", async () => {
    const fields: FieldError[] = [
      { field: "sources.2.url", code: "core.same_key", message: "URL is the same as in item 1." },
      { field: "sources.1", code: "core.set_twice", message: "Item 1 sets URL twice." },
      { field: "sources", code: "core.at_most_items", message: "At most 3 items." },
      { field: "", code: "x.group", message: "Group problem." },
      { field: "gone", code: "x.gone", message: "Unknown key problem." },
    ];
    const api = settingsApi([recordsGroup()], () =>
      Promise.reject(apiErr(422, { code: "validation", fields })),
    );
    const { user } = render(api, "/m/settings/extensions");
    await form("Extension list");
    await user.type(screen.getByRole("textbox", { name: "URL, item 2" }), "x");
    await user.click(saveButton());

    const summary = await screen.findByRole("alert");
    expect(within(summary).getByText("Problems: 5")).toBeDefined();
    expect(within(summary).getByText("Group problem.")).toBeDefined();
    expect(within(summary).getByText("Unknown key problem.")).toBeDefined();
    expect(within(summary).queryByText("At most 3 items.")).toBeNull();

    // Item 1's own problem marks its inputs, which come first in the form.
    const url1 = screen.getByRole("textbox", { name: "URL, item 1" });
    expect(url1.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(url1);
    expect(errorText(url1)).toBe("Item 1 sets URL twice.");
    const url2 = screen.getByRole("textbox", { name: "URL, item 2" });
    expect(url2.getAttribute("aria-invalid")).toBe("true");
    expect(errorText(url2)).toBe("URL is the same as in item 1.");
    const add = screen.getByRole("button", { name: "Add item" });
    expect(add.getAttribute("aria-invalid")).toBe("true");
    expect(add.getAttribute("aria-describedby")).toContain("setting-sources-error");
    expect(screen.getByText("At most 3 items.")).toBeDefined();
  });

  it("focuses the summary when no problem has a field", async () => {
    const api = settingsApi([kindsGroup()], () =>
      Promise.reject(
        apiErr(422, { code: "validation", fields: [{ field: "", code: "x", message: "Bad." }] }),
      ),
    );
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await user.click(saveButton());
    const summary = await screen.findByRole("alert");
    await waitFor(() => expect(document.activeElement).toBe(summary));
  });

  it("shows a 422 without fields as a summary with the server's message", async () => {
    const api = settingsApi([kindsGroup()], () =>
      Promise.reject(apiErr(422, { code: "validation", message: "Invalid." })),
    );
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await user.click(saveButton());
    const summary = await screen.findByRole("alert");
    expect(within(summary).getByText("Problems: 1")).toBeDefined();
    expect(within(summary).getByText("Invalid.")).toBeDefined();
  });

  it("clears a field's problem once it is edited", async () => {
    const fields: FieldError[] = [
      { field: "honeypot_delete_messages", code: "core.above_zero", message: "Must be above 0." },
    ];
    const api = settingsApi([kindsGroup()], () =>
      Promise.reject(apiErr(422, { code: "validation", fields })),
    );
    const { user } = render(api);
    await form("Anti-spam");
    const dur = screen.getByRole("textbox", { name: "Delete messages" });
    await user.clear(dur);
    await user.type(dur, "0");
    await user.click(saveButton());
    await waitFor(() => expect(dur.getAttribute("aria-invalid")).toBe("true"));
    expect(document.activeElement).toBe(dur);
    await user.type(dur, "s");
    expect(dur.getAttribute("aria-invalid")).toBeNull();
    expect(screen.queryByText("Must be above 0.")).toBeNull();
  });

  it("on a 409 keeps the changes, and Reload moves them onto the stored version", async () => {
    // Theirs: shadow off (not edited here) and delete history 3h (edited here too).
    const theirs = withField(
      withField(kindsGroup({ version: 7, via: "dashboard" }), "shadow", {
        value: false,
        isDefault: false,
      }),
      "honeypot_delete_messages",
      { value: "3h", isDefault: false },
    );
    let conflict = true;
    const api = settingsApi([kindsGroup()], () =>
      conflict
        ? Promise.reject(apiErr(409, { code: "conflict", message: "Conflict.", data: theirs }))
        : Promise.resolve(theirs),
    );
    const { user } = render(api);
    await form("Anti-spam");
    const dur = screen.getByRole("textbox", { name: "Delete messages" });
    await user.clear(dur);
    await user.type(dur, "2h");
    await user.selectOptions(screen.getByRole("combobox", { name: "Action" }), "softban");
    await user.click(saveButton());

    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("Conflict: revision 7 saved elsewhere")).toBeDefined();
    expect(within(alert).getByText(/^Dashboard · /)).toBeDefined();
    expect(saveButton()).toHaveProperty("disabled", true);
    expect(dur).toHaveProperty("value", "2h");

    await user.click(within(alert).getByRole("button", { name: "Reload" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    // Every change kept; the other writer's own change shows.
    expect(screen.getByRole("textbox", { name: "Delete messages" })).toHaveProperty("value", "2h");
    expect(screen.getByRole("combobox", { name: "Action" })).toHaveProperty("value", "softban");
    expect(screen.getByRole("switch", { name: "Shadow mode" }).getAttribute("aria-checked")).toBe(
      "false",
    );
    // A key both changed: marked, with theirs.
    expect(screen.getByText("Changed elsewhere: 3h")).toBeDefined();
    expect(screen.queryAllByText(/^Changed elsewhere/)).toHaveLength(1);
    expect(api.sent).toHaveLength(1);

    await user.click(screen.getByRole("button", { name: "Use theirs for Delete messages" }));
    expect(screen.getByRole("textbox", { name: "Delete messages" })).toHaveProperty("value", "3h");
    expect(screen.queryByText(/^Changed elsewhere/)).toBeNull();

    conflict = false;
    await user.click(saveButton());
    await waitFor(() => expect(api.sent).toHaveLength(2));
    expect(api.sent[1]).toEqual({
      baseVersion: 7,
      values: { honeypot_action: "softban" },
      reset: [],
    });
  });

  it("on a 409 without data keeps Save off until Reload fetches the stored version", async () => {
    let current = kindsGroup();
    const api = settingsApi(
      () => [current],
      () => Promise.reject(apiErr(409, { code: "conflict", message: "Conflict." })),
    );
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await user.click(saveButton());
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("Conflict: newer revision saved elsewhere")).toBeDefined();
    expect(saveButton()).toHaveProperty("disabled", true);

    current = kindsGroup({ version: 8 });
    await user.click(within(alert).getByRole("button", { name: "Reload" }));
    await waitFor(() => expect(saveButton()).toHaveProperty("disabled", false));
    expect(screen.getByRole("switch", { name: "Shadow mode" }).getAttribute("aria-checked")).toBe(
      "false",
    );
  });

  it("says Reload failed with a retry when the stored group can't be fetched", async () => {
    let fail = false;
    let current = kindsGroup();
    const api = settingsApi(
      () => {
        if (fail) {
          throw new Error("offline");
        }
        return [current];
      },
      () => Promise.reject(apiErr(409, { code: "conflict", message: "Conflict." })),
    );
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await user.click(saveButton());
    const alert = await screen.findByRole("alert");
    fail = true;
    await user.click(within(alert).getByRole("button", { name: "Reload" }));
    expect(await within(alert).findByText("Reload failed")).toBeDefined();
    expect(saveButton()).toHaveProperty("disabled", true);

    fail = false;
    current = kindsGroup({ version: 8 });
    await user.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });

  it("Discard during a conflict clears it", async () => {
    const api = settingsApi([kindsGroup()], () =>
      Promise.reject(apiErr(409, { code: "conflict", message: "Conflict." })),
    );
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await user.click(saveButton());
    await screen.findByRole("alert");
    await user.click(screen.getByRole("button", { name: "Discard" }));
    expect(screen.queryByRole("alert")).toBeNull();
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    expect(saveButton()).toHaveProperty("disabled", false);
  });

  it("keeps the changes and their revision when a refetch brings someone else's save", async () => {
    let current = kindsGroup();
    const api = settingsApi(
      () => [current],
      () => Promise.resolve(kindsGroup({ version: 10 })),
    );
    const { user, queryClient } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    current = withField(kindsGroup({ version: 9 }), "dup_channels", { value: 4, isDefault: false });
    await refetched(queryClient);
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("Conflict: revision 9 saved elsewhere")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Channels" })).toHaveProperty("value", "3");
    expect(screen.getByRole("switch", { name: "Shadow mode" }).getAttribute("aria-checked")).toBe(
      "false",
    );
    expect(saveButton()).toHaveProperty("disabled", true);
    await user.click(within(alert).getByRole("button", { name: "Reload" }));
    expect(screen.getByRole("textbox", { name: "Channels" })).toHaveProperty("value", "4");
    await user.click(saveButton());
    await waitFor(() => expect(api.sent[0]?.baseVersion).toBe(9));
  });

  it("keeps the changes when a refetch fails, and calls the same revision no conflict", async () => {
    let fail = true;
    const api = settingsApi(() => {
      if (fail) {
        fail = false;
        return [kindsGroup()];
      }
      throw new Error("offline");
    });
    const { user, queryClient } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await refetched(queryClient);
    expect(screen.getByRole("switch", { name: "Shadow mode" }).getAttribute("aria-checked")).toBe(
      "false",
    );
    fail = true;
    await refetched(queryClient);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(saveButton()).toHaveProperty("disabled", false);
  });

  it("shows what was saved, not a list read before the save and answered after it", async () => {
    let answer: () => Promise<unknown> = () => Promise.resolve({ groups: [kindsGroup()] });
    const api = settingsApi([kindsGroup()], () =>
      Promise.resolve(withField(kindsGroup({ version: 7 }), "shadow", { value: false })),
    );
    const get = api.get;
    api.get = <T,>(path: string, signal?: AbortSignal) =>
      path === groupsPath ? (answer() as Promise<T>) : get<T>(path, signal);
    const { user, queryClient } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    const late = deferred<unknown>();
    answer = () => late.promise;
    void queryClient.refetchQueries({ queryKey: ["settings"] });
    await user.click(saveButton());
    await screen.findAllByText("Saved");
    late.resolve({ groups: [kindsGroup()] });
    await settled();
    expect(screen.getByRole("switch", { name: "Shadow mode" }).getAttribute("aria-checked")).toBe(
      "false",
    );
  });

  it("shows another refusal with the server's message", async () => {
    const api = settingsApi([kindsGroup()], () =>
      Promise.reject(
        apiErr(403, { code: "missing_capability", message: "Needs Change protected settings." }),
      ),
    );
    const { user } = render(api);
    await form("Anti-spam");
    await user.click(screen.getByRole("switch", { name: "Shadow mode" }));
    await user.click(saveButton());
    expect(await screen.findByText("Not saved")).toBeDefined();
    expect(screen.getAllByText("Needs Change protected settings.")).not.toHaveLength(0);
  });

  it("shows a stored group's problems and the restart flag", async () => {
    const g = kindsGroup({
      restart: true,
      problems: [{ field: "dup_channels", code: "core.at_least", message: "Must be at least 2." }],
    });
    render(settingsApi([g]));
    await form("Anti-spam");
    expect(screen.getByText("Restart required")).toBeDefined();
    expect(screen.getByText("Invalid: not in use")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Channels" }).getAttribute("aria-invalid")).toBe(
      "true",
    );
    expect(screen.getByText("Must be at least 2.")).toBeDefined();
  });

  it("shows a failed load with Retry", async () => {
    const api = settingsApi([]);
    api.get = vi.fn(() => Promise.reject(apiErr(500, { code: "internal", message: "Boom." })));
    render(api);
    expect(await screen.findByText("Boom.")).toBeDefined();
    expect(screen.getByRole("button", { name: "Retry" })).toBeDefined();
  });
});
