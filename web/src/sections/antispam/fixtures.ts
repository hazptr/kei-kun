import type { Hit, HitFile, Hits } from "@/api/gen/antispam";
import type { Person } from "@/api/gen/people";
import { ana, answering, bo, me, person, sectionOf } from "@/test/app";

// The hits' test data.

export const hitsUrl = "/api/m/antispam/hits";

export const people: Record<string, Person> = {
  [ana]: person(ana, "ana", { left: true }),
  [bo]: person(bo, "bo"),
};

export function hit(over: Partial<Hit> = {}): Hit {
  return {
    id: 1,
    userId: ana,
    at: "2026-12-11T21:15:00Z",
    content: "Free nitro",
    files: [],
    action: "ban",
    shadow: false,
    failed: false,
    error: "",
    appId: null,
    case: 42,
    ...over,
  };
}

export function file(over: Partial<HitFile> = {}): HitFile {
  return {
    id: "4",
    filename: "scam.png",
    url: "https://cdn.discordapp.com/attachments/1/4/scam.png?ex=1",
    size: 245_000,
    contentType: "image/png",
    expiresAt: null,
    ...over,
  };
}

export function hits(items: Hit[], next = ""): Hits {
  return { items, next, people };
}

/** The API of a viewer of the hits, who holds `caps`. */
export function hitsApi(
  gets: Record<string, unknown>,
  caps: readonly string[] = ["dashboard.use", "antispam.hits", "mod.cases.view"],
) {
  return answering(
    me({
      caps: [...caps],
      sections: [
        sectionOf("antispam", "Anti-spam"),
        sectionOf("mod", "Moderation", "mod.cases.view"),
      ],
    }),
    gets,
  );
}
