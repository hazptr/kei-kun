import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Account } from "@/api/gen/filing";
import { sections } from "@/app/sections";
import { apiError, deferred, dropFocus, refusal, renderApp } from "@/test/app";
import {
  account,
  base,
  bot,
  checked,
  filingGroup,
  form,
  forms,
  githubApi,
  none,
  settingsGroups,
  target,
  token,
} from "./fixtures";
import { accountKey } from "./model";

function render(api: ReturnType<typeof githubApi>["api"], path = "/m/github/filing") {
  return renderApp(api, { path, sections });
}

const field = (name: string) => screen.findByRole("textbox", { name });
const button = (name: string | RegExp) => screen.findByRole("button", { name });

describe("connecting an account", () => {
  it("goes from nothing to a connected account", async () => {
    const { api, sent } = githubApi({}, (s) =>
      s.path === `${base}/account/check` ? checked() : account(),
    );
    const { user, queryClient } = render(api, "/m/github/filing");
    await user.type(await field("Repository 1"), "https://github.com/example/app");
    // The links name the owner and the repository once they are known.
    const href = (name: RegExp) => screen.getByRole("link", { name }).getAttribute("href");
    expect(href(/^People/)).toBe("https://github.com/orgs/example/people");
    expect(href(/^Invitation/)).toBe("https://github.com/orgs/example/invitation");
    await screen.findByText("Signed in as the bot's account, accept the invitation");
    expect(href(/^Access to/)).toBe("https://github.com/example/app/settings/access");
    expect(href(/^Create token/)).toContain("target_name=example&issues=write&expires_in=366");
    expect(href(/^Pending requests/)).toBe(
      "https://github.com/organizations/example/settings/personal-access-token-requests",
    );
    const check = await button("Check");
    expect(check.hasAttribute("disabled")).toBe(true);
    const input = screen.getByLabelText("Token");
    expect(input.getAttribute("type")).toBe("password");
    await user.type(input, token);
    await user.click(check);
    const dialog = await screen.findByRole("alertdialog", {
      name: "File issues as @project-bot?",
    });
    const text = dialog.textContent;
    expect(text).toContain("9001");
    expect(text).toContain("example/app");
    expect(text).toContain("Role: Triage");
    expect(text).toContain("Can open issues");
    expect(text).toContain("PermissionsNot readable");
    expect(text).not.toContain("Previous account");
    // Check was disabled while it ran; the dialog still leads back to it.
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement).toBe(check));
    await user.click(check);
    const again = await screen.findByRole("alertdialog");
    await user.click(within(again).getByRole("button", { name: "Connect" }));
    await screen.findByRole("button", { name: "Replace token" });
    // The form went with the dialog.
    await waitFor(() => expect(document.activeElement?.tagName).toBe("H1"));
    expect(sent).toEqual([
      { method: "POST", path: `${base}/account/check`, body: { targets: ["example/app"], token } },
      { method: "POST", path: `${base}/account/check`, body: { targets: ["example/app"], token } },
      {
        method: "POST",
        path: `${base}/account`,
        body: { targets: ["example/app"], token, accountId: bot.id },
      },
    ]);
    // Neither the page nor the query cache holds the token any more.
    expect(document.body.innerHTML).not.toContain(token);
    const cached = JSON.stringify([
      queryClient
        .getQueryCache()
        .getAll()
        .map((q) => q.state),
      queryClient
        .getMutationCache()
        .getAll()
        .map((m) => m.state),
    ]);
    expect(cached).not.toContain(token);
  });

  it("keeps what was typed when someone else connects one meanwhile", async () => {
    const { api } = githubApi({}, () => null);
    const { user, queryClient } = render(api);
    const typed = await field("Repository 1");
    const show = (a: Account) => act(() => queryClient.setQueryData(accountKey, a));
    show(account());
    await screen.findByRole("button", { name: "Replace token" });
    show(none);
    await user.type(await field("Repository 1"), "example/app");
    await user.type(screen.getByLabelText("Token"), token);
    const input = screen.getByLabelText<HTMLInputElement>("Token");
    show(account());
    await screen.findByText("Connected", { selector: "h2 ~ *" });
    expect(typed.isConnected).toBe(false);
    expect(screen.getByLabelText("Token")).toBe(input);
    expect(input.value).toBe(token);
    expect(document.activeElement).toBe(input);
    await user.click(await button("Cancel"));
    await screen.findByRole("button", { name: "Replace token" });
  });

  it("shows each refusal where it is to be changed", async () => {
    const answers = [
      refusal(["token", "Paste a token."], ["targets.1", "Listed twice."]),
      checked(
        {},
        { ...target(), opens: "yes" },
        {
          ...target({ id: 12, name: "example/old", problem: "Archived. Unarchive it." }),
          opens: "unknown",
        },
      ),
      apiError(503, "github_unavailable", "GitHub isn't answering. Try again."),
    ];
    const { api } = githubApi({}, () => answers.shift());
    const { user } = render(api);
    await user.type(await field("Repository 1"), "example/app");
    await user.click(await button("Add repository"));
    await user.click(await button("Add repository"));
    await user.type(await field("Repository 3"), "example/old");
    await user.type(screen.getByLabelText("Token"), token);
    await user.click(await button("Check"));
    await screen.findByText("Paste a token.");
    const third = await field("Repository 3");
    expect(third.getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByLabelText("Token").getAttribute("aria-invalid")).toBe("true");
    await waitFor(() => expect(document.activeElement).toBe(third));
    await user.click(await button("Check"));
    await screen.findByText("Archived. Unarchive it.");
    expect(screen.queryByText("Paste a token.")).toBeNull();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    await user.type(third, "x"); // the refusal goes with an edit
    expect(screen.queryByText("Archived. Unarchive it.")).toBeNull();
    await user.click(await button("Check"));
    await screen.findByText("GitHub isn't answering. Try again.");
  });

  it("replaces the token of another account with both shown, and stops when it changed", async () => {
    const answer = deferred<Error>();
    const { api } = githubApi({ [`${base}/account`]: account({ state: "rejected" }) }, () =>
      checked({
        identity: { id: 9002, login: "new-bot", avatar: "" },
        previous: bot,
        expiresAt: null,
      }),
    );
    const { user } = render({
      ...api,
      send: (method, path, body) =>
        path.endsWith("/check")
          ? api.send(method, path, body)
          : answer.promise.then((e) => Promise.reject(e)),
    });
    await screen.findByText("Token rejected");
    await screen.findByText("Replace the token.");
    await user.click(await button("Replace token"));
    expect((await field("Repository 1")).getAttribute("value")).toBe("example/app");
    await user.type(screen.getByLabelText("Token"), token);
    await user.click(await button("Check"));
    const dialog = await screen.findByRole("alertdialog", { name: "File issues as @new-bot?" });
    expect(dialog.textContent).toContain("Previous account@project-bot (9001)");
    expect(dialog.textContent).toContain("Not reported");
    const connect = within(dialog).getByRole("button", { name: "Connect" });
    await user.click(connect);
    await waitFor(() => expect(connect.matches(":disabled")).toBe(true));
    dropFocus();
    answer.resolve(
      apiError(409, "account_changed", "The token belongs to @third. Check it again."),
    );
    await within(dialog).findByText("The token belongs to @third. Check it again.");
    await waitFor(() => expect(document.activeElement).toBe(connect));
  });

  it("changes the repositories with the stored token", async () => {
    const { api, sent } = githubApi({ [`${base}/account`]: account() }, (s) =>
      s.path.endsWith("/check") ? checked() : account(),
    );
    const { user } = render(api);
    await user.click(await button("Change repositories"));
    expect(screen.queryByLabelText("Token")).toBeNull();
    await user.click(await button("Check"));
    await user.click(await button("Save"));
    await button("Change repositories");
    expect(sent.map((s) => s.body)).toEqual([
      { targets: ["example/app"] },
      { targets: ["example/app"], accountId: bot.id },
    ]);
  });

  it("offers no change without github.connect", async () => {
    render(githubApi({}, undefined, ["settings.view"]).api);
    await screen.findByText("Needs the permission Connect GitHub account.");
    expect(screen.queryByRole("button", { name: "Check" })).toBeNull();
  });
});

