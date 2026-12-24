import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { apiError, brand, fakeApi, renderApp } from "@/test/app";

const signedOut = { me: () => Promise.reject(apiError(401, "unauthenticated")) };
const link = () => screen.queryByRole("link", { name: /Privacy policy/ });

describe("the privacy page's link", () => {
  it.each([
    ["on the sign-in page", signedOut, () => screen.findByRole("link", { name: /Sign in/ })],
    ["in the dashboard", {}, () => screen.findByRole("button", { name: "Sign out" })],
  ])("is %s while there is a page", async (_, over, ready) => {
    const { unmount } = renderApp(
      fakeApi({ ...over, brand: () => Promise.resolve(brand({ privacy: true })) }),
    );
    await ready();
    expect((await screen.findByRole("link", { name: /Privacy policy/ })).getAttribute("href")).toBe(
      "/privacy",
    );
    unmount();
    window.localStorage.clear();
    renderApp(fakeApi(over));
    await ready();
    expect(link()).toBeNull();
  });
});
