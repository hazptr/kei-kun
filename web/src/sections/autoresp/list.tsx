import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Ban, Image, Plus, Tag, Upload } from "lucide-react";
import { memo } from "react";
import { Link, useSearchParams } from "react-router";
import {
  type Rule,
  type RuleRow,
  type Rules,
  type SetEnabled,
  type TagRef,
  TagStateMissing,
  TagStateOff,
} from "@/api/gen/autoresp";
import { useApi } from "@/app/api";
import { latest, useInstall } from "@/app/form-base";
import { ListState } from "@/app/list";
import { useSortedList } from "@/app/list-data";
import { SearchBox, searchOf, searchParams } from "@/app/search";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { useRoles } from "./fields";
import {
  capImport,
  capManage,
  enabledPath,
  importPage,
  listKey,
  newPath,
  ruleKey,
  rulePage,
  rulesPath,
  tagLabel,
  typeLabel,
} from "./model";

// The rule list: the search (in the URL), the rules in match order each with its switch, Load
// more.

/** /m/autoresp: the search, Import (with autoresp.import), New rule and the rules. */
export function RulesPage() {
  const { me } = useSession();
  const canManage = me.caps.includes(capManage);
  const canImport = me.caps.includes(capImport);
  const [params, setParams] = useSearchParams();
  const q = searchOf(params);
  const path = rulesPath(q);
  const list = useSortedList<RuleRow, Rules>({ key: [...listKey, path], path });
  const toggle = useToggle();
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-2xl">{t("autoresp.title")}</h1>
        <div className="flex flex-wrap gap-2">
          {canImport && (
            <Button asChild variant="outline" size="sm">
              <Link to={importPage}>
                <Upload aria-hidden />
                {t("autoresp.import")}
              </Link>
            </Button>
          )}
          {canManage && (
            <Button asChild size="sm">
              <Link to={newPath}>
                <Plus aria-hidden />
                {t("autoresp.new")}
              </Link>
            </Button>
          )}
        </div>
      </div>
      <div className="flex flex-col gap-4">
        <SearchBox
          label={t("autoresp.search")}
          value={q}
          onSearch={(next, replace) => setParams(searchParams(next), { replace })}
        />
        {toggle.isError && <Problem error={toggle.error} />}
        <ListState list={list}>
          {(items) => (
            <ul className="divide-y rounded-lg border">
              {items.map((r) => (
                <RuleItem
                  key={r.id}
                  r={r}
                  // The switch shows where it is going until the list is read again.
                  enabled={
                    toggle.isPending && toggle.variables.id === r.id
                      ? !toggle.variables.enabled
                      : r.enabled
                  }
                  busy={toggle.isPending}
                  onToggle={canManage ? toggle.mutate : undefined}
                />
              ))}
            </ul>
          )}
        </ListState>
      </div>
    </div>
  );
}

/** Switches a rule on or off; it settles once the list is read again, after a refusal too: a
 * rule someone changed shows as it is now. */
function useToggle() {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  return useMutation({
    mutationFn: (r: RuleRow) => {
      const body: SetEnabled = { enabled: !r.enabled, baseUpdatedAt: r.updatedAt };
      return api.send<Rule>("PATCH", enabledPath(r.id), body);
    },
    onSuccess: (rule) =>
      install(
        ruleKey(rule.id),
        latest(rule, (r) => r.updatedAt),
      ),
    onSettled: () => queryClient.invalidateQueries({ queryKey: listKey }),
  });
}

/** A rule in the list: its name (opening it), match type, a mark when it reads images, uses and switch (a badge for a viewer
 * who can't change it), its pattern, the response's start or its tag, and the roles it is not for. */
const RuleItem = memo(function RuleItem({
  r,
  enabled,
  busy,
  onToggle,
}: {
  readonly r: RuleRow;
  readonly enabled: boolean;
  readonly busy: boolean;
  readonly onToggle: ((r: RuleRow) => void) | undefined;
}) {
  return (
    <li className="flex flex-col gap-1.5 px-4 py-3 hover:bg-muted/40">
      <div className="flex items-center gap-3">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
          <Link
            to={rulePage(r.id)}
            className="inline-flex min-h-8 items-center break-all font-medium underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground"
          >
            {r.name}
          </Link>
          <Badge variant="outline">{t(typeLabel(r.matchType))}</Badge>
          {r.readsImages && (
            <Image
              role="img"
              aria-label={t("autoresp.readsImages")}
              className="size-4 text-muted-foreground"
            />
          )}
          <span className="whitespace-nowrap text-muted-foreground text-sm tabular-nums sm:ml-auto">
            {t("autoresp.usesCount", { count: r.uses })}
          </span>
        </div>
        {onToggle === undefined ? (
          !enabled && <Badge variant="secondary">{t("autoresp.off")}</Badge>
        ) : (
          <Switch
            aria-label={t("autoresp.enable", { name: r.name })}
            checked={enabled}
            disabled={busy}
            onCheckedChange={() => onToggle(r)}
          />
        )}
      </div>
      <p className="truncate font-mono text-sm">{r.pattern}</p>
      {r.tag === null ? (
        <p className="truncate text-muted-foreground text-sm">{r.preview}</p>
      ) : (
        <RuleTag tag={r.tag} />
      )}
      {r.notForRoles.length > 0 && <NotForRoles ids={r.notForRoles} />}
    </li>
  );
});

/** The tag a rule answers with, or why it can't. */
function RuleTag({ tag }: { readonly tag: TagRef }) {
  const broken = tag.state === TagStateMissing || tag.state === TagStateOff;
  return (
    <Badge variant={broken ? "destructive" : "secondary"} className="max-w-full">
      <Tag aria-hidden />
      <span className="truncate">{tagLabel(tag)}</span>
    </Badge>
  );
}

/** The roles a rule is not for, by name. */
function NotForRoles({ ids }: { readonly ids: readonly string[] }) {
  const { nameOf } = useRoles();
  return (
    <ul aria-label={t("autoresp.notForRoles")} className="flex flex-wrap gap-1">
      {ids.map((id) => (
        <li key={id}>
          <Badge variant="outline" className="gap-1">
            <Ban aria-hidden />
            {nameOf(id)}
          </Badge>
        </li>
      ))}
    </ul>
  );
}