describe("a connected account", () => {
  it("shows what is wrong with a repository and what the role lacks", async () => {
    const { api } = githubApi({
      [`${base}/account`]: account({
        targets: [
          target({ role: "write", writes: true }),
          target({ id: 12, name: "example/docs", role: "read", labels: false }),
          target({ id: 13, name: "example/old", problem: "Archived. Unarchive it." }),
        ],
        revocation: { login: "old-bot", state: "not_revoked" },
      }),
    });
    render(api);
    const row = async (name: string) =>
      (await screen.findByRole("link", { name: new RegExp(`^${name}`) })).closest("li")
        ?.textContent;
    expect(await row("example/app")).toContain("Role: WriteWrite access");
    expect(await row("example/docs")).toContain("Labels: not set by GitHub");
    expect(await row("example/old")).toContain("Archived. Unarchive it.");
    await screen.findByText("Previous token of @old-bot: not revoked. Delete it on GitHub.");
    expect(screen.getByRole("link", { name: /^Tokens/ }).getAttribute("href")).toBe(
      "https://github.com/settings/personal-access-tokens",
    );
  });

  it("keeps a token that may still work until it is dismissed", async () => {
    const unreadable = account({ revocation: { login: "old-bot", state: "unreadable" } });
    const { api, sent } = githubApi({ [`${base}/account`]: unreadable }, () => account());
    const { user } = render(api);
    const text =
      "Previous token of @old-bot: unreadable. Delete it on GitHub if it is another one.";
    await screen.findByText(text);
    await user.click(await button("Dismiss"));
    await waitFor(() => expect(screen.queryByText(text)).toBeNull());
    expect(sent.map((s) => s.path)).toEqual([`${base}/account/revocation/dismiss`]);
  });

  it.each([
    ["while it runs", "late", undefined],
    ["without github.connect", "not_revoked", ["settings.view"]],
  ] as const)("offers no dismissing %s", async (_, state, caps) => {
    const a = account({ revocation: { login: "old-bot", state } });
    render(githubApi({ [`${base}/account`]: a }, undefined, caps).api);
    await screen.findByText(/^Previous token of @old-bot: not revoked/);
    expect(screen.queryByRole("button", { name: "Dismiss" })).toBeNull();
  });

  it("tests, and reads the account and the forms again", async () => {
    const { api, calls, sent } = githubApi({ [`${base}/account`]: account() }, () =>
      checked({}, { ...target({ problem: "Can't open issues." }), opens: "no" }),
    );
    const { user } = render(api);
    await user.click(await button("Test"));
    await screen.findByText("Test failed");
    await screen.findByText("Can't open issues");
    expect(sent.map((s) => s.path)).toEqual([`${base}/account/test`]);
    await waitFor(() => {
      expect(calls.filter((c) => c === `${base}/account`)).toHaveLength(2);
      expect(calls.filter((c) => c === `${base}/forms`)).toHaveLength(2);
    });
  });

  it("disconnects, revoking the token unless the box is cleared", async () => {
    const { api, sent } = githubApi({ [`${base}/account`]: account() }, () => none);
    const { user } = render(api);
    await user.click(await button("Disconnect"));
    await screen.findByRole("alertdialog", { name: "Disconnect @project-bot?" });
    await user.keyboard("{Escape}");
    const opener = await button("Disconnect");
    await waitFor(() => expect(document.activeElement).toBe(opener));
    await user.click(opener);
    const dialog = await screen.findByRole("alertdialog", { name: "Disconnect @project-bot?" });
    const box = within(dialog).getByRole("checkbox", { name: "Revoke token" });
    expect(box.getAttribute("aria-checked")).toBe("true");
    await user.click(box);
    await user.click(within(dialog).getByRole("button", { name: "Disconnect" }));
    await screen.findByText("Not connected");
    expect(sent.map((s) => s.body)).toEqual([{ revoke: false }]);
    await waitFor(() => expect(document.activeElement?.tagName).toBe("H1"));
  });

  it("stays open when the disconnection is refused, the box as it was, and gives the focus back", async () => {
    const answer = deferred<Error>();
    const { api } = githubApi({ [`${base}/account`]: account() }, () => none);
    const { user } = render({ ...api, send: () => answer.promise.then((e) => Promise.reject(e)) });
    await user.click(await button("Disconnect"));
    const dialog = await screen.findByRole("alertdialog", { name: "Disconnect @project-bot?" });
    const box = within(dialog).getByRole("checkbox", { name: "Revoke token" });
    await user.click(box);
    const send = within(dialog).getByRole("button", { name: "Disconnect" });
    await user.click(send);
    await waitFor(() => expect(send.matches(":disabled")).toBe(true));
    dropFocus();
    answer.resolve(apiError(503, "github_unavailable", "GitHub isn't answering. Try again."));
    await within(dialog).findByText("GitHub isn't answering. Try again.");
    expect(box.getAttribute("aria-checked")).toBe("false");
    await waitFor(() => expect(document.activeElement).toBe(send));
  });
});

