import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronLeft, CircleX, Eraser, RotateCw } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Link, useLocation, useParams } from "react-router";
import {
  ActionClose,
  ActionRemove,
  ActionRetry,
  type CloseFiling,
  type Filing,
  MaxComment,
} from "@/api/gen/filing";
import { useApi } from "@/app/api";
import { isNotFound, useInstall } from "@/app/form-base";
import { When } from "@/app/list";
import { memberPath, PersonName } from "@/app/people";
import { ErrorState, Loading } from "@/app/states";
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
  return n === undefined ? <NotFound /> : <FilingView key={n} n={n} />;
}

function NotFound() {
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-3">
      <BackLink />
      <h1 className="font-semibold text-2xl">{t("state.notFound")}</h1>
    </div>
  );
}

function FilingView({ n }: { readonly n: number }) {
  const api = useApi();
  const query = useQuery({
    queryKey: filingKey(n),
    queryFn: ({ signal }) => api.get<Filing>(filingPath(n), signal),
  });
  if (query.data !== undefined) {
    return <Detail filing={query.data} />;
  }
  if (query.isPending) {
    return <Loading />;
  }
  return isNotFound(query.error) ? (
    <NotFound />
  ) : (
    <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  );
}

/** The back link: to the list the filing was opened from, filters kept. */
function BackLink() {
  const state = useLocation().state as FilingLinkState | null;
  const from = typeof state?.from === "string" ? state.from : "";
  return (
    <Link
      to={from === "" ? issuesPath() : `${issuesPath()}?${from}`}
      className="inline-flex min-h-8 w-fit items-center gap-1 text-muted-foreground text-sm hover:text-foreground"
    >
      <ChevronLeft aria-hidden className="size-4" />
      {t("github.issues")}
    </Link>
  );
}

function Detail({ filing: f }: { readonly filing: Filing }) {
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex min-w-0 flex-col gap-3">
        <BackLink />
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <h1 className="font-semibold text-2xl">
            {t("github.filingNumber", { number: String(f.number) })}
          </h1>
          <FilingBadges filing={f} />
        </div>
        {f.title !== "" && <p className="break-words font-medium">{f.title}</p>}
        {f.problem !== "" && <p className="break-words text-sm">{f.problem}</p>}
        <Actions filing={f} />
      </div>
      <dl className="grid grid-cols-1 gap-x-6 gap-y-4 rounded-lg border p-4 sm:grid-cols-[8rem_1fr] md:p-6">
        <Row label={t(f.issue === null ? "github.repository.one" : "github.issue")}>
          <IssueLink filing={f} />
        </Row>
        <Row label={t("github.form")}>
          <span className="break-words">{f.form}</span>
        </Row>
        <Row label={t("github.member")}>
          <Filer filing={f} member={f.people[f.userId]} />
        </Row>
        <Row label={t("github.submitted")}>
          <When at={f.submittedAt} />
        </Row>
        <Act label={t("github.retried")} filing={f} at={f.retriedAt} by={f.retriedBy} />
        <Act label={t("github.ended")} filing={f} at={f.finishedAt} by={null} />
        {(f.labels.length > 0 || f.unlabelled.length > 0) && (
          <Row label={t("github.labels")}>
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
          </Row>
        )}
        <Act label={t("github.closed")} filing={f} at={f.closedAt} by={f.closedBy} />
        {f.comment !== "" && <Row label={t("github.comment")}>{t(commentLabels[f.comment])}</Row>}
        <Act label={t("github.textRemoved")} filing={f} at={f.removedAt} by={f.removedBy} />
      </dl>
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
    </div>
  );
}

function Row({ label, children }: { readonly label: string; readonly children: ReactNode }) {
  return (
    <div className="contents">
      <dt className="font-medium text-muted-foreground text-sm">{label}</dt>
      <dd className="-mt-3 min-w-0 text-sm sm:mt-0">{children}</dd>
    </div>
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
    <Row label={label}>
      <span className="inline-flex max-w-full flex-wrap items-center gap-2">
        {by !== null && <PersonName id={by} person={f.people[by]} to={memberPath(by)} />}
        <When at={at} />
      </span>
    </Row>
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
