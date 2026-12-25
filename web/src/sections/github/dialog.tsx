import { type ComponentProps, useCallback, useId, useRef, useState } from "react";
import { Counter, Labelled } from "@/components/form";
import { DialogButtons, FormDialog } from "@/components/form-dialog";
import { type Offers, PostText } from "@/components/post-text/post-text";

// The dialogs of staff's actions on a filing and its member.

/** Whether a dialog is open, and its trigger, which gets the focus back. */
export function useDialog() {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const close = useCallback(() => setOpen(false), []);
  return { open, trigger, show: () => setOpen(true), close };
}

/** A FormDialog of one destructive action, `submit` its button. */
export function ActionDialog({
  submit,
  ready = true,
  onSubmit,
  ...dialog
}: Pick<
  ComponentProps<typeof FormDialog>,
  "title" | "pending" | "error" | "trigger" | "onSubmit" | "onClose" | "children"
> & {
  readonly submit: string;
  readonly ready?: boolean;
}) {
  return (
    <FormDialog
      {...dialog}
      onSubmit={() => ready && onSubmit()}
      footer={<DialogButtons submit={submit} ready={ready} pending={dialog.pending} destructive />}
    />
  );
}

/** Whether `text` is at most `max` characters, as the server counts them. */
export function fits(text: string, max: number): boolean {
  return [...text.trim()].length <= max;
}

// GitHub knows no server emoji.
const offers: Offers = { emoji: "standard" };

/** An optional text of at most `max` characters. */
export function TextField({
  label,
  max,
  value,
  onChange,
}: {
  readonly label: string;
  readonly max: number;
  readonly value: string;
  readonly onChange: (v: string) => void;
}) {
  const id = useId();
  return (
    <Labelled
      id={id}
      label={label}
      aside={<Counter id={`${id}-aside`} count={[...value.trim()].length} max={max} />}
      errors={undefined}
    >
      <PostText
        id={id}
        offers={offers}
        aria-describedby={`${id}-aside`}
        aria-invalid={!fits(value, max)}
        value={value}
        onChange={onChange}
        className="max-h-[40vh] min-h-24"
      />
    </Labelled>
  );
}
