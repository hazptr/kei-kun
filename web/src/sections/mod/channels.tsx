import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Lock, LockOpen, type LucideIcon, Timer, Trash2 } from "lucide-react";
import { type ComponentType, memo, type ReactNode, useId, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import {
  ActionLock,
  ActionLockdown,
  ActionPurge,
  ActionSlowmode,
  ActionUnlock,
  type Channel,
  type ChannelAction,
  type ChannelActions,
  type ChannelLock,
  type Channels,
  LockActive,
  type LockdownResult,
  MaxFilterIDs,
} from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import {
  type ApplyFilters,
  ChannelFilter,
  type FilterChips,
  MemberFilter,
  ToggleFilter,
  useListFilters,
} from "@/app/filters";
import { FilterBar, ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { memberPath, nameOf, type People, PersonName, useListPeople } from "@/app/people";
import { pollEvery, pollMs, slowPollMs } from "@/app/query";
import { SearchBox } from "@/app/search";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { type MessageId, t } from "@/app/strings";
import { ChannelIcon, channelsKind, listStatus, type PickerKind } from "@/components/picker";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import {
  type ChannelDialogProps,
  LockDialog,
  PurgeDialog,
  SlowmodeDialog,
  UnlockDialog,
} from "./channel-dialogs";
import {
  type ChannelFilters,
  type ChannelNode,
  capMessages,
  channelActionLabels,
  channelFilters,
  channelsKey,
  channelsPath,
  channelTree,
  delayText,
  deletedText,
  hasLock,
  historyKey,
  historyQuery,
  labelOfOnly,
  lockdownText,
  lockState,
  purgedMessagesPath,
  stateOf,
  untilText,
  whereOf,
} from "./channels-model";
import { LockdownButton, LockdownCard } from "./lockdown";
import { labelOf } from "./model";

// The Channels page (ADR 0025 §10): the server's channels with what the viewer may do in each, and
// what staff did to them.

const noChannels: readonly Channel[] = [];
const moving = (c: Channel) => c.lock !== null && c.lock.state !== LockActive;

/** /m/mod/channels: the search, the channels and the history. */
export function ChannelsPage() {
  const api = useApi();
  const { filters, apply, chips } = useListFilters(channelFilters);
  const query = useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    // Soon again while a lock is being made or taken back.
    refetchInterval: pollEvery((data: Channels) =>
      data.channels.some(moving) ? pollMs : slowPollMs,
    ),
  });
  const channels = query.data?.channels ?? noChannels;
  return (
    <div className="flex flex-col gap-8">
      <section className="flex flex-col gap-4">
        <div className="flex justify-end empty:hidden">
          <LockdownButton />
        </div>
        <LockdownCard />
        <SearchBox
          label={t("mod.searchChannels")}
          value={filters.q}
          onSearch={(q, replace) => apply({ q }, replace)}
        />
        {query.data !== undefined ? (
          <ChannelList channels={channels} q={filters.q} />
        ) : query.isPending ? (
          <Loading />
        ) : (
          <ErrorState error={query.error} onRetry={() => void query.refetch()} />
        )}
      </section>
      <History
        filters={filters}
        chips={chips}
        channels={channels}
        status={listStatus(query)}
        onChange={apply}
      />
    </div>
  );
}

/** What may be done to a channel, in the row's order. A new one is its entry here. */
const actions: readonly {
  readonly name: string;
  readonly label: (c: Channel) => MessageId;
  readonly of: (c: Channel) => MessageId;
  readonly icon: LucideIcon;
  readonly dialog: ComponentType<ChannelDialogProps>;
}[] = [
  {
    name: ActionSlowmode,
    label: () => "mod.slowmode",
    of: () => "mod.slowmodeOf",
    icon: Timer,
    dialog: SlowmodeDialog,
  },
  {
    name: ActionLock,
    label: (c) => (hasLock(c) ? "mod.lockAgain" : "mod.lock"),
    of: (c) => (hasLock(c) ? "mod.lockAgainOf" : "mod.lockOf"),
    icon: Lock,
    dialog: LockDialog,
  },
  {
    name: ActionUnlock,
    label: () => "mod.unlock",
    of: () => "mod.unlockOf",
    icon: LockOpen,
    dialog: UnlockDialog,
  },
  {
    name: ActionPurge,
    label: () => "mod.purge",
    of: () => "mod.purgeOf",
    icon: Trash2,
    dialog: PurgeDialog,
  },
];

