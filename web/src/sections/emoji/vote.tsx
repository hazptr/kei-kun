import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Hash } from "lucide-react";
import { type ReactNode, useId, useRef, useState } from "react";
import { Link } from "react-router";
import {
  type Declined,
  type DeclinedMany,
  type DeclineSuggestions,
  type Suggestion,
  type Suggestions,
  VoteCounting,
  VoteStarting,
} from "@/api/gen/emoji";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { hasSection, settingsTab } from "@/app/features";
import { useInstall } from "@/app/form-base";
import { linkClass } from "@/app/link";
import { usePeopleCache } from "@/app/people";
import { pollEvery, pollMs } from "@/app/query";
import { useSession } from "@/app/session";
import { ErrorState, errorText, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { ConfirmDialog } from "@/components/confirm";
import { Problem } from "@/components/form";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { cn } from "@/lib/utils";
import { declinePath, suggestionPath, suggestionsKey, suggestionsPath, voteSetting } from "./model";
import {
  CurrentVote,
  EmojiLine,
  LastVote,
  StartVoteForm,
  useStartVote,
  useStopVote,
} from "./votes";

/** Discord has the final count of a poll within seconds of its end. */
const countingPollMs = 2_000;

/** /m/emoji/vote, for emoji.add: the vote that runs, the last one's result, and the emoji members suggested, to
 * decline or to start a vote on. */
export function VotePage() {
  const api = useApi();
  const query = useQuery({
    queryKey: suggestionsKey,
    queryFn: ({ signal }) => api.get<Suggestions>(suggestionsPath, signal),
    refetchInterval: pollEvery((s: Suggestions) =>
      s.vote?.state === VoteCounting ? countingPollMs : pollMs,
    ),
  });
  const stop = useStopVote();
  const vote = query.data?.vote;
  return query.data !== undefined ? (
    <div className="flex flex-col gap-6">
      {!query.data.open && <NoChannel />}
      {stop.isError && (vote === undefined || vote.id === stop.variables) && (
        <Problem error={stop.error} />
      )}
      {vote !== undefined && (
        <CurrentVote key={vote.id} vote={vote} people={query.data.people} stop={stop} />
      )}
      {query.data.last !== undefined && (
        <LastVote key={query.data.last.id} vote={query.data.last} people={query.data.people} />
      )}
      <SuggestionList suggestions={query.data} />
    </div>
  ) : query.isPending ? (
    <Loading />
  ) : (
    <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  );
}

function NoChannel() {
  const { me } = useSession();
  return (
    <Alert>
      <Hash aria-hidden />
      <AlertTitle>{t("emoji.noVoteChannel")}</AlertTitle>
      {hasSection(me, settingsTab) && (
        <AlertDescription>
          <Link to={voteSetting} className={linkClass}>
            {t("emoji.settings")}
          </Link>
        </AlertDescription>
      )}
    </Alert>
  );
}

function SuggestionList({ suggestions }: { readonly suggestions: Suggestions }) {
  const { items, people } = suggestions;
  usePeopleCache(people);
  const title = useRef<HTMLHeadingElement>(null);
  const focusTitle = () => title.current?.focus({ preventScroll: true });
  // Here and not in the row, which goes with a suggestion that is gone.
  const [failure, setFailure] = useState<string | undefined>();
  const [chosen, setChosen] = useState<readonly number[]>([]);
  // Without those gone meanwhile.
  const picked = items.filter((s) => chosen.includes(s.id)).map((s) => s.id);
  const onDone = () => {
    setChosen([]);
    focusTitle();
  };
  const starting = useStartVote(onDone);
  const { vote } = suggestions;
  return (
    <section aria-labelledby="emoji-suggestions" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2
          id="emoji-suggestions"
          ref={title}
          tabIndex={-1}
          className="font-medium text-sm outline-none"
        >
          {t("emoji.suggestions")}
        </h2>
        {items.length > 0 && (
          <SelectAll
            all={picked.length === items.length}
            onChange={(on) => setChosen(on ? items.map((s) => s.id) : [])}
          />
        )}
      </div>
      {failure !== undefined && (
        <Alert variant="destructive">
          <AlertTitle className="break-words">{failure}</AlertTitle>
        </Alert>
      )}
      {items.length === 0 ? (
        <p className="rounded-lg border p-6 text-center text-muted-foreground text-sm">
          {t("emoji.noSuggestions")}
        </p>
      ) : (
        <ul aria-labelledby="emoji-suggestions" className="divide-y rounded-lg border">
          {items.map((s) => (
            <SuggestionRow
              key={s.id}
              suggestion={s}
              person={people[s.userId]}
              picked={picked.includes(s.id)}
              onPick={(on) =>
                setChosen(on ? [...picked, s.id] : picked.filter((id) => id !== s.id))
              }
              onFailure={setFailure}
              onGone={focusTitle}
            />
          ))}
        </ul>
      )}
      <DeclineBar picked={picked} onDone={onDone}>
        {/* One vote at a time. */}
        {suggestions.open && vote === undefined && items.length > 0 && (
          <StartVoteForm picked={picked} starting={starting} />
        )}
        {starting.start.isError && (vote === undefined || vote.state === VoteStarting) && (
          <Problem error={starting.start.error} />
        )}
      </DeclineBar>
    </section>
  );
}

function SelectAll({
  all,
  onChange,
}: {
  readonly all: boolean;
  readonly onChange: (on: boolean) => void;
}) {
  const id = useId();
  return (
    <div className="flex items-center gap-2">
      <Checkbox id={id} checked={all} onCheckedChange={(v) => onChange(v === true)} />
      <label htmlFor={id} className="text-sm">
        {t("emoji.selectAll")}
      </label>
    </div>
  );
}

/** What the suggestions picked are for: declining them all, once asked, and `children`. It stays in view
 * while any is picked. */
function DeclineBar({
  picked,
  onDone,
  children,
}: {
  readonly picked: readonly number[];
  /** They were declined. */
  readonly onDone: () => void;
  readonly children: ReactNode;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const [asking, setAsking] = useState(false);
  const decline = useMutation({
    mutationFn: () =>
      api.send<DeclinedMany>("POST", declinePath, {
        ids: [...picked],
      } satisfies DeclineSuggestions),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: suggestionsKey });
      onDone();
    },
    onError: () => queryClient.invalidateQueries({ queryKey: suggestionsKey }),
  });
  if (asking && picked.length === 0) {
    setAsking(false); // those asked about are gone
  }
  return (
    <>
      {decline.isError && <Problem error={decline.error} />}
      {decline.isSuccess && picked.length === 0 && (
        <p role="status" className="flex items-center gap-1.5 text-sm">
          <Check aria-hidden className="size-4" />
          {t("emoji.declined", { count: decline.data.ids.length })}
        </p>
      )}
      <div
        className={cn(
          "flex flex-col gap-3",
          picked.length > 0 && "sticky bottom-0 z-10 -mx-1 border-t bg-background px-1 py-3",
        )}
      >
        {picked.length > 0 && (
          <div className="flex items-center justify-between gap-3">
            <span role="status" className="text-sm tabular-nums">
              {t("emoji.selected", { count: picked.length })}
            </span>
            <Button
              type="button"
              variant="destructive"
              disabled={decline.isPending}
              onClick={() => setAsking(true)}
            >
              {t("emoji.decline")}
            </Button>
          </div>
        )}
        {children}
      </div>
      <ConfirmDialog
        open={asking}
        title={t("emoji.declineMany", { count: picked.length })}
        text={t("emoji.cantUndo")}
        confirm={t("emoji.decline")}
        destructive
        onConfirm={() => decline.mutate()}
        onOpenChange={setAsking}
      />
    </>
  );
}

