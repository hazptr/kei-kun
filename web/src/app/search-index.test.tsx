import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { type Access, PathAccess } from "@/api/gen/accessapi";
import type { Me } from "@/api/gen/dashboard";
import type { Index } from "@/api/gen/settingsapi";
import * as github from "@/sections/github/fixtures";
import * as levels from "@/sections/levels/fixtures";
import { open, server, viewer } from "@/test/features";
import { realAccess, realFeatures, realSettings } from "@/test/real";
import { landingId } from "./access-grants";
import { type Entry, entriesOf, find } from "./search-index";
import { sections } from "./sections";

// The search's entries and matches (ADR 0032 §10), over what the bot's own server answers.

const admin = viewer(realFeatures());

const entries = (
  me: Me = admin,
  settings: Index | undefined = realSettings,
  access: Access | undefined = realAccess,
) => entriesOf({ me, sections, settings, access });

const path = (e: Entry | undefined) => (e === undefined ? "" : [...e.where, e.label].join(" › "));

/** The settings with `values` by "group.key". */
function settingsWith(values: Readonly<Record<string, unknown>>): Index {
  const index = structuredClone(realSettings);
  for (const g of index.groups) {
    for (const f of g.sections.flatMap((s) => s.fields)) {
      f.value = values[`${g.name}.${f.key}`] ?? f.value;
    }
  }
  return index;
}

const all = entries();