type OpenAction = (action: string, channel: Channel, button: HTMLButtonElement) => void;

/** The channels, and the dialog open on one: it outlives its row. */
function ChannelList({
  channels,
  q,
}: {
  readonly channels: readonly Channel[];
  readonly q: string;
}) {
  const [open, setOpen] = useState<{ action: string; channel: Channel } | undefined>();
  const trigger = useRef<HTMLButtonElement>(null);
  const groups = useMemo(() => channelTree(channels, q), [channels, q]);
  const start: OpenAction = (action, channel, button) => {
    trigger.current = button;
    setOpen({ action, channel });
  };
  const Dialog = actions.find((a) => a.name === open?.action)?.dialog;
  const now = channels.find((c) => c.id === open?.channel.id);
  return (
    <>
      {groups.length === 0 ? (
        <p className="py-8 text-center text-muted-foreground text-sm">{t("list.noMatches")}</p>
      ) : (
        <div className="divide-y rounded-lg border">
          {groups.map((g) => (
            <div key={g.category?.id ?? ""} className="py-1">
              {g.category !== undefined && (
                <h2 className="truncate px-4 pt-2 pb-1 font-medium text-muted-foreground text-xs uppercase">
                  {g.category.name}
                </h2>
              )}
              <ul>
                {g.channels.map((n) => (
                  <ChannelRow key={n.channel.id} node={n} searching={q !== ""} onOpen={start} />
                ))}
              </ul>
            </div>
          ))}
        </div>
      )}
      {open !== undefined && Dialog !== undefined && (
        <Dialog
          channel={now ?? open.channel}
          gone={now === undefined}
          trigger={trigger}
          onClose={() => setOpen(undefined)}
        />
      )}
    </>
  );
}

