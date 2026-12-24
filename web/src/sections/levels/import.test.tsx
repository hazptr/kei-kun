import { cleanup, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { type ImportReport, type ImportState, MaxImportFile } from "@/api/gen/levels";
import { ApiError } from "@/app/api";
import { fakeApi, me, renderApp } from "@/test/app";
import { quiet } from "@/test/settings";
import {
  importGuild,
  importReport,
  importState,
  lastImport,
  levelsSection,
  rewards,
  settingsSection,
} from "./fixtures";
import { importDryRunPath, importPath } from "./model";
import { section } from "./routes";

interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** A fake API for the page: every send answered by `answer`, recorded. `caps` are the viewer's
 * besides staff's. */
function importApi(
  answer: (s: Sent) => unknown,
  {
    caps = ["levels.import"],
    state = () => importState(),
  }: { caps?: string[]; state?: () => ImportState } = {},
) {
  const sent: Sent[] = [];
  const api = fakeApi({
    me: () => {
      const m = me({ sections: [levelsSection, settingsSection] });
      return Promise.resolve({ ...m, caps: [...m.caps, ...caps, "settings.view"] });
    },
    get: <T,>(path: string) =>
      Promise.resolve((quiet[path] ?? (path === importPath ? state() : rewards())) as T),
    send: <T,>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      const v = answer(s);
      return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
    },
  });
  return { api, sent };
}

function render(api: ReturnType<typeof importApi>["api"], path = "/m/levels/import") {
  return renderApp(api, { path, sections: [section] });
}

function exportFile(size?: number): File {
  const f = new File(['{"guild":"1"}'], "amari.json", { type: "application/json" });
  if (size !== undefined) {
    Object.defineProperty(f, "size", { value: size });
  }
  return f;
}

/** The answers of a dry run and an import of the default report. */
function answers(dry: ImportReport = importReport()) {
  return (s: Sent) =>
    s.path === importDryRunPath ? dry : importReport({ dryRun: false, written: true });
}

function table(name: string): string[] {
  return within(screen.getByRole("table", { name }))
    .getAllByRole("row")
    .map((r) =>
      Array.from(r.querySelectorAll("th, td"))
        .map((c) => c.textContent?.trim() ?? "")
        .join(" "),
    );
}

