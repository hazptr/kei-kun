import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { apiError, fakeApi, renderApp } from "@/test/app";
import { outcomeFromSearch, withoutSignin } from "./signin";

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
    ["denied", "No dashboard access"],
    ["cancelled", "Sign-in cancelled"],
    ["expired", "Sign-in expired"],
    ["busy", "Sign-in rate limited"],
    ["unavailable", "Discord unavailable"],
    ["blocked", "Sign-in blocked"],
  ])("words ?signin=%s and drops it from the URL", async (outcome, title) => {
    const { router } = renderApp(signedOut, { path: `/?signin=${outcome}` });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain(title);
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

  it("shows the refusal requirements for a non-staff sign-in", async () => {
    renderApp(signedOut, { path: "/?signin=denied" });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Required: owner, Administrator or a staff role.");
  });

  it("tells a blocked sign-in to try again later", async () => {
    renderApp(signedOut, { path: "/?signin=blocked" });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Sign-in blocked");
    expect(alert.textContent).toContain("Try again later.");
  });

  it("ignores an unknown ?signin= value", async () => {
    renderApp(signedOut, { path: "/?signin=other" });
    await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("words a revoked session", async () => {
    renderApp(fakeApi({ me: () => Promise.reject(apiError(401, "revoked")) }));
    expect((await screen.findByRole("alert")).textContent).toContain("Access revoked");
  });
});

describe("outcomeFromSearch", () => {
  it("reads the callback's outcomes only", () => {
    expect(outcomeFromSearch("?signin=denied")).toBe("denied");
    expect(outcomeFromSearch("?signin=unavailable")).toBe("unavailable");
    expect(outcomeFromSearch("?signin=blocked")).toBe("blocked");
    expect(outcomeFromSearch("?signin=revoked")).toBeUndefined();
    expect(outcomeFromSearch("")).toBeUndefined();
  });
});

describe("withoutSignin", () => {
  it("drops signin and keeps the rest", () => {
    expect(withoutSignin("/", "?signin=denied", "")).toBe("/");
    expect(withoutSignin("/m/cases", "?page=2&signin=expired", "#x")).toBe("/m/cases?page=2#x");
  });
});
