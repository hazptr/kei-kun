import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { type Notice, PathNotice } from "@/api/gen/antispam";
import type { Field, Group, History, Index, Patch } from "@/api/gen/settingsapi";
import { fakeApi, me, renderApp, settled } from "@/test/app";
import { channels, roles } from "@/test/settings";
import golden from "../../../../cmd/kei-kun/testdata/groups.golden?raw";
import { descriptionPath } from "./bot-description";
import { channelsPath, groupsPath, historyPath, rolesPath } from "./model";
import { section } from "./routes";

// Settings that depend on another one (Field.when), on every group as the server describes it.

const { groups } = JSON.parse(golden) as Index;

const notice: Notice = {
  heading: "Trap",
  textBan: "Ban",
  textSoftban: "Softban",
  counter: "Bans",
  bans: 0,
  alt: "",
};

const real = (name: string, values: Readonly<Record<string, unknown>> = {}): Group => {
  const g = groups.find((x) => x.name === name);
  if (g === undefined) {
    throw new Error(`no group ${name}`);
  }
  const set = (f: Field): Field =>
    Object.hasOwn(values, f.key)
      ? { ...f, value: values[f.key], stored: true, isDefault: false }
      : f;
  return { ...g, sections: g.sections.map((s) => ({ ...s, fields: s.fields.map(set) })) };
};
const fieldOf = (g: Group, key: string): Field => {
  const f = g.sections.flatMap((s) => s.fields).find((x) => x.key === key);
  if (f === undefined) {
    throw new Error(`no setting ${key}`);
  }
  return f;
};

/** The page at `path` with `g`, whose saves are taken as sent. */
async function open(g: Group, path = `/m/settings/${g.name}`, history?: History) {
  let now = g;
  const sent: Patch[] = [];
  const answers = (path: string): unknown =>
    path.startsWith(historyPath)
      ? history
      : {
          [groupsPath]: { groups: [now] },
          [channelsPath]: { channels },
          [rolesPath]: { roles },
          [`/api/m/antispam${PathNotice}`]: notice,
          [descriptionPath]: { description: "" },
        }[path];
  const view = renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me(
            { sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] },
            { admin: true },
          ),
        ),
      get: <T,>(path: string) => Promise.resolve(answers(path) as T),
      send: <T,>(_method: string, _path: string, body?: unknown) => {
        const p = body as Patch;
        sent.push(p);
        now = {
          ...now,
          version: now.version + 1,
          sections: now.sections.map((s) => ({
            ...s,
            fields: s.fields.map((f) =>
              Object.hasOwn(p.values, f.key) ? { ...f, value: p.values[f.key], stored: true } : f,
            ),
          })),
        };
        return Promise.resolve(now as T);
      },
    }),
    { path, sections: [section] },
  );
  await screen.findByRole("heading", { level: 1 });
  await settled();
  const elsewhere = async (next: Group) => {
    now = next;
    await act(() => view.queryClient.refetchQueries({ queryKey: ["settings", "groups"] }));
    await settled();
  };
  return { ...view, sent, elsewhere };
}

const shows = (key: string) => document.getElementById(`setting-${key}-label`) !== null;
const save = () =>
  within(screen.getByRole("region", { name: "Changes" })).getByRole("button", { name: "Save" });

interface Row {
  readonly group: string;
  readonly choice: string;
  /** Its values the settings count with, then one they don't with; the page starts with the first. */
  readonly on: readonly unknown[];
  readonly off: unknown;
  readonly settings: readonly string[];
  /** What the choice itself needs. */
  readonly given?: Readonly<Record<string, unknown>>;
}

