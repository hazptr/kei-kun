import {
  type FormEvent,
  type ReactNode,
  type RefObject,
  useCallback,
  useId,
  useRef,
  useState,
} from "react";
import { t } from "@/app/strings";
import { Counter, Labelled, Problem } from "@/components/form";
import { type Offers, PostText } from "@/components/post-text/post-text";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";

// The dialogs of staff's actions on a filing and its member.

/** Whether a dialog is open, and its trigger, which gets the focus back. */
export function useDialog() {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const close = useCallback(() => setOpen(false), []);
  return { open, trigger, show: () => setOpen(true), close };
}

/** A dialog that sends one request: it stays open while that runs and when it fails. */
export function ActionDialog({
  title,
  submit,
  ready = true,
  pending,
  error,
  trigger,
  onSubmit,
  onClose,
  children,
}: {
  readonly title: string;
  readonly submit: string;
  readonly ready?: boolean;
  readonly pending: boolean;
  readonly error: unknown;
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onSubmit: () => void;
  readonly onClose: () => void;
  readonly children?: ReactNode;
}) {
  const send = (e: FormEvent) => {
    e.preventDefault();
    if (ready && !pending) {
      onSubmit();
    }
  };
  return (
    <AlertDialog open onOpenChange={(open) => !open && !pending && onClose()}>
      <AlertDialogContent
        aria-describedby={undefined}
        className="sm:max-w-md"
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          trigger.current?.focus();
        }}
      >
        <form onSubmit={send} className="flex min-w-0 flex-col gap-4">
          <AlertDialogTitle className="break-words">{title}</AlertDialogTitle>
          {children}
          {error !== null && <Problem error={error} />}
          <AlertDialogFooter>
            <AlertDialogCancel type="button" disabled={pending}>
              {t("github.cancel")}
            </AlertDialogCancel>
            <Button type="submit" variant="destructive" disabled={!ready || pending}>
              {submit}
            </Button>
          </AlertDialogFooter>
        </form>
      </AlertDialogContent>
    </AlertDialog>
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
