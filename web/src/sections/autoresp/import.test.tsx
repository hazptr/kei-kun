import { cleanup, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { renderApp } from "@/test/app";
import { base, importApi, rules, rulesApi } from "./fixtures";
import { section } from "./routes";

const file = new File(["{}"], "carl.json", { type: "application/json" });

describe("auto responses import", () => {
  it("links Import on the list only with autoresp.import", async () => {
    renderApp(importApi().api, { path: "/m/autoresp", sections: [section] });
    const link = await screen.findByRole("link", { name: "Import" });
    expect(link.getAttribute("href")).toBe("/m/autoresp/import");
    cleanup();
    renderApp(rulesApi({ [`${base}/rules`]: rules([]) }).api, {
      path: "/m/autoresp",
      sections: [section],
    });
    await screen.findByRole("link", { name: "New rule" });
    expect(screen.queryByRole("link", { name: "Import" })).toBeNull();
  });

  it("sends a dry run, shows the report, then imports; a change asks for a new dry run", async () => {
    const { api, forms, paths } = importApi();
    const { user } = renderApp(api, { path: "/m/autoresp/import", sections: [section] });
    const run = await screen.findByRole("button", { name: "Import" });
    expect(run.hasAttribute("disabled")).toBe(true);
    await user.upload(screen.getByLabelText("File"), file);
    await user.click(screen.getByRole("button", { name: "Preview" }));
    const report = await screen.findByRole("region", { name: "Import auto responses" });
    expect(within(report).getByRole("status").textContent).toBe("Preview: nothing imported yet.");
    expect(within(report).getByText("entry 5: no trigger text, skipped")).toBeDefined();
    expect(
      within(report).getByText("2 created, 0 replaced, 0 unchanged, 1 conflicts, 1 skipped, 1 off"),
    ).toBeDefined();
    const row = (name: string) => {
      const found = within(report)
        .getAllByRole("row")
        .find((r) => within(r).queryByRole("cell", { name }) !== null);
      return found?.textContent;
    };
    expect(row("guide")).toBe("CreatedguideTranslated: {blacklist}: Not for roles");
    expect(row("helpers only")).toBe("Createdhelpers onlyOff{require}: no equivalent: Volunteers");
    expect(row("faq")).toBe("Conflictfaqdiffers: response");
    expect(row("card")).toBe("Skippedcardembed");
    expect(paths).toEqual(["POST /api/m/autoresp/import"]);
    expect(forms).toEqual([{ dryRun: "true", replace: "false", file: "carl.json" }]);

    await user.click(screen.getByRole("checkbox", { name: "Replace differing rules" }));
    expect(screen.queryByText("Preview: nothing imported yet.")).toBeNull();
    expect(run.hasAttribute("disabled")).toBe(true);
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByText("Preview: nothing imported yet.");
    await user.click(run);
    await screen.findByText("Imported.");
    expect(forms.map((f) => [f.dryRun, f.replace])).toEqual([
      ["true", "false"],
      ["true", "true"],
      ["false", "true"],
    ]);
  });

  it("sends a viewer without autoresp.import back to the list", async () => {
    renderApp(rulesApi({ [`${base}/rules`]: rules([]) }).api, {
      path: "/m/autoresp/import",
      sections: [section],
    });
    await screen.findByRole("heading", { name: "Auto responses", level: 1 });
  });
});