const trap = { honeypot_channel: "201" };
const rows: readonly Row[] = [
  {
    group: "shared",
    choice: "bot_status_type",
    on: ["custom", "playing", "watching", "listening", "competing"],
    off: "none",
    settings: ["bot_status_text"],
  },
  {
    group: "levels",
    choice: "announce",
    on: ["channel"],
    off: "here",
    settings: ["announce_channel"],
  },
  {
    group: "github",
    choice: "hints",
    on: ["trial", "on"],
    off: "off",
    settings: [
      "hint_channels",
      "hint_wait_member",
      "hint_wait_member_extension",
      "hint_wait_channel_extension",
      "hint_fixed_days",
    ],
  },
  { group: "github", choice: "references", on: [true], off: false, settings: ["reference_scope"] },
  {
    group: "github",
    choice: "reference_scope",
    on: ["selected"],
    off: "all",
    settings: ["reference_channels"],
    given: { references: true },
  },
  {
    group: "github",
    choice: "fixed",
    on: ["trial", "on"],
    off: "off",
    settings: ["fixed_channels", "fixed_ping"],
  },
  { group: "github", choice: "search", on: [true], off: false, settings: ["search_answers"] },
  {
    group: "filing",
    choice: "mode",
    on: ["trusted", "on"],
    off: "off",
    settings: [
      "show_reporter",
      "member_daily",
      "server_hourly",
      "server_daily",
      "account_age",
      "member_age",
    ],
  },
  {
    group: "modlog",
    choice: "attachment_copies",
    on: [true],
    off: false,
    settings: ["attachment_uploads", "attachment_max_size"],
  },
  {
    group: "antispam",
    choice: "honeypot_channel",
    on: ["201"],
    off: null,
    settings: ["honeypot_action", "honeypot_delete_messages", "honeypot_dm", "honeypot_notice"],
  },
  {
    group: "antispam",
    choice: "honeypot_notice",
    on: [true],
    off: false,
    settings: [
      "honeypot_notice_heading",
      "honeypot_notice_text",
      "honeypot_notice_image",
      "honeypot_notice_color",
      "honeypot_notice_counter",
    ],
    given: trap,
  },
  {
    group: "antispam",
    choice: "honeypot_notice_counter",
    on: [true],
    off: false,
    settings: ["honeypot_notice_count_start"],
    given: { ...trap, honeypot_notice: true },
  },
];

