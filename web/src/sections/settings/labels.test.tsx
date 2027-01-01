import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Labels } from "@/api/gen/github";
import type { Index, Patch } from "@/api/gen/settingsapi";
import { ApiError } from "@/app/api";
import { answering, apiError, me, renderApp, sectionOf, settled } from "@/test/app";
import golden from "../../../../cmd/kei-kun/testdata/groups.golden?raw";
import { groupsPath, labelsPath } from "./model";
import { section } from "./routes";

// A repository's names with "|" between them, as lists: issue labels and form fields.

const github = (JSON.parse(golden) as Index).groups.find((g) => g.name === "github");

const stored: Labels = {
  repositories: [
    { repo: "example/app", labels: ["Bug", "Site down", "Site changed"] },
    { repo: "example/lib", labels: ["Lib only"] },
  ],
};

/** The repositories' page with one of `over`; `labels` answers the label list. */
async function open(over: object = {}, labels: Labels | ApiError = stored) {
  if (github === undefined) {
    throw new Error("no group github");
  }
  const repo = {
    repo: "Example/App",
    alias: "",
    match: "on",
    form_fields: "",
    language_fields: "",
    skip_labels: "",
    site_labels: "",
    ...over,
  };
  const sections = github.sections.map((s) => ({
    ...s,
    fields: s.fields.map((f) =>
      f.key === "repositories" ? { ...f, value: [repo], stored: true, isDefault: false } : f,
    ),
  }));
  const group = { ...github, sections };
  const sent: Patch[] = [];
  const { api } = answering(
    me({ sections: [sectionOf("settings", "Settings")] }, { admin: true }),
    (path) => {
      if (path === labelsPath) {
        if (labels instanceof ApiError) {
          throw labels;
        }
        return labels;
      }
      return path === groupsPath ? { groups: [group] } : undefined;
    },
    ({ body }) => {
      sent.push(body as Patch);
      return { ...group, version: 1 };
    },
  );
  const { user } = renderApp(api, { path: "/m/settings/github", sections: [section] });
  await screen.findByRole("heading", { level: 1 });
  await settled();
  const add = (key: string) =>
    document.getElementById(`setting-repositories-1-${key}`) as HTMLButtonElement;
  return {
    user,
    add,
    open: async (key: string) => {
      await user.click(add(key));
      return screen.findByRole("combobox", { name: /enter a /i });
    },
    /** The names in the list of `key`. */
    chips: (key: string) =>
      within(add(key).closest("fieldset") as HTMLElement)
        .getAllByRole("button")
        .map((b) => b.getAttribute("aria-label")?.replace("Remove ", ""))
        .filter((s) => s !== undefined),
    /** What a save sends of the repository. */
    saved: async () => {
      const changes = screen.getByRole("region", { name: "Changes" });
      await user.click(within(changes).getByRole("button", { name: "Save" }));
      await waitFor(() => expect(sent).toHaveLength(1));
      return (sent[0]?.values.repositories as Record<string, string>[] | undefined)?.[0];
    },
  };
}

/** The open picker's options. */
const options = () => {
  const list = screen.getByRole("combobox", { name: /enter a /i }).getAttribute("aria-controls");
  const box = document.getElementById(list ?? "") as HTMLElement;
  return within(box)
    .queryAllByRole("option")
    .map((o) => o.textContent);
};

describe("a repository's labels", () => {
  it("are picked from its own with the keyboard, and saved as one text", async () => {
    const p = await open({ skip_labels: "Bug" });
    await p.open("site_labels");
    expect(options()).toEqual(["Bug", "Site down", "Site changed"]);
    await p.user.keyboard("site{Enter}{ArrowDown}{Enter}{Escape}");
    expect(p.chips("site_labels")).toEqual(["Site down", "Site changed"]);
    expect(document.activeElement).toBe(p.add("site_labels"));
    expect(await p.saved()).toMatchObject({
      skip_labels: "Bug",
      site_labels: "Site down|Site changed",
    });
  });

  it("are picked and dropped again, spelled as they are stored", async () => {
    const p = await open({ site_labels: "site DOWN | Gone" });
    expect(p.chips("site_labels")).toEqual(["site DOWN", "Gone"]);
    await p.open("site_labels");
    const down = screen.getByRole("option", { name: "site DOWN" });
    expect(down.ariaSelected).toBe("true");
    await p.user.click(down);
    expect(p.chips("site_labels")).toEqual(["Gone"]);
    await p.user.keyboard("{Escape}");
    await p.user.click(screen.getByRole("button", { name: "Remove Gone" }));
    expect((await p.saved())?.site_labels).toBe("");
  });

  it("can be typed when none has the name", async () => {
    const p = await open({ site_labels: "Gone" });
    const box = await p.open("site_labels");
    await p.user.type(box, " New label ");
    expect(options()).toEqual(['Add "New label"']);
    await p.user.keyboard("{Enter}");
    expect(p.chips("site_labels")).toEqual(["Gone", "New label"]);
    expect((box as HTMLInputElement).value).toBe("");
    // One of the repository's, or one there already, in any case, isn't new; nor is text with the separator.
    await p.user.type(box, "SITE down");
    expect(options()).toEqual(["Site down"]);
    for (const no of ["gone", "NEW LABEL", "a|b"]) {
      await p.user.clear(box);
      await p.user.type(box, no);
      expect(options()).toEqual([]);
      expect(screen.getByText("No matches")).toBeDefined();
    }
  });

  it.each<[string, object, Labels | ApiError]>([
    ["of a repository not read yet", { repo: "example/new" }, stored],
    ["of a repository without issues", {}, { repositories: [] }],
    ["without the list", {}, apiError(500, "internal")],
  ])("can be typed: %s", async (_, over, labels) => {
    const p = await open({ ...over, site_labels: "Gone" }, labels);
    expect(p.chips("site_labels")).toEqual(["Gone"]);
    const box = await p.open("site_labels");
    expect(options()).toEqual([]);
    if (labels instanceof ApiError) {
      expect(await screen.findByText("List unavailable")).toBeDefined();
    }
    await p.user.type(box, "Site down{Enter}");
    expect((await p.saved())?.site_labels).toBe("Gone|Site down");
  });
});

it("a repository's extension fields are typed, one at a time", async () => {
  const p = await open({ form_fields: "Source name" });
  expect(p.chips("form_fields")).toEqual(["Source name"]);
  const box = await p.open("form_fields");
  expect(options()).toEqual([]);
  expect(screen.queryByText("No matches")).toBeNull();
  await p.user.type(box, "Extension{Enter}");
  expect(p.chips("form_fields")).toEqual(["Source name", "Extension"]);
  expect((await p.saved())?.form_fields).toBe("Source name|Extension");
});
