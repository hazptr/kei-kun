import type { Case, CaseRow, Cases } from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { ana, person, rowan } from "@/test/app";

// The cases' test data: one ban of ana by Rowan, in the list and on its own page.

const people: Record<string, Person> = {
  [ana]: person(ana, "ana"),
  [rowan]: person(rowan, "Rowan"),
};

export function caseRow(over: Partial<CaseRow> = {}): CaseRow {
  return {
    number: 42,
    action: "ban",
    targetId: ana,
    moderatorId: rowan,
    source: "bot",
    createdAt: "2026-12-11T21:15:00Z",
    expiresAt: null,
    ended: null,
    reason: "Spam links",
    dm: "sent",
    ...over,
  };
}

export function caseList(items: CaseRow[] = [], over: Partial<Cases> = {}): Cases {
  return { items, next: "", people, ...over };
}

export function fullCase(over: Partial<Case> = {}): Case {
  return {
    ...caseRow(),
    jumpUrl: "",
    reasonEditedBy: null,
    reasonEditedAt: null,
    auditEntryId: null,
    extra: {},
    actions: [],
    people,
    ...over,
  };
}
