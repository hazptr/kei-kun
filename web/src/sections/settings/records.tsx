import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import { type CSSProperties, type ReactNode, useEffect, useState } from "react";
import type { Field, Item } from "@/api/gen/settingsapi";
import { t } from "@/app/strings";
import { DurationInput } from "@/components/duration-input";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { describedBy, ProblemText } from "@/components/problem-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { cn } from "@/lib/utils";
import {
  type CellValue,
  cellChanged,
  cellCounts,
  channelsKey,
  channelsPath,
  ids,
  isItemLine,
  isItemText,
  itemNamesOf,
  newRow,
  type Problems,
  type RecordRow,
  type RowsChange,
} from "./model";
import { ChannelPicker, FormFieldsPicker, LabelsPicker, RolesPicker } from "./pickers";
import type { Pickers } from "./queries";

interface RecordsEditorProps {
  readonly field: Field;
  readonly rows: readonly RecordRow[];
  readonly onChange: (rows: readonly RecordRow[], change: RowsChange) => void;
  readonly problems: Problems;
  /** The item fields (by problem path) shown though they have no effect. */
  readonly held: ReadonlySet<string>;
  readonly pickers: Pickers;
  /** A problem with the list as a whole (too many items). */
  readonly invalid: boolean;
  readonly describedBy: string | undefined;
  /** A save is in flight: items can't move or go (problems it returns name their positions). */
  readonly frozen: boolean;
}

/**
 * An item field's column when the editor is wide (51rem: four strings, an enum and the buttons fit):
 * strings (URLs, names) take the room left.
 */
function column(it: Item): string {
  switch (it.kind) {
    case "string":
      return "minmax(8rem,3fr)";
    case "channel":
    case "roles":
      return "minmax(10rem,2fr)";
    case "duration":
      return "minmax(9rem,1fr)";
    default:
      return "minmax(7rem,1fr)";
  }
}

/** What an item's text may hold. */
const textOffers: Offers = {
  emoji: "standard",
  channels: { key: channelsKey, path: channelsPath },
};

/** Row numbers before a change: `from[i]` is the item number row i+1 had, null for a new row. */
function positions(n: number): (number | null)[] {
  return Array.from({ length: n }, (_, i) => i + 1);
}

/**
 * A records value: one row per item in order with move up, move down and remove, and Add item
 * below, up to maxItems. With room (the editor's own width, not the screen's) the rows line up under a header naming each item field
 * (with its help, "Unique" for a natural key, "Optional" and a length limit); on narrow ones each
 * row stacks its inputs under their own labels. An item's text or list of names (isItemLine) has a line below the others.
 * An item field without effect (Item.when) leaves its column empty, unless it holds a change or a problem. Focus stays with the moved row, goes to the next
 * row (or Add item) after a removal and to a new row's first input.
 */
