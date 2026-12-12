import { cleanup } from "@testing-library/react";
import { afterEach, beforeEach } from "vitest";

// Testing Library unmounts after each test only when the runner has globals; ours doesn't.
afterEach(cleanup);

// jsdom has no matchMedia; the sidebar and the theme ask it. Nothing matches: a wide screen
// that prefers dark. A test sets window.innerWidth for a phone.
beforeEach(() => {
  window.innerWidth = 1024;
  window.localStorage.clear();
  window.matchMedia = (query: string): MediaQueryList => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
    addListener: () => undefined,
    removeListener: () => undefined,
    dispatchEvent: () => false,
  });
});

// jsdom has no ResizeObserver; Radix's switch, checkbox and popover measure with it.
globalThis.ResizeObserver ??= class {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
};
