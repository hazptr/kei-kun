import { CircleAlert } from "lucide-react";
import type { ReactNode } from "react";
import { errorText } from "@/app/states";
import { t } from "@/app/strings";
import { Alert, AlertAction, AlertTitle } from "@/components/ui/alert";
import { cn } from "@/lib/utils";

// What the sections' forms share: a failed change's line and a field's length.

/** A change that failed: the server's message as it comes (a refusal), near its form, and what
 * can be done about it. */
export function Problem({
  error,
  action,
}: {
  readonly error: unknown;
  readonly action?: ReactNode;
}) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle className="whitespace-pre-wrap break-words">{errorText(error)}</AlertTitle>
      {action !== undefined && <AlertAction>{action}</AlertAction>}
    </Alert>
  );
}

/** A field's length against its limit; red once over. */
export function Counter({
  id,
  count,
  max,
}: {
  readonly id: string;
  readonly count: number;
  readonly max: number;
}) {
  return (
    <span
      id={id}
      className={cn(
        "text-xs tabular-nums",
        count > max ? "text-destructive" : "text-muted-foreground",
      )}
    >
      {t("form.count", { count, max })}
    </span>
  );
}
