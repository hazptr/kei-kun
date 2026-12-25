import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, CircleAlert, ExternalLink, Plus, Vote as VoteIcon } from "lucide-react";
import { type ReactNode, useId, useRef, useState } from "react";
import {
  type Added,
  type AddWinner,
  DefaultVoteDays,
  MaxName,
  type StartVote,
  type Vote,
  type VoteCandidate,
  VoteCounting,
  VoteRunning,
  VoteStarting,
  type VoteStopped,
} from "@/api/gen/emoji";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { formatStarted } from "@/app/format";
import { memberPath, PersonName } from "@/app/people";
import { useRefusedFocus } from "@/app/refused-focus";
import { t } from "@/app/strings";
import { ConfirmDialog } from "@/components/confirm";
import { Problem } from "@/components/form";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import {
  listKey,
  maxCandidates,
  stopPath,
  suggestionImage,
  suggestionsKey,
  validName,
  voteDays,
  votesPath,
  winnerPath,
} from "./model";

// The votes on suggestions, on the Vote tab: starting one on those picked, the one that runs, and the result
// of the last with Add.

type People = Readonly<Record<string, Person>>;

/** A suggestion's image and name, whose it is, and `note`. */
export function EmojiLine({
  emoji,
  person,
  note,
}: {
  readonly emoji: Pick<VoteCandidate, "id" | "name" | "hash" | "userId">;
  readonly person: Person | undefined;
  readonly note: ReactNode;
}) {
  return (
    <>
      <img
        src={suggestionImage(emoji)}
        alt=""
        loading="lazy"
        width={40}
        height={40}
        className="size-10 shrink-0 object-contain"
      />
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="truncate font-medium text-sm">{emoji.name}</span>
        <span className="flex min-w-0 items-center gap-1.5 text-muted-foreground text-sm">
          {emoji.userId !== undefined && (
            <PersonName id={emoji.userId} person={person} to={memberPath(emoji.userId)} />
          )}
          <span className="shrink-0 not-first:before:mr-1.5 not-first:before:content-['·']">
            {note}
          </span>
        </span>
      </div>
    </>
  );
}

/** Reads the suggestions and the votes again. */
function useReload() {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: suggestionsKey });
}

/** A start of a vote and its days. It outlives StartVoteForm, which goes while the list shows the vote as
 * starting. `onStarted`: the form goes, and the focus with it. */
export function useStartVote(onStarted: () => void) {
  const api = useApi();
  const reload = useReload();
  const [days, setDays] = useState<number>(DefaultVoteDays);
  const start = useMutation({
    mutationFn: (picked: readonly number[]) =>
      api.send<Vote>("POST", votesPath, { ids: [...picked], days } satisfies StartVote),
    onSuccess: async () => {
      await reload();
      onStarted();
    },
    onError: reload,
  });
  const focus = useRefusedFocus<HTMLDivElement>(start.isPending, start.error);
  return { days, setDays, start, focus };
}