export function RecordsEditor(p: RecordsEditorProps) {
  const { field, rows, onChange } = p;
  const key = field.key;
  const [focus, setFocus] = useState<readonly string[] | null>(null);
  useEffect(() => {
    if (focus === null) {
      return;
    }
    for (const id of focus) {
      const el = document.getElementById(id);
      if (el !== null && !(el instanceof HTMLButtonElement && el.disabled)) {
        el.focus();
        break;
      }
    }
    setFocus(null);
  }, [focus]);

  const addId = ids.input(key);
  const firstInput = (n: number) => ids.item(key, n, field.items[0]?.key ?? "");
  const full = field.maxItems > 0 && rows.length >= field.maxItems;

  const move = (i: number, by: -1 | 1) => {
    const j = i + by;
    const next = [...rows];
    const from = positions(rows.length);
    const a = next[i];
    const b = next[j];
    if (a === undefined || b === undefined) {
      return;
    }
    next[i] = b;
    next[j] = a;
    from[i] = j + 1;
    from[j] = i + 1;
    onChange(next, { kind: "rows", from });
    const n = j + 1;
    setFocus([
      `${firstInput(n)}-${by < 0 ? "up" : "down"}`,
      `${firstInput(n)}-${by < 0 ? "down" : "up"}`,
    ]);
  };
  const remove = (i: number) => {
    onChange(
      rows.filter((_, k) => k !== i),
      { kind: "rows", from: positions(rows.length).filter((_, k) => k !== i) },
    );
    // Row i+1 now holds the next item; else the previous one; else Add item.
    const after = i < rows.length - 1 ? i + 1 : i;
    setFocus(after >= 1 ? [`${firstInput(after)}-remove`, addId] : [addId]);
  };
  const add = () => {
    onChange([...rows, newRow(field.items)], {
      kind: "rows",
      from: [...positions(rows.length), null],
    });
    setFocus([firstInput(rows.length + 1)]);
  };
  const cellShown = (it: Item, row: RecordRow, i: number) => {
    const path = `${key}.${i + 1}.${it.key}`;
    return (
      cellCounts(it, field.items, row) ||
      p.held.has(path) ||
      p.problems.at.has(path) ||
      cellChanged(field, rows, i, it.key)
    );
  };
  const setCell = (i: number, sub: string, v: CellValue) =>
    onChange(
      rows.map((r, k) => (k === i ? { ...r, [sub]: v } : r)),
      { kind: "cells", paths: [`${key}.${i + 1}.${sub}`, `${key}.${i + 1}`] },
    );

  // Problems for items the form doesn't hold (a stored list longer than the edited one).
  const stray = [...p.problems.at]
    .filter(([path]) => path.startsWith(`${key}.`) && Number(path.split(".")[1]) > rows.length)
    .flatMap(([, msgs]) => msgs);

  const columns = field.items.filter((it) => !isItemLine(key, it));
  // The last column is the three buttons' width, so the header, which has none, lines up.
  const cols = { "--record-cols": `1.25rem ${columns.map(column).join(" ")} 6.25rem` };
  return (
    <fieldset
      aria-labelledby={ids.label(key)}
      style={cols as CSSProperties}
      className="@container m-0 flex min-w-0 flex-col gap-2 border-0 p-0"
    >
      <ItemHeader field={field} />
      {rows.length > 0 && (
        <ol className="flex flex-col gap-2">
          {rows.map((row, i) => {
            const n = i + 1;
            const rowPath = `${key}.${n}`;
            const rowErrors = p.problems.at.get(rowPath);
            const rowInvalid = rowErrors !== undefined && rowErrors.length > 0;
            const base = firstInput(n);
            return (
              <li
                // biome-ignore lint/suspicious/noArrayIndexKey: items have no identity of their own; the position is the item
                key={i}
                aria-label={t("settings.item", { n })}
                className={cn(
                  "grid grid-cols-[1.25rem_1fr_auto] items-start gap-2 rounded-md border p-2.5 @[51rem]:grid-cols-(--record-cols)",
                  rowInvalid && "border-destructive",
                )}
              >
                <span
                  aria-hidden
                  className="col-start-1 row-start-1 pt-2 text-muted-foreground text-xs tabular-nums"
                >
                  {n}.
                </span>
                {/* Narrow: the number and buttons on one line, the inputs stacked below. */}
                <div className="col-span-3 grid min-w-0 gap-2 sm:grid-cols-2 @[51rem]:contents">
                  {field.items.map((it) =>
                    cellShown(it, row, i) ? (
                      <ItemInput
                        key={it.key}
                        item={it}
                        fieldKey={key}
                        n={n}
                        value={row[it.key] ?? null}
                        repo={String(row.repo ?? "")}
                        onChange={(v) => setCell(i, it.key, v)}
                        problems={p.problems}
                        rowInvalid={rowInvalid}
                        rowErrorId={ids.error(rowPath)}
                        pickers={p.pickers}
                      />
                    ) : (
                      // Its column in a wide editor.
                      !isItemLine(key, it) && (
                        <span key={it.key} className="hidden @[51rem]:block" />
                      )
                    ),
                  )}
                </div>
                <div className="col-start-3 row-start-1 flex gap-0.5 pt-px @[51rem]:-col-start-2">
                  <Button
                    id={`${base}-up`}
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("settings.moveUp", { n })}
                    disabled={i === 0 || p.frozen}
                    onClick={() => move(i, -1)}
                  >
                    <ArrowUp aria-hidden />
                  </Button>
                  <Button
                    id={`${base}-down`}
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("settings.moveDown", { n })}
                    disabled={i === rows.length - 1 || p.frozen}
                    onClick={() => move(i, 1)}
                  >
                    <ArrowDown aria-hidden />
                  </Button>
                  <Button
                    id={`${base}-remove`}
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("settings.removeItem", { n })}
                    disabled={p.frozen}
                    onClick={() => remove(i)}
                  >
                    <Trash2 aria-hidden />
                  </Button>
                </div>
                <ProblemText
                  id={ids.error(rowPath)}
                  messages={rowErrors}
                  className="col-span-full order-last"
                />
              </li>
            );
          })}
        </ol>
      )}
      <ProblemText id={`${ids.error(key)}-items`} messages={stray} />
      <div className="flex flex-wrap items-center gap-3">
        <Button
          id={addId}
          type="button"
          variant="outline"
          size="sm"
          disabled={full}
          aria-invalid={p.invalid || undefined}
          aria-describedby={p.describedBy}
          onClick={add}
        >
          <Plus aria-hidden />
          {t("settings.addItem")}
        </Button>
        <span className="text-muted-foreground text-xs">
          {field.maxItems > 0
            ? t("settings.itemsOf", { count: rows.length, max: field.maxItems })
            : t("settings.items", { count: rows.length })}
        </span>
      </div>
    </fieldset>
  );
}

