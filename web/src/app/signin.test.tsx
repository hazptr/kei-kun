import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { apiError, fakeApi, renderApp } from "@/test/app";

const signedOut = fakeApi({ me: () => Promise.reject(apiError(401, "unauthenticated")) });

describe("sign-in screen", () => {
  it("links to /auth/login with the current path, query and fragment as next", async () => {
    renderApp(signedOut, { path: "/m/settings?group=antispam#mode" });
    const link = await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(link.getAttribute("href")).toBe(
      `/auth/login?next=${encodeURIComponent("/m/settings?group=antispam#mode")}`,
    );
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("navigation")).toBeNull();
  });

  it.each([
    ["denied", "No dashboard access", "Required: owner, Administrator or a staff role."],
    ["cancelled", "Sign-in canceled"],
    ["expired", "Sign-in expired"],
    ["busy", "Too many sign-ins"],
    ["unavailable", "Discord unavailable"],
    ["blocked", "Sign-in blocked", "Try again later."],
  ])("words ?signin=%s and drops it from the URL", async (outcome, title, advice = "") => {
    const { router } = renderApp(signedOut, { path: `/?signin=${outcome}` });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain(title);
    expect(alert.textContent).toContain(advice);
    await waitFor(() => expect(router.state.location.search).toBe(""));
    expect(screen.getByRole("alert").textContent).toContain(title);
    const link = screen.getByRole("link", { name: "Sign in with Discord" });
    expect(link.getAttribute("href")).toBe("/auth/login?next=%2F");
  });

  it("keeps the rest of the query when it drops ?signin=", async () => {
    const { router } = renderApp(signedOut, { path: "/m/cases?page=2&signin=expired#top" });
    await screen.findByRole("alert");
    await waitFor(() => expect(router.state.location.search).toBe("?page=2"));
    expect(router.state.location.hash).toBe("#top");
  });

  // The callback names no revoked session.
  it.each(["other", "revoked"])("ignores ?signin=%s", async (outcome) => {
    renderApp(signedOut, { path: `/?signin=${outcome}` });
    await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("words a revoked session", async () => {
    renderApp(fakeApi({ me: () => Promise.reject(apiError(401, "revoked")) }));
    expect((await screen.findByRole("alert")).textContent).toContain("Access revoked");
  });
});
