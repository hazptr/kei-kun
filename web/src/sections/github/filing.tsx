import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleX, Eraser, RotateCw } from "lucide-react";
import { useState } from "react";
import { useLocation, useParams } from "react-router";
import {
  ActionClose,
  ActionRemove,
  ActionRetry,
  type CloseFiling,
  type Filing,
  MaxComment,
} from "@/api/gen/filing";
import { useApi } from "@/app/api";
import { useInstall } from "@/app/form-base";
import { When } from "@/app/list";
import { memberPath, PersonName } from "@/app/people";
import { BackLink, Detail, Details, RecordNotFound, RecordPage, RecordState } from "@/app/record";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { BlockControl } from "./block";
import { ActionDialog, fits, TextField, useDialog } from "./dialog";
import {
  closePath,
  commentLabels,
  filingKey,
  filingNumber,
  filingPath,
  filingsKey,
  issuesPath,
  removePath,
  retryPath,
} from "./filings-model";
import { Filer, FilingBadges, type FilingLinkState, IssueLink, isDeleted } from "./issues";

// One filing (ADR 0026 §10, §13): its text as sent, what became of it, and what staff can do.

/** /m/github/issues/<n>. */
export function FilingPage() {
  const n = filingNumber(useParams().n);
  return n === undefined ? <RecordNotFound back={<Back />} /> : <FilingView key={n} n={n} />;
}

function FilingView({ n }: { readonly n: number }) {
  const api = useApi();
  const query = useQuery({
    queryKey: filingKey(n),
    queryFn: ({ signal }) => api.get<Filing>(filingPath(n), signal),
  });
  return (
    <RecordState query={query} back={<Back />}>
      {(filing) => <FilingDetail filing={filing} />}
    </RecordState>
  );
}

/** The back link: to the list the filing was opened from, filters kept. */
function Back() {
  const state = useLocation().state as FilingLinkState | null;
  const from = typeof state?.from === "string" ? state.from : "";
  return (
    <BackLink
      to={from === "" ? issuesPath() : `${issuesPath()}?${from}`}
      label={t("github.issues")}
    />
  );
}

function FilingDetail({ filing: f }: { readonly filing: Filing }) {
  return (
    <RecordPage
      back={<Back />}
      title={t("github.filingNumber", { number: String(f.number) })}
      badges={<FilingBadges filing={f} />}
      head={
        <>
          {f.title !== "" && <p className="break-words font-medium">{f.title}</p>}
          {f.problem !== "" && <p className="break-words text-sm">{f.problem}</p>}
          <Actions filing={f} />
        </>
      }
    >
      <Details>
        <Detail label={t(f.issue === null ? "github.repository.one" : "github.issue")}>
          <IssueLink filing={f} />
        </Detail>
        <Detail label={t("github.form")}>
          <span className="break-words">{f.form}</span>
        </Detail>
        <Detail label={t("github.member")}>
          <Filer filing={f} member={f.people[f.userId]} />
        </Detail>
        <Detail label={t("github.submitted")}>
          <When at={f.submittedAt} />
        </Detail>
        <Act label={t("github.retried")} filing={f} at={f.retriedAt} by={f.retriedBy} />
        <Act label={t("github.ended")} filing={f} at={f.finishedAt} by={null} />
        {(f.labels.length > 0 || f.unlabelled.length > 0) && (
          <Detail label={t("github.labels")}>
            <span className="flex flex-wrap gap-1">
              {f.labels
                .filter((l) => !f.unlabelled.includes(l))
                .map((l) => (
                  <Badge key={l} variant="secondary">
                    {l}
                  </Badge>
                ))}
              {f.unlabelled.map((l) => (
                <Badge key={l} variant="outline">
                  {t("github.unlabelled", { label: l })}
                </Badge>
              ))}
            </span>
          </Detail>
        )}
        <Act label={t("github.closed")} filing={f} at={f.closedAt} by={f.closedBy} />
        {f.comment !== "" && (
          <Detail label={t("github.comment")}>{t(commentLabels[f.comment])}</Detail>
        )}
        <Act label={t("github.textRemoved")} filing={f} at={f.removedAt} by={f.removedBy} />
      </Details>
      <section aria-label={t("github.text")} className="flex min-w-0 flex-col gap-2">
        <h2 className="font-semibold text-lg">{t("github.text")}</h2>
        {f.text === "" ? (
          <p className="text-muted-foreground text-sm">{t("github.noText")}</p>
        ) : (
          // As sent, never rendered: it is a member's.
          <pre className="max-h-[60vh] overflow-auto whitespace-pre-wrap break-words rounded-lg border bg-muted/40 p-4 text-sm">
            {f.text}
          </pre>
        )}
      </section>
      {!isDeleted(f) && <BlockControl userId={f.userId} />}
    </RecordPage>
  );
}

