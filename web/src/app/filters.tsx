import { type ReactNode, useId, useMemo } from "react";
import { useSearchParams } from "react-router";
import { ListPicker, type PickerKind } from "@/components/picker";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import { type Chip, DayInput, dayLabel, dayStart, Field, isId, validDay } from "./list";
import { MemberPicker, type People } from "./people";
import { type MessageId, t } from "./strings";

// A list's filters (ADR 0013 §3). A section says once what filters its list has; from that come the
// page's address, the request and the chips. The fields several lists have are here too.

/** One filter: how it is read from the address, and written there and to the API. */
export interface Param<T> {
  /** The value that filters nothing. */
  readonly none: T;
  /** What the address's values say; those that aren't valid are left out. */
  readonly read: (values: readonly string[]) => T;
  readonly write: (value: T) => readonly string[];
  /** A written value as the API takes it, where that is another one. */
  readonly ask?: (written: string) => string;
}

/** A text as `read` makes it; "" for none. */
export function text<T extends string>(read: (v: string) => T | ""): Param<T | ""> {
  return { none: "", read: ([v = ""]) => read(v), write: (v) => (v === "" ? [] : [v]) };
}

/** One value that is `ok`; "" for none. */
export function one<T extends string>(ok: (v: string) => v is T): Param<T | "">;
export function one(ok: (v: string) => boolean): Param<string>;
export function one(ok: (v: string) => boolean): Param<string> {
  return text((v) => (ok(v) ? v : ""));
}

/** The first `max` values that are `ok`, each once. */
export function many(ok: (v: string) => boolean, max?: number): Param<readonly string[]> {
  return {
    none: [],
    read: (values) => [...new Set(values.filter(ok))].slice(0, max),
    write: (values) => values,
  };
}

/** On or off. */
export const flag: Param<boolean> = {
  none: false,
  read: ([v]) => v === "true",
  write: (on) => (on ? ["true"] : []),
};

/** A user's ID. */
export const person = one(isId);

/** From and To, local days written YYYY-MM-DD. To includes its whole day. */
export const days = {
  from: { ...one(validDay), ask: (day: string) => dayStart(day) },
  to: { ...one(validDay), ask: (day: string) => dayStart(day, 1) },
};

interface Days {
  readonly from: string;
  readonly to: string;
}

/** Whether From is after To: no day is in the range. */
export function badRange({ from, to }: Days): boolean {
  return from !== "" && to !== "" && from > to;
}

type Params<F> = { readonly [K in keyof F]: Param<F[K]> };

/** What a list can be filtered by. */
export interface ListFilters<F> {
  readonly params: Params<F>;
  readonly none: F;
  /** The filters in a page's address. */
  readonly read: (address: URLSearchParams) => F;
  /** The address's search for the filters. */
  readonly search: (f: Partial<F>) => URLSearchParams;
  /** `path` in the app, filtered. */
  readonly link: (path: string, f: Partial<F>) => string;
  /** `path` of the API, filtered, at most `limit` rows a page. */
  readonly request: (path: string, f: Partial<F>, limit?: number) => string;
}

/** The filters a list has. Each is a parameter of its name in the address, in this order, and in the
 * request, where `names` may give another name. */
export function listFilters<F extends object>(
  params: Params<F>,
  names: { readonly [K in keyof NoInfer<F>]?: string } = {},
): ListFilters<F> {
  const all = Object.entries(params) as [keyof F & string, Param<F[keyof F]>][];
  const each = (value: (key: keyof F & string, p: Param<F[keyof F]>) => F[keyof F]) =>
    Object.fromEntries(all.map(([key, p]) => [key, value(key, p)])) as F;
  const search = (f: Partial<F>, asked = false) =>
    new URLSearchParams(
      all.flatMap(([key, { none, write, ask }]) =>
        write(f[key] ?? none).map((v) => (asked ? [names[key] ?? key, ask?.(v) ?? v] : [key, v])),
      ),
    );
  const at = (path: string, q: URLSearchParams) => {
    const s = q.toString();
    return s === "" ? path : `${path}?${s}`;
  };
  return {
    params,
    none: each((_, p) => p.none),
    read: (address) => each((key, p) => p.read(address.getAll(key))),
    search: (f) => search(f),
    link: (path, f) => at(path, search(f)),
    request: (path, f, limit) => {
      const q = search(f, true);
      if (limit !== undefined) {
        q.set("limit", String(limit));
      }
      return at(path, q);
    },
  };
}

/** The filters `list` reads from an address. */
export type FiltersOf<L> = L extends ListFilters<infer F> ? F : never;

/** Changes some filters. `replace`: a date settled, replacing the history entry instead of adding one. */
export type ApplyFilters<F> = (next: Partial<F>, replace?: boolean) => void;

/** What a filter's chip says: the filter's name, and its value where that isn't what is written. */
type ChipText = readonly [name: MessageId, value?: (written: string) => string];

/** The chips of From and To. */
export const dayChips = {
  from: ["list.from", (day: string) => dayLabel(day)],
  to: ["list.to", (day: string) => dayLabel(day)],
} as const;

/** The chips of the active filters among those in `texts`, in that order. */
export type FilterChips<F> = (texts: { readonly [K in keyof F]?: ChipText }) => Chip[];

