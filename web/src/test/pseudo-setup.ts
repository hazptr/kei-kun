import { vi } from "vitest";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("./pseudo")).pseudoStrings(importOriginal),
);
