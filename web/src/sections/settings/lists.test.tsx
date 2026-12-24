import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  type Access,
  type Patch as AccessPatch,
  type Members,
  PathAccess,
  type Scope,
} from "@/api/gen/accessapi";
import type { Group, Patch } from "@/api/gen/settingsapi";
import { accessDoc } from "@/app/access-fixtures";
import { ApiError } from "@/app/api";
import { apiError, deferred, fakeApi, me, refetched, renderApp, settled } from "@/test/app";
import { field, group } from "@/test/settings";
import { groupPath, groupsPath } from "./model";
import { section } from "./routes";

// The lists of members on a settings form: shown with the settings, saved by the same Save against the
// access document.

const exempt = "antispam.exempt";
const only = "antispam.only";
const labels: Readonly<Record<string, string>> = { [exempt]: "Never checked", [only]: "Can post" };
const staff: Members = { groups: ["staff"], roles: [] };
const nobody: Members = { groups: [], roles: [] };

function scope(id: string, over: Partial<Scope> = {}): Scope {
  return {
    id,
    label: labels[id] ?? id,
    help: "",
    search: "",
    default: staff,
    members: staff,
    changed: false,
    ignored: "",
    editor: "settings.antispam",
    editable: true,
    ...over,
  };
}

/** The document with the two lists, each changed as given. */
function doc(
  over: Partial<Access> = {},
  lists: Readonly<Record<string, Partial<Scope>>> = {},
): Access {
  return accessDoc({
    declarers: [
      {
        name: "antispam",
        title: "Anti-spam",
        caps: [],
        scopes: [
          scope(exempt, lists[exempt]),
          scope(only, { default: nobody, members: nobody, ...lists[only] }),
        ],
      },
    ],
    ...over,
  });
}

const choices = [
  { value: "all", label: "Everyone" },
  { value: "some", label: "Selected members" },
];

/** A form with a list after its first setting, one that counts only with a choice, and a setting last. */
function settings(who = "all", over: Partial<Group> = {}, readOnly = false): Group {
  return group({
    sections: [
      {
        title: "Checks",
        fields: [
          field({ key: "links", kind: "bool", label: "Links", value: true, readOnly }),
          field({ key: "who", kind: "enum", label: "Who can post", value: who, choices, readOnly }),
          field({ key: "files", kind: "bool", label: "Files", value: true, readOnly }),
        ],
        scopes: [
          { scope: exempt, label: "Never checked", after: "links", when: null },
          { scope: only, label: "Can post", after: "who", when: { key: "who", values: ["some"] } },
        ],
      },
    ],
    ...over,
  });
}

interface Sent {
  readonly path: string;
  readonly body: unknown;
}

/** A server that saves both, unless `refuse` answers for it. */
function site(access = doc(), g = settings()) {
  const state = {
    access,
    group: g,
    refuse: (_s: Sent): ApiError | Promise<never> | undefined => undefined,
  };
  const sent: Sent[] = [];
  const saveAccess = (p: AccessPatch): Access => {
    const { access: a } = state;
    if (p.baseRevision !== a.revision) {
      throw new ApiError(409, { code: "conflict", message: "", fields: [], data: a });
    }
    const next = (s: Scope): Scope => {
      const r = p.scopes?.find((x) => x.scope === s.id);
      if (r !== undefined) {
        return { ...s, members: { groups: r.groups, roles: r.roles }, changed: true, ignored: "" };
      }
      return p.resetScopes?.includes(s.id) === true
        ? { ...s, members: s.default, changed: false, ignored: "" }
        : s;
    };
    return {
      ...a,
      revision: a.revision + 1,
      declarers: a.declarers.map((d) => ({ ...d, scopes: d.scopes.map(next) })),
    };
  };
  const saveGroup = (p: Patch): Group => ({
    ...state.group,
    version: state.group.version + 1,
    sections: state.group.sections.map((s) => ({
      ...s,
      fields: s.fields.map((f) => (f.key in p.values ? { ...f, value: p.values[f.key] } : f)),
    })),
  });
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({ sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] }),
      ),
    get: <T,>(path: string) =>
      path === groupsPath
        ? Promise.resolve({ groups: [state.group] } as T)
        : path === PathAccess
          ? Promise.resolve(state.access as T)
          : Promise.reject(new Error(`unexpected get ${path}`)),
    send: async <T,>(_method: string, path: string, body?: unknown) => {
      const s = { path, body };
      sent.push(s);
      const refused = state.refuse(s);
      if (refused !== undefined) {
        throw await refused;
      }
      if (path === PathAccess) {
        state.access = saveAccess(body as AccessPatch);
        return state.access as T;
      }
      state.group = saveGroup(body as Patch);
      return state.group as T;
    },
  });
  return { state, sent, api };
}

