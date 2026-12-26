import { useId } from "react";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { type Sort, sorts, type UsedEmoji } from "./model";

/** The ID of an emoji's uses on the page, which describe its control. */
export function usesId(emoji: UsedEmoji): string {
  return `emoji-uses-${emoji.id}`;
}

/** An emoji's uses, under its name, and whether it is new. */
export function Uses({ emoji }: { readonly emoji: UsedEmoji }) {
  return (
    <>
      <span id={usesId(emoji)} className="text-muted-foreground text-xs tabular-nums">
        <span className="sr-only">{t("emoji.usesOf")} </span>
        {emoji.uses.toLocaleString()}
      </span>
      {emoji.fresh && (
        <Badge variant="outline" className="max-w-full truncate">
          {t("emoji.new")}
        </Badge>
      )}
    </>
  );
}

/** The order of the emoji. */
export function SortPicker({
  sort,
  onSort,
}: {
  readonly sort: Sort;
  readonly onSort: (sort: Sort) => void;
}) {
  const id = useId();
  return (
    <div className="flex items-center gap-2">
      <label htmlFor={id} className="text-muted-foreground text-sm">
        {t("emoji.sort")}
      </label>
      <NativeSelect
        id={id}
        value={sort}
        onChange={(e) => {
          const chosen = sorts.find(([value]) => value === e.target.value);
          if (chosen !== undefined) {
            onSort(chosen[0]);
          }
        }}
      >
        {sorts.map(([value, label]) => (
          <NativeSelectOption key={value} value={value}>
            {t(label)}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </div>
  );
}
