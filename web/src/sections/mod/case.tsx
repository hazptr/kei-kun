import { useQuery } from "@tanstack/react-query";
import { ExternalLink, ListFilter, ShieldAlert } from "lucide-react";
import { Link, useLocation, useParams } from "react-router";
import { ActionReason, type Case } from "@/api/gen/mod";
import { useApi } from "@/app/api";
import { useNow } from "@/app/clock";
import { When } from "@/app/list";
import { memberPath, nameOf, PersonName } from "@/app/people";
import { BackLink, Detail, Details, RecordNotFound, RecordPage, RecordState } from "@/app/record";
import { useSession } from "@/app/session";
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
  return n === undefined ? <RecordNotFound back={<Back />} /> : <CaseView key={n} n={n} />;
}

function CaseView({ n }: { readonly n: number }) {
  const api = useApi();
  const query = useQuery({
    queryKey: caseKey(n),
    queryFn: ({ signal }) => api.get<Case>(caseQuery(n), signal),
  });
  return (
    <RecordState query={query} back={<Back />}>
      {(c) => <CaseDetail c={c} />}
    </RecordState>
  );
}

/** The back link: to the list the case was opened from, filters kept. */
function Back() {
  const state: unknown = useLocation().state;
  const from =
    typeof state === "object" &&
    state !== null &&
    "from" in state &&
    typeof (state as CaseLinkState).from === "string"
      ? (state as CaseLinkState).from
      : "";
  return <BackLink to={`/m/mod/cases${from.startsWith("?") ? from : ""}`} label={t("mod.cases")} />;
}

function CaseDetail({ c }: { readonly c: Case }) {
  const now = useNow();
  const { me } = useSession();
  const people = c.people;
  // A temporary ban ends when the bot lifts it, not by its time alone.
  const expired = c.action !== "tempban" && c.expiresAt !== null && Date.parse(c.expiresAt) <= now;
  return (
    <RecordPage
      back={<Back />}
      title={t("mod.case", { number: c.number })}
      badges={<ActionBadge action={c.action} />}
      head={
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
              to={casesPath({ member: [c.targetId] })}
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
      }
    >
      <Details>
        <Detail label={t("mod.member")}>
          <span className="inline-flex max-w-full items-center gap-2">
            <PersonName id={c.targetId} person={people[c.targetId]} to={memberPath(c.targetId)} />
            {people[c.targetId]?.left === true && (
              <span className="text-muted-foreground text-xs">{t("people.left")}</span>
            )}
          </span>
        </Detail>
        <Detail label={t("mod.moderator")}>
          <Moderator id={c.moderatorId} person={people[c.moderatorId ?? ""]} />
        </Detail>
        <Detail label={t("mod.reason")}>
          {c.reason === "" ? (
            <span className="text-muted-foreground">{t("mod.noReason")}</span>
          ) : (
            <p className="whitespace-pre-wrap break-words">
              <ReasonText text={c.reason} />
            </p>
          )}
        </Detail>
        <Detail label={t("mod.opened")}>
          <When at={c.createdAt} />
        </Detail>
        {c.ended !== null && (
          <Detail label={t("mod.ended")}>
            <span className="inline-flex flex-wrap items-center gap-x-2">
              {labelOf(endLabels, c.ended.how)}
              {c.ended.case !== null && (
                <Link to={casePath(c.ended.case)} className="underline underline-offset-4">
                  {t("mod.case", { number: c.ended.case })}
                </Link>
              )}
            </span>
          </Detail>
        )}
        {c.ended === null && c.expiresAt !== null && (
          <Detail label={expired ? t("mod.expired") : t("mod.ends")}>
            <When at={c.expiresAt} />
          </Detail>
        )}
        <Detail label={t("mod.source")}>{labelOf(sourceLabels, c.source)}</Detail>
        <Detail label={t("mod.dm")}>{c.dm === "" ? t("mod.none") : labelOf(dmLabels, c.dm)}</Detail>
        {c.reasonEditedBy !== null && c.reasonEditedAt !== null && (
          <Detail label={t("mod.edited")}>
            <span className="inline-flex flex-wrap items-center gap-2">
              <PersonName
                id={c.reasonEditedBy}
                person={people[c.reasonEditedBy]}
                to={memberPath(c.reasonEditedBy)}
              />
              <When at={c.reasonEditedAt} />
            </span>
          </Detail>
        )}
      </Details>
    </RecordPage>
  );
}
