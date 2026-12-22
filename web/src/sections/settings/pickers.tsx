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
