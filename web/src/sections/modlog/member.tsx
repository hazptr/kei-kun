import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Check, Copy, ExternalLink } from "lucide-react";
import { useMemo, useState } from "react";
import { Link } from "react-router";
import {
  EventBanned,
  EventJoined,
  EventKicked,
  EventLeft,
  EventRenamed,
  EventUnbanned,
  type MemberEvent,
  type MemberNames,
  type Messages,
  type Profile,
} from "@/api/gen/modlog";
import { useApi } from "@/app/api";
import { ListError, When } from "@/app/list";
import { memberPath, type People, PersonAvatar, PersonName, usePeopleCache } from "@/app/people";
import type { MemberPanelProps } from "@/app/sections";
import { Loading } from "@/app/states";
import { type MessageId, t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { MessageLog } from "./log";
import {
  filterSearch,
  messagesQuery,
  messagesRoute,
  type Names,
  noFilters,
  profilePath,
} from "./model";
import { useChannels } from "./page";

// The Messages section's panels on the member page (ADR 0013 §8): the header (who the person
// is), their timeline (joins, leaves, kicks, bans, unbans, renames) and their latest deleted and
// edited messages.

/** The person's profile: GET /people/{id}, its events continued with ?before=. */
function useProfile(userId: string) {
  const api = useApi();
  const path = profilePath(userId);
  return useInfiniteQuery({
    queryKey: ["modlog", "person", userId],
    refetchInterval: false, // as useList
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) =>
      api.get<Profile>(
        pageParam === "" ? path : `${path}?before=${encodeURIComponent(pageParam)}`,
        signal,
      ),
    getNextPageParam: (last) => (last.events.next === "" ? undefined : last.events.next),
  });
}

/** The person, from the newest page of their profile. */
export function MemberHeader({ userId }: MemberPanelProps) {
  const query = useProfile(userId);
  const profile = query.data?.pages[0];
  if (profile === undefined) {
    return query.isError ? (
      <ListError error={query.error} onRetry={() => void query.refetch()} />
    ) : (
      <Loading />
    );
  }
  const p = profile.person;
  const named = p.name !== "";
  return (
    <div className="flex flex-col gap-4 sm:flex-row sm:items-start">
      <PersonAvatar id={userId} person={p} className="size-16 text-2xl sm:size-20" />
      <div className="flex min-w-0 flex-1 flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h1 className={cn("truncate font-semibold text-2xl", !named && "font-mono text-xl")}>
            {named ? p.name : userId}
          </h1>
          <Badge variant={profile.inServer ? "secondary" : "outline"}>
            {profile.inServer
              ? t("member.inServer")
              : profile.left
                ? t("member.left")
                : t("member.notInServer")}
          </Badge>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-mono text-muted-foreground text-sm">{userId}</span>
          <CopyId id={userId} />
        </div>
        <dl className="flex flex-wrap gap-x-6 gap-y-1 text-sm">
          {profile.joinedAt !== null && <Fact label="member.joined" at={profile.joinedAt} />}
          <Fact label="member.created" at={profile.createdAt} />
        </dl>
      </div>
      <Button variant="outline" size="sm" asChild className="self-start">
        <a href={`https://discord.com/users/${userId}`} target="_blank" rel="noopener noreferrer">
          <ExternalLink aria-hidden />
          {t("member.openInDiscord")} <span className="sr-only">{t("link.newTab")}</span>
        </a>
      </Button>
    </div>
  );
}

/** A labelled date of the header: the label, and the day with the full time on hover and tap. */
function Fact({ label, at }: { readonly label: MessageId; readonly at: string }) {
  return (
    <div className="flex items-center gap-1.5">
      <dt className="text-muted-foreground">{t(label)}</dt>
      <dd className="m-0">
        <When at={at} />
      </dd>
    </div>
  );
}

/** Copies the ID to the clipboard; says Copied for a moment. */
function CopyId({ id }: { readonly id: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <Button
      variant="ghost"
      size="xs"
      className="h-8 sm:h-6"
      onClick={() => {
        void navigator.clipboard?.writeText(id).then(() => {
          setCopied(true);
          setTimeout(() => setCopied(false), 1500);
        });
      }}
    >
      {copied ? <Check aria-hidden /> : <Copy aria-hidden />}
      {copied ? t("member.copied") : t("member.copyId")}
    </Button>
  );
}

const eventLabels: Readonly<Record<string, MessageId>> = {
  [EventJoined]: "member.event.joined",
  [EventLeft]: "member.event.left",
  [EventKicked]: "member.event.kicked",
  [EventBanned]: "member.event.banned",
  [EventUnbanned]: "member.event.unbanned",
  [EventRenamed]: "member.event.renamed",
};

const eventTones: Readonly<Record<string, string>> = {
  [EventJoined]: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-400",
  [EventKicked]: "bg-amber-500/15 text-amber-700 dark:text-amber-400",
  [EventBanned]: "bg-destructive/15 text-destructive",
};

/** The name a server showed for names: the nickname, else the display name, else the username. */
function shown(n: MemberNames): string {
  return n.nick ?? n.globalName ?? n.username;
}

