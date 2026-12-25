import { memo, useId } from "react";
import {
  type Fix,
  type FixChannel,
  FixResultSent,
  FixResultTrial,
  type FixStatus,
  FixStatusOut,
  FixStatusRemoved,
} from "@/api/gen/github";
import type { Page } from "@/api/gen/webapi";
import { useListFilters } from "@/app/filters";
import { FilterBar, ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import {
  fixesKey,
  fixesPath,
  fixFilters,
  resultLabels,
  statuses,
  statusLabels,
} from "./fixes-model";

/** /m/github/fixes: the closed issues channels asked about, and what they were told (ADR 0027 §6). */
export function FixesPage() {
  const { filters, apply, chips } = useListFilters(fixFilters);
  const isMobile = useIsMobile();
  const path = fixFilters.request(fixesPath, filters);
  const list = useList<Fix, Page<Fix>>({
    key: [...fixesKey, path],
    path,
    id: (f) => f.id,
    newer: (a, b) => {
      const [x, y] = [Date.parse(a.closedAt), Date.parse(b.closedAt)];
      return x === y ? a.id > b.id : x > y;
    },
  });
  const Rows = isMobile ? FixCards : FixTable;
  return (
    <div className="flex flex-col gap-4">
      <FilterBar
        chips={chips({ status: ["github.fixState", (v) => t(statusLabels[v as FixStatus])] })}
        onClear={() => apply(fixFilters.none)}
        form={<StatusFilter status={filters.status} onChange={(status) => apply({ status })} />}
      />
      <ListState list={list}>{(items) => <Rows items={items} />}</ListState>
    </div>
  );
}

function StatusFilter({
  status,
  onChange,
}: {
  readonly status: FixStatus | "";
  readonly onChange: (s: FixStatus | "") => void;
}) {
  const id = useId();
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <span id={id} className="font-medium text-sm">
        {t("github.fixState")}
      </span>
      <ToggleGroup
        type="single"
        variant="outline"
        aria-labelledby={id}
        className="flex-wrap"
        value={status}
        onValueChange={(v) => onChange(statuses.find((s) => s === v) ?? "")}
      >
        {statuses.map((s) => (
          <ToggleGroupItem key={s} value={s}>
            {t(statusLabels[s])}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
    </div>
  );
}

interface RowsProps {
  readonly items: readonly Fix[];
}

function Issue({ fix: f }: { readonly fix: Fix }) {
  return (
    <span className="flex min-w-0 flex-col">
      <a
        href={f.url}
        target="_blank"
        rel="noopener noreferrer"
        className="break-words underline underline-offset-4"
      >
        {f.title}
      </a>
      <span className="break-words text-muted-foreground text-xs">{`${f.repo}#${f.number}`}</span>
    </span>
  );
}

function Status({ fix: f }: { readonly fix: Fix }) {
  const told = f.status === FixStatusOut || f.status === FixStatusRemoved;
  return <Badge variant={told ? "secondary" : "outline"}>{t(statusLabels[f.status])}</Badge>;
}

function Extensions({ fix: f }: { readonly fix: Fix }) {
  return (
    <span className="flex min-w-0 flex-col">
      {f.extensions.map((e) => (
        <span key={`${e.name} ${e.version}`} className="break-words">
          {`${e.name} ${e.version}`}
        </span>
      ))}
    </span>
  );
}

function Channels({ fix: f }: { readonly fix: Fix }) {
  const more = f.total - f.channels.length;
  return (
    <ul className="flex min-w-0 flex-col gap-1">
      {f.channels.map((c) => (
        <li key={c.id} className="flex min-w-0 flex-wrap items-baseline gap-x-2">
          <a
            href={c.jump}
            target="_blank"
            rel="noopener noreferrer"
            className="min-w-0 break-words underline underline-offset-4"
          >
            {c.name || c.id}
          </a>
          <Result channel={c} />
        </li>
      ))}
      {more > 0 && <li className="text-muted-foreground">{t("github.more", { count: more })}</li>}
    </ul>
  );
}

function Result({ channel }: { readonly channel: FixChannel }) {
  const label = resultLabels[channel.result];
  if (label === undefined) {
    return null;
  }
  const well = channel.result === FixResultSent || channel.result === FixResultTrial;
  return (
    <span className={cn("text-xs", well ? "text-muted-foreground" : "text-destructive")}>
      {t(label)}
    </span>
  );
}

const TableRow = memo(function TableRow({ fix: f }: { readonly fix: Fix }) {
  return (
    <tr className="border-b align-top last:border-b-0">
      <td className="px-4 py-3">
        <Issue fix={f} />
      </td>
      <td className="px-4 py-3">
        <Status fix={f} />
      </td>
      <td className="px-4 py-3">
        <Extensions fix={f} />
      </td>
      <td className="px-4 py-2">
        <When at={f.closedAt} />
      </td>
      <td className="px-4 py-2">{f.publishedAt !== null && <When at={f.publishedAt} />}</td>
      <td className="px-4 py-3">
        <Channels fix={f} />
      </td>
    </tr>
  );
});

function FixTable({ items }: RowsProps) {
  return (
    <div className="overflow-x-auto rounded-lg border">
      <table className="w-full min-w-4xl table-fixed text-sm">
        <colgroup>
          <col />
          <col className="w-32" />
          <col className="w-40" />
          <col className="w-32" />
          <col className="w-32" />
          <col className="w-52" />
        </colgroup>
        <thead className="border-b text-left text-muted-foreground">
          <tr>
            <th className="px-4 py-3 font-medium">{t("github.issue")}</th>
            <th className="px-4 py-3 font-medium">{t("github.fixState")}</th>
            <th className="px-4 py-3 font-medium">{t("github.extension")}</th>
            <th className="px-4 py-3 font-medium">{t("github.closed")}</th>
            <th className="px-4 py-3 font-medium">{t("github.published")}</th>
            <th className="px-4 py-3 font-medium">{t("github.channels")}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((f) => (
            <TableRow key={f.id} fix={f} />
          ))}
        </tbody>
      </table>
    </div>
  );
}

const Card = memo(function Card({ fix: f }: { readonly fix: Fix }) {
  return (
    <li className="flex flex-col gap-2 px-4 py-3 text-sm">
      <div className="flex items-center justify-between gap-2">
        <Status fix={f} />
        <When at={f.closedAt} />
      </div>
      <Issue fix={f} />
      <Extensions fix={f} />
      <Channels fix={f} />
    </li>
  );
});

function FixCards({ items }: RowsProps) {
  return (
    <ul className="divide-y rounded-lg border">
      {items.map((f) => (
        <Card key={f.id} fix={f} />
      ))}
    </ul>
  );
}