async function open(s = site(), hash = "") {
  const view = renderApp(s.api, { path: `/m/settings/antispam${hash}`, sections: [section] });
  await screen.findByRole("form", { name: "Anti-spam" });
  await screen.findByText("Default: Staff");
  return { ...view, ...s };
}

type User = Awaited<ReturnType<typeof open>>["user"];

const list = (name = "Never checked") => within(screen.getByRole("group", { name }));

/** Adds to or removes from a list what the option says. */
async function toggle(user: User, option: string, name?: string) {
  await user.click(list(name).getByRole("button", { name: "Add role or group" }));
  await user.click(await screen.findByRole("option", { name: option }));
  await user.keyboard("{Escape}");
}

const bar = () => within(screen.getByRole("region", { name: "Changes" }));
const press = (user: User, name: string) => user.click(bar().getByRole("button", { name }));

/** The names in the order of the form. */
const rows = () =>
  [...document.querySelectorAll("[data-setting]")].map((r) => r.getAttribute("data-setting"));

/** What a screen reader is told of the save. */
const told = () => document.querySelector("p[role=status]")?.textContent;

const refusal = (id: string, message: string) =>
  new ApiError(422, {
    code: "access_refused",
    message: "Refused",
    fields: [{ field: `scopes.${id}`, code: "accessapi.unknown_role", message }],
  });

describe("a list of members", () => {
  it("takes groups and roles, and only what changed is sent", async () => {
    const { user, sent } = await open();
    await toggle(user, "Helpers");
    await user.click(list().getByRole("button", { name: "Remove Staff (Group)" }));
    expect(screen.getByText("Unsaved (was Staff)")).toBeDefined();
    expect(bar().getByText("Unsaved changes: 1")).toBeDefined();
    await press(user, "Save");
    expect(await bar().findByText("Saved")).toBeDefined();
    expect(sent).toEqual([
      {
        path: PathAccess,
        body: { baseRevision: 3, scopes: [{ scope: exempt, groups: [], roles: ["23"] }] },
      },
    ]);
    expect(list().getByText("Helpers")).toBeDefined();
    expect(list().queryByText("Staff")).toBeNull();
  });

  it("tells a group from a role of the same name", async () => {
    const { user } = await open();
    await user.click(list().getByRole("button", { name: "Add role or group" }));
    const box = await screen.findByRole("listbox", { name: "Never checked" });
    const names = within(box)
      .getAllByRole("option")
      .map((o) => o.textContent);
    expect(names).toEqual([
      "Staff Group",
      "Moderators Group",
      "Helpers Group",
      "Staff",
      "Mods",
      "Helpers",
    ]);
  });

  it("goes with the settings in one Save, after them", async () => {
    const { user, sent } = await open();
    await user.click(screen.getByRole("switch", { name: "Links" }));
    await toggle(user, "Mods");
    expect(bar().getByText("Unsaved changes: 2")).toBeDefined();
    await press(user, "Save");
    expect(await bar().findByText("Saved")).toBeDefined();
    expect(sent.map((s) => s.path)).toEqual([groupPath("antispam"), PathAccess]);
    expect(sent[0]?.body).toEqual({ baseVersion: 6, values: { links: false }, reset: [] });
  });

  it("follows its default again after Reset", async () => {
    const own = { members: nobody, changed: true };
    const { user, sent } = await open(site(doc({}, { [exempt]: own })));
    await user.click(screen.getByRole("button", { name: "Reset Never checked" }));
    await press(user, "Save");
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toEqual({ baseRevision: 3, resetScopes: [exempt] });
  });

  it("is no change once it is back as it was", async () => {
    const { user } = await open();
    await toggle(user, "Mods");
    await toggle(user, "Mods");
    expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  });

  it("goes back with Discard, and holds the page while it is unsaved", async () => {
    const { user, router, sent } = await open();
    await toggle(user, "Mods");
    await act(() => router.navigate("/access"));
    await user.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Stay" }),
    );
    await press(user, "Discard");
    expect(list().queryByText("Mods")).toBeNull();
    expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
    expect(sent).toEqual([]);
  });

  it("says why its stored record isn't in use", async () => {
    await open(site(doc({}, { [exempt]: { ignored: "Reaches @everyone" } })));
    expect(screen.getByText("Ignored: Reaches @everyone")).toBeDefined();
  });
});

