import { describe, expect, it } from "vitest";
import type { Kind } from "@/api/gen/settingsapi";
import { relativeTime } from "@/app/strings";
import { channelGroups, filterGroups } from "@/components/picker";
import { field, kindsGroup, recordsGroup, savedCommandsGroup } from "@/test/settings";
import {
  afterSave,
  cellChanged,
  type Draft,
  displayValue,
  fieldsOf,
  formValue,
  groupFromData,
  mapProblems,
  newRow,
  problemPath,
  rebase,
  remapItems,
  sameValue,
  unsent,
  wireValue,
  withGroup,
  withoutKey,
} from "./model";

/** A single-line field of kind, for wireValue. */
function kindOnly(kind: Kind) {
  return { key: "k", kind, multiline: false, items: [] };
}

describe("problemPath", () => {
  const fields = fieldsOf(recordsGroup());
  const kinds = fieldsOf(kindsGroup());
  it.each([
    ["sources", "sources"],
    ["sources.2", "sources.2"],
    ["sources.2.url", "sources.2.url"],
    ["sources.2.nope", undefined],
    ["sources.0", undefined],
    ["sources.x.url", undefined],
    ["sources.1.url.more", undefined],
    ["", undefined],
    ["gone", undefined],
  ])("%s -> %s", (path, want) => {
    expect(problemPath(fields, path)).toBe(want);
  });
  it("refuses item paths on fields that aren't records", () => {
    expect(problemPath(kinds, "shadow.1")).toBeUndefined();
  });
});

describe("mapProblems", () => {
  it("puts each problem at its path and the rest in general", () => {
    const p = mapProblems(recordsGroup(), [
      { field: "sources.1.url", code: "a", message: "A" },
      { field: "sources.1.url", code: "b", message: "B" },
      { field: "", code: "c", message: "C" },
    ]);
    expect(p.at.get("sources.1.url")).toEqual(["A", "B"]);
    expect(p.general).toEqual(["C"]);
    expect(p.count).toBe(3);
    const q = withoutKey(p, "sources");
    expect(q.at.size).toBe(0);
    expect(q.count).toBe(1);
  });
});

describe("values", () => {
  it("keeps ints as text and sends whole numbers as numbers", () => {
    const f = field({ key: "n", kind: "int", label: "N" });
    expect(formValue(f, 3)).toBe("3");
    expect(wireValue(kindOnly("int"), " 12 ")).toBe(12);
    expect(wireValue(kindOnly("int"), "1.5")).toBe("1.5");
  });

  it("reads records rows in item order, channels as ID or null", () => {
    const f = recordsGroup().sections[0]?.fields[0];
    if (f === undefined) {
      throw new Error("no field");
    }
    expect(formValue(f, [{ every: "1h", url: "u", channel: "", action: "post" }])).toEqual([
      { url: "u", channel: null, action: "post", every: "1h" },
    ]);
    expect(newRow(f.items)).toEqual({ url: "", channel: null, action: "post", every: "0" });
  });

  it("reads an item's roles as a list, and tells a changed one by its content", () => {
    const f = savedCommandsGroup().sections[0]?.fields[0];
    if (f === undefined) {
      throw new Error("no field");
    }
    expect(newRow(f.items)).toEqual({
      name: "",
      command: "warn",
      duration: "0",
      roles: [],
      reason: "",
    });
    expect(
      formValue(f, [{ name: "calm", command: "timeout", duration: "1h", reason: "" }]),
    ).toEqual([{ name: "calm", command: "timeout", duration: "1h", roles: [], reason: "" }]);
    const row = { name: "calm", command: "timeout", duration: "1h", reason: "See <#202>" };
    expect(cellChanged(f, [{ ...row, roles: ["303", "302"] }], 0, "roles")).toBe(false);
    expect(cellChanged(f, [{ ...row, roles: ["303"] }], 0, "roles")).toBe(true);
  });

  it("trims an item's text alone", () => {
    const f = savedCommandsGroup().sections[0]?.fields[0];
    if (f === undefined) {
      throw new Error("no field");
    }
    const row = {
      name: "calm ",
      command: "warn",
      duration: "0",
      roles: [],
      reason: " Slow down. ",
    };
    expect(wireValue(f, [row])).toEqual([{ ...row, reason: "Slow down." }]);
    expect(sameValue(f, [row], [{ ...row, reason: "Slow down." }])).toBe(true);
    expect(wireValue({ ...f, key: "saved_reasons" }, [row])).toEqual(wireValue(f, [row]));
    expect(wireValue({ ...f, key: "other" }, [row])).toEqual([row]);
  });

  it("displays values by kind", () => {
    const names = {
      channels: [],
      roles: [{ id: "1", name: "Mod", color: 0, position: 0, managed: false }],
    };
    expect(displayValue(field({ key: "b", kind: "bool", label: "B" }), true, names)).toBe("On");
    expect(displayValue(field({ key: "r", kind: "roles", label: "R" }), ["1", "2"], names)).toBe(
      "@Mod, 2",
    );
    expect(displayValue(field({ key: "c", kind: "channel", label: "C" }), null, names)).toBe(
      "Not set",
    );
    expect(
      displayValue(field({ key: "c", kind: "channel", label: "C", unsetOff: true }), null, names),
    ).toBe("Off");
  });

  it("reads a conflict's group only when it is one", () => {
    expect(groupFromData(kindsGroup())?.name).toBe("antispam");
    expect(groupFromData({ name: "x" })).toBeUndefined();
    expect(groupFromData(null)).toBeUndefined();
  });
});

