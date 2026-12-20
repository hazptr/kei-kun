import type { SilentSwitch } from "@/api/gen/dashboard";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import { moduleStateLabel, moduleTone, type Tone } from "./format";
import { list, type MessageId, t } from "./strings";

const toneDot: Record<Tone, string> = {
  ok: "bg-emerald-500",
  warn: "bg-amber-500",
  bad: "bg-red-500",
};

// Text -700 on light, -400 on dark; badge tints /10 on light, /15 on dark. Every pair is at
// least 4.5:1 (lowest: amber badge on light, 4.67:1).
const toneBadge: Record<Tone, string> = {
  ok: "bg-emerald-500/10 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-400",
  warn: "bg-amber-500/10 text-amber-700 dark:bg-amber-500/15 dark:text-amber-400",
  bad: "bg-red-500/10 text-red-700 dark:bg-red-500/15 dark:text-red-400",
};

/** Detail text in a health state's colour. */
export const toneText: Record<Tone, string> = {
  ok: "text-muted-foreground",
  warn: "text-amber-700 dark:text-amber-400",
  bad: "text-red-700 dark:text-red-400",
};

export function Dot({ tone }: { readonly tone: Tone }) {
  return <span aria-hidden className={cn("inline-block size-2 rounded-full", toneDot[tone])} />;
}

/** A health row's state ("ok", "degraded", "down") as a coloured badge. */
export function StateBadge({ state }: { readonly state: string }) {
  const tone = moduleTone(state);
  return (
    <Badge className={cn("gap-1.5", toneBadge[tone])}>
      <Dot tone={tone} />
      {moduleStateLabel(state)}
    </Badge>
  );
}

const modeLabels: Readonly<Record<string, MessageId>> = {
  off: "mode.off",
  shadow: "mode.shadow",
  on: "mode.on",
};

/** A feature module's mode ("off", "shadow", "on") as the dashboard names it. */
export function modeLabel(mode: string): string {
  const id = Object.hasOwn(modeLabels, mode) ? modeLabels[mode] : undefined;
  return t(id ?? "mode.unknown");
}

/** A mode badge: Off greyed, Shadow amber; nothing for On or a core service. */
export function ModeBadge({ mode }: { readonly mode: string }) {
  if (mode === "off") {
    return <Badge variant="secondary">{modeLabel(mode)}</Badge>;
  }
  if (mode === "shadow") {
    return <Badge className={toneBadge.warn}>{modeLabel(mode)}</Badge>;
  }
  return null;
}

/** The silent switches of a module's row, as the settings name their silent state. */
export function silentLabels(silent: readonly SilentSwitch[]): string {
  return list(silent.map((s) => s.label));
}
