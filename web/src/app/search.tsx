import { Search, XIcon } from "lucide-react";
import { type FormEvent, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t } from "./strings";

// A list's search, kept in the page's URL as ?q=.

/** At most how many characters the search may have (webapi.MaxText). */
export const maxQuery = 100;

/** How long typing in the search pauses before the list is asked. */
export const searchDelayMs = 300;

/** The search in the page's URL: trimmed, "" when longer than maxQuery. */
export function searchOf(params: URLSearchParams): string {
  const q = (params.get("q") ?? "").trim();
  return [...q].length <= maxQuery ? q : "";
}

/** The URL's search for `q`. */
export function searchParams(q: string): URLSearchParams {
  const p = new URLSearchParams();
  if (q !== "") {
    p.set("q", q);
  }
  return p;
}

/**
 * The search: what is typed settles for searchDelayMs before it goes to the URL (replacing the
 * history entry); Enter sends it at once, the clear button empties it.
 */
export function SearchBox({
  label,
  value,
  onSearch,
}: {
  readonly label: string;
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
          aria-label={label}
          placeholder={label}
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