describe("search", () => {
  // What is typed and the first result.
  it.each([
    ["reply to staff", "GitHub › Settings › Issue hints › No issue hints for"],
    ["don't reply to staff", "GitHub › Settings › Issue hints › No issue hints for"],
    [
      "How do I make it stop replying to staff?",
      "Auto responses › Settings › No auto responses for",
    ],
    ["xp", "Levels"],
    ["rank", "Levels"],
    ["level up", "Levels › Settings › Level-up announcements"],
    ["Level-Up", "Levels › Settings › Level-up announcements"],
    ["xp per message", "Levels › Settings › Minimum XP"],
    ["disable xp", "Levels"],
    ["level roles", "Levels › Rewards"],
    ["amari", "Levels"],
    ["mute", "Moderation"],
    ["case log", "General › Mod log and language › Mod log"],
    ["mod log", "General › Mod log and language"],
    ["log channels", "General › Mod log and language › Mod log"],
    ["log channel", "Logging › Settings › Attachment copies › Files in the log channel"],
    ["join leave", "Logging › Settings › Members"],
    ["nickname", "Logging › Settings › Member updates"],
    ["deleted messages", "Logging"],
    ["scam", "Anti-spam"],
    ["trap", "Anti-spam"],
    ["custom commands", "Tags"],
    ["command prefix", "Tags › Settings › Prefixes"],
    ["tags cooldown", "Tags › Settings › Cooldown"],
    ["trusted", "GitHub › Filing › Who can file › No filing limits for"],
    ["who can file", "GitHub › Filing › Who can file"],
    ["report a bug", "GitHub › Filing › Who can file"],
    ["#123", "GitHub › Settings › Issue links"],
    ["pin", "Sticky messages"],
    ["7tv", "Emoji"],
    ["language", "General › Mod log and language"],
    ["bot description", "General › Mod log and language › Description"],
    ["lock down", "Access › Moderation › Lock down the server"],
    ["kick members", "Access › Moderation › Kick members"],
    ["moderators", "Access › Groups › Moderators"],
    ["permissions", "Access"],
    ["who changed", "Audit"],
    ["shadow", "Shadow log"],
    ["restart", "Overview"],
    ["logs", "Logging"],
    ["message logs", "Logging"],
    ["keep logs", "Logging › Settings › Keep messages for"],
    ["warnings", "Moderation"],
    ["warns", "Moderation"],
    ["mutes", "Moderation"],
    ["notes", "Moderation › Cases"],
    ["infractions", "Moderation › Cases"],
    ["strikes", "Moderation › Cases"],
    ["rate limits", "Tags › Settings › Cooldown"],
    ["canned responses", "Tags"],
    ["faq", "Tags"],
    ["presets", "Moderation › Settings › Saved commands"],
    ["repeated messages", "Anti-spam › Settings › Channel count"],
    ["turn off level up messages", "Levels › Settings › Level-up announcements"],
    ["levelup", "Levels › Settings › Level-up announcements"],
    ["forms", "GitHub › Filing"],
    ["issue form", "GitHub › Filing"],
    ["connect account", "GitHub › Filing"],
    ["rank card", "Levels › Cards"],
    ["automod", "Anti-spam"],
    ["antiraid", "Anti-spam"],
    ["phishing", "Anti-spam"],
    ["hacked accounts", "Anti-spam"],
    ["autoresponse", "Auto responses"],
    ["trigger words", "Auto responses"],
    ["sticky note", "Sticky messages"],
    ["pinned message", "Sticky messages"],
    ["embed", "Bot messages"],
    ["post", "Bot messages"],
    ["say", "Bot messages"],
    ["username change", "Logging › Settings › Member updates"],
    ["staff role", "Access › Groups › Staff"],
    ["moderator permissions", "Access › Groups › Moderators"],
    ["blacklist channel", "Logging › Settings › Ignored channels"],
    ["bot offline", "Overview"],
    ["errors", "Overview"],
    ["problems", "Overview"],
    ["hide answer", "Levels › Settings › /rank answers"],
    ["ephemeral", "Levels › Settings › /rank answers"],
    ["ping when fixed", "GitHub › Settings › Fix notices"],
    ["quick ban", "Moderation › Settings › Saved commands"],
    ["reset xp", "Access › Levels › Change XP"],
    ["shadow mode", "Shadow log"],
    ["extension search", "Extension lookup"],
    ["welcome message", "Welcome"],
    ["template", "Moderation › Settings › Saved reasons"],
    ["can't be banned", "Moderation › Settings › No mod actions on"],
  ])("finds for %j first %s", (q, first) => {
    expect(path(find(all, q)[0])).toBe(first);
  });

  it("finds both kinds of announcement", () => {
    const found = find(all, "announcement").map(path);
    expect(found).toEqual(expect.arrayContaining(["Extension announcements", "Bot messages"]));
  });

  it("finds an entry by every word, case, accents and punctuation aside", () => {
    expect(find(all, "tags cooldown").map(path)).toEqual(["Tags › Settings › Cooldown"]);
    expect(find(all, "CÓOLDOWN tags").map(path)).toEqual(["Tags › Settings › Cooldown"]);
    expect(find(all, "tags cooldown xyz")).toEqual([]);
    // Words start where they start: no "ana" in "Manage".
    expect(find(all, "ana")).toEqual([]);
  });

  it.each([
    ["who can ban", ["Access › Moderation › Ban members"]],
    ["who can add emoji", ["Access › Emoji › Add emoji"]],
    [
      "who can import",
      [
        "Access › Tags › Import tags",
        "Access › Auto responses › Import auto responses",
        "Access › Levels › Import from Amari",
      ],
    ],
  ])("finds for %j only the permissions", (q, only) => {
    expect(find(all, q).map(path)).toEqual(only);
  });

  it.each([
    ["mod role", "Access › Groups › Moderators"],
    ["colour", "Anti-spam › Settings › Honeypot channel › Notice color"],
    ["blacklist channel", "Levels › Settings › Ignored channels"],
    ["ephemeral", "GitHub › Settings › Answers"],
    ["ephemeral", "Extension lookup › Answers"],
  ])("finds for %j among others %s", (q, one) => {
    expect(find(all, q).map(path)).toContain(one);
  });

  // What the bot doesn't do.
  it.each(["reaction roles", "tickets", "giveaways", "polls", "voice xp"])(
    "finds nothing for %j",
    (q) => {
      expect(find(all, q).map(path)).toEqual([]);
    },
  );

  it("takes a plural's s off only when nothing matches", () => {
    expect(find(all, "kick members").map(path)).toEqual(["Access › Moderation › Kick members"]);
  });

  it("doesn't find by the place alone", () => {
    const found = find(all, "levels").map(path);
    expect(found[0]).toBe("Levels");
    expect(found).not.toContain("Levels › Settings › Cooldown");
  });

  it("finds nothing for nothing", () => {
    expect(find(all, " ")).toEqual([]);
    expect(find(all, "?!")).toEqual([]);
  });

  it("leaves small words out only beside others", () => {
    expect(find(all, "the").map(path)).toContain("Access › Shadow log › View the shadow log");
    expect(find(all, "the xyz")).toEqual([]);
  });

  it("puts pages before settings before access", () => {
    const kinds = find(all, "log").map((e) => e.kind);
    expect([...new Set(kinds)]).toEqual(["pages", "settings", "access"]);
    expect(kinds).toEqual([...kinds].sort((a, b) => order.indexOf(a) - order.indexOf(b)));
  });

  it("names the choice that hides a setting, and not once it is chosen", () => {
    const fixes = "GitHub › Settings › Fix notices › Fix notice channels";
    expect(path(find(all, "fix notice channels")[0])).toBe(fixes);
    const shown = entries(admin, settingsWith({ "github.fixed": "on" }));
    expect(path(find(shown, "fix notice channels")[0])).toBe(
      "GitHub › Settings › Fix notice channels",
    );
  });
});

const order = ["pages", "settings", "access"];

/** The admin with every feature Off. */
const allOff = viewer(realFeatures(Object.fromEntries(realFeatures().map((f) => [f.name, "off"]))));

