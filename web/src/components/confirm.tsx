import type { ReactNode } from "react";
import { t } from "@/app/strings";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { buttonVariants } from "@/components/ui/button";
import { useFocusBack } from "./focus-back";

/**
 * Asks before something is done, and closes with either button: what comes of it is shown on the
 * page. A dialog that stays open while it sends, or whose button can be refused, is its own.
 */
export function ConfirmDialog({
  open,
  title,
  text,
  confirm,
  destructive = false,
  onConfirm,
  onOpenChange,
}: {
  readonly open: boolean;
  readonly title: string;
  readonly text?: ReactNode;
  /** The button's label: what it does. */
  readonly confirm: string;
  /** What is done takes something away. */
  readonly destructive?: boolean;
  readonly onConfirm: () => void;
  readonly onOpenChange: (open: boolean) => void;
}) {
  const focusBack = useFocusBack();
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent
        {...focusBack}
        {...(text === undefined && { "aria-describedby": undefined })}
      >
        <AlertDialogTitle className="break-all">{title}</AlertDialogTitle>
        {text !== undefined && <AlertDialogDescription>{text}</AlertDialogDescription>}
        <AlertDialogFooter>
          <AlertDialogCancel>{t("form.cancel")}</AlertDialogCancel>
          <AlertDialogAction
            className={buttonVariants({ variant: destructive ? "destructive" : "default" })}
            // It takes clicks while it closes: a double click would do it twice.
            onClick={() => open && onConfirm()}
          >
            {confirm}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
