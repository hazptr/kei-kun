import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Hash } from "lucide-react";
import { useRef, useState } from "react";
import { Link } from "react-router";
import type { Declined, Suggestion, Suggestions } from "@/api/gen/emoji";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { hasSection, settingsTab } from "@/app/features";
import { useInstall } from "@/app/form-base";
import { linkClass } from "@/app/link";
import { memberPath, PersonName, usePeopleCache } from "@/app/people";
import { useSession } from "@/app/session";
import { ErrorState, errorText, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  suggestionImage,
  suggestionPath,
  suggestionsKey,
  suggestionsPath,
  voteSetting,
} from "./model";

/** /m/emoji/vote, for emoji.add: the emoji members suggested, each with Decline. */
export function VotePage() {
  const api = useApi();
  const query = useQuery({
    queryKey: suggestionsKey,
    queryFn: ({ signal }) => api.get<Suggestions>(suggestionsPath, signal),
  });
  return query.data !== undefined ? (
    <div className="flex flex-col gap-6">
      {!query.data.open && <NoChannel />}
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
  // Here and not in the row, which goes with a suggestion that is gone.
  const [failure, setFailure] = useState<string | undefined>();
  return (
    <section aria-labelledby="emoji-suggestions" className="flex flex-col gap-3">
      <h2
        id="emoji-suggestions"
        ref={title}
        tabIndex={-1}
        className="font-medium text-sm outline-none"
      >
        {t("emoji.suggestions")}
      </h2>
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
              onFailure={setFailure}
              onGone={() => title.current?.focus({ preventScroll: true })}
            />
          ))}
        </ul>
      )}
    </section>
  );
}

/** One suggestion: its image and name, whose it is, static or animated, and Decline. */
function SuggestionRow({
  suggestion: s,
  person,
  onFailure,
  onGone,
}: {
  readonly suggestion: Suggestion;
  readonly person: Person | undefined;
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
      <img
        src={suggestionImage(s.id)}
        alt=""
        loading="lazy"
        width={40}
        height={40}
        className="size-10 shrink-0 object-contain"
      />
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="truncate font-medium text-sm">{s.name}</span>
        <span className="flex min-w-0 items-center gap-1.5 text-muted-foreground text-sm">
          <PersonName id={s.userId} person={person} to={memberPath(s.userId)} />
          <span className="shrink-0 before:mr-1.5 before:content-['·']">
            {s.animated ? t("emoji.animated") : t("emoji.static")}
          </span>
        </span>
      </div>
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
