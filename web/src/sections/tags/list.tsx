import { Download, Lock, PanelTop, Plus, Trash2, Upload } from "lucide-react";
import { memo, useMemo } from "react";
import { Link, useSearchParams } from "react-router";
import type { Person } from "@/api/gen/people";
import type { Role, TagRow, Tags } from "@/api/gen/tags";
import { ListState, useList, When } from "@/app/list";
import { type People, PersonName } from "@/app/people";
import { SearchBox, searchOf, searchParams } from "@/app/search";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useTagRoles } from "./fields";
import {
  capImport,
  exportPath,
  importPage,
  listKey,
  newPath,
  roleNameOf,
  tagPage,
  tagsQuery,
} from "./model";

// The tag list: the search (in the URL), the tags by primary name, Load more.

/** /m/tags: the search, New tag, Export, Import (with tags.import) and the tags. */
export function TagsPage() {
  const canImport = useSession().me.caps.includes(capImport);
  const [params, setParams] = useSearchParams();
  const q = searchOf(params);
  const path = tagsQuery(q);
  const query = useList<TagRow, Tags>([...listKey, path], path, true, false);
  const pages = query.data?.pages;
  // Named only when a row is restricted.
  const restricted = pages?.some((p) => p.items.some((r) => r.allowedRoles.length > 0)) === true;
  const roles = useTagRoles(restricted).data?.roles;
  // The first page naming a person wins, so Load more keeps the rows' Person objects.
  const people = useMemo<People>(() => {
    const out: Record<string, Person> = {};
    for (const p of pages ?? []) {
      for (const [id, person] of Object.entries(p.people)) {
        out[id] ??= person;
      }
    }
    return out;
  }, [pages]);

  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-2xl">{t("tags.title")}</h1>
        <div className="flex flex-wrap gap-2">
          <Button asChild variant="outline" size="sm">
            <a href={exportPath} download>
              <Download aria-hidden />
              {t("tags.export")}
            </a>
          </Button>
          {canImport && (
            <Button asChild variant="outline" size="sm">
              <Link to={importPage}>
                <Upload aria-hidden />
                {t("tags.import")}
              </Link>
            </Button>
          )}
          <Button asChild size="sm">
            <Link to={newPath}>
              <Plus aria-hidden />
              {t("tags.new")}
            </Link>
          </Button>
        </div>
      </div>
      <div className="flex flex-col gap-4">
        <SearchBox
          label={t("tags.search")}
          value={q}
          onSearch={(next, replace) => setParams(searchParams(next), { replace })}
        />
        <ListState query={query}>
          {(items) => (
            <ul className="divide-y rounded-lg border">
              {items.map((r) => (
                <TagItem key={r.id} r={r} owner={people[r.ownerId]} roles={roles} />
              ))}
            </ul>
          )}
        </ListState>
      </div>
    </div>
  );
}

/** A restricted tag's badges: its allowed roles by name (Deleted role for one the list lacks,
 * the ID while it loads). */
function RolesBadges({
  ids,
  roles,
}: {
  readonly ids: readonly string[];
  readonly roles: readonly Role[] | undefined;
}) {
  return (
    <ul aria-label={t("tags.allowedRoles")} className="flex flex-wrap gap-1">
      {ids.map((id) => (
        <li key={id}>
          <Badge variant="outline" className="gap-1">
            <Lock aria-hidden />
            {roles === undefined ? id : (roleNameOf(roles, id) ?? t("tags.deletedRole"))}
          </Badge>
        </li>
      ))}
    </ul>
  );
}

/** A tag in the list: its name (opening it), aliases, review state, allowed roles, whether it
 * deletes its calls, uses, owner, time, preview. */
const TagItem = memo(function TagItem({
  r,
  owner,
  roles,
}: {
  readonly r: TagRow;
  readonly owner: Person | undefined;
  readonly roles: readonly Role[] | undefined;
}) {
  return (
    <li className="flex flex-col gap-1.5 px-4 py-3 hover:bg-muted/40">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <Link
          to={tagPage(r.id)}
          className="inline-flex min-h-8 items-center break-all font-medium underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground"
        >
          {r.name}
        </Link>
        {r.aliases.length > 0 && (
          <ul aria-label={t("tags.aliases")} className="flex flex-wrap gap-1">
            {r.aliases.map((a) => (
              <li key={a}>
                <Badge variant="outline">{a}</Badge>
              </li>
            ))}
          </ul>
        )}
        {r.review && <Badge variant="secondary">{t("tags.needsReview")}</Badge>}
        {r.embed && (
          <Badge variant="outline" className="gap-1">
            <PanelTop aria-hidden />
            {t("tags.embed")}
          </Badge>
        )}
        {r.allowedRoles.length > 0 && <RolesBadges ids={r.allowedRoles} roles={roles} />}
        {r.deleteCall && (
          <Badge variant="outline" className="gap-1">
            <Trash2 aria-hidden />
            {t("tags.deletesCall")}
          </Badge>
        )}
        <span className="ml-auto flex flex-wrap items-center gap-x-3 gap-y-1">
          <span className="whitespace-nowrap text-muted-foreground text-sm tabular-nums">
            {t("tags.usesCount", { count: r.uses })}
          </span>
          <PersonName id={r.ownerId} person={owner} />
          <When at={r.updatedAt} />
        </span>
      </div>
      {r.preview !== "" && <p className="truncate text-muted-foreground text-sm">{r.preview}</p>}
    </li>
  );
});