/** When something happened to the filing, and who did it. */
function Act({
  label,
  filing: f,
  at,
  by,
}: {
  readonly label: string;
  readonly filing: Filing;
  readonly at: string | null;
  readonly by: string | null;
}) {
  return at === null ? null : (
    <Detail label={label}>
      <span className="inline-flex max-w-full flex-wrap items-center gap-2">
        {by !== null && <PersonName id={by} person={f.people[by]} to={memberPath(by)} />}
        <When at={at} />
      </span>
    </Detail>
  );
}

/** A POST about the filing, answered with it. A refusal or no clear answer reads it again. */
function useAct(f: Filing, onDone?: () => void) {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  const key = filingKey(f.number);
  return useMutation({
    mutationFn: ({ path, body }: { readonly path: string; readonly body: unknown }) =>
      api.send<Filing>("POST", path, body),
    onSuccess: async (next) => {
      await install<Filing>(key, () => next);
      onDone?.();
    },
    onError: () => void queryClient.invalidateQueries({ queryKey: key }),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: filingsKey }),
  });
}

function Actions({ filing: f }: { readonly filing: Filing }) {
  const retry = useAct(f);
  const closing = useDialog();
  const removing = useDialog();
  const can = (action: string) => f.actions.includes(action);
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap gap-2 empty:hidden">
        {can(ActionRetry) && (
          <Button
            variant="outline"
            size="sm"
            disabled={retry.isPending}
            onClick={() => retry.mutate({ path: retryPath(f.number), body: {} })}
          >
            <RotateCw aria-hidden />
            {t("state.retry")}
          </Button>
        )}
        {can(ActionClose) && (
          <Button ref={closing.trigger} variant="outline" size="sm" onClick={closing.show}>
            <CircleX aria-hidden />
            {t("github.closeIssue")}
          </Button>
        )}
        {can(ActionRemove) && (
          <Button ref={removing.trigger} variant="outline" size="sm" onClick={removing.show}>
            <Eraser aria-hidden />
            {t("github.removeText")}
          </Button>
        )}
      </div>
      {retry.isError && <Problem error={retry.error} />}
      {closing.open && <CloseDialog filing={f} trigger={closing.trigger} onClose={closing.close} />}
      {removing.open && (
        <RemoveDialog filing={f} trigger={removing.trigger} onClose={removing.close} />
      )}
    </div>
  );
}

interface DialogProps {
  readonly filing: Filing;
  readonly trigger: ReturnType<typeof useDialog>["trigger"];
  readonly onClose: () => void;
}

function CloseDialog({ filing: f, trigger, onClose }: DialogProps) {
  const [comment, setComment] = useState("");
  const close = useAct(f, onClose);
  return (
    <ActionDialog
      title={t("github.closeTitle", { issue: `${f.repo}#${f.issue}` })}
      submit={t("github.closeIssue")}
      ready={fits(comment, MaxComment)}
      pending={close.isPending}
      error={close.error}
      trigger={trigger}
      onSubmit={() => {
        const body: CloseFiling = { comment: comment.trim() };
        close.mutate({ path: closePath(f.number), body });
      }}
      onClose={onClose}
    >
      <TextField
        label={t("github.publicComment")}
        max={MaxComment}
        value={comment}
        onChange={setComment}
      />
    </ActionDialog>
  );
}

function RemoveDialog({ filing: f, trigger, onClose }: DialogProps) {
  const remove = useAct(f, onClose);
  return (
    <ActionDialog
      title={t("github.removeTitle", { issue: `${f.repo}#${f.issue}` })}
      submit={t("github.removeText")}
      pending={remove.isPending}
      error={remove.error}
      trigger={trigger}
      onSubmit={() => remove.mutate({ path: removePath(f.number), body: {} })}
      onClose={onClose}
    >
      <p className="text-sm">{t("github.removeKept")}</p>
    </ActionDialog>
  );
}
