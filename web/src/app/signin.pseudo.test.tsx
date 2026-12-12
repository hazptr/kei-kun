import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import type { Setup } from "@/api/gen/dashboard";
import { apiError, brand, fakeApi, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";

vi.mock("./strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const signedOut = () => Promise.reject(apiError(401, "unauthenticated"));
const invite = "https://discord.com/oauth2/authorize?client_id=1&scope=bot";
const name = "Helper Bot";

describe("signed-out screens in en-XA", () => {
  it.each<[string, Setup, string]>([
    [
      "connecting",
      { known: false, bound: false, publicBot: false, inServer: false },
      "Bot connecting",
    ],
    ["public", { known: true, bound: false, publicBot: true, inServer: false }, "Public Bot on"],
    [
      "not added",
      { known: true, bound: false, publicBot: false, inServer: false, inviteUrl: invite },
      "Bot not added",
    ],
    [
      "not in the server",
      { known: true, bound: true, publicBot: false, inServer: false, inviteUrl: invite },
      "Bot not in the server",
    ],
    ["sign-in", { known: true, bound: true, publicBot: false, inServer: true }, "Sign in"],
  ])("%s leaves no English", async (_, setup, heading) => {
    renderApp(
      fakeApi({
        me: signedOut,
        setup: () => Promise.resolve(setup),
        brand: () => Promise.resolve(brand({ name })),
      }),
    );
    await screen.findByRole("heading", { name: pseudo(heading) });
    await screen.findByRole("heading", { name });
    // The bot's name is Discord's data, and its avatar's initial.
    expectNoEnglish(renderedTexts(), [name, name.charAt(0)]);
  });
});
