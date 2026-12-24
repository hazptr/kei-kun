import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { status } from "@/test/app";
import { features, open, server, viewer } from "@/test/features";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { modulesFixture } from "@/test/settings";
import { formatStarted } from "./format";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const all = features({ antispam: "shadow", emoji: "off" });

// Data shown as it comes: the features' names, notes and problems, the viewer and the bot.
const values = [
  ...all.map((f) => f.title).sort((a, b) => b.length - a.length),
  "Off leaves the honeypot notice posted.",
  "Answers prefix commands and /tag.",
  "bogus is not a setting",
  "Issue hints: Shadow",
  "slow",
  "not_found",
  "Rowan",
  "Helper",
];

describe("a feature's page in en-XA", () => {
  it.each([true, false])("leaves no English (restart policy %s)", async (available) => {
    const modules = {
      ...modulesFixture(available),
      problems: [{ key: "tags", text: "bogus is not a setting" }],
    };
    const { router } = open("/m/tags/shadowlog", server({ me: viewer(all), modules }));
    await screen.findByText(pseudo("Restart required"));
    await screen.findByRole("radiogroup", { name: pseudo("Mode: {module}", { module: "Tags" }) });
    expect(screen.getByText("slow")).toBeDefined();
    expectNoEnglish(renderedTexts(), values);
    await router.navigate("/m/antispam/settings");
    await screen.findByText(pseudo("Shadow: logged, not posted"));
    expectNoEnglish(renderedTexts(), values);
    await router.navigate("/modules");
    await screen.findByText(pseudo("Reset"));
    expectNoEnglish(renderedTexts(), [formatStarted(status().startedAt), ...values, "v1.2.3"]);
  });
});
