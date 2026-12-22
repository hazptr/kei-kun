import { useMutation } from "@tanstack/react-query";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { Link } from "react-router";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";

// What the sections' imports share (tags, auto responses): a file and its format, an optional
// Replace, Dry run for the report, then Import, which runs the same file and choices; and the
// report's head (written or not, the counts, the file's warnings) and table. A section supplies
// the request, its formats and labels, the counts' line and the table's columns.

/** What every import report carries: whether it was a dry run, and the file's warnings. */
export interface ImportOutcome {
  readonly dryRun: boolean;
  readonly warnings: readonly string[];
}

/** The choices an import is sent with. */
export interface ImportChoice<F extends string> {
  readonly file: File;
  readonly format: F;
  readonly dryRun: boolean;
  readonly replace: boolean;
}

/** An import's form and its report: Dry run, then Import, enabled only after a dry run of the
 * same file and choices (changing one drops the report). `send` posts the choice; `onImported`
 * runs after a real import; `report` renders the report below the form. */
export function ImportFlow<F extends string, R extends ImportOutcome>({
  formats,
  replaceLabel,
  cancelTo,
  send,
  onImported,
  report,
}: {
  /** The formats, the first the default, with their labels. */
  readonly formats: readonly { readonly value: F; readonly label: string }[];
  /** The Replace checkbox's label; no checkbox without one. */
  readonly replaceLabel?: string;
  /** Where Cancel goes. */
  readonly cancelTo: string;
  readonly send: (choice: ImportChoice<F>) => Promise<R>;
  readonly onImported?: (report: R) => Promise<void> | void;
  readonly report: (report: R) => ReactNode;
}) {
  const id = useId();
  const [file, setFile] = useState<File | null>(null);
  const [format, setFormat] = useState<F | undefined>(formats[0]?.value);
  const [replace, setReplace] = useState(false);
  const run = useMutation({
    mutationFn: (dryRun: boolean) => {
      if (file === null || format === undefined) {
        return Promise.reject(new Error("no file"));
      }
      return send({ file, format, dryRun, replace });
    },
    onSuccess: async (rep) => {
      if (!rep.dryRun) {
        await onImported?.(rep);
      }
    },
  });
  const changed = () => run.reset();
  const dryRun = (e: FormEvent) => {
    e.preventDefault();
    if (file !== null && !run.isPending) {
      run.mutate(true);
    }
  };
  return (
    <>
      <form onSubmit={dryRun} className="flex flex-col gap-4 rounded-lg border p-4 md:p-6">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-[1fr_12rem]">
          <div className="flex min-w-0 flex-col gap-1.5">
            <label htmlFor={`${id}-file`} className="font-medium text-sm">
              {t("import.file")}
            </label>
            <Input
              id={`${id}-file`}
              type="file"
              accept="application/json,.json"
              onChange={(e) => {
                setFile(e.target.files?.[0] ?? null);
                changed();
              }}
            />
          </div>
          <div className="flex min-w-0 flex-col gap-1.5">
            <label htmlFor={`${id}-format`} className="font-medium text-sm">
              {t("import.format")}
            </label>
            <NativeSelect
              id={`${id}-format`}
              className="w-full"
              value={format}
              onChange={(e) => {
                const next = formats.find((f) => f.value === e.target.value);
                if (next !== undefined) {
                  setFormat(next.value);
                  changed();
                }
              }}
            >
              {formats.map((f) => (
                <NativeSelectOption key={f.value} value={f.value}>
                  {f.label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
        </div>
        {replaceLabel !== undefined && (
          <div className="flex items-center gap-2.5">
            <Checkbox
              id={`${id}-replace`}
              checked={replace}
              onCheckedChange={(v) => {
                setReplace(v === true);
                changed();
              }}
            />
            <label htmlFor={`${id}-replace`} className="font-medium text-sm">
              {replaceLabel}
            </label>
          </div>
        )}
        {run.isError && <Problem error={run.error} />}
        <div className="flex justify-end gap-2">
          <Button asChild variant="outline" size="sm">
            <Link to={cancelTo}>{t("import.cancel")}</Link>
          </Button>
          <Button
            type="submit"
            variant="outline"
            size="sm"
            disabled={file === null || run.isPending}
          >
            {t("import.dryRun")}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={run.data?.dryRun !== true || run.isPending}
            onClick={() => run.mutate(false)}
          >
            {t("import.run")}
          </Button>
        </div>
      </form>
      {run.data !== undefined && report(run.data)}
    </>
  );
}

/** A report table's column: its header and a line's cell. */
export interface ImportColumn<L> {
  readonly header: string;
  readonly cell: (line: L) => ReactNode;
  /** The cell's classes (width, wrapping). */
  readonly className?: string;
}

/** An import's report: whether it wrote, the counts' line, the file's warnings and a line per
 * item in `columns`. */
export function ImportReport<L>({
  label,
  report,
  counts,
  lines,
  columns,
}: {
  readonly label: string;
  readonly report: ImportOutcome;
  readonly counts: string;
  readonly lines: readonly L[];
  readonly columns: readonly ImportColumn<L>[];
}) {
  return (
    <section aria-label={label} className="flex flex-col gap-4">
      <div className="flex flex-col gap-1">
        <p className="font-medium" role="status">
          {t(report.dryRun ? "import.dryRunDone" : "import.done")}
        </p>
        <p className="text-muted-foreground text-sm">{counts}</p>
      </div>
      {report.warnings.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <h2 className="font-medium text-sm">{t("import.warnings")}</h2>
          <ul className="list-disc pl-5 text-sm">
            {report.warnings.map((w, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: warnings repeat and keep their order
              <li key={i} className="break-words">
                {w}
              </li>
            ))}
          </ul>
        </div>
      )}
      <div className="overflow-x-auto rounded-lg border">
        <table className="w-full text-sm">
          <thead className="bg-muted/40 text-left">
            <tr>
              {columns.map((c) => (
                <th key={c.header} className="px-3 py-2 font-medium">
                  {c.header}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y">
            {lines.map((l, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: a name may show twice (an item and its alias)
              <tr key={i} className="align-top">
                {columns.map((c) => (
                  <td key={c.header} className={c.className ?? "px-3 py-2"}>
                    {c.cell(l)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}