/** Runs for and Start vote, for the suggestions picked: ten at most. */
export function StartVoteForm({
  picked,
  starting: { days, setDays, start, focus },
}: {
  readonly picked: readonly number[];
  readonly starting: ReturnType<typeof useStartVote>;
}) {
  const id = useId();
  return (
    <div ref={focus.root} className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <label htmlFor={id} className="text-sm">
            {t("emoji.runsFor")}
          </label>
          <NativeSelect
            id={id}
            value={days}
            disabled={start.isPending}
            onChange={(e) => setDays(Number(e.target.value))}
          >
            {voteDays.map(([n, label]) => (
              <NativeSelectOption key={n} value={n}>
                {t(label)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        <div className="flex items-center gap-2">
          {picked.length > maxCandidates && (
            <span className="text-muted-foreground text-sm">
              {t("emoji.atMost", { count: maxCandidates })}
            </span>
          )}
          <Button
            type="button"
            disabled={picked.length === 0 || picked.length > maxCandidates || start.isPending}
            onClick={() => focus.send(() => start.mutate(picked))}
          >
            <VoteIcon aria-hidden />
            {start.isPending ? t("emoji.starting") : t("emoji.startVote")}
          </Button>
        </div>
      </div>
    </div>
  );
}

function PollLink({ url }: { readonly url: string }) {
  return (
    <Button asChild variant="outline" size="sm">
      <a href={url} target="_blank" rel="noopener noreferrer">
        <ExternalLink aria-hidden />
        {t("emoji.openPoll")}
        <span className="sr-only">{t("link.newTab")}</span>
      </a>
    </Button>
  );
}

/** A vote's heading with when it ends or ended, its buttons, and its candidates. */
function VoteCard({
  title,
  when,
  buttons,
  children,
}: {
  readonly title: string;
  readonly when: ReactNode;
  readonly buttons: ReactNode;
  readonly children: ReactNode;
}) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-baseline gap-x-2">
          <h2 id={id} className="font-medium text-sm">
            {title}
          </h2>
          <span className="text-muted-foreground text-sm">{when}</span>
        </div>
        <div className="flex gap-2">{buttons}</div>
      </div>
      {children}
    </section>
  );
}

/** The stop of a vote, by its ID. It outlives CurrentVote, which goes with a vote whose poll was deleted. */
export function useStopVote() {
  const api = useApi();
  const reload = useReload();
  return useMutation({
    mutationFn: (id: number) => api.send<VoteStopped>("POST", stopPath(id), {}),
    onSettled: reload,
  });
}

/** The vote that isn't over: its poll, its end and Stop. */
export function CurrentVote({
  vote,
  people,
  stop,
}: {
  readonly vote: Vote;
  readonly people: People;
  readonly stop: ReturnType<typeof useStopVote>;
}) {
  const [asking, setAsking] = useState(false);
  const when =
    vote.state === VoteStarting ? (
      t("emoji.starting")
    ) : vote.state === VoteCounting ? (
      t("emoji.counting")
    ) : (
      <time dateTime={vote.endsAt}>
        {t("emoji.voteEnds", { time: formatStarted(vote.endsAt) })}
      </time>
    );
  return (
    <VoteCard
      title={t("emoji.vote")}
      when={when}
      buttons={
        <>
          {vote.url !== "" && <PollLink url={vote.url} />}
          {vote.state === VoteRunning && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={stop.isPending}
              onClick={() => setAsking(true)}
            >
              {t("emoji.stop")}
            </Button>
          )}
        </>
      }
    >
      {vote.problem !== "" && (
        <Alert>
          <CircleAlert aria-hidden />
          <AlertTitle className="break-words">{vote.problem}</AlertTitle>
        </Alert>
      )}
      <ul className="divide-y rounded-lg border">
        {vote.candidates.map((c) => (
          <li key={c.id} className="flex items-center gap-3 px-4 py-3">
            <EmojiLine
              emoji={c}
              person={c.userId === undefined ? undefined : people[c.userId]}
              note={c.animated ? t("emoji.animated") : t("emoji.static")}
            />
          </li>
        ))}
      </ul>
      <ConfirmDialog
        open={asking}
        title={t("emoji.stopAsk")}
        confirm={t("emoji.stop")}
        destructive
        onConfirm={() => stop.mutate(vote.id)}
        onOpenChange={setAsking}
      />
    </VoteCard>
  );
}

/** The result of the last vote, most votes first, each with Add. */
export function LastVote({ vote, people }: { readonly vote: Vote; readonly people: People }) {
  return (
    <VoteCard
      title={t("emoji.lastVote")}
      when={
        <time dateTime={vote.endsAt}>
          {t("emoji.voteEnded", { time: formatStarted(vote.endsAt) })}
        </time>
      }
      buttons={<PollLink url={vote.url} />}
    >
      <ul aria-label={t("emoji.lastVote")} className="divide-y rounded-lg border">
        {vote.candidates.map((c) => (
          <WinnerRow
            key={c.id}
            candidate={c}
            person={c.userId === undefined ? undefined : people[c.userId]}
          />
        ))}
      </ul>
    </VoteCard>
  );
}

/** One emoji of the result. Once Add was refused its name can be changed. */
function WinnerRow({
  candidate: c,
  person,
}: {
  readonly candidate: VoteCandidate;
  readonly person: Person | undefined;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const reload = useReload();
  // Once added the button goes, and the focus with it: Added takes it.
  const refocus = useRef(false);
  const [name, setName] = useState<string | undefined>();
  const add = useMutation({
    mutationFn: () =>
      api.send<Added>("POST", winnerPath(c.id), { name: name ?? c.name } satisfies AddWinner),
    onSuccess: () => {
      refocus.current = true;
      setName(undefined);
    },
    onError: () => setName((n) => n ?? c.name),
    onSettled: () => Promise.all([reload(), queryClient.invalidateQueries({ queryKey: listKey })]),
  });
  const focus = useRefusedFocus<HTMLLIElement>(add.isPending, add.error);
  const added = c.added || add.isSuccess;
  const ok = name === undefined || validName(name);
  return (
    <li ref={focus.root} className="flex flex-col gap-2 px-4 py-3">
      <div className="flex items-center gap-3">
        <EmojiLine emoji={c} person={person} note={t("emoji.votes", { count: c.votes })} />
        {added ? (
          <span
            ref={(el) => {
              if (el !== null && refocus.current) {
                refocus.current = false;
                el.focus({ preventScroll: true });
              }
            }}
            tabIndex={-1}
            className="flex shrink-0 items-center gap-1.5 text-sm outline-none"
          >
            <Check aria-hidden className="size-4" />
            {t("emoji.added")}
          </span>
        ) : (
          <Button
            type="button"
            variant="outline"
            size="sm"
            aria-label={t("emoji.addOf", { emoji: c.name })}
            disabled={!ok || add.isPending}
            onClick={() => focus.send(add.mutate)}
          >
            <Plus aria-hidden />
            {t("emoji.add")}
          </Button>
        )}
      </div>
      {!added && name !== undefined && (
        <Input
          className="font-mono sm:max-w-64"
          aria-label={t("emoji.nameOf", { emoji: c.name })}
          aria-invalid={!ok}
          placeholder={t("emoji.nameHint")}
          maxLength={MaxName}
          autoComplete="off"
          spellCheck={false}
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      )}
      {!added && add.isError && <Problem error={add.error} />}
    </li>
  );
}