describe("import page", () => {
  it("shows the cutover steps with their links, and the tab", async () => {
    const { api } = importApi(answers());
    render(api);
    expect(await screen.findByRole("heading", { level: 1, name: "Levels" })).toBeDefined();
    const steps = within(screen.getByRole("region", { name: "Steps" })).getAllByRole("listitem");
    expect(steps.map((s) => s.textContent)).toEqual([
      "Rewards set as Amari'sRewards",
      "Levels on, Give reward roles onRewards",
      "Amari leveling stopped",
      "Leaderboard exported, previewed, imported",
      "Left members marked (takes a few minutes)",
      "Sync rolesRewards",
    ]);
    expect(
      within(steps[1] as HTMLElement)
        .getByRole("link", { name: "Rewards" })
        .getAttribute("href"),
    ).toBe("/m/levels/rewards");
    expect(
      within(steps[5] as HTMLElement)
        .getByRole("link", { name: "Rewards" })
        .getAttribute("href"),
    ).toBe("/m/levels/rewards");
    expect(
      within(screen.getByRole("navigation", { name: "Levels" }))
        .getAllByRole("link", { name: "Import", hidden: true })
        .every((a) => a.getAttribute("href") === "/m/levels/import"),
    ).toBe(true);
  });

  it("lists no Import without levels.import", async () => {
    const { api } = importApi(answers(), { caps: [] });
    render(api, "/m/levels/rewards");
    await screen.findByText("Regular");
    expect(screen.queryByRole("link", { name: "Import", hidden: true })).toBeNull();
  });

  it("dry runs the file with the choices, shows the report, then imports after asking", async () => {
    const { api, sent } = importApi(answers());
    const { user } = render(api);
    const run = await screen.findByRole("button", { name: "Import" });
    expect((run as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole("button", { name: "Preview" }) as HTMLButtonElement).disabled).toBe(
      true,
    );
    await user.upload(screen.getByLabelText("File"), exportFile());
    await user.click(screen.getByRole("checkbox", { name: "Replace earlier import" }));
    await user.selectOptions(screen.getByLabelText("XP"), "raw");
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByRole("heading", { name: "Report" });
    const body = sent[0]?.body as FormData;
    expect(sent[0]?.path).toBe(importDryRunPath);
    expect(body.get("file")).toBeInstanceOf(File);
    expect([body.get("map"), body.get("replace"), body.get("allowIncomplete")]).toEqual([
      "raw",
      "true",
      "false",
    ]);
    expect(screen.getByText(`Test server (${importGuild})`)).toBeDefined();
    expect(screen.getByText((1100).toLocaleString())).toBeDefined();
    const n = (v: number) => v.toLocaleString();
    expect(table("Levels")).toEqual([
      "Level Amari After Now",
      `0 ${n(1000)} ${n(1000)} ${n(1210)}`,
      "5 200 200 40",
      "12 50 50 0",
    ]);
    // The state is under the name on phones, in its column from sm.
    expect(table("Rewards")).toEqual([
      "Role Amari Here State",
      "NewcomerMatch 5 5 Match",
      "RegularDiffers 12 10 Differs",
      "Role 1215000000000000310Missing 20 None Missing",
      "AdminsNot at Amari None 30 Not at Amari",
    ]);
    expect(table("Top members")[1]).toBe(
      `Avery 22 ${(9349).toLocaleString()} 120 ${(32384).toLocaleString()} 22`,
    );
    await user.click(screen.getByRole("button", { name: "Import" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Rewards differ: 3")).toBeDefined();
    expect(within(dialog).getByText(`Import ${(1250).toLocaleString()} members?`)).toBeDefined();
    await user.click(within(dialog).getByRole("button", { name: "Import" }));
    expect(await screen.findByText("Added")).toBeDefined();
    expect(screen.getByText("Changed")).toBeDefined();
    expect(sent[1]?.path).toBe(importPath);
    expect(sent[1]?.body instanceof FormData && sent[1].body.get("map")).toBe("raw");
    expect((screen.getByRole("button", { name: "Import" }) as HTMLButtonElement).disabled).toBe(
      true,
    );
  });

  it("names an export without its page record as incomplete", async () => {
    const refused = importReport({
      refusals: ["incomplete"],
      file: {
        ...importReport().file,
        pages: {
          recorded: false,
          members: 1250,
          total: 0,
          read: 0,
          available: 0,
          failed: 0,
          orderViolations: 0,
        },
      },
    });
    const { api } = importApi(answers(refused));
    const { user } = render(api);
    await user.upload(await screen.findByLabelText("File"), exportFile());
    await user.click(screen.getByRole("button", { name: "Preview" }));
    expect(await screen.findByText("Export incomplete: no page record")).toBeDefined();
  });

  it("keeps Import off for a refused dry run, naming the refusals and mismatches", async () => {
    const refused = importReport({
      refusals: ["guild", "incomplete", "curve", "imported"],
      file: {
        ...importReport().file,
        guild: "1215000000000000002",
        pages: {
          recorded: true,
          members: 1200,
          total: 1250,
          read: 24,
          available: 25,
          failed: 1,
          orderViolations: 0,
        },
      },
      imported: 300,
      mismatchCount: 101,
      mismatches: [{ user: "1215000000000000702", name: "Casey", exp: 100, level: 7, curve: 2 }],
    });
    const { api } = importApi(answers(refused));
    const { user } = render(api);
    await user.upload(await screen.findByLabelText("File"), exportFile());
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByText("Refused");
    for (const line of [
      `Another server's export: 1215000000000000002; this server: ${importGuild}`,
      `Export incomplete: 24 / 25 pages read, ${(1200).toLocaleString()} / ${(1250).toLocaleString()} members, 1 failed, 0 out of order`,
      "Curve mismatches: 101",
      "Imported before: 300 changes; Replace required",
    ]) {
      expect(screen.getByText(line)).toBeDefined();
    }
    expect(table("Curve mismatches")[1]).toBe("Casey 100 7 2");
    expect(screen.getByText("…and 100 more")).toBeDefined();
    expect((screen.getByRole("button", { name: "Import" }) as HTMLButtonElement).disabled).toBe(
      true,
    );
  });

  it("drops the report when a choice changes, and warns of an incomplete export allowed", async () => {
    const { api } = importApi(answers(importReport({ warnings: ["incomplete"] })));
    const { user } = render(api);
    await user.upload(await screen.findByLabelText("File"), exportFile());
    await user.click(screen.getByRole("button", { name: "Preview" }));
    expect(await screen.findByText("Warning")).toBeDefined();
    expect((screen.getByRole("button", { name: "Import" }) as HTMLButtonElement).disabled).toBe(
      false,
    );
    await user.click(screen.getByRole("checkbox", { name: "Allow incomplete export" }));
    await waitFor(() => expect(screen.queryByRole("heading", { name: "Report" })).toBeNull());
    expect((screen.getByRole("button", { name: "Import" }) as HTMLButtonElement).disabled).toBe(
      true,
    );
  });

  it("refuses a file over the limit before sending", async () => {
    const { api, sent } = importApi(answers());
    const { user } = render(api);
    await user.upload(await screen.findByLabelText("File"), exportFile(MaxImportFile + 1));
    expect(screen.getByText("File over 20 MiB")).toBeDefined();
    expect((screen.getByRole("button", { name: "Preview" }) as HTMLButtonElement).disabled).toBe(
      true,
    );
    expect(sent).toEqual([]);
  });

  it("shows the server's refusal", async () => {
    const { api } = importApi(
      () =>
        new ApiError(409, {
          code: "import_running",
          message: "Another import is running.",
          fields: [],
        }),
    );
    const { user } = render(api);
    await user.upload(await screen.findByLabelText("File"), exportFile());
    await user.click(screen.getByRole("button", { name: "Preview" }));
    expect(await screen.findByText("Another import is running.")).toBeDefined();
  });

  /** The page with an import's state, its texts and controls. */
  async function shown(state: ImportState, caps = ["levels.import", "levels.rewards"]) {
    const { api } = importApi(answers(), { state: () => state, caps });
    render(api);
    await screen.findByRole("heading", { name: "Amari export" });
    await waitFor(() =>
      expect(screen.queryAllByRole("status").some((s) => s.textContent !== "")).toBe(true),
    );
    const box = screen.getAllByRole("status").find((s) => s.textContent !== "") as HTMLElement;
    return { box };
  }

  it("has nothing left to do once the roles are synced from it", async () => {
    let synced = false;
    const { api } = importApi(
      () => {
        synced = true;
        return { queued: 1240, outbox: { due: 1240, retrying: 0 } };
      },
      {
        state: () => importState({ last: lastImport({ synced }) }),
        caps: ["levels.import", "levels.rewards"],
      },
    );
    const { user } = render(api);
    await screen.findByText("Reward roles not synced");
    await user.click(screen.getByRole("button", { name: "Sync roles" }));
    const dialog = await screen.findByRole("alertdialog");
    const sync = within(dialog).getByRole("button", { name: "Sync" }) as HTMLButtonElement;
    await waitFor(() => expect(sync.disabled).toBe(false));
    await user.click(sync);
    await waitFor(() => expect(screen.queryByText("Reward roles not synced")).toBeNull());
  });

  it("says that an import runs, then what the last one did and what is left to do", async () => {
    const running = await shown(importState({ running: { members: 1250 }, last: lastImport() }));
    expect(running.box.textContent).toBe(`Importing${(1250).toLocaleString()} members`);
    cleanup();

    const marking = await shown(
      importState({ last: lastImport({ marked: false, synced: false }) }),
    );
    expect(marking.box.textContent).toBe(
      `Imported 2 hours ago${(1100).toLocaleString()} added, 140 changedMarking members who leftSync roles`,
    );
    expect(
      (within(marking.box).getByRole("button", { name: "Sync roles" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    cleanup();

    const unsynced = await shown(importState({ last: lastImport({ synced: false }) }));
    expect(within(unsynced.box).getByText("Reward roles not synced")).toBeDefined();
    expect(
      (within(unsynced.box).getByRole("button", { name: "Sync roles" }) as HTMLButtonElement)
        .disabled,
    ).toBe(false);
    cleanup();

    const off = await shown(importState({ last: lastImport({ synced: false }), syncs: "off" }));
    expect(within(off.box).getByText("Give reward roles: Off")).toBeDefined();
    expect(within(off.box).queryByRole("button")).toBeNull();
    expect(within(off.box).getByRole("link", { name: "Rewards" }).getAttribute("href")).toBe(
      "/m/levels/rewards",
    );
    cleanup();

    const featureOff = await shown(
      importState({ last: lastImport({ marked: false, synced: false }), syncs: "feature_off" }),
    );
    expect(featureOff.box.textContent).toBe(
      `Imported 2 hours ago${(1100).toLocaleString()} added, 140 changedNot synced: Levels is Off`,
    );
    cleanup();

    const mayNot = await shown(importState({ last: lastImport({ synced: false }) }), [
      "levels.import",
    ]);
    expect(within(mayNot.box).getByText("Reward roles not synced")).toBeDefined();
    expect(within(mayNot.box).queryByRole("button")).toBeNull();
  });

  it("asks for the state again after its import", async () => {
    let state = importState();
    const { api } = importApi(
      (s) => {
        if (s.path === importPath) state = importState({ last: lastImport({ synced: false }) });
        return answers()(s);
      },
      { state: () => state },
    );
    const { user } = render(api);
    await user.upload(await screen.findByLabelText("File"), exportFile());
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByRole("heading", { name: "Report" });
    expect(screen.queryByText("Reward roles not synced")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Import" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Import" }));
    expect(await screen.findByText("Reward roles not synced")).toBeDefined();
  });
});
