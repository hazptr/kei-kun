import { Check, Lock, Users } from "lucide-react";
import { Link } from "react-router";
import type { ScopeLine } from "@/api/gen/settingsapi";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";

const scopeIds = {
  label: (scope: string) => `scope-${scope.replaceAll(".", "-")}-label`,
  note: (scope: string) => `scope-${scope.replaceAll(".", "-")}-note`,
};

/** One of the module's scopes: its label and the groups assigned to it, read-only, linking to the
 * Access page where they change (ADR 0018 §8). */
export function ScopeRow({
  line,
  showKeys,
}: {
  readonly line: ScopeLine;
  readonly showKeys: boolean;
}) {
  const labelId = scopeIds.label(line.scope);
  const noteId = scopeIds.note(line.scope);
  return (
    <div className="-mx-6 grid gap-3 border-l-2 border-transparent px-6 py-1 md:grid-cols-2 md:gap-8">
      <div className="flex min-w-0 flex-col gap-1">
        <div className="flex flex-wrap items-center gap-2">
          <span id={labelId} className="font-medium text-sm">
            {line.label}
          </span>
          <Badge variant="outline">
            <Users aria-hidden />
            {t("settings.scope")}
          </Badge>
        </div>
        {showKeys && <code className="text-muted-foreground text-xs">{line.scope}</code>}
      </div>
      <div className="flex min-w-0 flex-col gap-1.5">
        <fieldset
          aria-labelledby={labelId}
          aria-describedby={noteId}
          className="m-0 flex min-h-9 min-w-0 items-center gap-2 rounded-md border border-dashed px-2.5 py-1.5 text-sm"
        >
          <span className="flex min-w-0 flex-1 flex-wrap gap-1">
            {line.groups.length === 0 ? (
              <span className="text-muted-foreground">{t("settings.scopeNone")}</span>
            ) : (
              line.groups.map((g) => (
                <Badge key={g} variant="secondary">
                  {g}
                </Badge>
              ))
            )}
          </span>
          <Lock aria-hidden className="size-4 shrink-0 text-muted-foreground" />
        </fieldset>
        <p id={noteId} className="flex flex-wrap gap-x-3 text-muted-foreground text-xs">
          <Link
            to={`/access#${line.scope.split(".")[0]}`}
            className="underline underline-offset-2 hover:text-foreground"
          >
            {t("settings.scopeAccess")}
          </Link>
          {line.isDefault && (
            <span className="inline-flex items-center gap-1">
              <Check aria-hidden className="size-3" />
              {t("settings.scopeDefault")}
            </span>
          )}
        </p>
      </div>
    </div>
  );
}
