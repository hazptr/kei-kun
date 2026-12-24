import { useQuery } from "@tanstack/react-query";
import { ChevronLeft, ExternalLink, ListFilter, ShieldAlert } from "lucide-react";
import type { ReactNode } from "react";
import { Link, useLocation, useParams } from "react-router";
import { ActionReason, type Case } from "@/api/gen/mod";
import { useApi } from "@/app/api";
import { useNow } from "@/app/clock";
import { isNotFound } from "@/app/form-base";
import { When } from "@/app/list";
import { memberPath, nameOf, PersonName } from "@/app/people";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { ActionsMenu, EditReasonButton } from "./actions";
import { ActionBadge, type CaseLinkState, Moderator } from "./cases";
import {
  capHits,
  caseKey,
  caseNumber,
  casePath,
  caseQuery,
  casesPath,
  dmLabels,
  endLabels,
  extraHoneypot,
  hitPath,
  labelOf,
  sourceLabels,
} from "./model";
import { ReasonText } from "./reason";

// A case (ADR 0013 §5): what the mod log's post says, with its jump link, the member's other cases
// and what the viewer may do from it (ADR 0025 §10).

/** /m/mod/cases/<n>. */
export function CasePage() {
  const n = caseNumber(useParams().n);
  return n === undefined ? <NotFound /> : <CaseView key={n} n={n} />;
}

function NotFound() {
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-3">
      <BackLink />
      <h1 className="font-semibold text-2xl">{t("state.notFound")}</h1>
    </div>
  );
}

function CaseView({ n }: { readonly n: number }) {
  const api = useApi();
  const query = useQuery({
    queryKey: caseKey(n),
    queryFn: ({ signal }) => api.get<Case>(caseQuery(n), signal),
  });
  if (query.data !== undefined) {
    return <CaseDetail c={query.data} />;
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

/** The back link: to the list the case was opened from, filters kept. */
function BackLink() {
  const state: unknown = useLocation().state;
  const from =
    typeof state === "object" &&
    state !== null &&
    "from" in state &&
    typeof (state as CaseLinkState).from === "string"
      ? (state as CaseLinkState).from
      : "";
  return (
    <Link
      to={`/m/mod/cases${from.startsWith("?") ? from : ""}`}
      className="inline-flex min-h-8 w-fit items-center gap-1 text-muted-foreground text-sm hover:text-foreground"
    >
      <ChevronLeft aria-hidden className="size-4" />
      {t("mod.cases")}
    </Link>
  );
}

function CaseDetail({ c }: { readonly c: Case }) {
  const now = useNow();
  const { me } = useSession();
  const people = c.people;
  // A temporary ban ends when the bot lifts it, not by its time alone.
  const expired = c.action !== "tempban" && c.expiresAt !== null && Date.parse(c.expiresAt) <= now;
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex flex-col gap-3">
        <BackLink />
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="font-semibold text-2xl">{t("mod.case", { number: c.number })}</h1>
          <ActionBadge action={c.action} />
        </div>
        <div className="flex flex-wrap gap-2">
          {c.jumpUrl !== "" && (
            <Button asChild variant="outline" size="sm">
              <a href={c.jumpUrl} target="_blank" rel="noopener noreferrer">
                <ExternalLink aria-hidden />
                {t("link.jump")} <span className="sr-only">{t("link.newTab")}</span>
              </a>
            </Button>
          )}
          <Button asChild variant="outline" size="sm">
            <Link
              to={casesPath({ members: [c.targetId] })}
              aria-label={t("mod.filterMember", { name: nameOf(people, c.targetId) })}
            >
              <ListFilter aria-hidden />
              {t("mod.allCases")}
            </Link>
          </Button>
          {Object.hasOwn(c.extra, extraHoneypot) && me.caps.includes(capHits) && (
            <Button asChild variant="outline" size="sm">
              <Link to={hitPath(c.number)}>
                <ShieldAlert aria-hidden />
                {t("mod.honeypotHit")}
              </Link>
            </Button>
          )}
          {c.actions.includes(ActionReason) && <EditReasonButton c={c} />}
          <ActionsMenu userId={c.targetId} person={people[c.targetId]} allowed={c.actions} />
        </div>
      </div>
      <dl className="grid grid-cols-1 gap-x-6 gap-y-4 rounded-lg border p-4 sm:grid-cols-[8rem_1fr] md:p-6">
        <Row label={t("mod.member")}>
          <span className="inline-flex max-w-full items-center gap-2">
            <PersonName id={c.targetId} person={people[c.targetId]} to={memberPath(c.targetId)} />
            {people[c.targetId]?.left === true && (
              <span className="text-muted-foreground text-xs">{t("people.left")}</span>
            )}
          </span>
        </Row>
        <Row label={t("mod.moderator")}>
          <Moderator id={c.moderatorId} person={people[c.moderatorId ?? ""]} />
        </Row>
        <Row label={t("mod.reason")}>
          {c.reason === "" ? (
            <span className="text-muted-foreground">{t("mod.noReason")}</span>
          ) : (
            <p className="whitespace-pre-wrap break-words">
              <ReasonText text={c.reason} />
            </p>
          )}
        </Row>
        <Row label={t("mod.opened")}>
          <When at={c.createdAt} />
        </Row>
        {c.ended !== null && (
          <Row label={t("mod.ended")}>
            <span className="inline-flex flex-wrap items-center gap-x-2">
              {labelOf(endLabels, c.ended.how)}
              {c.ended.case !== null && (
                <Link to={casePath(c.ended.case)} className="underline underline-offset-4">
                  {t("mod.case", { number: c.ended.case })}
                </Link>
              )}
            </span>
          </Row>
        )}
        {c.ended === null && c.expiresAt !== null && (
          <Row label={expired ? t("mod.expired") : t("mod.ends")}>
            <When at={c.expiresAt} />
          </Row>
        )}
        <Row label={t("mod.source")}>{labelOf(sourceLabels, c.source)}</Row>
        <Row label={t("mod.dm")}>{c.dm === "" ? t("mod.none") : labelOf(dmLabels, c.dm)}</Row>
        {c.reasonEditedBy !== null && c.reasonEditedAt !== null && (
          <Row label={t("mod.edited")}>
            <span className="inline-flex flex-wrap items-center gap-2">
              <PersonName
                id={c.reasonEditedBy}
                person={people[c.reasonEditedBy]}
                to={memberPath(c.reasonEditedBy)}
              />
              <When at={c.reasonEditedAt} />
            </span>
          </Row>
        )}
      </dl>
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
