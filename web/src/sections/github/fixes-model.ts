import {
  type FixResult,
  FixResultExpired,
  FixResultFailed,
  FixResultGone,
  FixResultLocked,
  FixResultNone,
  FixResultNoPermission,
  FixResultSent,
  FixResultTrial,
  type FixStatus,
  FixStatusByHand,
  FixStatusDuplicate,
  FixStatusNotPlanned,
  FixStatusNoVersion,
  FixStatusOut,
  FixStatusRemoved,
  FixStatusSeveral,
  FixStatusWaiting,
  FixStatusWithdrawn,
  PathFixes,
} from "@/api/gen/github";
import type { MessageId } from "@/app/strings";

// The Fixes page's request and labels (ADR 0027 §6).

export const fixesKey = ["github", "fixes"] as const;

export const statusLabels: Readonly<Record<FixStatus, MessageId>> = {
  [FixStatusWaiting]: "github.fix.waiting",
  [FixStatusOut]: "github.fix.out",
  [FixStatusRemoved]: "github.fix.removed",
  [FixStatusByHand]: "github.fix.byHand",
  [FixStatusNotPlanned]: "github.fix.notPlanned",
  [FixStatusDuplicate]: "github.fix.duplicate",
  [FixStatusNoVersion]: "github.fix.noVersion",
  [FixStatusSeveral]: "github.fix.several",
  [FixStatusWithdrawn]: "github.fix.withdrawn",
};

/** What came of telling a channel; nothing yet has no label. */
export const resultLabels: Readonly<Record<FixResult, MessageId | undefined>> = {
  [FixResultNone]: undefined,
  [FixResultSent]: "github.told.sent",
  [FixResultTrial]: "github.told.trial",
  [FixResultGone]: "github.told.gone",
  [FixResultLocked]: "github.told.locked",
  [FixResultNoPermission]: "github.told.noPermission",
  [FixResultFailed]: "github.told.failed",
  [FixResultExpired]: "github.told.expired",
};

function isStatus(v: string): v is FixStatus {
  return Object.hasOwn(statusLabels, v);
}

export const statuses = Object.keys(statusLabels).filter(isStatus);

/** The status the page's address filters by; undefined for all. */
export function statusOf(params: URLSearchParams): FixStatus | undefined {
  const v = params.get("status") ?? "";
  return isStatus(v) ? v : undefined;
}

/** GET /fixes's path and query. */
export function fixesPath(status: FixStatus | undefined): string {
  const path = `/api/m/github${PathFixes}`;
  return status === undefined ? path : `${path}?status=${status}`;
}
