import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Section } from "@/app/sections";
import { fakeApi, me, renderApp } from "@/test/app";
import { type ImportChoice, ImportFlow, type ImportOutcome, ImportReport } from "./import";

interface Line {
  readonly what: string;
  readonly name: string;
}

interface Rep extends ImportOutcome {
  readonly lines: readonly Line[];
}

function setup(withReplace: boolean) {
  const sent: ImportChoice<"a" | "b">[] = [];
  const imported: Rep[] = [];
  const section: Section = {
    name: "x",
    routes: [
      {
        index: true,
        element: (
          <ImportFlow<"a" | "b", Rep>
            formats={[
              { value: "a", label: "Format A" },
              { value: "b", label: "Format B" },
            ]}
            {...(withReplace ? { replaceLabel: "Overwrite" } : {})}
            cancelTo="/"
            send={(c) => {
              sent.push(c);
              return Promise.resolve({
                dryRun: c.dryRun,
                warnings: ["w1"],
                lines: [{ what: "added", name: "one" }],
              });
            }}
            onImported={(r) => {
              imported.push(r);
            }}
            report={(r) => (
              <ImportReport
                label="Report"
                report={r}
                counts="1 added"
                lines={r.lines}
                columns={[
                  { header: "What", cell: (l) => l.what },
                  { header: "Name", cell: (l) => l.name },
                ]}
              />
            )}
          />
        ),
      },
    ],
  };
  const api = fakeApi({
    me: () => Promise.resolve(me({ sections: [{ name: "x", title: "X", cap: "dashboard.use" }] })),
  });
  return { sent, imported, ...renderApp(api, { path: "/m/x", sections: [section] }) };
}

describe("import flow", () => {
  it("runs a dry run, shows the report, then imports the same choice", async () => {
    const { sent, imported, user } = setup(true);
    const run = await screen.findByRole("button", { name: "Import" });
    expect(screen.getByRole("button", { name: "Preview" }).hasAttribute("disabled")).toBe(true);
    await user.selectOptions(screen.getByRole("combobox", { name: "Format" }), "b");
    await user.click(screen.getByRole("checkbox", { name: "Overwrite" }));
    await user.upload(screen.getByLabelText("File"), new File(["{}"], "f.json"));
    await user.click(screen.getByRole("button", { name: "Preview" }));
    const report = await screen.findByRole("region", { name: "Report" });
    expect(within(report).getByRole("status").textContent).toBe("Preview: nothing imported yet.");
    expect(within(report).getByText("1 added")).toBeDefined();
    expect(within(report).getByText("w1")).toBeDefined();
    expect(
      within(report)
        .getAllByRole("columnheader")
        .map((h) => h.textContent),
    ).toEqual(["What", "Name"]);
    expect(within(report).getByRole("cell", { name: "one" })).toBeDefined();
    expect(imported).toHaveLength(0);
    await user.click(run);
    await screen.findByText("Imported.");
    expect(sent.map((c) => [c.file.name, c.format, c.dryRun, c.replace])).toEqual([
      ["f.json", "b", true, true],
      ["f.json", "b", false, true],
    ]);
    expect(imported).toHaveLength(1);
  });

  it("leaves Replace out without its label, and a changed choice asks for a new dry run", async () => {
    const { user } = setup(false);
    await screen.findByRole("button", { name: "Preview" });
    expect(screen.queryByRole("checkbox")).toBeNull();
    await user.upload(screen.getByLabelText("File"), new File(["{}"], "f.json"));
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByText("Preview: nothing imported yet.");
    expect(screen.getByRole("button", { name: "Import" }).hasAttribute("disabled")).toBe(false);
    await user.selectOptions(screen.getByRole("combobox", { name: "Format" }), "b");
    expect(screen.queryByText("Preview: nothing imported yet.")).toBeNull();
    expect(screen.getByRole("button", { name: "Import" }).hasAttribute("disabled")).toBe(true);
  });
});