/** The person's member history, newest first, with Load more. */
export function MemberTimeline({ userId, hasSection }: MemberPanelProps) {
  const query = useProfile(userId);
  const cases = hasSection("mod");
  const pages = query.data?.pages;
  const people = useMemo<People>(
    () => Object.assign({}, ...(pages?.map((p) => p.people) ?? [])),
    [pages],
  );
  usePeopleCache(people);
  if (pages === undefined) {
    return query.isError ? (
      <ListError error={query.error} onRetry={() => void query.refetch()} />
    ) : (
      <Loading />
    );
  }
  const events = pages.flatMap((p) => p.events.items);
  return (
    <div className="flex flex-col gap-4">
      {events.length === 0 ? (
        <p className="py-4 text-center text-muted-foreground text-sm">{t("list.noResults")}</p>
      ) : (
        <ol className="flex flex-col rounded-lg border">
          {events.map((e) => (
            <li key={e.id} className="border-b last:border-b-0">
              <EventItem event={e} people={people} cases={cases} />
            </li>
          ))}
        </ol>
      )}
      {query.isFetchNextPageError && (
        <ListError error={query.error} onRetry={() => void query.fetchNextPage()} />
      )}
      {query.hasNextPage && (
        <div className="flex justify-center">
          <Button
            variant="outline"
            size="sm"
            disabled={query.isFetchingNextPage}
            onClick={() => void query.fetchNextPage()}
          >
            {t("list.loadMore")}
          </Button>
        </div>
      )}
    </div>
  );
}

interface EventProps {
  readonly event: MemberEvent;
  readonly people: People;
  /** The Moderation section is there: case numbers link to it. */
  readonly cases: boolean;
}

function EventItem({ event: e, people, cases }: EventProps) {
  const label = eventLabels[e.kind];
  return (
    <article className="flex flex-col gap-1.5 px-3 py-2.5 sm:px-4">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span
          className={cn(
            "inline-flex h-6 items-center rounded px-2 font-medium text-xs",
            eventTones[e.kind] ?? "bg-muted text-muted-foreground",
          )}
        >
          {label === undefined ? e.kind : t(label)}
        </span>
        {e.rejoin && <Badge variant="outline">{t("member.rejoin")}</Badge>}
        {e.bypass && <Badge variant="outline">{t("member.bypass")}</Badge>}
        {e.pending && <Badge variant="outline">{t("member.pending")}</Badge>}
        {e.case !== null &&
          (cases ? (
            <Link
              to={`/m/mod/cases/${e.case}`}
              className="text-sm underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground"
            >
              {t("member.case", { number: e.case })}
            </Link>
          ) : (
            <span className="text-sm">{t("member.case", { number: e.case })}</span>
          ))}
        <span className="ml-auto">
          <When at={e.at} />
        </span>
      </div>
      {e.before !== null && (
        <p className="break-words text-sm">
          {t("member.renamed", { before: shown(e.before), after: shown(e.names) })}
        </p>
      )}
      {e.moderatorId !== null && (
        <div className="flex min-w-0 items-center gap-1.5 text-sm">
          <span className="text-muted-foreground">{t("mod.moderator")}</span>
          <PersonName
            id={e.moderatorId}
            person={people[e.moderatorId]}
            to={memberPath(e.moderatorId)}
          />
        </div>
      )}
      {e.reason !== null && e.reason !== "" && (
        <p className="break-words text-sm">
          <span className="text-muted-foreground">{t("mod.reason")}</span> {e.reason}
        </p>
      )}
    </article>
  );
}

/** How many of the person's latest messages the panel shows. */
const panelMessages = 10;

/** The person's latest deleted and edited messages (the list's default range), and All messages. */
export function MemberMessages({ userId }: MemberPanelProps) {
  const api = useApi();
  const filters = { ...noFilters, authors: [userId] };
  const path = `${messagesQuery(filters)}&limit=${panelMessages}`;
  const query = useQuery({
    queryKey: ["modlog", "messages", path],
    queryFn: ({ signal }) => api.get<Messages>(path, signal),
    refetchInterval: false, // as useList
    refetchOnWindowFocus: false,
  });
  const channels = useChannels();
  const data = query.data;
  usePeopleCache(data?.people ?? noPeople);
  const names = useMemo(
    (): Names => ({
      people: data?.people ?? {},
      threads: data?.threads ?? {},
      channels: new Map((channels.data?.channels ?? []).map((c) => [c.id, c])),
    }),
    [data, channels.data],
  );
  const search = filterSearch(filters).toString();
  const all = (
    <Button variant="outline" size="sm" asChild className="self-start">
      <Link to={{ pathname: messagesRoute, search }}>{t("member.allMessages")}</Link>
    </Button>
  );
  if (data === undefined) {
    return query.isError ? (
      <ListError error={query.error} onRetry={() => void query.refetch()} />
    ) : (
      <Loading />
    );
  }
  return (
    <div className="flex flex-col gap-3">
      {data.items.length === 0 ? (
        <p className="py-4 text-center text-muted-foreground text-sm">{t("list.noResults")}</p>
      ) : (
        <MessageLog items={data.items} names={names} search={search} />
      )}
      {all}
    </div>
  );
}

const noPeople = {};
