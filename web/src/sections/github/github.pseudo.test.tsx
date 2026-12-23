import { screen } from "@testing-library/react";
import { afterEach, describe, it, vi } from "vitest";
import { formatStarted } from "@/app/format";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import {
  account,
  base,
  checked,
  checkedAt,
  closedAt,
  connectedAt,
  expiresAt,
  filingGroup,
  fix,
  form,
  forms,
  githubApi,
  publishedAt,
  settingsGroups,
  target,
  token,
} from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const now = Date.parse("2026-12-22T12:00:00Z");

// Data shown as it comes: the server's section titles and problems, names, GitHub's own, times.
const values = [
  "example/app#12", // before its repository alone
  "Helper", // the bot
  "GitHub",
  "Settings",
  "Rowan",
  "@project-bot",
  "project-bot",
  "@old-bot",
  "old-bot",
  "9001",
  "owner/name",
  "github_pat_…",
  "example/app/bug.yml",
  "example/app/gone.yml",
  "example/app",
  "example/docs",
  "gone.yml",
  "Bug report",
  "Archived. Unarchive it.",
  "Unknown field type: slider",
  "Access refused",
  "not indexed",
  "Issue filing",
  "Limits",
  "Files without limits",
  "Staff",
  "Mode",
  "Off",
  "Show the reporter",
  "Per member",
  "Reader shows no pages",
  "Example Scans 1.6.9",
  "support",
  ...[connectedAt, checkedAt, expiresAt, closedAt, publishedAt].flatMap((at) => [
    relativeTime(at, now),
    fullTime(at),
    formatStarted(at),
  ]),
];

afterEach(() => {
  vi.useRealTimers();
});

describe("GitHub setup in en-XA", () => {
  it("leaves no English in the steps and the dialog", async () => {
    const { api } = githubApi({}, () =>
      checked({ expiresAt: null, previous: { id: 9001, login: "old-bot", avatar: "" } }),
    );
    const { user } = renderApp(api, { path: "/m/github/setup", sections: [section] });
    await user.type(
      await screen.findByRole("textbox", { name: pseudo("Repository {n}", { n: 1 }) }),
      "example/app",
    );
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByLabelText(pseudo("Token")));
    await user.paste(token);
    await user.click(screen.getByRole("button", { name: pseudo("Check") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it.each(["running", "late", "revoked", "not_revoked", "unreadable"] as const)(
    "leaves no English on a connected account (%s)",
    async (state) => {
      vi.useFakeTimers({ toFake: ["Date"], now });
      const { api } = githubApi({
        [`${base}/account`]: account({
          state: "unreadable",
          revocation: { login: "old-bot", state },
          targets: [
            target({ role: "admin", writes: true, unsearched: "not indexed" }),
            target({
              id: 12,
              name: "example/docs",
              role: "none",
              labels: false,
              problem: "Archived. Unarchive it.",
            }),
          ],
        }),
        [`${base}/forms`]: {
          ...forms(form({ problem: "Unknown field type: slider" })),
          failed: [{ target: "example/docs", problem: "Access refused" }],
        },
        [settingsGroups]: { groups: [filingGroup(["example/app/gone.yml"])] },
      });
      const { user } = renderApp(api, { path: "/m/github/setup", sections: [section] });
      await screen.findByText(pseudo("Missing"));
      expectNoEnglish(renderedTexts(), values);
      await user.click(screen.getByRole("button", { name: pseudo("Disconnect") }));
      await screen.findByRole("alertdialog");
      expectNoEnglish(renderedTexts(), values);
    },
  );

  it("leaves no English for a viewer who can't connect", async () => {
    const { api } = githubApi({}, undefined, ["settings.view"]);
    renderApp(api, { path: "/m/github/setup", sections: [section] });
    await screen.findByText(pseudo("No forms"));
    expectNoEnglish(renderedTexts(), values);
  });
});

describe("GitHub fixes in en-XA", () => {
  it("leaves no English in the table, its states and its filter", async () => {
    vi.useFakeTimers({ toFake: ["Date"], now });
    const channel = fix().channels[0];
    const results = ["", "sent", "trial", "gone", "locked", "no_permission", "failed", "expired"];
    const { api } = githubApi({
      [`${base}/fixes`]: {
        items: [
          fix({
            channels: results.map((result, i) => ({
              ...channel,
              id: String(100 + i),
              result,
            })) as never,
            total: 12,
          }),
          ...(["waiting", "removed", "by_hand", "several", "withdrawn"] as const).map((status, i) =>
            fix({ id: 10 + i, status }),
          ),
        ],
        next: "",
      },
    });
    const { user } = renderApp(api, { path: "/m/github/fixes", sections: [section] });
    await screen.findByText(pseudo("{count} more", { count: 4 }));
    await user.click(screen.getByRole("button", { name: pseudo("Filters") }));
    expectNoEnglish(renderedTexts(), values);
  });
});
