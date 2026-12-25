import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { type Cards, MaxCardImage } from "@/api/gen/levels";
import { ApiError } from "@/app/api";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { cards, levelsSection } from "./fixtures";
import { accentOf, cardImagePath, cardsPath } from "./model";
import { section } from "./routes";

interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** The page over a fake API: GET answers `start`, every send `answer`, recorded. */
function render(
  answer: (s: Sent) => unknown = () => cards(),
  { start = cards(), caps = ["levels.cards"], path = "/m/levels/cards" } = {},
) {
  const sent: Sent[] = [];
  const api = fakeApi({
    me: () => {
      const m = me({ sections: [levelsSection] });
      return Promise.resolve({ ...m, caps: [...m.caps, ...caps] });
    },
    get: <T,>() => Promise.resolve(start as T),
    send: <T,>(method: string, p: string, body?: unknown) => {
      const s = { method, path: p, body };
      sent.push(s);
      const v = answer(s);
      return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
    },
  });
  return { sent, ...renderApp(api, { path, sections: [section] }) };
}

/** The look the preview named alt is drawn in. */
function drawn(alt: string): Record<string, string> {
  const src = screen.getByRole("img", { name: alt }).getAttribute("src") ?? "";
  expect(src.startsWith("/api/m/levels/cards/preview?")).toBe(true);
  return Object.fromEntries(new URL(src, "http://x").searchParams);
}

const saveButton = () => screen.getByRole<HTMLButtonElement>("button", { name: "Save" });