describe("what a Save refuses", () => {
  it("leaves a refused list unsaved and says why at it, the settings saved", async () => {
    const s = site();
    s.state.refuse = ({ path }) =>
      path === PathAccess ? refusal(exempt, "Mods no longer exists") : undefined;
    const { user, state, sent } = await open(s);
    await user.click(screen.getByRole("switch", { name: "Links" }));
    await toggle(user, "Mods");
    await press(user, "Save");
    expect(await screen.findByText("Mods no longer exists")).toBeDefined();
    expect(bar().getByText("Unsaved changes: 1")).toBeDefined();
    expect(state.group.version).toBe(7);
    expect(told()).toBe("");
    const add = list().getByRole("button", { name: "Add role or group" });
    expect(add.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(add);
    // Changed, it may be saved: only the list is left.
    state.refuse = () => undefined;
    await toggle(user, "Helpers");
    expect(screen.queryByText("Mods no longer exists")).toBeNull();
    await press(user, "Save");
    expect(await bar().findByText("Saved")).toBeDefined();
    expect(told()).toBe("Saved");
    expect(sent.map((x) => x.path)).toEqual([groupPath("antispam"), PathAccess, PathAccess]);
  });

  it("saves the list when a setting is refused", async () => {
    const s = site();
    s.state.refuse = ({ path }) =>
      path === PathAccess
        ? undefined
        : new ApiError(422, {
            code: "validation",
            message: "",
            fields: [{ field: "links", code: "x", message: "Not now" }],
          });
    const { user, state } = await open(s);
    await user.click(screen.getByRole("switch", { name: "Links" }));
    await toggle(user, "Mods");
    await press(user, "Save");
    expect(await screen.findByText("Not now")).toBeDefined();
    await waitFor(() => expect(state.access.revision).toBe(4));
    await waitFor(() => expect(bar().getByText("Unsaved changes: 1")).toBeDefined());
    expect(list().getByText("Mods")).toBeDefined();
    expect(screen.getByText("Not now")).toBeDefined();
    // Half a save isn't told as one, nor once the rest is discarded.
    expect(told()).toBe("");
    await press(user, "Discard");
    expect(told()).toBe("");
    expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  });

  it("shows a failure that names no list", async () => {
    const s = site();
    s.state.refuse = () => apiError(500, "internal");
    const { user } = await open(s);
    await toggle(user, "Mods");
    await press(user, "Save");
    expect(await screen.findByText("Not saved")).toBeDefined();
    expect(bar().getByText("Unsaved changes: 1")).toBeDefined();
  });
});

describe("a list taken back while a save runs", () => {
  /** Holds the requests to `path` until `go`. */
  function held(path: string) {
    const s = site();
    const hold = deferred<void>();
    const send = s.api.send;
    const api = {
      ...s.api,
      send: async <T,>(...args: Parameters<typeof send>) => {
        if (args[1] === path) {
          await hold.promise;
        }
        return send<T>(...args);
      },
    };
    return { ...s, api, go: () => hold.resolve() };
  }

  it("isn't sent when the settings were still being saved", async () => {
    const s = held(groupPath("antispam"));
    const { user, state, sent } = await open(s);
    await user.click(screen.getByRole("switch", { name: "Links" }));
    await toggle(user, "Mods");
    await press(user, "Save");
    await toggle(user, "Mods");
    s.go();
    expect(await bar().findByText("Saved")).toBeDefined();
    await settled();
    expect(sent.map((x) => x.path)).toEqual([groupPath("antispam")]);
    expect(state.access.revision).toBe(3);
  });

  it("is sent as it is by then", async () => {
    const s = held(groupPath("antispam"));
    const { user, sent } = await open(s);
    await user.click(screen.getByRole("switch", { name: "Links" }));
    await toggle(user, "Mods");
    await press(user, "Save");
    await toggle(user, "Helpers");
    await toggle(user, "Mods");
    s.go();
    expect(await bar().findByText("Saved")).toBeDefined();
    expect(sent[1]?.body).toEqual({
      baseRevision: 3,
      scopes: [{ scope: exempt, groups: ["staff"], roles: ["23"] }],
    });
  });

  it("stays as a change back when it was on its way", async () => {
    const s = held(PathAccess);
    const { user, sent } = await open(s);
    await toggle(user, "Mods");
    await press(user, "Save");
    await toggle(user, "Mods");
    s.go();
    expect(await screen.findByText("Unsaved (was Staff, Mods)")).toBeDefined();
    expect(bar().getByText("Unsaved changes: 1")).toBeDefined();
    expect(list().queryByText("Mods")).toBeNull();
    // Its default before, it follows that again.
    await press(user, "Save");
    expect(await bar().findByText("Saved")).toBeDefined();
    expect(sent[1]?.body).toEqual({ baseRevision: 4, resetScopes: [exempt] });
  });
});

describe("a list another admin changes meanwhile", () => {
  it("is saved all the same when it was another list or permission", async () => {
    const s = site();
    const { user, state, sent } = await open(s);
    await toggle(user, "Mods");
    state.access = doc({ revision: 9 }, { [only]: { members: staff, changed: true } });
    await press(user, "Save");
    expect(await bar().findByText("Saved")).toBeDefined();
    expect(sent.map((x) => (x.body as AccessPatch).baseRevision)).toEqual([3, 9]);
    expect(state.access.declarers[0]?.scopes.map((x) => x.members)).toEqual([
      { groups: ["staff"], roles: ["22"] },
      staff,
    ]);
  });

  it("is a conflict: Reload keeps the change and offers theirs", async () => {
    const { user, state, sent } = await open();
    await toggle(user, "Mods");
    state.access = doc(
      { revision: 4 },
      { [exempt]: { members: { groups: ["helpers"], roles: [] }, changed: true } },
    );
    await press(user, "Save");
    const notice = await screen.findByRole("alert");
    expect(within(notice).getByText("Conflict: lists of members changed elsewhere")).toBeDefined();
    expect(sent).toHaveLength(1);
    expect(bar().getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
    await user.click(within(notice).getByRole("button", { name: "Reload" }));
    expect(await screen.findByText("Changed elsewhere: Helpers")).toBeDefined();
    expect(list().getByText("Mods")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Use theirs for Never checked" }));
    expect(list().getByText("Helpers")).toBeDefined();
    expect(list().queryByText("Mods")).toBeNull();
    expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  });

  it("keeps what is changed while a save runs", async () => {
    const s = site();
    const hold = deferred<never>();
    const { user, state, sent, queryClient } = await open(s);
    await toggle(user, "Mods");
    let first = true;
    state.refuse = () => {
      const now = first;
      first = false;
      return now ? hold.promise : undefined;
    };
    await press(user, "Save");
    await toggle(user, "Helpers");
    // The held save is lost: both changes are still there, against the document read since.
    hold.resolve(apiError(500, "internal") as never);
    await screen.findByText("Not saved");
    await refetched(queryClient, ["access"]);
    await press(user, "Save");
    expect(await bar().findByText("Saved")).toBeDefined();
    expect(sent[1]?.body).toEqual({
      baseRevision: 3,
      scopes: [{ scope: exempt, groups: ["staff"], roles: ["22", "23"] }],
    });
  });
});

describe("where a list is", () => {
  it("follows the setting it goes with, and counts only with its choice", async () => {
    const { user, sent } = await open();
    expect(rows()).toEqual(["links", exempt, "who", "files"]);
    await user.selectOptions(screen.getByRole("combobox", { name: "Who can post" }), "some");
    expect(rows()).toEqual(["links", exempt, "who", only, "files"]);
    await toggle(user, "Mods", "Can post");
    // Changed, it stays in view with the choice gone, so nothing is saved unseen.
    await user.selectOptions(screen.getByRole("combobox", { name: "Who can post" }), "all");
    expect(rows()).toContain(only);
    await press(user, "Discard");
    expect(rows()).not.toContain(only);
    expect(sent).toEqual([]);
  });

  it("is where a link lands; hidden, at the choice that hides it", async () => {
    const shown = await open(site(), `#${exempt}`);
    expect(document.activeElement?.textContent).toBe("Never checked");
    shown.unmount();
    await open(site(), `#${only}`);
    expect(document.activeElement?.textContent).toBe("Who can post");
  });
});

describe("a viewer who may not change a list", () => {
  it("sees who is in it", async () => {
    await open(site(doc({}, { [exempt]: { editable: false } })));
    expect(list().getByText("Staff")).toBeDefined();
    expect(list().queryByRole("button")).toBeNull();
    expect(screen.getAllByText("Read-only")).toHaveLength(1);
    expect(screen.getByRole("switch", { name: "Links" })).toHaveProperty("disabled", false);
  });

  it("is told once when nothing of the form can be changed", async () => {
    const off = { editable: false };
    await open(site(doc({}, { [exempt]: off, [only]: off }), settings("some", {}, true)));
    expect(screen.getAllByText("Read-only")).toHaveLength(1);
  });

  it("may still change a list of a form whose settings are read-only", async () => {
    await open(site(doc(), settings("all", {}, true)));
    expect(list().getByRole("button", { name: "Add role or group" })).toBeDefined();
  });

  it("changes none while the stored document isn't in use", async () => {
    const problems = [{ field: "groups", code: "x", message: "Broken" }];
    await open(site(doc({ problems })));
    expect(list().queryByRole("button")).toBeNull();
  });
});

describe("without the access document", () => {
  it("the settings still save, and the list can be read again", async () => {
    const s = site();
    let fail = true;
    const { get } = s.api;
    const api = {
      ...s.api,
      get: <T,>(path: string, signal?: AbortSignal) =>
        fail && path === PathAccess
          ? Promise.reject(apiError(503, "internal"))
          : get<T>(path, signal),
    };
    const { user } = renderApp(api, { path: "/m/settings/antispam", sections: [section] });
    const retry = await screen.findByRole("button", { name: "Retry" });
    await user.click(screen.getByRole("switch", { name: "Links" }));
    await press(user, "Save");
    expect(await bar().findByText("Saved")).toBeDefined();
    fail = false;
    await user.click(retry);
    expect(await screen.findByRole("group", { name: "Never checked" })).toBeDefined();
    await settled();
  });
});
