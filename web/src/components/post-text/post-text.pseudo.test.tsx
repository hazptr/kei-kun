import { QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { ApiContext } from "@/app/api";
import { createQueryClient } from "@/app/query";
import { apiError, fakeApi } from "@/test/app";
import { expectNoEnglish, pseudo } from "@/test/pseudo";
import { PostText } from "./post-text";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

it("leaves no English around a text field", async () => {
  window.localStorage.setItem("kei-kun-emoji-recent", '["👍"]');
  const user = userEvent.setup();
  const api = fakeApi({
    get: () => Promise.reject(apiError(503, "discord_unavailable")),
  });
  render(
    <ApiContext value={api}>
      <QueryClientProvider client={createQueryClient({ retry: false })}>
        <PostText id="f" value="" onChange={() => undefined} offers={{ emoji: "all" }} />
      </QueryClientProvider>
    </ApiContext>,
  );
  await user.click(screen.getByRole("button", { name: pseudo("Emoji") }));
  await screen.findByText(pseudo("Server emoji unavailable"));
  const headings = (await screen.findAllByRole("group")).map((g) => {
    const by = document.getElementById(g.getAttribute("aria-labelledby") ?? "");
    return by?.textContent ?? "";
  });
  expect(headings).toHaveLength(9);
  expectNoEnglish(headings);
  screen.getByRole("dialog", { name: pseudo("Emoji") });
  const search = screen.getByRole<HTMLInputElement>("combobox", { name: pseudo("Search emoji") });
  expectNoEnglish([search.placeholder]);
  await user.type(search, "nothing like it");
  screen.getByText(pseudo("No matches"));
});
