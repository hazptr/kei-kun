import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { fakeApi, renderApp } from "@/test/app";

async function themeRadio(name: string): Promise<HTMLElement> {
  const group = await screen.findByRole("radiogroup", { name: "Theme" });
  return within(group).getByRole("radio", { name });
}

/** matchMedia that answers `light` for prefers-color-scheme: light. */
function prefer(light: boolean) {
  window.matchMedia = (query: string): MediaQueryList => ({
    matches: light && query === "(prefers-color-scheme: light)",
    media: query,
    onchange: null,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
    addListener: () => undefined,
    removeListener: () => undefined,
    dispatchEvent: () => false,
  });
}

const dark = () => document.documentElement.classList.contains("dark");

describe("theme", () => {
  it("defaults to dark", async () => {
    renderApp(fakeApi());
    expect((await themeRadio("Dark")).getAttribute("aria-checked")).toBe("true");
    expect(dark()).toBe(true);
  });

  it("keeps the chosen theme across a remount", async () => {
    const first = renderApp(fakeApi());
    await first.user.click(await themeRadio("Light"));
    expect(dark()).toBe(false);
    expect(window.localStorage.getItem("kei-kun-theme")).toBe("light");
    first.unmount();
    document.documentElement.classList.add("dark");
    renderApp(fakeApi());
    expect((await themeRadio("Light")).getAttribute("aria-checked")).toBe("true");
    expect(dark()).toBe(false);
  });

  it("follows the system with Auto, across a remount", async () => {
    prefer(true);
    const first = renderApp(fakeApi());
    await first.user.click(await themeRadio("Auto"));
    expect(dark()).toBe(false);
    first.unmount();
    document.documentElement.classList.add("dark");
    renderApp(fakeApi());
    expect((await themeRadio("Auto")).getAttribute("aria-checked")).toBe("true");
    expect(dark()).toBe(false);
  });

  it("is dark with Auto when the system prefers dark", async () => {
    prefer(false);
    window.localStorage.setItem("kei-kun-theme", "system");
    renderApp(fakeApi());
    expect((await themeRadio("Auto")).getAttribute("aria-checked")).toBe("true");
    expect(dark()).toBe(true);
  });
});