describe("forms", () => {
  const gets = {
    [`${base}/account`]: account(),
    [`${base}/forms`]: forms(
      form(),
      form({ file: "odd.yml", name: "", problem: "Unknown field type: slider" }),
    ),
    [settingsGroups]: { groups: [filingGroup(["example/app/gone.yml"])] },
  };

  it("switches a form on, saved at once on the version shown", async () => {
    const { api, sent } = githubApi(gets, () =>
      filingGroup(["example/app/gone.yml", "example/app/bug.yml"], { version: 5 }),
    );
    const { user } = render(api);
    const bug = await screen.findByRole("switch", { name: "Offer Bug report" });
    const odd = screen.getByRole("switch", { name: "Offer example/app/odd.yml" });
    expect(odd.hasAttribute("disabled")).toBe(true);
    await screen.findByText("Unknown field type: slider");
    // One switched on that is gone can only be switched off.
    const gone = screen.getByRole("switch", { name: "Offer example/app/gone.yml" });
    expect(gone.getAttribute("aria-checked")).toBe("true");
    await screen.findByText("Missing");
    await user.click(bug);
    await waitFor(() => expect(bug.hasAttribute("disabled")).toBe(false));
    expect(bug.getAttribute("aria-checked")).toBe("true");
    await user.click(gone);
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent.map((s) => s.body)).toEqual([
      {
        baseVersion: 4,
        values: {
          forms: [
            { form: "example/app/gone.yml", closed_within: "0" },
            { form: "example/app/bug.yml" },
          ],
        },
        reset: [],
      },
      {
        baseVersion: 5,
        values: { forms: [{ form: "example/app/bug.yml", closed_within: "0" }] },
        reset: [],
      },
    ]);
  });

  it("saves how far back closed duplicates go, for the forms that are on", async () => {
    const bug = { form: "example/app/bug.yml", closed_within: "30d" };
    const idea = { form: "example/app/idea.yml", closed_within: "0" };
    const answers = [
      refusal(["forms.2.closed_within", "At most 365d."]),
      filingGroup([bug, { ...idea, closed_within: "1w" }], { version: 5 }),
      filingGroup([{ ...idea, closed_within: "1w" }], { version: 6 }),
    ];
    const { api, sent } = githubApi(
      {
        ...gets,
        [`${base}/forms`]: forms(
          form(),
          form({ file: "idea.yml", name: "Idea" }),
          form({ file: "off.yml", name: "Off" }),
        ),
        [settingsGroups]: { groups: [filingGroup([bug, idea])] },
      },
      () => answers.shift(),
    );
    const { user } = render(api);
    const field = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Closed duplicates: Idea",
    });
    expect(field.value).toBe("0");
    expect(screen.queryByRole("textbox", { name: "Closed duplicates: Off" })).toBeNull();
    await user.clear(field);
    await user.type(field, "400{Enter}");
    await screen.findByText("At most 365d.");
    expect(field.value).toBe("400");
    // Neither Enter nor leaving the field sends the refused value again.
    await user.keyboard("{Enter}");
    await user.tab();
    expect(sent).toHaveLength(1);
    await screen.findByText("At most 365d.");
    // A switch flipped right after typing saves both, the second on top of the first.
    await user.clear(field);
    await user.type(field, "7");
    await user.click(screen.getByRole("switch", { name: "Offer Bug report" }));
    await waitFor(() => expect(sent).toHaveLength(3));
    await waitFor(() => expect(field.value).toBe("1w"));
    expect(screen.queryByText("At most 365d.")).toBeNull();
    const within = (closed: string) => ({ ...idea, closed_within: closed });
    expect(sent.map((s) => s.body)).toEqual([
      { baseVersion: 4, values: { forms: [bug, within("400d")] }, reset: [] },
      { baseVersion: 4, values: { forms: [bug, within("7d")] }, reset: [] },
      { baseVersion: 5, values: { forms: [within("1w")] }, reset: [] },
    ]);
    // Leaving it as it is saves nothing.
    await user.click(field);
    await user.tab();
    expect(sent).toHaveLength(3);
  });

  it("shows what is stored after a conflict over closed duplicates", async () => {
    const stored = (within: string, version: number) =>
      filingGroup([{ form: "example/app/bug.yml", closed_within: within }], { version });
    let now = stored("0", 4);
    const { api, sent } = githubApi(gets, () => {
      now = stored("30d", 5);
      return apiError(409, "conflict", "Changed elsewhere.");
    });
    const { user } = render({
      ...api,
      get: <T,>(path: string, signal?: AbortSignal) =>
        path === settingsGroups
          ? Promise.resolve({ groups: [now] } as T)
          : api.get<T>(path, signal),
    });
    const field = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Closed duplicates: Bug report",
    });
    await user.clear(field);
    await user.type(field, "90{Enter}");
    await waitFor(() => expect(field.value).toBe("30d"));
    await screen.findByText("Changed elsewhere.");
    await user.tab();
    expect(sent).toHaveLength(1);
  });

  it("tries a failed save of closed duplicates again on Enter only", async () => {
    const { api, sent } = githubApi(
      { ...gets, [settingsGroups]: { groups: [filingGroup(["example/app/bug.yml"])] } },
      () => apiError(503, "unavailable", "Try again."),
    );
    const { user } = render(api);
    const field = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Closed duplicates: Bug report",
    });
    await user.clear(field);
    await user.type(field, "90{Enter}");
    await screen.findByText("Try again.");
    await user.tab();
    expect(sent).toHaveLength(1);
    expect(field.value).toBe("90");
    await user.type(field, "{Enter}");
    await waitFor(() => expect(sent).toHaveLength(2));
  });

  it("switches the extension search of a form that has the field", async () => {
    const bug = { form: "example/app/bug.yml", closed_within: "30d", extension_search: false };
    const idea = { form: "example/app/idea.yml", closed_within: "0", extension_search: false };
    const on = { ...bug, extension_search: true };
    const stored = { groups: [filingGroup([bug, idea])] };
    const { api, sent } = githubApi(
      {
        ...gets,
        [`${base}/forms`]: forms(
          form({ extension: true }),
          form({ file: "idea.yml", name: "Idea" }),
        ),
        [settingsGroups]: stored,
      },
      ({ body }) => {
        if ((body as { baseVersion: number }).baseVersion === 5) {
          return apiError(503, "unavailable", "Later.");
        }
        stored.groups = [filingGroup([on, idea], { version: 5 })];
        return stored.groups[0];
      },
    );
    const { user } = render(api);
    const search = await screen.findByRole("switch", { name: "Extension search: Bug report" });
    expect(screen.queryByRole("switch", { name: "Extension search: Idea" })).toBeNull();
    await user.click(search);
    await waitFor(() => expect(search.getAttribute("aria-checked")).toBe("true"));
    await user.click(search);
    await screen.findByText("Later.");
    expect(search.getAttribute("aria-checked")).toBe("true");
    expect(sent.map((s) => s.body)).toEqual([
      { baseVersion: 4, values: { forms: [on, idea] }, reset: [] },
      { baseVersion: 5, values: { forms: [bug, idea] }, reset: [] },
    ]);
  });

  it("shows a refused switch as stored, with the reason", async () => {
    const { api, calls } = githubApi(gets, () => apiError(409, "conflict", "Changed elsewhere."));
    const { user } = render(api);
    const bug = await screen.findByRole("switch", { name: "Offer Bug report" });
    await user.click(bug);
    await screen.findByText("Changed elsewhere.");
    await waitFor(() => expect(calls.filter((c) => c === settingsGroups)).toHaveLength(2));
    expect(bug.getAttribute("aria-checked")).toBe("false");
  });

  it("says which repository's forms couldn't be read", async () => {
    const unread = {
      items: [],
      readAt: null,
      failed: [{ target: "example/app", problem: "Access refused" }],
    };
    render(githubApi({ ...gets, [`${base}/forms`]: unread }).api);
    await screen.findByText("example/app: forms not read. Access refused");
    expect(screen.queryByText("Reading forms")).toBeNull();
    // Nor is one that is switched on called gone.
    await screen.findByRole("switch", { name: "Offer example/app/gone.yml" });
    expect(screen.queryByText("Missing")).toBeNull();
  });

  it("refreshes", async () => {
    const { api, sent } = githubApi(gets, () => forms(form({ file: "new.yml", name: "New one" })));
    const { user } = render(api);
    await user.click(await button("Refresh"));
    await screen.findByText("New one");
    expect(sent.map((s) => s.path)).toEqual([`${base}/forms/refresh`]);
  });

  it("can't be changed without settings.filing", async () => {
    render(githubApi(gets, undefined, ["settings.view"]).api);
    const bug = await screen.findByRole("switch", { name: "Offer Bug report" });
    expect(bug.hasAttribute("disabled")).toBe(true);
    const gone = screen.getByRole("textbox", { name: "Closed duplicates: example/app/gone.yml" });
    expect(gone.hasAttribute("disabled")).toBe(true);
    expect(screen.queryByRole("button", { name: "Refresh" })).toBeNull();
  });
});

