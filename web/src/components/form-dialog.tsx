import type { FormEvent, ReactNode, RefObject } from "react";
import { useRefusedFocus } from "@/app/refused-focus";
import { t } from "@/app/strings";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { useFocusBack } from "./focus-back";
import { Problem } from "./form";

/**
 * A dialog that sends a request: it can't be closed while that runs, and stays open when it is
 * refused. The focus goes back to `trigger` once it closes.
 */
export function FormDialog({
  title,
  about,
  focus,
  pending,
  error,
  trigger,
  footer,
  onSubmit,
  onClose,
  children,
}: {
  readonly title: string;
  /** Who or what it is about, under the title. */
  readonly about?: ReactNode;
  /** The ID of the field that gets the focus first; Cancel without it. */
  readonly focus?: string;
  readonly pending: boolean;
  /** The refusal to show above the buttons, or null. */
  readonly error: unknown;
  readonly trigger: RefObject<HTMLButtonElement | null>;
  /** The buttons (DialogButtons). */
  readonly footer: ReactNode;
  /** Sends it, once until the answer; left out when there is nothing to send. */
  readonly onSubmit?: () => void;
  readonly onClose: () => void;
  readonly children?: ReactNode;
}) {
  const back = useFocusBack(trigger);
  const refused = useRefusedFocus<HTMLFormElement>(pending, error);
  const send = (e: FormEvent) => {
    e.preventDefault();
    if (onSubmit !== undefined) {
      refused.send(onSubmit);
    }
  };
  return (
    <AlertDialog open onOpenChange={(open) => !open && !pending && onClose()}>
      <AlertDialogContent
        aria-describedby={undefined}
        className="sm:max-w-md"
        onOpenAutoFocus={(e) => {
          back.onOpenAutoFocus();
          if (focus !== undefined) {
            e.preventDefault();
            document.getElementById(focus)?.focus();
          }
        }}
        onCloseAutoFocus={back.onCloseAutoFocus}
      >
        <form ref={refused.root} onSubmit={send} className="flex min-w-0 flex-col gap-4">
          <div className="flex min-w-0 flex-col gap-1">
            <AlertDialogTitle className="break-words">{title}</AlertDialogTitle>
            {about}
          </div>
          {children}
          {error !== null && <Problem error={error} />}
          <AlertDialogFooter>{footer}</AlertDialogFooter>
        </form>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** Cancel, and the button that sends a FormDialog. */
export function DialogButtons({
  submit,
  ready,
  pending,
  destructive = false,
}: {
  /** The button's label: what it does. */
  readonly submit: string;
  readonly ready: boolean;
  readonly pending: boolean;
  readonly destructive?: boolean;
}) {
  return (
    <>
      <AlertDialogCancel type="button" disabled={pending}>
        {t("form.cancel")}
      </AlertDialogCancel>
      <Button
        type="submit"
        variant={destructive ? "destructive" : "default"}
        disabled={!ready || pending}
      >
        {submit}
      </Button>
    </>
  );
}
