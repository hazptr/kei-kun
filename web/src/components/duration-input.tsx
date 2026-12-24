import { t } from "@/app/strings";
import { Input } from "@/components/ui/input";
import { describedBy } from "./problem-text";

/** A duration's text field with its units inside, always shown and short enough to leave the
 * value room; screen readers get the full hint. */
export function DurationInput({
  id,
  value,
  onChange,
  invalid,
  describedBy: described,
  label,
  disabled,
}: {
  readonly id: string;
  readonly value: string;
  readonly onChange: (v: string) => void;
  readonly invalid: boolean;
  readonly describedBy: string | undefined;
  readonly label?: string;
  readonly disabled?: boolean;
}) {
  const hintId = `${id}-hint`;
  return (
    <div className="relative min-w-0">
      <Input
        id={id}
        aria-label={label}
        disabled={disabled}
        className="pr-20"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        aria-invalid={invalid || undefined}
        aria-describedby={describedBy(described, hintId)}
      />
      <span id={hintId} className="sr-only">
        {t("settings.durationHint")}
      </span>
      <span
        aria-hidden
        title={t("settings.durationHint")}
        className="absolute top-1/2 right-2.5 -translate-y-1/2 text-muted-foreground text-xs"
      >
        {t("settings.durationUnits")}
      </span>
    </div>
  );
}