describe("a setting that depends on another", () => {
  it("is in the table below", () => {
    const table = rows.flatMap((r) => r.settings.map((s) => `${r.group}.${s} by ${r.choice}`));
    const served = groups.flatMap((g) =>
      g.sections
        .flatMap((s) => s.fields)
        .flatMap((f) => (f.when === null ? [] : [`${g.name}.${f.key} by ${f.when.key}`])),
    );
    expect(served.sort()).toEqual(table.sort());
  });

  it.each(rows)("$group.$choice shows and hides its settings", async (r) => {
    const g = real(r.group, { ...r.given, [r.choice]: r.on[0] });
    const f = fieldOf(g, r.choice);
    const { user } = await open(g);
    const pick = async (v: unknown) => {
      if (f.kind === "enum") {
        const label = f.choices.find((c) => c.value === v)?.label ?? "";
        await user.selectOptions(screen.getByRole("combobox", { name: f.label }), label);
      } else if (f.kind === "bool") {
        await user.click(screen.getByRole("switch", { name: f.label }));
      } else if (v === null) {
        await user.click(screen.getByRole("button", { name: `Clear ${f.label}` }));
      } else {
        await user.click(document.getElementById(`setting-${f.key}`) as HTMLElement);
        await user.click(await screen.findByRole("option", { name: "honeypot" }));
      }
    };
    const shown = () => r.settings.filter(shows);
    expect(shown()).toEqual(r.settings);
    await pick(r.off);
    expect(shown()).toEqual([]);
    for (const v of r.on) {
      await pick(v);
      expect(shown()).toEqual(r.settings);
    }
  });

  it("goes with the setting it depends on, and so does that one's preview", async () => {
    const g = real("antispam", trap);
    const { user } = await open(g);
    expect(await screen.findByRole("figure")).toBeDefined();
    const { label } = fieldOf(g, "honeypot_channel");
    await user.click(screen.getByRole("button", { name: `Clear ${label}` }));
    expect(shows("honeypot_notice_count_start")).toBe(false);
    expect(screen.queryByRole("figure")).toBeNull();
  });

  it("has no preview when an unsaved change alone keeps it", async () => {
    const g = real("antispam", { ...trap, honeypot_notice: false });
    const { user } = await open(g);
    await user.click(screen.getByRole("switch", { name: fieldOf(g, "honeypot_notice").label }));
    expect(await screen.findByRole("figure")).toBeDefined();
    const { label } = fieldOf(g, "honeypot_channel");
    await user.click(screen.getByRole("button", { name: `Clear ${label}` }));
    expect(shows("honeypot_notice")).toBe(true);
    expect(screen.queryByRole("figure")).toBeNull();
  });

  it("leaves the control where it is on screen, also at the end of the page", async () => {
    const g = real("antispam", { ...trap, honeypot_notice: true });
    const { user } = await open(g);
    const control = screen.getByRole("switch", { name: fieldOf(g, "honeypot_notice").label });
    const form = control.closest("form") as HTMLFormElement;
    // Off, everything moves down by 40, and the page has room to scroll by 30.
    let scrolled = 0;
    vi.spyOn(window, "scrollBy").mockImplementation((_x, y) => {
      const room = form.style.minHeight === "" ? 30 : 40;
      scrolled = Math.min(room, scrolled + Number(y));
    });
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(500);
    vi.spyOn(control, "getBoundingClientRect").mockImplementation(
      () => new DOMRect(0, 100 + (control.ariaChecked === "true" ? 0 : 40) - scrolled, 32, 18),
    );
    await user.click(control);
    expect(control.getBoundingClientRect().top).toBe(100);
    expect(form.style.minHeight).toBe("510px");
    expect(form.style.getPropertyValue("overflow-anchor")).toBe("");
    vi.restoreAllMocks();
  });

  it("takes its heading along when nothing else is under it", async () => {
    const g = real("filing");
    const title = g.sections.find((s) => s.fields.some((f) => f.key === "member_daily"))?.title;
    const { user } = await open(g);
    const heading = () => screen.queryByRole("heading", { level: 2, name: title ?? "" });
    expect(heading()).toBeNull();
    const mode = screen.getByRole("combobox", { name: fieldOf(g, "mode").label });
    await user.selectOptions(mode, "on");
    expect(heading()).not.toBeNull();
  });

  it("keeps its value over a save and shows it again", async () => {
    const g = real("levels", { announce: "channel", announce_channel: "201" });
    const { user, sent } = await open(g);
    const announce = screen.getByRole("combobox", { name: fieldOf(g, "announce").label });
    await user.selectOptions(announce, "off");
    await user.click(save());
    await waitFor(() => expect(screen.getAllByText(/^Saved/)).not.toHaveLength(0));
    expect(sent).toEqual([{ baseVersion: 0, values: { announce: "off" }, reset: [] }]);
    expect(shows("announce_channel")).toBe(false);
    await user.selectOptions(announce, "channel");
    expect(document.getElementById("setting-announce_channel")?.textContent).toContain("honeypot");
  });

  it("stays while it is typed back to its value, until Discard", async () => {
    const { user } = await open(real("filing", { mode: "on" }));
    const mode = screen.getByRole("combobox", { name: fieldOf(real("filing"), "mode").label });
    const daily = document.getElementById("setting-member_daily") as HTMLInputElement;
    const was = daily.value;
    await user.type(daily, "0");
    await user.selectOptions(mode, "off");
    await user.click(daily);
    await user.keyboard("{Backspace}");
    expect(daily.value).toBe(was);
    expect(document.activeElement).toBe(daily);
    expect(shows("server_daily")).toBe(false);
    await user.click(screen.getByRole("button", { name: "Discard" }));
    await user.selectOptions(mode, "off");
    expect(shows("member_daily")).toBe(false);
  });

  it("shows with a problem inside its value", async () => {
    const g = real("github", { hints: "off" });
    await open({
      ...g,
      problems: [{ field: "hint_channels", code: "x", message: "At most 25." }],
    });
    expect(screen.getByText("At most 25.")).toBeDefined();
    expect(shows("hint_wait_member")).toBe(false);
  });

  it("hands the focus to its choice when it goes", async () => {
    const { elsewhere } = await open(real("levels", { announce: "channel" }));
    act(() => document.getElementById("setting-announce_channel")?.focus());
    await elsewhere({ ...real("levels", { announce: "off" }), version: 1 });
    expect(shows("announce_channel")).toBe(false);
    expect(document.activeElement?.id).toBe("setting-announce");
  });
});

