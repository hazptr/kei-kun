import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import type { Status, Update } from "@/api/gen/updates";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import {
  createdAt,
  draft,
  editedAt,
  endedAt,
  extension,
  one,
  page,
  postedAt,
  row,
  rowsOf,
  update,
  updated,
  updatesApi,
} from "./fixtures";
import { statePath } from "./model";
import { section } from "./routes";

const now = Date.parse("2026-12-13T18:00:00Z");
const times = [createdAt, postedAt, editedAt, endedAt, updated, new Date(now).toISOString()];
const long = new Intl.DateTimeFormat("en-XA", { dateStyle: "long" });
const full = new Intl.DateTimeFormat("en-XA", { dateStyle: "full", timeStyle: "short" });

// Data shown as it comes: the server's section title and texts, names, the update's own texts, times.
const values = [
  "Alpha, Gamma",
  " · Alpha 1.4.10",
  "Helper", // the bot
  "Status updates",
  "Updated",
  "Rowan",
  "sora",
  "news",
  "#news",
  "Alpha is down",
  "Alpha",
  "Gamma",
  "all",
  "The site is moving.",
  "Wait for the site.",
  "Discord: no",
  "Beta is slow",
  ...times.flatMap((x) => [
    relativeTime(x, now),
    fullTime(x),
    long.format(new Date(x)),
    full.format(new Date(x)),
  ]),
  // The longest first: a time holds its date.
].sort((a, b) => b.length - a.length);

function render(path: string, gets: Record<string, unknown>, mode = "on") {
  vi.useFakeTimers({ shouldAdvanceTime: true, now });
  return renderApp(updatesApi(gets, undefined, mode).api, { path, sections: [section] });
}

describe("status updates in en-XA", () => {
  it("leaves no English in the list", async () => {
    const statuses: Status[] = ["up", "not_confirmed", "gone"];
    const rows = statuses.map((status, i) =>
      row({ id: String(i), status, unpublished: true, outdated: true }),
    );
    render("/m/updates/up", { [statePath("up")]: rowsOf(...rows) });
    await screen.findByText(pseudo("Not confirmed"));
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English where there is none", async () => {
    render("/m/updates/ended", {});
    await screen.findByText(pseudo("No updates"));
    expectNoEnglish(renderedTexts(), values);
  });

  it.each<[string, Update, string?]>([
    ["one that is up", update({ unpublished: true, outdated: true, problem: "Discord: no" })],
    ["one not confirmed", update({ status: "not_confirmed", url: "" })],
    ["one whose post is gone", update({ status: "gone", url: "" })],
    ["one that is removed", update({ status: "removing", endedAt })],
    ["an ended one", update({ status: "ended", url: "", endedAt })],
    ["a draft", draft({ extensions: [extension({ listed: false })], listedNames: ["Gamma"] })],
    ["one while Off", update(), "off"],
  ])("leaves no English on the page of %s", async (_, u, mode) => {
    render(page, { [one]: u }, mode);
    await screen.findByRole("heading", { name: "Alpha is down", level: 1 });
    await screen.findByRole("region", { name: pseudo("Preview") });
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the dialogs", async () => {
    const linked = [{ id: "1", title: "Beta is slow" }];
    const { user, unmount } = render(page, { [one]: update({ linked }) });
    await user.click(await screen.findByRole("button", { name: pseudo("End") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
    unmount();
    const other = render(page, { [one]: draft() });
    await other.user.click(await screen.findByRole("button", { name: pseudo("Discard") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the new update form and its pickers", async () => {
    const { user } = render("/m/updates/new", {});
    await screen.findByRole("heading", { name: pseudo("New update"), level: 1 });
    for (const name of ["Add extension", "Add name"]) {
      await user.click(screen.getByRole("button", { name: pseudo(name) }));
      await screen.findByRole("combobox");
      expectNoEnglish(renderedTexts(), [...values, "Beta", "en"]);
      await user.keyboard("{Escape}");
    }
  });
});
