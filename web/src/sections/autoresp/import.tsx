import { useQueryClient } from "@tanstack/react-query";
import { Navigate } from "react-router";
import {
  ActionConflict,
  ActionSkipped,
  type ImportLine,
  type ImportReport as Report,
} from "@/api/gen/autoresp";
import { useApi } from "@/app/api";
import { useSession } from "@/app/session";
import { list, t } from "@/app/strings";
import { type ImportColumn, ImportFlow, ImportReport } from "@/components/import";
import { Badge } from "@/components/ui/badge";
import { BackLink } from "./back";
import { capImport, importBody, importPath, listPath, sectionKey } from "./model";

// The auto responses import (autoresp.import) on the shared import flow: Carl-bot's triggers,
// Replace differing rules, and the report's columns: the action, the rule, and why it was left
// out or comes switched off, and what was translated.

/** /m/autoresp/import; the list for a viewer without autoresp.import. */
export function ImportPage() {
  const canImport = useSession().me.caps.includes(capImport);
  return canImport ? <RulesImport /> : <Navigate to={listPath} replace />;
}

function RulesImport() {
  const api = useApi();
  const queryClient = useQueryClient();
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <div className="flex flex-col gap-3">
        <BackLink />
        <h1 className="font-semibold text-2xl">{t("autoresp.import.title")}</h1>
      </div>
      <ImportFlow
        formats={[{ value: "carl", label: t("autoresp.import.format.carl") }]}
        replaceLabel={t("autoresp.import.replace")}
        cancelTo={listPath}
        send={(c) => api.send<Report>("POST", importPath, importBody(c.file, c.dryRun, c.replace))}
        // Replaced rules' pages too.
        onImported={() => queryClient.invalidateQueries({ queryKey: sectionKey })}
        report={(r) => (
          <ImportReport
            label={t("autoresp.import.title")}
            report={r}
            counts={t("autoresp.import.counts", {
              created: r.created,
              replaced: r.replaced,
              unchanged: r.unchanged,
              conflicts: r.conflicts,
              skipped: r.skipped,
              off: r.off,
            })}
            lines={r.lines}
            columns={columns()}
          />
        )}
      />
    </div>
  );
}

/** Whether a line's action wants a look: a conflict or a skip. */
function flagged(l: ImportLine): boolean {
  return l.action === ActionConflict || l.action === ActionSkipped;
}

/** The report's columns. */
function columns(): readonly ImportColumn<ImportLine>[] {
  return [
    {
      header: t("autoresp.import.action"),
      className: "whitespace-nowrap px-3 py-2",
      cell: (l) => (
        <Badge variant={flagged(l) ? "destructive" : "outline"}>
          {t(`autoresp.import.action.${l.action}`)}
        </Badge>
      ),
    },
    {
      header: t("autoresp.import.rule"),
      className: "break-words px-3 py-2 font-medium",
      cell: (l) => l.name,
    },
    {
      header: t("autoresp.import.notes"),
      cell: (l) => (
        <div className="flex flex-col gap-1">
          {l.detail !== "" && <span>{l.detail}</span>}
          {l.off.length > 0 && (
            <span>
              <Badge variant="secondary" className="mr-1.5">
                {t("autoresp.import.off")}
              </Badge>
              {list(l.off)}
            </span>
          )}
          {l.translated.length > 0 && (
            <span className="text-muted-foreground">
              {t("autoresp.import.translatedList", { items: list(l.translated) })}
            </span>
          )}
        </div>
      ),
    },
  ];
}
