import { CircleAlert } from "lucide-react";
import type { ComponentProps } from "react";
import { MaxContent, MaxName } from "@/api/gen/tags";
import { errorText } from "@/app/states";
import { t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { contentLength, nameLength } from "./model";

// The tag forms' fields and their failure line.

/** A change that failed: the server's message as it comes (a refusal), near its form. */
export function Problem({ error }: { readonly error: unknown }) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle className="whitespace-pre-wrap break-words">{errorText(error)}</AlertTitle>
    </Alert>
  );
}

/** A field's length against its limit; red once over. */
function Counter({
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
      {t("tags.count", { count, max })}
    </span>
  );
}

interface FieldProps {
  readonly id: string;
  readonly label: string;
  readonly value: string;
  readonly onChange: (v: string) => void;
}

/** A name (primary or alias): its label, the input and its length in characters. */
export function NameField({
  id,
  label,
  value,
  onChange,
  ...rest
}: FieldProps & Omit<ComponentProps<typeof Input>, "id" | "value" | "onChange">) {
  const n = nameLength(value.trim());
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="font-medium text-sm">
          {label}
        </label>
        <Counter id={`${id}-count`} count={n} max={MaxName} />
      </div>
      <Input
        id={id}
        autoComplete="off"
        aria-describedby={`${id}-count`}
        aria-invalid={n > MaxName}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        {...rest}
      />
    </div>
  );
}

/** A tag's body: its label, the text area and its length in UTF-16 code units. */
export function BodyField({ id, label, value, onChange }: FieldProps) {
  const n = contentLength(value);
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="font-medium text-sm">
          {label}
        </label>
        <Counter id={`${id}-count`} count={n} max={MaxContent} />
      </div>
      <Textarea
        id={id}
        aria-describedby={`${id}-count`}
        aria-invalid={n > MaxContent}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="min-h-40 font-mono"
      />
    </div>
  );
}