describe("wire values", () => {
  it("sends ints outside the safe range as typed and trims durations and multi-line strings", () => {
    expect(wireValue(kindOnly("int"), "9007199254740991")).toBe(9007199254740991);
    expect(wireValue(kindOnly("int"), "9007199254740992")).toBe("9007199254740992");
    expect(wireValue(kindOnly("duration"), " 1w ")).toBe("1w");
    expect(wireValue({ ...kindOnly("string"), multiline: true }, "Keep out.\n")).toBe("Keep out.");
    expect(wireValue(kindOnly("string"), "padded ")).toBe("padded ");
  });
});

describe("relativeTime", () => {
  const now = Date.parse("2026-12-12T12:00:00Z");
  it.each([
    ["2026-12-10T12:00:00Z", "2 days ago"],
    ["2026-12-11T12:00:00Z", "yesterday"],
    ["2026-12-12T11:59:30Z", "just now"],
    ["2026-12-12T12:00:30Z", "now"],
    ["bad", ""],
  ])("%s -> %s", (iso, want) => {
    expect(relativeTime(iso, now)).toBe(want);
  });
});

describe("remapItems", () => {
  it("moves item problems with their items, drops removed ones and the list's own", () => {
    const p = mapProblems(recordsGroup(), [
      { field: "sources.1.url", code: "a", message: "A" },
      { field: "sources.2", code: "b", message: "B" },
      { field: "sources", code: "c", message: "C" },
    ]);
    const moved = remapItems(p, "sources", [2, 1]);
    expect([...moved.at.keys()].sort()).toEqual(["sources.1", "sources.2.url"]);
    const removed = remapItems(p, "sources", [2]);
    expect([...removed.at]).toEqual([["sources.1", ["B"]]]);
    expect(removed.count).toBe(1);
  });
});

