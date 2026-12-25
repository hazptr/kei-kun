import { Counter, describe, Labelled } from "./form";
import { ListPicker, type PickerKind } from "./picker";

export interface ListFieldProps {
  readonly id: string;
  readonly value: readonly string[];
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: string[]) => void;
}

/** A list with the settings pages' picker: how many it has of `max`, or `empty` for none. */
export function ListField({
  id,
  label,
  empty,
  max,
  kind,
  addDisabled,
  value,
  errors,
  onChange,
}: ListFieldProps & {
  readonly label: string;
  readonly empty: string;
  readonly max: number;
  readonly kind: PickerKind;
  readonly addDisabled?: boolean | undefined;
}) {
  return (
    <Labelled
      id={id}
      group
      label={label}
      errors={errors}
      aside={
        value.length === 0 ? (
          <span id={`${id}-aside`} className="text-muted-foreground text-xs">
            {empty}
          </span>
        ) : (
          <Counter id={`${id}-aside`} count={value.length} max={max} />
        )
      }
    >
      <ListPicker
        id={id}
        labelId={`${id}-label`}
        label={label}
        value={value}
        onChange={(v) => onChange([...v])}
        invalid={value.length > max || errors !== undefined}
        describedBy={describe(id, errors)}
        addDisabled={addDisabled}
        {...kind}
      />
    </Labelled>
  );
}