const none: readonly string[] = [];

describe("search entries", () => {
  it("have each page once and no link twice", () => {
    const links = all.map((e) => e.to);
    expect(links.filter((to, i) => links.indexOf(to) !== i)).toEqual([]);
  });

  it("are only what the viewer can open", () => {
    const kinds = (caps: readonly string[]) => {
      const found = entries(viewer(realFeatures(), [...caps]));
      return { found: found.map(path), kinds: [...new Set(found.map((e) => e.kind))] };
    };
    const staff = kinds(["dashboard.use"]);
    expect(staff.kinds).toEqual(["pages", "access"]);
    expect(staff.found).toContain("Tags");
    for (const page of [
      "Moderation › Cases",
      "Logging › Messages",
      "Levels › Import",
      "Levels › Settings",
      "Levels › Level cards",
      "GitHub › Issues",
      "Anti-spam",
      "Shadow log",
      "Audit",
      "General › Extension list",
    ]) {
      expect(staff.found, page).not.toContain(page);
    }
    expect(kinds(["dashboard.use", "mod.cases.view"]).found).toContain("Moderation › Cases");
    expect(kinds(["dashboard.use", "settings.view"]).kinds).toEqual(order);
    expect(kinds(["settings.view"]).kinds).toEqual(["pages", "settings"]);
    expect(kinds(none).found).toEqual(["Overview"]);
  });

  it("of a feature that is Off are what is left of it", () => {
    const found = entries(allOff);
    const labels = found.map(path);
    // What is prepared while Off, and what needs no feature.
    for (const page of [
      "Auto responses › Rules",
      "Sticky messages",
      "Levels › Leaderboard",
      "Levels › Rewards",
      "GitHub › Filing",
    ]) {
      expect(labels, page).toContain(page);
    }
    for (const page of ["/m/github/issues", "/m/mod/cases", "/m/modlog/messages"]) {
      expect(found.map((e) => e.to)).not.toContain(page);
    }
    expect(find(found, "give reward roles")[0]).toMatchObject({
      where: ["Levels", "Rewards"],
      to: "/m/levels/rewards#reward_roles",
      feature: { mode: "off" },
    });
    expect(find(found, "who can file")[0]?.to).toBe("/m/github/filing#mode");
  });
});

/** The server of the entries' links. */
const answered = (me: Me) =>
  server({
    me,
    groups: realSettings.groups,
    gets: {
      [PathAccess]: realAccess,
      "/api/m/github/account": github.account(),
      "/api/m/github/forms": github.forms(),
      "/api/m/levels/rewards": levels.rewards(),
      "/api/m/settings/bot/description": { description: "" },
    },
  });

describe.each([
  ["On", admin],
  ["Off", allOff],
])("a link of the search with every feature %s", (_, viewing) => {
  const all = entries(viewing);
  const rows = all.filter((e) => e.kind !== "pages" && e.kind !== "access");
  const pages = [...new Set(rows.map((e) => e.to.split("#")[0] ?? ""))];

  it.each(pages)("lands on its row on %s", async (page) => {
    const { router } = open(page, answered(viewing));
    for (const e of rows.filter((x) => x.to.startsWith(`${page}#`))) {
      await router.navigate(e.to);
      // A hidden setting's is the choice that hides it, the last of its place.
      const names = [e.label, e.where.at(-1)];
      await waitFor(() => {
        const row = document.activeElement;
        expect(row?.hasAttribute("data-setting-name"), path(e)).toBe(true);
        expect(names, path(e)).toContain(row?.textContent);
      });
    }
  });

  it.each(all.filter((e) => e.kind === "pages").map((e) => [e.to, e] as const))(
    "opens the page %s",
    async (to, e) => {
      const { router } = open(to, answered(viewing));
      const title = e.where[0] ?? e.label;
      await screen.findByRole("heading", { level: 1, name: title });
      expect(router.state.location.pathname.startsWith(to)).toBe(true);
      if (e.where.length > 0) {
        const tab = await screen.findByRole("link", { name: e.label, current: "page" });
        expect(tab).toBeDefined();
      }
    },
  );
});

// The same whatever the features' modes, and slow to draw for each of its rows.
it("a link of the search to /access lands on its row", async () => {
  const rows = all.filter((e) => e.kind === "access");
  const { router } = open("/access", answered(admin));
  await screen.findByRole("heading", { name: "Groups" });
  const hashOf = (e: Entry) => e.to.split("#")[1] ?? "";
  for (const e of rows) {
    expect(document.getElementById(landingId(hashOf(e)))?.textContent, path(e)).toBe(e.label);
  }
  for (const e of [rows.at(-1), rows[0]] as Entry[]) {
    await router.navigate(e.to);
    await waitFor(() => expect(document.activeElement?.id).toBe(landingId(hashOf(e))));
  }
});