describe("drafts", () => {
  const base = kindsGroup();
  const d = (values: Draft["values"], reset: string[] = []): Draft => ({
    base,
    values,
    reset,
    elsewhere: {},
  });

  it("keeps what changed after the save was sent", () => {
    const now = d({ shadow: false, dup_channels: "5", note: "x" }, ["alert_role"]);
    const sent = d({ shadow: false, dup_channels: "4" }, ["alert_role"]);
    expect(unsent(now, sent)).toEqual(d({ dup_channels: "5", note: "x" }));
  });

  it("rebases onto a newer version, marking keys the other writer changed", () => {
    const theirs = kindsGroup({ version: 7 });
    const s = theirs.sections[1]?.fields.find((f) => f.key === "dup_channels");
    if (s !== undefined) {
      s.value = 9;
    }
    const r = rebase(d({ dup_channels: "5", note: "" }, ["alert_role"]), theirs, true);
    // note "" is what theirs uses: dropped.
    expect(r?.values).toEqual({ dup_channels: "5" });
    expect(r?.reset).toEqual(["alert_role"]);
    expect(r?.elsewhere).toEqual({ dup_channels: 9 });
    expect(r?.base.version).toBe(7);
    expect(rebase(d({ note: "" }), theirs, true)).toBeNull();
  });
});

describe("after a save", () => {
  const base = kindsGroup();
  const d = (values: Draft["values"], reset: string[] = []): Draft => ({
    base,
    values,
    reset,
    elsewhere: {},
  });
  /** kindsGroup at revision 7 with `values` stored. */
  const saved = (values: Record<string, unknown>) => {
    const g = structuredClone(kindsGroup({ version: 7 }));
    for (const f of g.sections.flatMap((x) => x.fields)) {
      if (Object.hasOwn(values, f.key)) {
        f.value = values[f.key];
        f.stored = true;
      }
    }
    return g;
  };

  it("turns a sent change taken back into a change back to the value before", () => {
    const sent = d({ shadow: false, note: "x" });
    const g = saved({ shadow: false, note: "x" });
    expect(afterSave(null, sent, g)?.values).toEqual({ shadow: true, note: "" });
    // Only note taken back; shadow saved as sent.
    expect(afterSave(d({ shadow: false }), sent, g)?.values).toEqual({ note: "" });
    expect(afterSave(sent, sent, g)).toBeNull();
  });

  it("takes back a change to a key that wasn't stored with a reset", () => {
    const unstored = structuredClone(base);
    const f = unstored.sections.flatMap((x) => x.fields).find((x) => x.key === "dup_channels");
    if (f !== undefined) {
      f.stored = false;
    }
    const sent: Draft = { base: unstored, values: { dup_channels: "5" }, reset: [], elsewhere: {} };
    const r = afterSave(null, sent, saved({ dup_channels: 5 }));
    expect(r?.values).toEqual({});
    expect(r?.reset).toEqual(["dup_channels"]);
  });
});

describe("withGroup", () => {
  it("never puts back an older revision than the cached one", () => {
    const index = { groups: [kindsGroup({ version: 8 }), recordsGroup()] };
    expect(withGroup(index, kindsGroup({ version: 7 }))?.groups[0]?.version).toBe(8);
    expect(withGroup(index, kindsGroup({ version: 9 }))?.groups[0]?.version).toBe(9);
    expect(withGroup(index, kindsGroup({ version: 9 }))?.groups[1]).toBe(index.groups[1]);
  });
});

describe("channel options", () => {
  const list = [
    { id: "1", name: "Text", type: 4, position: 0, parentId: null },
    { id: "2", name: "Text", type: 4, position: 1, parentId: null },
    { id: "11", name: "a", type: 0, position: 0, parentId: "1" },
    { id: "21", name: "b", type: 0, position: 0, parentId: "2" },
  ];
  it("keys categories by ID, so two of one name stay apart", () => {
    const groups = channelGroups(list, []);
    expect(groups.map((g) => g.id)).toEqual(["1", "2"]);
  });
  it("matches a category's name with all of its channels", () => {
    expect(filterGroups(channelGroups(list, []), "text").flatMap((g) => g.options)).toHaveLength(2);
    expect(
      filterGroups(channelGroups(list, []), "b").flatMap((g) => g.options.map((o) => o.id)),
    ).toEqual(["21"]);
  });
});
