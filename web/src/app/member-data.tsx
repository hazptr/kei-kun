import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Trash2 } from "lucide-react";
import { type FormEvent, useId, useRef, useState } from "react";
import {
  CapMemberData,
  type DeletedMemberData,
  type DeleteMemberData,
  PathMemberData,
} from "@/api/gen/dashboard";
import { Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { useApi } from "./api";
import { nameOf, useNames } from "./people";
import { useSession } from "./session";
import { t } from "./strings";

/** Delete data on the member page: what the bot keeps about `userId`, once confirmed. */
export function DeleteData({ userId }: { readonly userId: string }) {
  const { me } = useSession();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  if (!me.caps.includes(CapMemberData)) {
    return null;
  }
  return (
    <>
      <Button ref={trigger} variant="outline" size="sm" onClick={() => setOpen(true)}>
        <Trash2 aria-hidden />
        {t("member.deleteData")}
      </Button>
      {/* It stays open while the deletion runs. */}
      <AlertDialog open={open} onOpenChange={(v) => !busy && setOpen(v)}>
        <AlertDialogContent
          className="sm:max-w-md"
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            trigger.current?.focus();
          }}
        >
          <Confirm userId={userId} onBusy={setBusy} onDone={() => setOpen(false)} />
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

function Confirm({
  userId,
  onBusy,
  onDone,
}: {
  readonly userId: string;
  readonly onBusy: (busy: boolean) => void;
  readonly onDone: () => void;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const id = useId();
  const name = nameOf(useNames([userId], {}, true), userId);
  const [moderation, setModeration] = useState(false);
  const send = useMutation({
    mutationFn: () => {
      const body: DeleteMemberData = { moderation };
      return api.send<DeletedMemberData>("POST", PathMemberData.replace("{user}", userId), body);
    },
    onMutate: () => onBusy(true),
    onSettled: () => {
      onBusy(false);
      // Any list may have shown them.
      void queryClient.invalidateQueries();
    },
    onSuccess: (done) => done.problem === "" && onDone(),
  });
  if (send.data !== undefined && send.data.problem !== "") {
    return (
      <>
        <AlertDialogTitle className="break-words">
          {t("member.deleteDataOf", { name })}
        </AlertDialogTitle>
        <AlertDialogDescription role="alert">{send.data.problem}</AlertDialogDescription>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("member.close")}</AlertDialogCancel>
        </AlertDialogFooter>
      </>
    );
  }
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!send.isPending) {
      send.mutate();
    }
  };
  return (
    <form onSubmit={submit} className="flex min-w-0 flex-col gap-4">
      <AlertDialogTitle className="break-words">
        {t("member.deleteDataOf", { name })}
      </AlertDialogTitle>
      <AlertDialogDescription asChild>
        <div className="flex flex-col gap-3 text-left">
          <p>
            <span className="font-medium text-foreground">{t("member.dataGoes")}</span>{" "}
            {t("member.dataGoesList")}
          </p>
          <p>
            <span className="font-medium text-foreground">{t("member.dataStays")}</span>{" "}
            {t("member.dataStaysList")}
          </p>
        </div>
      </AlertDialogDescription>
      <div className="flex items-start gap-2.5">
        <Checkbox
          id={`${id}-moderation`}
          aria-describedby={`${id}-list`}
          className="mt-0.5"
          checked={moderation}
          disabled={send.isPending}
          onCheckedChange={(v) => setModeration(v === true)}
        />
        <div className="flex min-w-0 flex-col pointer-coarse:py-3 text-sm">
          <label htmlFor={`${id}-moderation`} className="font-medium">
            {t("member.dataModeration")}
          </label>
          <span id={`${id}-list`} className="text-muted-foreground">
            {t("member.dataModerationList")}
          </span>
        </div>
      </div>
      <p className="font-medium text-sm">{t("member.dataFinal")}</p>
      {send.error !== null && <Problem error={send.error} />}
      <AlertDialogFooter>
        <AlertDialogCancel type="button" disabled={send.isPending}>
          {t("member.cancel")}
        </AlertDialogCancel>
        <Button type="submit" variant="destructive" disabled={send.isPending}>
          {t("member.delete")}
        </Button>
      </AlertDialogFooter>
    </form>
  );
}
