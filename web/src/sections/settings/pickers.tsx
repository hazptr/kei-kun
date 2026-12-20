import {
  Folder,
  Hash,
  Image,
  type LucideIcon,
  Megaphone,
  MessagesSquare,
  Radio,
  Volume2,
} from "lucide-react";
import type { Channel } from "@/api/gen/settingsapi";
import { t } from "@/app/strings";
import {
  ListPicker,
  type OptionGroup,
  type PickerKind,
  type PickerOption,
  rolesKind,
  SinglePicker,
} from "@/components/picker";
import { channelName, type Names } from "./model";
import type { Pickers } from "./queries";

/** Discord's channel type numbers the pickers draw. */
const channelIcons: Readonly<Record<number, LucideIcon>> = {
  2: Volume2,
  4: Folder,
  5: Megaphone,
  13: Radio,
  15: MessagesSquare,
  16: Image,
};
const categoryType = 4;

export function ChannelIcon({ type }: { readonly type: number | undefined }) {
  const Icon = (type !== undefined ? channelIcons[type] : undefined) ?? Hash;
  return <Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />;
}

/**
 * The channels a picker offers, grouped by category in the server's order: channels outside a
 * category first. `types` (Discord's numbers) limits them; categories are offered only when it
 * names them.
 */
export function channelGroups(
  channels: readonly Channel[],
  types: readonly number[],
): OptionGroup[] {
  const offered = (c: Channel) =>
    types.length === 0 ? c.type !== categoryType : types.includes(c.type);
  const option = (c: Channel): PickerOption => ({
    id: c.id,
    name: c.name,
    marker: <ChannelIcon type={c.type} />,
  });
  const byPos = [...channels].sort((a, b) => a.position - b.position);
  const categories = byPos.filter((c) => c.type === categoryType);
  const known = new Set(categories.map((c) => c.id));
  const top = byPos.filter(
    (c) => offered(c) && (c.type === categoryType || c.parentId === null || !known.has(c.parentId)),
  );
  const out: OptionGroup[] = [];
  if (top.length > 0) {
    out.push({ id: "", options: top.map(option) });
  }
  for (const cat of categories) {
    const children = byPos.filter(
      (c) => c.parentId === cat.id && c.type !== categoryType && offered(c),
    );
    if (children.length > 0) {
      out.push({ id: cat.id, heading: cat.name, options: children.map(option) });
    }
  }
  return out;
}

/** Channel pickers' options and names (without the "#": the icon marks them), filtered by
 * `types`. */
export function channelKind(pickers: Pickers, types: readonly number[]): PickerKind {
  const { names, channels } = pickers;
  return {
    groups: channelGroups(names.channels, types),
    status: channels.status,
    nameOf: (id: string) => bareChannelName(names, id),
    markerOf: (id: string) => <ChannelIcon type={names.channels.find((c) => c.id === id)?.type} />,
    addLabel: t("settings.addChannel"),
    searchLabel: t("settings.searchChannels"),
  };
}

/** Role pickers' options and names (without the "@" messages use). */
export function roleKind(pickers: Pickers): PickerKind {
  return rolesKind(pickers.names.roles, pickers.roles.status);
}

/** A channel's name without the "#": its icon marks it. */
function bareChannelName(names: Names, id: string): string {
  return channelName(names, id).replace(/^#/, "");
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
