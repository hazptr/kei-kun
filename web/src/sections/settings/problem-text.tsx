import { CircleAlert } from "lucide-react";
import { cn } from "@/lib/utils";

/** IDs joined for aria-describedby; undefined when none. */
export function describedBy(...parts: readonly (string | false | undefined)[]): string | undefined {
  const s = parts.filter((p): p is string => typeof p === "string" && p !== "").join(" ");
  return s === "" ? undefined : s;
}

/** A problem's messages under its input, referenced by the input's aria-describedby. */
export function ProblemText({
  id,
  messages,
  className,
}: {
  readonly id: string;
  readonly messages: readonly string[] | undefined;
  readonly className?: string;
}) {
  if (messages === undefined || messages.length === 0) {
    return null;
  }
  return (
    <div id={id} className={cn("flex flex-col gap-0.5 text-destructive text-xs", className)}>
      {messages.map((m, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: messages can repeat and never reorder
        <p key={i} className="flex items-start gap-1.5">
          <CircleAlert aria-hidden className="mt-px size-3.5 shrink-0" />
          {m}
        </p>
      ))}
    </div>
  );
}