describe("level cards page", () => {
  it("shows the look and both previews, Save waiting for a change", async () => {
    render();
    const accent = await screen.findByLabelText<HTMLInputElement>("Accent color");
    expect(accent.value).toBe("#6d7cff");
    expect(screen.getByText("Members can pick their own.")).toBeTruthy();
    expect(screen.getByRole("radio", { name: "Glow" }).getAttribute("aria-checked")).toBe("true");
    expect(drawn("Rank card preview")).toEqual({
      card: "rank",
      accent: "#6d7cff",
      background: "glow",
      rev: "0",
    });
    expect(drawn("Leaderboard preview")).toMatchObject({ card: "leaderboard" });
    expect(saveButton().disabled).toBe(true);
    expect(screen.getByRole<HTMLButtonElement>("radio", { name: "Image" }).disabled).toBe(true);
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
  });

  it("draws the edited look before it is saved, then saves it", async () => {
    const saved = cards({ accent: "#ff8800", background: "waves" });
    const { user, sent } = render(() => saved);
    const accent = await screen.findByLabelText("Accent color");
    await user.clear(accent);
    await user.type(accent, "FF88");
    expect(accent.getAttribute("aria-invalid")).toBe("true");
    expect(saveButton().disabled).toBe(true);
    await user.type(accent, "00");
    await user.click(screen.getByRole("radio", { name: "Waves" }));
    await waitFor(() =>
      expect(drawn("Leaderboard preview")).toMatchObject({
        accent: "#ff8800",
        background: "waves",
      }),
    );
    expect(sent).toEqual([]);
    await user.click(saveButton());
    expect(sent).toEqual([
      {
        method: "POST",
        path: cardsPath,
        body: { baseVersion: 0, accent: "#ff8800", background: "waves" },
      },
    ]);
    await waitFor(() => expect(saveButton().disabled).toBe(true));
  });

  it("keeps a colour typed while a save is under way", async () => {
    let finish = (_: Cards) => {};
    const saving = new Promise<Cards>((resolve) => {
      finish = resolve;
    });
    const { user, sent } = render(() => saving);
    const accent = await screen.findByLabelText<HTMLInputElement>("Accent color");
    fireEvent.change(accent, { target: { value: "#FF8800" } });
    await user.click(screen.getByRole("radio", { name: "Waves" }));
    await user.click(saveButton());
    fireEvent.change(accent, { target: { value: "#00ff88" } });
    await act(async () => finish(cards({ accent: "#ff8800", background: "waves", version: 1 })));
    expect(accent.value).toBe("#00ff88");
    await waitFor(() => expect(saveButton().disabled).toBe(false));
    await user.click(saveButton());
    expect(sent[1]?.body).toEqual({ baseVersion: 1, accent: "#00ff88", background: "waves" });
  });

  it("asks before an edited look is left: a refused save stays, a saved one goes", async () => {
    const answers: unknown[] = [
      apiError(503, "unavailable", "Try again shortly."),
      cards({ accent: "#ff8800", version: 1 }),
    ];
    const { user, router, sent } = render(() => answers.shift());
    const accent = await screen.findByLabelText("Accent color");
    fireEvent.change(accent, { target: { value: "#FF8800" } });
    const leave = async () => {
      await act(() => router.navigate("/elsewhere"));
      const dialog = await screen.findByRole("alertdialog", { name: "Unsaved changes" });
      await user.click(within(dialog).getByRole("button", { name: "Save" }));
    };
    await leave();
    await screen.findByText("Try again shortly.");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(saveButton()));
    expect(router.state.location.pathname).toBe("/m/levels/cards");
    await leave();
    await waitFor(() => expect(router.state.location.pathname).toBe("/elsewhere"));
    expect(sent).toHaveLength(2);
  });

  it("offers the look somebody else saved meanwhile, the edits here kept over it", async () => {
    const theirs = cards({ accent: "#112233", background: "rings", version: 4 });
    const answers = [
      new ApiError(409, {
        code: "conflict",
        message: "Level cards changed since you opened them.",
        fields: [],
        data: theirs,
      }),
      cards({ accent: "#112233", background: "waves", version: 5 }),
    ];
    const { user, sent } = render(() => answers.shift(), { start: cards({ version: 3 }) });
    await user.click(await screen.findByRole("radio", { name: "Waves" }));
    await user.click(saveButton());
    const notice = within(await screen.findByRole("alert"));
    expect(notice.getByText("Changed elsewhere")).toBeDefined();
    expect(notice.getByText("Rings")).toBeDefined();
    expect(saveButton().disabled).toBe(true);
    await user.click(screen.getByRole("button", { name: "Reload" }));
    expect(screen.getByLabelText<HTMLInputElement>("Accent color").value).toBe("#112233");
    await user.click(saveButton());
    expect(sent.map((s) => s.body)).toEqual([
      { baseVersion: 3, accent: "#6d7cff", background: "waves" },
      { baseVersion: 4, accent: "#112233", background: "waves" },
    ]);
    await waitFor(() => expect(saveButton().disabled).toBe(true));
  });

  it("uploads an image and picks it, unsaved; removes it after asking", async () => {
    const answers: Record<string, Cards> = {
      POST: cards({ hasImage: true, imageRev: 1 }),
      DELETE: cards({ imageRev: 2 }),
    };
    const { user, sent } = render((s) => answers[s.method]);
    const file = new File(["x"], "bg.png", { type: "image/png" });
    await user.upload(await screen.findByLabelText("Background file"), file);
    await waitFor(() =>
      expect(drawn("Rank card preview")).toMatchObject({ background: "custom", rev: "1" }),
    );
    const [sending] = sent;
    expect(sending?.path).toBe(cardImagePath);
    const body = sending?.body;
    expect(body instanceof FormData && body.get("file") instanceof File).toBe(true);
    expect(saveButton().disabled).toBe(false);

    await user.click(screen.getByRole("button", { name: "Remove" }));
    const dialog = within(await screen.findByRole("alertdialog"));
    await user.click(dialog.getByRole("button", { name: "Remove" }));
    await waitFor(() =>
      expect(drawn("Rank card preview")).toMatchObject({ background: "glow", rev: "2" }),
    );
    expect(sent[1]).toMatchObject({ method: "DELETE", path: cardImagePath });
  });

  it("refuses a file too large without sending it, and shows the server's refusal", async () => {
    const refusal = new ApiError(422, {
      code: "validation",
      message: "PNG or JPEG only.",
      fields: [],
    });
    const { user, sent } = render(() => refusal);
    const input = await screen.findByLabelText("Background file");
    const large = new File(["x"], "bg.png", { type: "image/png" });
    Object.defineProperty(large, "size", { value: MaxCardImage + 1 });
    await user.upload(input, large);
    expect((await screen.findByRole("alert")).textContent).toBe("File over 4 MiB");
    expect(sent).toEqual([]);
    await user.upload(input, new File(["x"], "bg.png", { type: "image/png" }));
    expect((await screen.findByRole("alert")).textContent).toBe("PNG or JPEG only.");
  });

  it("says when a preview can't be drawn, until the look changes", async () => {
    const { user } = render();
    const img = await screen.findByRole("img", { name: "Rank card preview" });
    act(() => {
      fireEvent.error(img);
    });
    expect(screen.getByRole("alert").textContent).toBe("No preview");
    await user.click(screen.getByRole("radio", { name: "Plain" }));
    expect(await screen.findByRole("img", { name: "Rank card preview" })).toBeDefined();
  });

  it("lists no Cards without levels.cards", async () => {
    render(undefined, { caps: ["levels.import"], path: "/m/levels/import" });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByRole("link", { name: "Cards", hidden: true })).toBeNull();
  });
});

describe("accentOf", () => {
  it.each([
    ["#A0b1C2", "#a0b1c2"],
    [" a0b1c2 ", "#a0b1c2"],
    ["#fff", undefined],
    ["#a0b1cg", undefined],
    ["", undefined],
  ])("reads %j as %j", (s, want) => {
    expect(accentOf(s)).toBe(want);
  });
});
