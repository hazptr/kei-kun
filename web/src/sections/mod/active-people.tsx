import { useQuery } from "@tanstack/react-query";
import { TimerOff, Undo2 } from "lucide-react";
import { type ReactNode, type RefObject, useEffect, useId, useRef, useState } from "react";
import {
  type ActionResult,
  ActionTempban,
  ActionTimeout,
  type ActiveBan,
  type ActiveBans,
  type ActiveTimeouts,
} from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { useNow } from "@/app/clock";
import { fullTime, ListState } from "@/app/list";
import { useSortedList } from "@/app/list-data";
import {
  memberPath,
  nameOf,
  type People,
  PersonName,
  usePagePeople,
  usePeopleCache,
} from "@/app/people";
import type { MemberPanelProps } from "@/app/sections";
import { ErrorState, Loading } from "@/app/states";
import { relativeTime, t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { Result, UnbanDialog, UntimeoutDialog } from "./actions";
import { ActionBadge, CaseLink } from "./cases";
import { causeText } from "./channels-model";
import { activeKey, bansPath, timeoutsPath } from "./model";
import { ReasonText } from "./reason";

// Who is timed out and who is banned for a time (ADR 0025 §10): the Active page's lists, and the member
// page's Active panel, one person's.

/** A timeout or a temporary ban, as a row shows it. */
interface Entry {
  readonly kind: typeof ActionTimeout | typeof ActionTempban;
  readonly userId: string;
  readonly endsAt: string;
  readonly case: number | null;
  readonly moderatorId: string | null;
  readonly reason: string;
  readonly cause: string;
  readonly canEnd: boolean;
}

const nobody: People = {};

function useTimeouts(member?: string) {
  const api = useApi();
  const path = timeoutsPath(member);
  return useQuery({
    queryKey: [...activeKey, "timeouts", path],
    queryFn: ({ signal }) => api.get<ActiveTimeouts>(path, signal),
  });
}

function useBans(member?: string) {
  const path = bansPath(member);
  return useSortedList<ActiveBan, ActiveBans>({ key: [...activeKey, "bans", path], path });
}

const timeoutEntries = (data: ActiveTimeouts | undefined): Entry[] =>
  (data?.items ?? []).map(({ canLift, ...e }) => ({
    ...e,
    kind: ActionTimeout,
    cause: "",
    canEnd: canLift,
  }));

const banEntry = ({ canUnban, ...e }: ActiveBan): Entry => ({
  ...e,
  kind: ActionTempban,
  canEnd: canUnban,
});

/** The Active page's timeouts, those given outside the bot too. */
export function Timeouts() {
  const query = useTimeouts();
  const { data } = query;
  const entries = timeoutEntries(data);
  const people = data?.people ?? nobody;
  usePeopleCache(people);
  return (
    <Titled
      title={t("mod.timeouts")}
      people={people}
      aside={
        data !== undefined &&
        data.total > entries.length && (
          <span className="text-muted-foreground text-sm">
            {t("mod.shownOf", { shown: entries.length, total: data.total })}
          </span>
        )
      }
    >
      {(end) =>
        data === undefined ? (
          query.isPending ? (
            <Loading />
          ) : (
            <ErrorState error={query.error} onRetry={() => void query.refetch()} />
          )
        ) : entries.length === 0 ? (
          <p className="py-8 text-center text-muted-foreground text-sm">{t("mod.noTimeouts")}</p>
        ) : (
          <Entries entries={entries} people={people} onEnd={end} />
        )
      }
    </Titled>
  );
}

/** The Active page's temporary bans, the first to end first. */
export function Tempbans() {
  const list = useBans();
  const people = usePagePeople(list.pages);
  return (
    <Titled title={t("mod.tempbans")} people={people}>
      {(end) => (
        <ListState list={list} empty={t("mod.noTempbans")}>
          {(items) => <Entries entries={items.map(banEntry)} people={people} onEnd={end} />}
        </ListState>
      )}
    </Titled>
  );
}

/** The member page's Active: the person's timeout and temporary ban. */
export function MemberActive({ userId }: MemberPanelProps) {
  const timeouts = useTimeouts(userId);
  const bans = useBans(userId);
  const entries = [...timeoutEntries(timeouts.data), ...bans.items.map(banEntry)];
  const people = { ...timeouts.data?.people, ...usePagePeople(bans.pages) };
  const { end, result, dialog, top } = useEnding<HTMLDivElement>(people);
  return (
    <div ref={top} tabIndex={-1} className="flex flex-col gap-3 outline-none">
      {result}
      {(timeouts.data === undefined && timeouts.isPending) ||
      (bans.pages === undefined && bans.error === null) ? (
        <Loading />
      ) : timeouts.data === undefined ? (
        <ErrorState error={timeouts.error} onRetry={() => void timeouts.refetch()} />
      ) : bans.pages === undefined ? (
        <ErrorState error={bans.error} onRetry={bans.retry} />
      ) : entries.length === 0 ? (
        <p className="py-8 text-center text-muted-foreground text-sm">{t("mod.nothingActive")}</p>
      ) : (
        <Entries entries={entries} people={people} onEnd={end} own />
      )}
      {dialog}
    </div>
  );
}

type End = (entry: Entry, button: HTMLButtonElement) => void;

/** Untimeout and Unban of a list's rows: the dialog lives beside the list, so it outlives its row. The
 * focus a row takes along goes to `top`. */
function useEnding<T extends HTMLElement>(people: People) {
  const [open, setOpen] = useState<Entry | undefined>();
  const [result, setResult] = useState<ActionResult | undefined>();
  const trigger = useRef<HTMLButtonElement>(null) as RefObject<HTMLButtonElement | null>;
  const top = useRef<T>(null);
  useEffect(() => {
    if (open !== undefined || trigger.current === null || trigger.current.isConnected) {
      return;
    }
    trigger.current = null;
    if (document.activeElement === document.body) {
      top.current?.focus();
    }
  });
  const Dialog = open?.kind === ActionTempban ? UnbanDialog : UntimeoutDialog;
  const end: End = (entry, button) => {
    trigger.current = button;
    setResult(undefined);
    setOpen(entry);
  };
  return {
    top,
    end,
    result: result !== undefined && <Result result={result} />,
    dialog: open !== undefined && (
      <Dialog
        userId={open.userId}
        person={people[open.userId]}
        trigger={trigger}
        onDone={(r) => {
          setResult(r);
          setOpen(undefined);
        }}
        onClose={() => setOpen(undefined)}
      />
    ),
  };
}

/** A list of the Active page under its heading, with what the last Untimeout or Unban did. */
function Titled({
  title,
  people,
  aside,
  children,
}: {
  readonly title: string;
  readonly people: People;
  readonly aside?: ReactNode;
  readonly children: (end: End) => ReactNode;
}) {
  const id = useId();
  const { end, result, dialog, top } = useEnding<HTMLHeadingElement>(people);
  return (
    <section aria-labelledby={id} className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <h2 id={id} ref={top} tabIndex={-1} className="font-semibold text-lg outline-none">
          {title}
        </h2>
        {aside}
        {result}
      </div>
      {children(end)}
      {dialog}
    </section>
  );
}

/** The rows; `own` leaves out who they are about, one person. */
function Entries({
  entries,
  people,
  onEnd,
  own = false,
}: {
  readonly entries: readonly Entry[];
  readonly people: People;
  readonly onEnd: End;
  readonly own?: boolean;
}) {
  return (
    <ul className="divide-y rounded-lg border">
      {entries.map((e) => (
        <EntryRow
          key={`${e.kind} ${e.userId}`}
          entry={e}
          person={people[e.userId]}
          moderator={e.moderatorId === null ? undefined : people[e.moderatorId]}
          onEnd={onEnd}
          own={own}
        />
      ))}
    </ul>
  );
}

function EntryRow({
  entry: e,
  person,
  moderator,
  onEnd,
  own,
}: {
  readonly entry: Entry;
  readonly person: Person | undefined;
  readonly moderator: Person | undefined;
  readonly onEnd: End;
  readonly own: boolean;
}) {
  const now = useNow();
  const ban = e.kind === ActionTempban;
  const over = ban ? t("mod.ending") : t("mod.expired");
  const name = nameOf(person === undefined ? nobody : { [e.userId]: person }, e.userId);
  const Icon = ban ? Undo2 : TimerOff;
  return (
    <li className="flex items-center gap-2 px-4 py-3 text-sm">
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <span className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
          {own ? (
            <ActionBadge action={e.kind} />
          ) : (
            <PersonName id={e.userId} person={person} to={memberPath(e.userId)} />
          )}
          <span title={fullTime(e.endsAt)} className="whitespace-nowrap">
            {Date.parse(e.endsAt) <= now
              ? over
              : t("mod.endsAt", { when: relativeTime(e.endsAt, now) })}
          </span>
          {e.cause !== "" && <span className="text-destructive">{causeText(e.cause)}</span>}
        </span>
        {(e.case !== null || e.moderatorId !== null) && (
          <span className="flex min-w-0 flex-wrap items-center gap-x-3">
            {e.case !== null && <CaseLink n={e.case} search="" />}
            {e.moderatorId !== null && (
              <PersonName id={e.moderatorId} person={moderator} to={memberPath(e.moderatorId)} />
            )}
          </span>
        )}
        {e.reason !== "" && (
          <span className="break-words text-muted-foreground">
            <ReasonText text={e.reason} />
          </span>
        )}
      </div>
      {e.canEnd && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-label={t(ban ? "mod.unbanOf" : "mod.untimeoutOf", { name })}
          className="max-sm:size-9 max-sm:px-0"
          onClick={(ev) => onEnd(e, ev.currentTarget)}
        >
          <Icon aria-hidden />
          <span className="max-sm:hidden">
            {t(ban ? "mod.action.unban" : "mod.action.untimeout")}
          </span>
        </Button>
      )}
    </li>
  );
}