/** A channel, with its threads behind their count; a search shows those it found. */
function ChannelRow({
  node: { channel, threads },
  searching,
  onOpen,
}: {
  readonly node: ChannelNode;
  readonly searching: boolean;
  readonly onOpen: OpenAction;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const shown = open || searching;
  return (
    <li>
      <Row channel={channel} onOpen={onOpen}>
        {threads.length > 0 && !searching && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="shrink-0 px-2 text-muted-foreground"
            aria-expanded={open}
            aria-controls={open ? id : undefined}
            aria-label={t("mod.threadsOf", { name: channel.name, count: threads.length })}
            onClick={() => setOpen((o) => !o)}
          >
            <ChevronRight aria-hidden className={cn("transition-transform", open && "rotate-90")} />
            {t("mod.threads", { count: threads.length })}
          </Button>
        )}
      </Row>
      {threads.length > 0 && shown && (
        <ul id={id} className="pl-6">
          {threads.map((c) => (
            <li key={c.id}>
              <Row channel={c} onOpen={onOpen} />
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

function Row({
  channel,
  onOpen,
  children,
}: {
  readonly channel: Channel;
  readonly onOpen: OpenAction;
  readonly children?: ReactNode;
}) {
  return (
    <div className="flex min-h-11 items-center gap-2 px-4 py-1 hover:bg-muted/40">
      <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2">
        <span className="flex min-w-0 max-w-full items-center gap-2 text-sm">
          <ChannelIcon type={channel.type} />
          <span className="truncate" title={channel.name}>
            {channel.name}
          </span>
        </span>
        {channel.delay > 0 && (
          <Badge variant="secondary">
            {t("mod.slowmodeIs", { delay: delayText(channel.delay) })}
          </Badge>
        )}
        {channel.lock !== null && <LockBadge lock={channel.lock} />}
        {children}
      </span>
      {actions
        .filter((a) => channel.actions.includes(a.name))
        .map(({ name, label, of, icon: Icon }) => (
          <Button
            key={name}
            type="button"
            variant="outline"
            size="sm"
            aria-label={t(of(channel), { name: channel.name })}
            className="max-sm:size-9 max-sm:px-0"
            onClick={(e) => onOpen(name, channel, e.currentTarget)}
          >
            <Icon aria-hidden />
            <span className="max-sm:hidden">{t(label(channel))}</span>
          </Button>
        ))}
    </div>
  );
}

/** A lock's state, and when it ends if it does. */
export function LockBadge({ lock }: { readonly lock: ChannelLock }) {
  const state = lockState(lock);
  return (
    <Badge variant="secondary" className="h-auto min-h-5 max-w-full shrink whitespace-normal">
      {lock.endsAt === null ? state : t("mod.stateCause", { state, cause: untilText(lock.endsAt) })}
    </Badge>
  );
}

/** What staff did to channels, newest first. */
function History({
  filters,
  chips,
  channels,
  status,
  onChange,
}: {
  readonly filters: ChannelFilters;
  readonly chips: FilterChips<ChannelFilters>;
  readonly channels: readonly Channel[];
  readonly status: "pending" | "error" | "success";
  readonly onChange: ApplyFilters<ChannelFilters>;
}) {
  const isMobile = useIsMobile();
  const canRead = useSession().me.caps.includes(capMessages);
  const path = historyQuery(filters);
  const list = useList<ChannelAction, ChannelActions>({
    key: [...historyKey, path],
    path,
    id: (a) => Number(a.id),
  });
  const people = useListPeople(list.pages, filters.moderator);
  const kind = useMemo(
    () =>
      channelsKind(
        channels.map((c, position) => ({ ...c, position })),
        [],
        status,
      ),
    [channels, status],
  );
  const Rows = isMobile ? HistoryCards : HistoryTable;
  const id = useId();
  return (
    <section aria-labelledby={id} className="flex flex-col gap-4">
      <h2 id={id} className="font-semibold text-lg">
        {t("mod.history")}
      </h2>
      <FilterBar
        chips={chips({
          channel: ["mod.channel", kind.nameOf],
          moderator: ["mod.moderator", (v) => nameOf(people, v)],
          action: ["mod.action", (v) => labelOf(channelActionLabels, v)],
        })}
        onClear={() => onChange({ ...channelFilters.none, q: filters.q })}
        form={<HistoryFilters filters={filters} kind={kind} people={people} onChange={onChange} />}
      />
      <ListState list={list}>
        {(items) => <Rows items={items} people={people} canRead={canRead} />}
      </ListState>
    </section>
  );
}

function HistoryFilters({
  filters,
  kind,
  people,
  onChange,
}: {
  readonly filters: ChannelFilters;
  readonly kind: PickerKind;
  readonly people: People;
  readonly onChange: ApplyFilters<ChannelFilters>;
}) {
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
      <ChannelFilter
        label={t("mod.channel")}
        kind={kind}
        value={filters.channel}
        max={MaxFilterIDs}
        onChange={(channel) => onChange({ channel })}
      />
      <MemberFilter
        label={t("mod.moderator")}
        value={filters.moderator}
        people={people}
        max={MaxFilterIDs}
        onChange={(moderator) => onChange({ moderator })}
      />
      <ToggleFilter
        label={t("mod.action")}
        labels={channelActionLabels}
        value={filters.action}
        onChange={(action) => onChange({ action })}
      />
    </div>
  );
}

interface HistoryRowsProps {
  readonly items: readonly ChannelAction[];
  readonly people: People;
  /** Whether the viewer may open the deleted messages. */
  readonly canRead: boolean;
}

interface HistoryRowProps {
  readonly action: ChannelAction;
  readonly moderator: Person | undefined;
  readonly member: Person | undefined;
  readonly canRead: boolean;
}

function rowsOf(Item: ComponentType<HistoryRowProps>, p: HistoryRowsProps) {
  return p.items.map((a) => (
    <Item
      key={a.id}
      action={a}
      moderator={p.people[a.moderatorId]}
      member={p.people[a.purge?.member ?? ""]}
      canRead={p.canRead}
    />
  ));
}

function ActionLabel({ action }: { readonly action: string }) {
  return <Badge variant="secondary">{labelOf(channelActionLabels, action)}</Badge>;
}

function State({ action }: { readonly action: ChannelAction }) {
  const { text, bad } = stateOf(action);
  return <span className={cn(bad ? "text-destructive" : "text-muted-foreground")}>{text}</span>;
}

/** What was asked and done: the delay set, or the messages deleted, linking to them, and what the
 * purge was limited to. */
function Details({
  action: a,
  member,
  canRead,
}: {
  readonly action: ChannelAction;
  readonly member: Person | undefined;
  readonly canRead: boolean;
}) {
  if (a.lockdown !== null) {
    return <LockDetails action={a} lockdown={a.lockdown} />;
  }
  if (a.action === ActionLock || a.action === ActionUnlock) {
    return <LockDetails action={a} />;
  }
  if (a.purge === null) {
    return a.delay !== null && <span>{a.delay === 0 ? t("mod.off") : delayText(a.delay)}</span>;
  }
  const p = a.purge;
  const text = deletedText(a, p);
  const to = purgedMessagesPath(a);
  const limits = [
    ...(p.member !== null
      ? [t("mod.limit", { name: t("mod.member"), value: member?.name || p.member })]
      : []),
    ...(p.only !== "" ? [labelOfOnly(p.only)] : []),
    ...(p.contains !== "" ? [t("mod.limit", { name: t("mod.contains"), value: p.contains })] : []),
  ];
  return (
    <span className="flex min-w-0 flex-col">
      {canRead && to !== undefined ? (
        <Link to={to} className="w-fit underline underline-offset-4">
          {text}
        </Link>
      ) : (
        <span>{text}</span>
      )}
      {limits.map((l) => (
        <span key={l} className="break-words text-muted-foreground text-xs">
          {l}
        </span>
      ))}
    </span>
  );
}

/** A lock's end and reason, and what of the channel's permissions someone else had changed; a
 * lockdown's channels before them. */
function LockDetails({
  action: a,
  lockdown,
}: {
  readonly action: ChannelAction;
  readonly lockdown?: LockdownResult;
}) {
  const lines = [
    ...(lockdown !== undefined ? [lockdownText(a, lockdown)] : []),
    ...(lockdown !== undefined && lockdown.failed > 0
      ? [t("mod.lockdown.failed", { count: lockdown.failed })]
      : []),
    ...(a.endChanged ? [t("mod.endChanged")] : []),
    ...(a.action === ActionLock ? [untilText(a.endsAt)] : []),
    ...(a.action === ActionLockdown && a.endsAt !== null ? [untilText(a.endsAt)] : []),
    ...(a.kept > 0 ? [t("mod.lockKept", { count: a.kept })] : []),
  ];
  return (
    <span className="flex min-w-0 flex-col">
      {lines.map((l) => (
        <span key={l}>{l}</span>
      ))}
      {a.reason !== "" && (
        <span className="break-words text-muted-foreground text-xs">{a.reason}</span>
      )}
    </span>
  );
}

const TableRow = memo(function TableRow({
  action: a,
  moderator,
  member,
  canRead,
}: HistoryRowProps) {
  return (
    <tr className="border-b align-top last:border-b-0">
      <td className="px-4 py-3">
        <ActionLabel action={a.action} />
      </td>
      <td className="truncate px-4 py-3" title={whereOf(a)}>
        {whereOf(a)}
      </td>
      <td className="px-4 py-2">
        <PersonName id={a.moderatorId} person={moderator} to={memberPath(a.moderatorId)} />
      </td>
      <td className="px-4 py-3">
        <Details action={a} member={member} canRead={canRead} />
      </td>
      <td className="px-4 py-3">
        <State action={a} />
      </td>
      <td className="px-4 py-2">
        <When at={a.createdAt} />
      </td>
    </tr>
  );
});

function HistoryTable(p: HistoryRowsProps) {
  return (
    <div className="overflow-x-auto rounded-lg border">
      <table className="w-full table-fixed text-sm">
        <colgroup>
          <col className="w-32" />
          <col />
          <col className="w-44" />
          <col />
          <col className="w-48" />
          <col className="w-32" />
        </colgroup>
        <thead className="border-b text-left text-muted-foreground">
          <tr>
            <th className="px-4 py-3 font-medium">{t("mod.action")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.channel")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.moderator")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.result")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.state")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.when")}</th>
          </tr>
        </thead>
        <tbody>{rowsOf(TableRow, p)}</tbody>
      </table>
    </div>
  );
}

const Card = memo(function Card({ action: a, moderator, member, canRead }: HistoryRowProps) {
  return (
    <li className="flex flex-col gap-1 px-4 py-3 text-sm">
      <div className="flex items-center gap-2">
        <ActionLabel action={a.action} />
        <span className="min-w-0 flex-1 truncate">{whereOf(a)}</span>
        <When at={a.createdAt} />
      </div>
      <Details action={a} member={member} canRead={canRead} />
      <div className="flex items-center justify-between gap-2">
        <PersonName id={a.moderatorId} person={moderator} to={memberPath(a.moderatorId)} />
        <State action={a} />
      </div>
    </li>
  );
});

function HistoryCards(p: HistoryRowsProps) {
  return <ul className="divide-y rounded-lg border">{rowsOf(Card, p)}</ul>;
}
