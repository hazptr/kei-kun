import { Plus } from "lucide-react";
import { t } from "@/app/strings";
import {
  channelsKind,
  ListPicker,
  listStatus,
  type PickerKind,
  rolesKind,
  SinglePicker,
} from "@/components/picker";
import type { Pickers } from "./queries";

/** Channel pickers' options and names (without the "#": the icon marks them), filtered by
 * `types`. */
export function channelKind(pickers: Pickers, types: readonly number[]): PickerKind {
  return channelsKind(pickers.names.channels, types, listStatus(pickers.channels));
}

/** Role pickers' options and names (without the "@" messages use). */
export function roleKind(pickers: Pickers): PickerKind {
  return rolesKind(pickers.names.roles, listStatus(pickers.roles));
}

interface KindPickerProps<V> {
  readonly id: string;
  readonly labelId: string;
  readonly label: string;
  readonly value: V;
  readonly onChange: (v: V) => void;
  readonly pickers: Pickers;
  readonly invalid: boolean;
  readonly describedBy: string | undefined;
}

export function ChannelPicker(
  p: KindPickerProps<string | null> & {
    readonly types: readonly number[];
    readonly unsetOff?: boolean;
  },
) {
  return <SinglePicker {...p} {...channelKind(p.pickers, p.types)} />;
}

export function ChannelsPicker(
  p: KindPickerProps<readonly string[]> & { readonly types: readonly number[] },
) {
  return <ListPicker {...p} {...channelKind(p.pickers, p.types)} />;
}

export function RolePicker(p: KindPickerProps<string | null>) {
  return <SinglePicker {...p} {...roleKind(p.pickers)} />;
}

export function RolesPicker(p: KindPickerProps<readonly string[]>) {
  return <ListPicker {...p} {...roleKind(p.pickers)} />;
}

/** Names compare as the server folds them. */
const folded = (s: string) => s.normalize("NFKC").toLowerCase();
const separator = "|";

/**
 * A text of names with "|" between them, as a list: names are typed, or picked from `offered`. A name
 * is offered as the list spells it when it is there already.
 */
function NamesPicker({
  value,
  onChange,
  offered,
  ...p
}: Omit<KindPickerProps<string>, "pickers"> & {
  readonly offered: readonly string[];
} & Pick<PickerKind, "status" | "addLabel" | "searchLabel">) {
  const names = value
    .split(separator)
    .map((s) => s.trim())
    .filter((s) => s !== "");
  const among = (list: readonly string[], name: string) =>
    list.find((x) => folded(x) === folded(name));
  const options = offered.map((name) => {
    const id = among(names, name) ?? name;
    return { id, name: id, marker: null };
  });
  return (
    <ListPicker
      {...p}
      groups={[{ id: "", options }]}
      value={names}
      onChange={(v) => onChange(v.join(separator))}
      nameOf={(name) => name}
      markerOf={() => null}
      typed={(name) =>
        name.includes(separator) || among([...names, ...offered], name) !== undefined
          ? undefined
          : {
              id: name,
              name: t("settings.addTyped", { name }),
              marker: <Plus aria-hidden className="size-4 shrink-0 text-muted-foreground" />,
            }
      }
    />
  );
}

/** Issue labels: those on the stored issues of `repo`, in any case, are offered. */
export function LabelsPicker(p: KindPickerProps<string> & { readonly repo: string }) {
  const { pickers, repo, ...rest } = p;
  const { labels } = pickers;
  return (
    <NamesPicker
      {...rest}
      offered={
        labels.data?.repositories.find((r) => r.repo === repo.trim().toLowerCase())?.labels ?? []
      }
      status={listStatus(labels)}
      addLabel={t("settings.addLabel")}
      searchLabel={t("settings.searchLabels")}
    />
  );
}

/** The headings of an issue form, which nothing here knows: typed only. */
export function FormFieldsPicker({ pickers: _, ...p }: KindPickerProps<string>) {
  return (
    <NamesPicker
      {...p}
      offered={[]}
      status="success"
      addLabel={t("settings.addField")}
      searchLabel={t("settings.enterField")}
    />
  );
}
