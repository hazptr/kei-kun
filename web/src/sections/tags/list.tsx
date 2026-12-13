import { Plus, Search, XIcon } from "lucide-react";
import { type FormEvent, memo, useEffect, useMemo, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router";
import type { Person } from "@/api/gen/people";
import type { TagRow, Tags } from "@/api/gen/tags";
import { ListState, useList, When } from "@/app/list";
import { type People, PersonName } from "@/app/people";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  listKey,
  maxQuery,
  newPath,
  searchDelayMs,
  searchOf,
  searchParams,
  tagPage,
  tagsQuery,
} from "./model";

// The tag list: the search (in the URL), the tags by primary name, Load more.

/** /m/tags: the search, New tag and the tags. */
export function TagsPage() {
  const [params, setParams] = useSearchParams();
  const q = searchOf(params);
  const path = tagsQuery(q);
  const query = useList<TagRow, Tags>([...listKey, path], path, true, false);
  const pages = query.data?.pages;
  // The first page naming a person wins, so Load more keeps the rows' Person objects.
  const people = useMemo<People>(() => {
    const out: Record<string, Person> = {};
    for (const p of pages ?? []) {
      for (const [id, person] of Object.entries(p.people)) {
        out[id] ??= person;
      }
    }
    return out;
  }, [pages]);

  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-2xl">{t("tags.title")}</h1>
        <Button asChild size="sm">
          <Link to={newPath}>
            <Plus aria-hidden />
            {t("tags.new")}
          </Link>
        </Button>
      </div>
      <div className="flex flex-col gap-4">
        <SearchBox
          value={q}
          onSearch={(next, replace) => setParams(searchParams(next), { replace })}
        />
        <ListState query={query}>
          {(items) => (
            <ul className="divide-y rounded-lg border">
              {items.map((r) => (
                <TagItem key={r.id} r={r} owner={people[r.ownerId]} />
              ))}
            </ul>
          )}
        </ListState>
      </div>
    </div>
  );
}

/**
 * The search: what is typed settles for searchDelayMs before it goes to the URL (replacing the
 * history entry); Enter sends it at once, the clear button empties it.
 */
function SearchBox({
  value,
  onSearch,
}: {
  readonly value: string;
  readonly onSearch: (q: string, replace: boolean) => void;
}) {
  const [text, setText] = useState(value);
  const [seen, setSeen] = useState(value);
  const input = useRef<HTMLInputElement>(null);
  if (value !== seen) {
    // The URL changed elsewhere (back, a link): show it.
    setSeen(value);
    setText(value);
  }
  const search = useRef(onSearch);
  search.current = onSearch;
  useEffect(() => {
    const q = text.trim();
    if (q === value) {
      return;
    }
    const timer = setTimeout(() => search.current(q, true), searchDelayMs);
    return () => clearTimeout(timer);
  }, [text, value]);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const q = text.trim();
    if (q !== value) {
      onSearch(q, false);
    }
  };
  return (
    <search className="relative w-full sm:w-72">
      <form onSubmit={submit}>
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          ref={input}
          type="search"
          aria-label={t("tags.search")}
          placeholder={t("tags.search")}
          autoComplete="off"
          maxLength={maxQuery}
          value={text}
          onChange={(e) => setText(e.target.value)}
          className="pr-9 pl-8 [&::-webkit-search-cancel-button]:hidden"
        />
        {text !== "" && (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("list.clearSearch")}
            className="absolute top-1/2 right-1 size-8 -translate-y-1/2 sm:right-1.5 sm:size-6"
            onClick={() => {
              setText("");
              // The button goes once the text is empty: focus stays in the field.
              input.current?.focus();
              if (value !== "") {
                onSearch("", false);
              }
            }}
          >
            <XIcon aria-hidden />
          </Button>
        )}
      </form>
    </search>
  );
}

/** A tag in the list: its name (opening it), aliases, review state, uses, owner, time, preview. */
const TagItem = memo(function TagItem({
  r,
  owner,
}: {
  readonly r: TagRow;
  readonly owner: Person | undefined;
}) {
  return (
    <li className="flex flex-col gap-1.5 px-4 py-3 hover:bg-muted/40">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <Link
          to={tagPage(r.id)}
          className="inline-flex min-h-8 items-center break-all font-medium underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground"
        >
          {r.name}
        </Link>
        {r.aliases.length > 0 && (
          <ul aria-label={t("tags.aliases")} className="flex flex-wrap gap-1">
            {r.aliases.map((a) => (
              <li key={a}>
                <Badge variant="outline">{a}</Badge>
              </li>
            ))}
          </ul>
        )}
        {r.review && <Badge variant="secondary">{t("tags.needsReview")}</Badge>}
        <span className="ml-auto flex flex-wrap items-center gap-x-3 gap-y-1">
          <span className="whitespace-nowrap text-muted-foreground text-sm tabular-nums">
            {t("tags.usesCount", { count: r.uses })}
          </span>
          <PersonName id={r.ownerId} person={owner} />
          <When at={r.updatedAt} />
        </span>
      </div>
      {r.preview !== "" && <p className="truncate text-muted-foreground text-sm">{r.preview}</p>}
    </li>
  );
});
