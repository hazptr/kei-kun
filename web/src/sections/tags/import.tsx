import { useQueryClient } from "@tanstack/react-query";
import { Navigate } from "react-router";
import type { ImportLine, ImportReport as Report } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { useSession } from "@/app/session";
import { list, type MessageId, t } from "@/app/strings";
import { type ImportColumn, ImportFlow, ImportReport } from "@/components/import";
import { Badge } from "@/components/ui/badge";
import { BackLink } from "./back";
import { capImport, importBody, importFormats, importPath, listKey, listPath } from "./model";

// The tags import (tags.import) on the shared import flow: Carl-bot's tags or a kei-kun export,
// Replace differing tags, and the report's columns: the action, the tag, and what was translated
// and why a body needs review.

/** /m/tags/import; the list for a viewer without tags.import. */
export function ImportPage() {
  const canImport = useSession().me.caps.includes(capImport);
  return canImport ? <TagsImport /> : <Navigate to={listPath} replace />;
}

function TagsImport() {
  const api = useApi();
  const queryClient = useQueryClient();
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <div className="flex flex-col gap-3">
        <BackLink />
        <h1 className="font-semibold text-2xl">{t("tags.import.title")}</h1>
      </div>
      <ImportFlow
        formats={importFormats.map((f) => ({ value: f, label: t(`tags.import.format.${f}`) }))}
        replaceLabel={t("tags.import.replace")}
        cancelTo={listPath}
        send={(c) =>
          api.send<Report>("POST", importPath, importBody(c.file, c.format, c.dryRun, c.replace))
        }
        onImported={() => queryClient.invalidateQueries({ queryKey: listKey })}
        report={(r) => (
          <ImportReport
            label={t("tags.import.title")}
            report={r}
            counts={t("tags.import.counts", {
              created: r.created,
              replaced: r.replaced,
              unchanged: r.unchanged,
              conflicts: r.conflicts,
              skipped: r.skipped,
              aliases: r.aliases,
            })}
            lines={r.lines}
            columns={columns()}
          />
        )}
      />
    </div>
  );
}

/** An action's label. */
function actionLabel(action: string): MessageId {
  switch (action) {
    case "created":
      return "tags.import.action.created";
    case "replaced":
      return "tags.import.action.replaced";
    case "unchanged":
      return "tags.import.action.unchanged";
    case "conflict":
      return "tags.import.action.conflict";
    case "skipped":
      return "tags.import.action.skipped";
    case "alias":
      return "tags.import.action.alias";
    default:
      return "tags.import.action.aliasSkipped";
  }
}

/** Whether a line's action wants a look: a conflict or a skip. */
function flagged(l: ImportLine): boolean {
  return l.action === "conflict" || l.action === "skipped" || l.action === "alias skipped";
}

/** The report's columns: the action, the tag, and the detail, translations and review notes. */
function columns(): readonly ImportColumn<ImportLine>[] {
  return [
    {
      header: t("tags.import.action"),
      className: "whitespace-nowrap px-3 py-2",
      cell: (l) => (
        <Badge variant={flagged(l) ? "destructive" : "outline"}>{t(actionLabel(l.action))}</Badge>
      ),
    },
    {
      header: t("tags.import.tag"),
      className: "break-words px-3 py-2 font-medium",
      cell: (l) => l.name,
    },
    {
      header: t("tags.import.notes"),
      cell: (l) => (
        <div className="flex flex-col gap-1">
          {l.detail !== "" && <span>{l.detail}</span>}
          {l.translated.length > 0 && (
            <span className="text-muted-foreground">
              {t("tags.import.translatedList", { items: list(l.translated) })}
            </span>
          )}
          {l.review.length > 0 && (
            <span>
              <Badge variant="secondary" className="mr-1.5">
                {t("tags.import.review")}
              </Badge>
              {list(l.review)}
            </span>
          )}
        </div>
      ),
    },
  ];
}