describe("a repository's fields", () => {
  const repo = (over: object) => ({
    repo: "example/app",
    alias: "",
    match: "on",
    form_fields: "",
    skip_labels: "",
    ...over,
  });
  const cells = (n: number) =>
    ["form_fields", "skip_labels"].filter(
      (s) => document.getElementById(`setting-repositories-${n}-${s}`) !== null,
    );
  const cell = (n: number, s: string) =>
    document.getElementById(`setting-repositories-${n}-${s}`) as HTMLInputElement;
  const both = ["form_fields", "skip_labels"];

  it("follow its own Match, and stay with a change", async () => {
    const { user, sent } = await open(
      real("github", {
        repositories: [
          repo({ skip_labels: "wontfix" }),
          repo({ repo: "example/lib", match: "off", form_fields: "Source" }),
        ],
      }),
    );
    expect(cells(1)).toEqual(both);
    expect(cells(2)).toEqual([]);
    await user.selectOptions(cell(1, "match"), "off");
    expect(cells(1)).toEqual([]);
    // Moved and renamed, what isn't changed still stays hidden.
    await user.click(screen.getByRole("button", { name: "Move item 1 down" }));
    expect([cells(1), cells(2)]).toEqual([[], []]);
    await user.type(cell(2, "repo"), "2");
    expect(cells(1)).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Move item 2 up" }));
    await user.selectOptions(cell(1, "match"), "on");
    await user.type(cell(1, "form_fields"), "App");
    await user.selectOptions(cell(1, "match"), "off");
    expect(cells(1)).toEqual(["form_fields"]);
    // Back to what is stored, it stays while someone is in it.
    await user.clear(cell(1, "form_fields"));
    expect(cells(1)).toEqual(["form_fields"]);
    await user.click(save());
    await waitFor(() => expect(cells(1)).toEqual([]));
    expect(sent[0]?.values.repositories).toEqual([
      repo({ repo: "example/app2", match: "off", skip_labels: "wontfix" }),
      repo({ repo: "example/lib", match: "off", form_fields: "Source" }),
    ]);
  });

  it("show with a problem", async () => {
    await open({
      ...real("github", { repositories: [repo({ match: "off" })] }),
      problems: [{ field: "repositories.1.skip_labels", code: "x", message: "Too many." }],
    });
    expect(cells(1)).toEqual(["skip_labels"]);
  });
});

describe("a link to a setting that isn't shown", () => {
  it.each([
    ["levels", {}, "announce_channel", "announce"],
    ["levels", { announce: "channel" }, "announce_channel", "announce_channel"],
    ["antispam", {}, "honeypot_notice_count_start", "honeypot_channel"],
    ["antispam", { ...trap, honeypot_notice: false }, "honeypot_notice_text", "honeypot_notice"],
    ["filing", {}, "account_age", "mode"],
  ])("lands on the choice that hides it: %s %o %s", async (name, values, key, lands) => {
    const { sent } = await open(real(name, values), `/m/settings/${name}#${key}`);
    expect(document.activeElement?.id).toBe(`setting-${lands}-label`);
    expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
    expect(sent).toEqual([]);
  });

  it("comes from the settings history", async () => {
    const at = "2026-12-20T09:00:00Z";
    const value = (text: string) => ({ text: [text], default: false });
    const change = (key: string, label: string) => ({
      key,
      label,
      entries: false,
      before: value("a"),
      after: value("b"),
    });
    const { user, router } = await open(real("levels"), "/audit/settings", {
      items: [
        {
          group: "levels",
          title: "Levels",
          revision: 2,
          at,
          by: "",
          via: "cli",
          changes: [change("announce_channel", "Announcement channel"), change("gone", "gone")],
          unreadable: false,
        },
      ],
      next: "",
      people: {},
    });
    expect(screen.queryByRole("link", { name: "gone" })).toBeNull();
    await user.click(await screen.findByRole("link", { name: "Announcement channel" }));
    await waitFor(() => expect(document.activeElement?.id).toBe("setting-announce-label"));
    expect(router.state.location.pathname).toBe("/m/settings/levels");
  });
});