/** The page's filters, kept in its address, and their chips. */
export function useListFilters<F extends object>(list: ListFilters<F>) {
  const [address, setAddress] = useSearchParams();
  const filters = useMemo(() => list.read(address), [list, address]);
  const apply: ApplyFilters<F> = (next, replace = false) =>
    setAddress(list.search({ ...filters, ...next }), { replace });
  const chips: FilterChips<F> = (texts) =>
    (Object.entries(texts) as [keyof F & string, ChipText][]).flatMap(
      ([key, [name, value = (v: string) => v]]) => {
        const { read, write } = list.params[key];
        const written = write(filters[key]);
        return written.map((v) => ({
          key: `${key}-${v}`,
          name: t(name),
          value: value(v),
          onRemove: () =>
            apply({ [key]: read(written.filter((x) => x !== v)) } as unknown as Partial<F>),
        }));
      },
    );
  return { filters, apply, chips };
}

/** Why a list asks for nothing. */
export function Notice({ text: says }: { readonly text: string }) {
  return (
    <Alert>
      <AlertTitle>{says}</AlertTitle>
    </Alert>
  );
}

/** From and To, two fields of the form's grid. */
export function DayFilters({
  filters,
  onChange,
}: {
  readonly filters: Days;
  readonly onChange: ApplyFilters<Days>;
}) {
  const id = useId();
  return (
    <>
      <Field label={t("list.from")} htmlFor={`${id}-from`}>
        <DayInput
          id={`${id}-from`}
          value={filters.from}
          max={filters.to}
          onCommit={(from) => onChange({ from }, true)}
        />
      </Field>
      <Field label={t("list.to")} htmlFor={`${id}-to`}>
        <DayInput
          id={`${id}-to`}
          value={filters.to}
          min={filters.from}
          invalid={badRange(filters)}
          onCommit={(to) => onChange({ to }, true)}
        />
      </Field>
    </>
  );
}

/** A filter of more than one control, named by its label. */
export function GroupField({
  label,
  className,
  children,
}: {
  readonly label: string;
  readonly className?: string | undefined;
  /** The controls; `id` is the label's. */
  readonly children: (id: string) => ReactNode;
}) {
  const id = useId();
  return (
    <div className={cn("flex min-w-0 flex-col gap-1.5", className)}>
      <span id={id} className="font-medium text-sm">
        {label}
      </span>
      {children(id)}
    </div>
  );
}

/** At most `max` people, picked through the member search. */
export function MemberFilter({
  label,
  value,
  people,
  max,
  onChange,
  className,
}: {
  readonly label: string;
  readonly value: readonly string[];
  readonly people: People;
  readonly max: number;
  readonly onChange: (ids: readonly string[]) => void;
  readonly className?: string;
}) {
  return (
    <GroupField label={label} className={className}>
      {(id) => (
        <MemberPicker
          id={`${id}-add`}
          labelId={id}
          value={value}
          people={people}
          max={max}
          onChange={onChange}
        />
      )}
    </GroupField>
  );
}

/** At most `max` channels of `kind`, a channel picker's; picking one more does nothing. */
export function ChannelFilter({
  label,
  kind,
  value,
  max,
  onChange,
}: {
  readonly label: string;
  readonly kind: PickerKind;
  readonly value: readonly string[];
  readonly max: number;
  readonly onChange: (ids: readonly string[]) => void;
}) {
  return (
    <GroupField label={label}>
      {(id) => (
        <ListPicker
          {...kind}
          id={`${id}-add`}
          labelId={id}
          label={label}
          invalid={false}
          describedBy={undefined}
          value={value}
          onChange={(ids) => ids.length <= max && onChange(ids)}
        />
      )}
    </GroupField>
  );
}

/** One of `options`, or `all`. A value from the address that isn't offered stays chosen. */
export function SelectFilter({
  label,
  all,
  options,
  value,
  onChange,
}: {
  readonly label: string;
  readonly all: string;
  readonly options: readonly { readonly value: string; readonly label: string }[];
  readonly value: string;
  readonly onChange: (v: string) => void;
}) {
  const id = useId();
  const offered = value === "" || options.some((o) => o.value === value);
  return (
    <Field label={label} htmlFor={id}>
      <NativeSelect
        id={id}
        className="w-full"
        value={value}
        onChange={(e) => onChange(e.target.value)}
      >
        <NativeSelectOption value="">{all}</NativeSelectOption>
        {!offered && <NativeSelectOption value={value}>{value}</NativeSelectOption>}
        {options.map((o) => (
          <NativeSelectOption key={o.value} value={o.value}>
            {o.label}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </Field>
  );
}

/** Any of `labels`' values, a button each. */
export function ToggleFilter({
  label,
  labels,
  value,
  onChange,
  className,
}: {
  readonly label: string;
  readonly labels: Readonly<Record<string, MessageId>>;
  readonly value: readonly string[];
  readonly onChange: (v: readonly string[]) => void;
  readonly className?: string;
}) {
  return (
    <GroupField label={label} className={className}>
      {(id) => (
        <ToggleGroup
          type="multiple"
          variant="outline"
          size="sm"
          aria-labelledby={id}
          value={[...value]}
          onValueChange={onChange}
          className="flex-wrap justify-start"
        >
          {Object.entries(labels).map(([v, name]) => (
            <ToggleGroupItem key={v} value={v}>
              {t(name)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      )}
    </GroupField>
  );
}