describe("who may file and the limits", () => {
  const gets = { [`${base}/account`]: account(), [`${base}/forms`]: forms(form()) };

  it("saves them on the Filing tab, without the forms' field", async () => {
    const { api, sent } = githubApi(gets, () => filingGroup([], { version: 5 }));
    const { user } = render(api);
    const settings = await screen.findByRole("form", { name: "Issue filing" });
    within(settings).getByRole("heading", { name: "Limits" });
    within(settings).getByText("No filing limits for");
    // The card above has the forms.
    expect(within(settings).queryByRole("heading", { name: "Forms" })).toBeNull();
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    const daily = within(settings).getByRole("textbox", { name: /^Daily limit per member/ });
    await user.clear(daily);
    await user.type(daily, "8");
    await user.click(within(settings).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toEqual({ baseVersion: 4, values: { member_daily: 8 }, reset: [] });
  });

  it("keeps an edit when a form is switched meanwhile", async () => {
    const { api, sent } = githubApi(gets, () =>
      filingGroup(["example/app/bug.yml"], { version: 5 }),
    );
    const { user } = render(api);
    const settings = await screen.findByRole("form", { name: "Issue filing" });
    const daily = within(settings).getByRole("textbox", { name: /^Daily limit per member/ });
    await user.clear(daily);
    await user.type(daily, "8");
    await user.click(await screen.findByRole("switch", { name: "Offer Bug report" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect((daily as HTMLInputElement).value).toBe("8");
    await user.click(await within(settings).findByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent[1]?.body).toEqual({ baseVersion: 5, values: { member_daily: 8 }, reset: [] });
  });

  it("says where duplicates can't be searched", async () => {
    const unsearched = target({ unsearched: "not indexed" });
    render(githubApi({ ...gets, [`${base}/account`]: account({ targets: [unsearched] }) }).api);
    await screen.findByText("Duplicate search: off, not indexed");
  });
});