/** The line below the item's other fields, in a wide editor. */
const belowOthers = "@[51rem]:col-start-2 @[51rem]:-col-end-1";

/** What an item field's header says besides its label: "Unique", "Optional", a length limit. */
function itemNotes(key: string, it: Item): ReactNode[] {
  const notes: ReactNode[] = [];
  if (it.naturalKey) {
    notes.push(
      <Badge key="unique" variant="outline" className="h-4 px-1 text-[10px]">
        {t("settings.unique")}
      </Badge>,
    );
  }
  // Whether an item's text may be empty can depend on the item: its help says when.
  if (it.kind === "string" && it.optional && !isItemText(key, it)) {
    notes.push(<span key="optional">{t("settings.optional")}</span>);
  }
  if (it.kind === "string" && it.maxLen > 0 && itemNamesOf(key, it) === undefined) {
    notes.push(<span key="max">{t("settings.maxLen", { count: it.maxLen })}</span>);
  }
  return notes;
}

/** Each item field once, in the rows' columns (a wide editor only; a row's inputs carry their
 * names, and their notes by ID). */
function ItemHeader({ field }: { readonly field: Field }) {
  return (
    <div className="hidden gap-x-2 gap-y-1 border border-transparent px-2.5 text-xs @[51rem]:grid @[51rem]:grid-cols-(--record-cols)">
      <span aria-hidden />
      {field.items.map((it) => {
        const notes = itemNotes(field.key, it);
        return (
          <div
            key={it.key}
            className={cn(
              "flex min-w-0 flex-col gap-0.5",
              isItemLine(field.key, it) && belowOthers,
            )}
          >
            <span className="font-medium">{it.label}</span>
            {(notes.length > 0 || it.help !== "") && (
              <span
                id={ids.itemHelp(field.key, it.key)}
                className="flex flex-wrap items-center gap-1.5 text-muted-foreground"
              >
                {notes}
                {it.help !== "" && <span>{it.help}</span>}
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}

interface ItemInputProps {
  readonly item: Item;
  readonly fieldKey: string;
  readonly n: number;
  readonly value: CellValue;
  /** The item's repository, whose labels are offered. */
  readonly repo: string;
  readonly onChange: (v: CellValue) => void;
  readonly problems: Problems;
  readonly rowInvalid: boolean;
  readonly rowErrorId: string;
  readonly pickers: Pickers;
}

/** One item field: its label, input and problems. A row's own problem marks each of its inputs. */
function ItemInput(p: ItemInputProps) {
  const { item, n } = p;
  const id = ids.item(p.fieldKey, n, item.key);
  const path = `${p.fieldKey}.${n}.${item.key}`;
  const errors = p.problems.at.get(path);
  const hasErrors = errors !== undefined && errors.length > 0;
  const invalid = p.rowInvalid || hasErrors;
  const errorId = ids.error(path);
  const labelId = `${id}-label`;
  const name = t("settings.itemField", { label: item.label, n });
  const hasNotes =
    item.help !== "" ||
    item.naturalKey ||
    (item.kind === "string" && (item.optional || item.maxLen > 0));
  const described = describedBy(
    hasNotes && ids.itemHelp(p.fieldKey, item.key),
    hasErrors && errorId,
    p.rowInvalid && p.rowErrorId,
  );
  const text = isItemText(p.fieldKey, item);
  const names = itemNamesOf(p.fieldKey, item);
  const line = isItemLine(p.fieldKey, item);
  const aria = { "aria-invalid": invalid || undefined, "aria-describedby": described } as const;
  const value = typeof p.value === "string" ? p.value : "";
  let input: ReactNode;
  switch (item.kind) {
    case "enum":
      input = (
        <NativeSelect
          id={id}
          className="w-full"
          aria-label={name}
          value={value}
          onChange={(e) => p.onChange(e.target.value)}
          {...aria}
        >
          {!item.choices.some((c) => c.value === value) && (
            <NativeSelectOption value={value}>
              {value === "" ? t("settings.notSet") : value}
            </NativeSelectOption>
          )}
          {item.choices.map((c) => (
            <NativeSelectOption key={c.value} value={c.value}>
              {c.label}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      );
      break;
    case "channel":
      input = (
        <ChannelPicker
          id={id}
          labelId={labelId}
          label={name}
          types={item.channelTypes}
          value={typeof p.value === "string" ? p.value : null}
          onChange={p.onChange}
          pickers={p.pickers}
          invalid={invalid}
          describedBy={described}
        />
      );
      break;
    case "roles":
      input = (
        <RolesPicker
          id={id}
          labelId={labelId}
          label={name}
          value={Array.isArray(p.value) ? p.value : []}
          onChange={p.onChange}
          pickers={p.pickers}
          invalid={invalid}
          describedBy={described}
        />
      );
      break;
    case "duration":
      input = (
        <DurationInput
          id={id}
          label={name}
          value={value}
          onChange={p.onChange}
          invalid={invalid}
          describedBy={described}
        />
      );
      break;
    default:
      if (names !== undefined) {
        const picker = {
          id,
          labelId,
          label: name,
          value,
          onChange: p.onChange,
          pickers: p.pickers,
          invalid,
          describedBy: described,
        };
        input =
          names === "labels" ? (
            <LabelsPicker {...picker} repo={p.repo} />
          ) : (
            <FormFieldsPicker {...picker} />
          );
        break;
      }
      input = text ? (
        <PostText
          id={id}
          value={value}
          onChange={p.onChange}
          offers={textOffers}
          oneLine
          className="min-h-22 md:min-h-19"
          aria-label={name}
          aria-invalid={invalid}
          aria-describedby={described}
        />
      ) : (
        <Input
          id={id}
          aria-label={name}
          value={value}
          aria-required={!item.optional || undefined}
          onChange={(e) => p.onChange(e.target.value)}
          {...aria}
        />
      );
  }
  const notes = itemNotes(p.fieldKey, item);
  return (
    <div className={cn("flex min-w-0 flex-col gap-1", line && ["sm:col-span-2", belowOthers])}>
      {/* The label shows in a narrow editor; a wide one shows the header, and the label too of what
          stands under other columns. */}
      <span
        id={labelId}
        className={cn("flex flex-wrap items-center gap-1.5 text-xs", !line && "@[51rem]:sr-only")}
      >
        <span className="sr-only">{name}</span>
        <span aria-hidden className="text-muted-foreground">
          {item.label}
        </span>
        {notes.length > 0 && (
          <span
            aria-hidden
            className="flex items-center gap-1.5 text-muted-foreground @[51rem]:hidden"
          >
            {notes}
          </span>
        )}
      </span>
      {input}
      <ProblemText id={errorId} messages={errors} />
    </div>
  );
}
