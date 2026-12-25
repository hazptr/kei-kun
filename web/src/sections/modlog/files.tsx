import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Trash2 } from "lucide-react";
import { useState } from "react";
import type { FileRemoved, MessageFile } from "@/api/gen/modlog";
import { useApi } from "@/app/api";
import { Files } from "@/app/message";
import { useRefusedFocus } from "@/app/refused-focus";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { useFocusBack } from "@/components/focus-back";
import { Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button, buttonVariants } from "@/components/ui/button";
import { messagesKey, removeFilePath } from "./model";

/** Deletes a file's copies for good; Administrators only by default. */
export const capRemoveFiles = "modlog.files.remove";

/** A logged message's files; whoever may remove a copy finds Remove on it. */
export function LogFiles({
  files,
  removed,
}: {
  readonly files: readonly MessageFile[];
  readonly removed?: ReadonlySet<string>;
}) {
  const canRemove = useSession().me.caps.includes(capRemoveFiles);
  return (
    <Files
      files={files}
      {...(removed !== undefined && { removed })}
      action={(f) =>
        canRemove && f.copy?.state === "stored" ? <RemoveFile id={f.id} name={f.filename} /> : null
      }
    />
  );
}

function RemoveFile({ id, name }: { readonly id: string; readonly name: string }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const focusBack = useFocusBack();
  const remove = useMutation({
    mutationFn: () => api.send<FileRemoved>("POST", removeFilePath(id), {}),
    onSuccess: async () => {
      // Every list: the same file may be in another entry, and on the member's page.
      await queryClient.invalidateQueries({ queryKey: messagesKey });
      setOpen(false);
    },
  });
  const focus = useRefusedFocus<HTMLDivElement>(remove.isPending, remove.error);
  return (
    <>
      <Button
        variant="ghost"
        size="icon-sm"
        className="-my-1.5 shrink-0"
        aria-label={t("messages.removeFile", { name })}
        onClick={() => {
          remove.reset();
          setOpen(true);
        }}
      >
        <Trash2 aria-hidden />
      </Button>
      <AlertDialog open={open} onOpenChange={setOpen}>
        <AlertDialogContent {...focusBack} ref={focus.root}>
          <AlertDialogTitle className="break-all">
            {t("messages.removeFileTitle", { name })}
          </AlertDialogTitle>
          <AlertDialogDescription>{t("messages.removeFileText")}</AlertDialogDescription>
          {remove.isError && <Problem error={remove.error} />}
          <AlertDialogFooter>
            <AlertDialogCancel>{t("messages.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              className={buttonVariants({ variant: "destructive" })}
              disabled={remove.isPending}
              onClick={(e) => {
                e.preventDefault(); // open until it is gone, or says why not
                // It takes clicks while it closes.
                if (open) {
                  focus.saves();
                  remove.mutate();
                }
              }}
            >
              {t("messages.remove")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
