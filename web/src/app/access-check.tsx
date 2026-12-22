import { Check as CheckIcon, X } from "lucide-react";
import { useId } from "react";
import type { Access, Check } from "@/api/gen/accessapi";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { roleText } from "./access-grants";
import { groupName, useAccessCheck, useAccessHistory } from "./access-model";
import { useNow } from "./clock";
import { MemberSearch, memberPath, nameOf, PersonName } from "./people";
import { ErrorState, Loading } from "./states";
import { list, relativeTime, t } from "./strings";

// The Access page's member check (?check=<id>) and the access group's history.

/** Check a member: the search, then what they hold and why. */
export function CheckPanel({
  access,
  user,
  onPick,
}: {
  readonly access: Access;
  readonly user: string;
  readonly onPick: (id: string) => void;
}) {
  const listboxId = useId();
  const check = useAccessCheck(user);
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("access.checkTitle")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <div className="flex flex-wrap items-start gap-2">
          <div className="min-w-0 flex-1">
            <MemberSearch
              listboxId={listboxId}
              selected={[]}
              full={false}
              max={0}
              multi={false}
              onPick={(p) => onPick(p.id)}
            />
          </div>
          {user !== "" && (
            <Button variant="outline" size="sm" onClick={() => onPick("")}>
              {t("access.checkClear")}
            </Button>
          )}
        </div>
        {user === "" ? null : check.data !== undefined ? (
          <CheckResult access={access} check={check.data} />
        ) : check.isPending ? (
          <Loading />
        ) : (
          <ErrorState error={check.error} onRetry={() => void check.refetch()} />
        )}
      </CardContent>
    </Card>
  );
}

/** Why a member holds a capability: owner, Administrator, groups, roles, @everyone, hand. */
function why(access: Access, c: Check["caps"][number], permission: string): string {
  if (c.owner) {
    return t("access.checkOwner");
  }
  if (c.admin) {
    return t("access.checkAdmin");
  }
  const parts = [
    ...c.groups.map((g) => groupName(access, g)),
    ...c.roles.map((r) => roleText(access, r)),
    ...(c.everyone ? [t("access.checkEveryone")] : []),
    ...(c.hand && permission !== "" ? [permission] : []),
  ];
  return list(parts);
}

function CheckResult({ access, check }: { readonly access: Access; readonly check: Check }) {
  const caps = access.declarers.flatMap((d) => d.caps);
  const scopes = access.declarers.flatMap((d) => d.scopes);
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <PersonName id={check.person.id} person={check.person} to={memberPath(check.person.id)} />
        {check.owner && <Badge variant="secondary">{t("access.checkOwner")}</Badge>}
        {check.admin && <Badge variant="secondary">{t("access.checkAdmin")}</Badge>}
      </div>
      <p className="text-muted-foreground text-sm">
        {t("access.checkGroups", {
          list:
            check.groups.length === 0
              ? t("access.noGroups")
              : list(check.groups.map((g) => groupName(access, g))),
        })}
      </p>
      {check.fallback && <p className="text-destructive text-sm">{t("access.checkFallback")}</p>}
      <ul className="flex flex-col divide-y rounded-md border">
        {check.caps.map((c) => {
          const cap = caps.find((x) => x.id === c.id);
          return (
            <li
              key={c.id}
              className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-sm"
            >
              {c.ok ? (
                <CheckIcon aria-label={t("access.checkYes")} className="size-4 text-green-600" />
              ) : (
                <X aria-label={t("access.checkNo")} className="size-4 text-muted-foreground" />
              )}
              <span className="min-w-0 flex-1">{cap?.label ?? c.id}</span>
              <span className="text-muted-foreground text-xs">
                {c.ok
                  ? why(access, c, cap?.permission ?? "")
                  : c.missing !== ""
                    ? t("access.checkMissing", { permission: c.missing })
                    : ""}
              </span>
            </li>
          );
        })}
        {check.scopes.map((s) => (
          <li key={s.id} className="flex flex-wrap items-center gap-x-3 px-3 py-2 text-sm">
            <Badge variant="outline">{t("settings.scope")}</Badge>
            <span className="min-w-0 flex-1">
              {scopes.find((x) => x.id === s.id)?.label ?? s.id}
            </span>
            <span className="text-muted-foreground text-xs">
              {s.in ? t("access.checkIn") : t("access.checkOut")}
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}

const viaLabels = {
  seed: "settings.via.seed",
  cli: "settings.via.cli",
  dashboard: "settings.via.dashboard",
} as const;

/** The access group's revisions, newest first. */
export function HistoryPanel() {
  const history = useAccessHistory();
  const now = useNow();
  const items = history.data?.pages.flatMap((p) => p.items) ?? [];
  const people = Object.assign({}, ...(history.data?.pages.map((p) => p.people) ?? []));
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("access.history")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {history.isPending ? (
          <Loading />
        ) : history.isError && items.length === 0 ? (
          <ErrorState error={history.error} onRetry={() => void history.refetch()} />
        ) : items.length === 0 ? (
          <p className="text-muted-foreground text-sm">{t("access.historyEmpty")}</p>
        ) : (
          <ol className="flex flex-col divide-y">
            {items.map((r) => {
              const via =
                r.via in viaLabels ? t(viaLabels[r.via as keyof typeof viaLabels]) : r.via;
              return (
                <li key={r.revision} className="flex flex-col gap-1 py-2">
                  <span className="flex flex-wrap items-center gap-2 text-sm">
                    <span className="font-medium">
                      {t("access.revision", { revision: r.revision })}
                    </span>
                    <span className="text-muted-foreground text-xs">
                      {t("access.historyChanged", {
                        who: r.by === "" ? t("access.historySeed") : nameOf(people, r.by),
                        via,
                        when: relativeTime(r.at, now),
                      })}
                    </span>
                  </span>
                  {r.changes.length === 0 ? (
                    <span className="text-muted-foreground text-xs">
                      {t("access.historyNoChanges")}
                    </span>
                  ) : (
                    <ul className="text-xs">
                      {r.changes.map((c, i) => (
                        // biome-ignore lint/suspicious/noArrayIndexKey: a revision's lines never reorder
                        <li key={i}>{c}</li>
                      ))}
                    </ul>
                  )}
                </li>
              );
            })}
          </ol>
        )}
        {history.hasNextPage && (
          <Button
            variant="outline"
            size="sm"
            className="self-start"
            disabled={history.isFetchingNextPage}
            onClick={() => void history.fetchNextPage()}
          >
            {t("list.loadMore")}
          </Button>
        )}
      </CardContent>
    </Card>
  );
}