/** One suggestion: its image and name, whose it is, static or animated, and Decline. */
function SuggestionRow({
  suggestion: s,
  person,
  picked,
  onPick,
  onFailure,
  onGone,
}: {
  readonly suggestion: Suggestion;
  readonly person: Person | undefined;
  readonly picked: boolean;
  readonly onPick: (on: boolean) => void;
  readonly onFailure: (text: string | undefined) => void;
  /** It was declined: its button goes, and the focus with it. */
  readonly onGone: () => void;
}) {
  const api = useApi();
  const install = useInstall();
  const queryClient = useQueryClient();
  const decline = useMutation({
    mutationFn: () => api.send<Declined>("DELETE", suggestionPath(s.id)),
    onMutate: () => onFailure(undefined),
    onSuccess: async ({ id }) => {
      await install<Suggestions>(
        suggestionsKey,
        (old) => old && { ...old, items: old.items.filter((i) => i.id !== id) },
      );
      onGone();
    },
    onError: (err) => {
      onFailure(t("emoji.failure", { name: s.name, message: errorText(err) }));
      return queryClient.invalidateQueries({ queryKey: suggestionsKey });
    },
  });
  return (
    <li className="flex items-center gap-3 px-4 py-3">
      <Checkbox
        aria-label={t("emoji.selectOf", { emoji: s.name })}
        checked={picked}
        onCheckedChange={(v) => onPick(v === true)}
      />
      <EmojiLine
        emoji={s}
        person={person}
        note={s.animated ? t("emoji.animated") : t("emoji.static")}
      />
      <Button
        type="button"
        variant="outline"
        size="sm"
        aria-label={t("emoji.declineOf", { emoji: s.name })}
        disabled={decline.isPending}
        onClick={() => decline.mutate()}
      >
        {t("emoji.decline")}
      </Button>
    </li>
  );
}
