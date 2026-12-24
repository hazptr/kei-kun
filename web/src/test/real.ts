import type { Access } from "@/api/gen/accessapi";
import type { Feature } from "@/api/gen/dashboard";
import type { Index } from "@/api/gen/settingsapi";
import access from "../../../cmd/kei-kun/testdata/access.golden?raw";
import groups from "../../../cmd/kei-kun/testdata/groups.golden?raw";
import { feature } from "./app";

// What the bot's own server answers, in English over the defaults: its settings, permissions and features.

export const realSettings = JSON.parse(groups) as Index;
export const realAccess = JSON.parse(access) as Access;

/** Every feature, On but for `modes`. */
export function realFeatures(modes: Readonly<Record<string, string>> = {}): Feature[] {
  const fields = realSettings.groups
    .filter((g) => g.name === "modules")
    .flatMap((g) => g.sections.flatMap((s) => s.fields));
  return fields.map((f) =>
    feature({ name: f.key, title: f.label, mode: modes[f.key] ?? "on", search: f.search }),
  );
}
