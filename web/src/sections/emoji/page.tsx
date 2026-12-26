import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronLeft, ChevronRight, CircleAlert, Clock, Plus, Search } from "lucide-react";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import {
  type Added,
  DefaultPeriod,
  type List,
  MaxName,
  MaxQuery,
  MaxText,
  type Period,
  type Resolved,
  type ResolvedEmoji,
  type SearchItem,
  type SearchResults,
  Source7TV,
  UseDays,
} from "@/api/gen/emoji";
import { useApi } from "@/app/api";
import { useNow } from "@/app/clock";
import { dayLabel } from "@/app/list";
import { pollEvery, slowPollMs } from "@/app/query";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import { ManagedGrid } from "./manage";
import {
  addBody,
  emojiImage,
  emojiPath,
  fileName,
  imageTypes,
  isHot,
  kib,
  listKey,
  maxImageKiB,
  pauseTime,
  periods,
  resolvePath,
  type Sort,
  searchKey,
  searchPath,
  tooLarge,
  type UsedEmoji,
  uploadBody,
  uploadPath,
  usedEmoji,
  validName,
} from "./model";
import { SortPicker, Uses } from "./uses";

// The Emoji page: the slots, the rate-limit pause, the server's emoji, and for emoji.add the Add
// panel (Search: 7TV results with previews through the bot, one picked, named and added; Paste:
// emoji or links read into rows to name and add one by one; Upload: a file, a name and its
// preview). Every add, done or refused, reloads the list: the slots and the pause move
// with it. For emoji.manage the grid is ManagedGrid (manage.tsx): each emoji's menu and Select.

/** /m/emoji. */
export function EmojiPage() {
  const api = useApi();
  const query = useQuery({
    queryKey: listKey,
    queryFn: ({ signal }) => api.get<List>(emojiPath, signal),
    refetchInterval: pollEvery(slowPollMs),
  });
  return (
    <div className="flex flex-col gap-6">
      {query.data !== undefined ? (
        <ListView list={query.data} />
      ) : query.isPending ? (
        <Loading />
      ) : (
        <ErrorState error={query.error} onRetry={() => void query.refetch()} />
      )}
    </div>
  );
}

/** An add's end, done or refused: the list again. */
function useReload() {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: listKey });
}

function ListView({ list }: { readonly list: List }) {
  const now = useNow();
  const [sort, setSort] = useState<Sort>("name");
  const emoji = usedEmoji(list, sort, now);
  const order = <SortPicker sort={sort} onSort={setSort} />;
  return (
    <div className="flex flex-col gap-6">
      <p className="text-muted-foreground text-sm tabular-nums">
        {t("emoji.slots", {
          staticUsed: list.static.used,
          staticMax: list.static.max,
          animatedUsed: list.animated.used,
          animatedMax: list.animated.max,
        })}
      </p>
      {list.pausedUntil !== undefined && (
        <Alert>
          <Clock aria-hidden />
          <AlertTitle>{t("emoji.paused", { time: pauseTime(list.pausedUntil) })}</AlertTitle>
        </Alert>
      )}
      {list.sevenTvDownUntil !== undefined && (
        <Alert>
          <Clock aria-hidden />
          <AlertTitle>
            {t("emoji.sevenTvDown", { time: pauseTime(list.sevenTvDownUntil) })}
          </AlertTitle>
        </Alert>
      )}
      {list.canAdd && <AddPanel search={list.sources.sevenTv} />}
      <section aria-label={t("emoji.list")} className="flex flex-col gap-3">
        {list.emoji.length > 0 && (
          <p className="text-muted-foreground text-sm">
            {t("emoji.uses", { days: UseDays })}
            {list.countedSince !== undefined &&
              ` ${t("emoji.countedSince", { date: dayLabel(list.countedSince, new Date(now)) })}`}
          </p>
        )}
        {list.emoji.length === 0 ? (
          <p className="rounded-lg border p-6 text-center text-muted-foreground text-sm">
            {t("emoji.none")}
          </p>
        ) : list.canManage ? (
          <ManagedGrid emoji={emoji} sort={sort} sortPicker={order} />
        ) : (
          <div className="flex flex-col gap-3">
            <div className="flex">{order}</div>
            <ul className="grid grid-cols-[repeat(auto-fill,minmax(5.5rem,1fr))] gap-2">
              {emoji.map((e) => (
                <EmojiTile key={e.id} emoji={e} />
              ))}
            </ul>
          </div>
        )}
      </section>
    </div>
  );
}

/** One server emoji: its image, its name, its uses, who added it when Discord says. */
function EmojiTile({ emoji }: { readonly emoji: UsedEmoji }) {
  const notes = [
    emoji.creatorName === undefined ? "" : t("emoji.addedBy", { name: emoji.creatorName }),
    emoji.available ? "" : t("emoji.unavailable"),
    emoji.managed ? t("emoji.managed") : "",
  ].filter((n) => n !== "");
  return (
    <li
      className={cn(
        "flex min-w-0 flex-col items-center gap-1.5 rounded-lg border p-2",
        !emoji.available && "opacity-50",
      )}
      title={notes.length === 0 ? undefined : notes.join("\n")}
    >
      <img
        src={emojiImage(emoji.id, emoji.animated)}
        alt={emoji.name}
        loading="lazy"
        width={40}
        height={40}
        className="size-10 object-contain"
      />
      <span className="w-full truncate text-center text-xs">{emoji.name}</span>
      <Uses emoji={emoji} />
      {(!emoji.available || emoji.managed) && (
        <Badge variant="secondary" className="max-w-full truncate">
          {emoji.available ? t("emoji.managed") : t("emoji.unavailable")}
        </Badge>
      )}
    </li>
  );
}

type Tab = "search" | "paste" | "upload";

/** Add: the Search (while 7TV is on), Paste and Upload tabs. */
function AddPanel({ search }: { readonly search: boolean }) {
  const id = useId();
  const [chosen, setTab] = useState<Tab>(search ? "search" : "paste");
  const tab = chosen === "search" && !search ? "paste" : chosen;
  return (
    <section aria-labelledby={`${id}-title`} className="flex flex-col gap-4 rounded-lg border p-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 id={`${id}-title`} className="font-medium text-sm">
          {t("emoji.addTitle")}
        </h2>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          aria-label={t("emoji.addTitle")}
          value={tab}
          onValueChange={(v) => {
            if (v === "search" || v === "paste" || v === "upload") {
              setTab(v);
            }
          }}
        >
          {search && <ToggleGroupItem value="search">{t("emoji.search")}</ToggleGroupItem>}
          <ToggleGroupItem value="paste">{t("emoji.paste")}</ToggleGroupItem>
          <ToggleGroupItem value="upload">{t("emoji.upload")}</ToggleGroupItem>
        </ToggleGroup>
      </div>
      {tab === "search" ? <SearchPanel /> : tab === "paste" ? <PastePanel /> : <UploadPanel />}
    </section>
  );
}

/**
 * Search: a 7TV query, its results a page at a time, one picked to name and add. With no query
 * (on open, or an empty one submitted), 7TV's hot list for the period chosen.
 */
function SearchPanel() {
  const api = useApi();
  const id = useId();
  const [text, setText] = useState("");
  const [query, setQuery] = useState({ q: "", page: 1 });
  const [period, setPeriod] = useState<Period>(DefaultPeriod);
  const [picked, setPicked] = useState<SearchItem | undefined>();
  const hot = isHot(query.q);
  const results = useQuery({
    queryKey: searchKey(query.q, query.page, period),
    queryFn: ({ signal }) =>
      api.get<SearchResults>(searchPath(query.q, query.page, period), signal),
    // The shown set's 10 minutes: a page kept longer would outlive its previews.
    staleTime: 10 * 60 * 1000,
    refetchInterval: false,
    retry: false,
  });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    setQuery({ q: text.trim(), page: 1 });
    setPicked(undefined);
  };
  const go = (page: number) => setQuery({ q: query.q, page });
  const choose = (v: string) => {
    const p = periods.find(([value]) => value === v);
    if (p !== undefined) {
      setPeriod(p[0]);
      setQuery({ q: "", page: 1 });
    }
  };
  return (
    <div className="flex flex-col gap-4">
      <form onSubmit={submit} className="flex flex-col gap-2">
        <label htmlFor={`${id}-q`} className="text-muted-foreground text-xs">
          {t("emoji.searchLabel")}
        </label>
        <div className="flex gap-2">
          <Input
            id={`${id}-q`}
            type="search"
            className="flex-1"
            maxLength={MaxQuery}
            autoComplete="off"
            spellCheck={false}
            value={text}
            onChange={(e) => setText(e.target.value)}
          />
          <Button type="submit" variant="secondary" disabled={results.isFetching}>
            <Search aria-hidden />
            {t("emoji.search")}
          </Button>
        </div>
      </form>
      {picked !== undefined && (
        <PickedRow key={picked.id} item={picked} onDone={() => setPicked(undefined)} />
      )}
      {hot && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="font-medium text-sm">{t("emoji.hot")}</h3>
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            aria-label={t("emoji.period")}
            value={period}
            onValueChange={choose}
            className="flex-wrap justify-start"
          >
            {periods.map(([value, label]) => (
              <ToggleGroupItem key={value} value={value}>
                {t(label)}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
        </div>
      )}
      {results.isError && <Problem error={results.error} />}
      {results.isPending && !results.isError && <Loading />}
      {results.isSuccess && (
        <ResultGrid results={results.data} picked={picked?.id} onPick={setPicked} onPage={go} />
      )}
    </div>
  );
}

/** A page of results as a grid of previews, with the pager. */
function ResultGrid({
  results,
  picked,
  onPick,
  onPage,
}: {
  readonly results: SearchResults;
  readonly picked: string | undefined;
  readonly onPick: (item: SearchItem) => void;
  readonly onPage: (page: number) => void;
}) {
  if (results.items.length === 0) {
    return (
      <p className="rounded-lg border p-6 text-center text-muted-foreground text-sm">
        {t("emoji.noResults")}
      </p>
    );
  }
  return (
    <div className="flex flex-col gap-3">
      <ul
        aria-label={t("emoji.results")}
        className="grid grid-cols-[repeat(auto-fill,minmax(5rem,1fr))] gap-2"
      >
        {results.items.map((item) => (
          <li key={item.id}>
            <button
              type="button"
              aria-label={t("emoji.pick", { emoji: item.name })}
              aria-pressed={picked === item.id}
              disabled={!item.fits}
              onClick={() => onPick(item)}
              className={cn(
                "flex w-full min-w-0 flex-col items-center gap-1 rounded-lg border p-2 text-xs",
                "hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                "disabled:cursor-not-allowed disabled:opacity-50",
                picked === item.id && "border-primary bg-accent",
              )}
            >
              <img
                src={item.preview}
                alt=""
                loading="lazy"
                width={40}
                height={40}
                className="size-10 object-contain"
              />
              <span className="w-full truncate text-center font-medium">{item.name}</span>
              <span className="text-center text-muted-foreground tabular-nums">
                {item.fits
                  ? t("emoji.size", { px: item.px, kib: kib(item.bytes) })
                  : t("emoji.overLimit", { kib: maxImageKiB })}
              </span>
              {item.animated && <Badge variant="secondary">{t("emoji.animated")}</Badge>}
            </button>
          </li>
        ))}
      </ul>
      {results.pages > 1 && (
        <nav className="flex items-center justify-center gap-2" aria-label={t("emoji.results")}>
          <Button
            type="button"
            size="icon"
            variant="outline"
            aria-label={t("emoji.previous")}
            disabled={results.page <= 1}
            onClick={() => onPage(results.page - 1)}
          >
            <ChevronLeft aria-hidden />
          </Button>
          <span className="text-muted-foreground text-sm tabular-nums">
            {t("emoji.page", { page: results.page, pages: results.pages })}
          </span>
          <Button
            type="button"
            size="icon"
            variant="outline"
            aria-label={t("emoji.next")}
            disabled={results.page >= results.pages}
            onClick={() => onPage(results.page + 1)}
          >
            <ChevronRight aria-hidden />
          </Button>
        </nav>
      )}
    </div>
  );
}

/** The picked result: its preview, its name to edit, Add; then Added or the refusal. */
function PickedRow({ item, onDone }: { readonly item: SearchItem; readonly onDone: () => void }) {
  const api = useApi();
  const reload = useReload();
  const id = useId();
  const [name, setName] = useState(item.name.slice(0, MaxName));
  const add = useMutation({
    mutationFn: (n: string) => api.send<Added>("POST", emojiPath, addBody(Source7TV, item.id, n)),
    onSettled: reload,
  });
  const ok = validName(name);
  const row = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  // A pick brings its name into view and focus: on a phone the row sits above a long grid.
  useEffect(() => {
    row.current?.scrollIntoView?.({ block: "nearest" });
    input.current?.focus({ preventScroll: true });
  }, []);
  return (
    <div ref={row} className="flex scroll-mt-4 flex-col gap-2 rounded-lg border bg-muted/40 p-3">
      <div className="flex flex-wrap items-end gap-3">
        <img
          src={item.preview}
          alt={item.name}
          width={40}
          height={40}
          className="size-10 shrink-0 object-contain"
        />
        <div className="flex w-56 flex-1 flex-col gap-1.5 sm:flex-none">
          <label htmlFor={`${id}-name`} className="text-muted-foreground text-xs">
            {t("emoji.name")}
          </label>
          <Input
            ref={input}
            id={`${id}-name`}
            className="font-mono"
            aria-invalid={!ok}
            placeholder={t("emoji.nameHint")}
            maxLength={MaxName}
            autoComplete="off"
            spellCheck={false}
            value={name}
            disabled={add.isSuccess}
            onChange={(e) => setName(e.target.value)}
          />
        </div>
        {add.isSuccess ? (
          <p role="status" className="flex items-center gap-1.5 text-sm">
            <Check aria-hidden className="size-4" />
            {t("emoji.addedName", { name: add.data.emoji.name })}
          </p>
        ) : (
          <Button
            type="button"
            aria-label={t("emoji.addOf", { emoji: item.name })}
            disabled={!ok || add.isPending}
            onClick={() => add.mutate(name)}
          >
            <Plus aria-hidden />
            {t("emoji.add")}
          </Button>
        )}
        {add.isSuccess && (
          <Button type="button" variant="ghost" size="sm" onClick={onDone}>
            {t("shell.close")}
          </Button>
        )}
      </div>
      {add.isError && <Problem error={add.error} />}
    </div>
  );
}

/** Paste: the text read into candidates, each a row of its own. */
function PastePanel() {
  const api = useApi();
  const id = useId();
  const [text, setText] = useState("");
  const read = useMutation({
    mutationFn: (body: string) => api.send<Resolved>("POST", resolvePath, { text: body }),
  });
  const ready = text.trim() !== "" && !read.isPending;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      read.mutate(text);
    }
  };
  return (
    <div className="flex flex-col gap-4">
      <form onSubmit={submit} className="flex flex-col gap-2">
        <label htmlFor={`${id}-text`} className="text-muted-foreground text-xs">
          {t("emoji.pasteLabel")}
        </label>
        <div className="flex flex-col gap-2 sm:flex-row sm:items-start">
          <Textarea
            id={`${id}-text`}
            className="min-h-10 font-mono"
            rows={2}
            maxLength={MaxText}
            autoComplete="off"
            spellCheck={false}
            value={text}
            onChange={(e) => setText(e.target.value)}
          />
          <Button type="submit" variant="secondary" disabled={!ready}>
            {t("emoji.read")}
          </Button>
        </div>
      </form>
      {read.isError && <Problem error={read.error} />}
      {read.isSuccess && (
        <ul className="divide-y rounded-lg border">
          {read.data.candidates.map((c) => (
            <CandidateRow key={c.ref} candidate={c} />
          ))}
        </ul>
      )}
    </div>
  );
}

/** One candidate: its preview, its name to edit, Add; then Added or the refusal. */
function CandidateRow({ candidate }: { readonly candidate: ResolvedEmoji }) {
  const api = useApi();
  const reload = useReload();
  const [name, setName] = useState(candidate.name);
  const add = useMutation({
    mutationFn: (n: string) =>
      api.send<Added>("POST", emojiPath, addBody(candidate.source, candidate.ref, n)),
    onSettled: reload,
  });
  const label = candidate.name === "" ? t("emoji.link") : candidate.name;
  const ok = validName(name);
  return (
    <li className="flex flex-col gap-2 px-4 py-3">
      <div className="flex flex-wrap items-center gap-3">
        <img
          src={candidate.preview}
          alt={label}
          width={32}
          height={32}
          className="size-8 shrink-0 object-contain"
        />
        <Input
          className="w-48 flex-1 font-mono sm:flex-none"
          aria-label={t("emoji.nameOf", { emoji: label })}
          aria-invalid={!ok}
          placeholder={t("emoji.nameHint")}
          maxLength={MaxName}
          autoComplete="off"
          spellCheck={false}
          value={name}
          disabled={add.isSuccess}
          onChange={(e) => setName(e.target.value)}
        />
        {add.isSuccess ? (
          <span className="flex items-center gap-1.5 text-sm">
            <Check aria-hidden className="size-4" />
            {t("emoji.added")}
          </span>
        ) : (
          <Button
            type="button"
            size="sm"
            aria-label={t("emoji.addOf", { emoji: label })}
            disabled={!ok || add.isPending}
            onClick={() => add.mutate(name)}
          >
            <Plus aria-hidden />
            {t("emoji.add")}
          </Button>
        )}
      </div>
      {add.isError && <Problem error={add.error} />}
    </li>
  );
}

/** Upload: a file, its name and its preview. */
function UploadPanel() {
  const api = useApi();
  const reload = useReload();
  const id = useId();
  const [file, setFile] = useState<File | undefined>();
  const [name, setName] = useState("");
  const [input, setInput] = useState(0);
  const preview = usePreview(file);
  const upload = useMutation({
    mutationFn: (v: { name: string; file: File }) =>
      api.send<Added>("POST", uploadPath, uploadBody(v.name, v.file)),
    onSuccess: () => {
      setFile(undefined);
      setName("");
      // A new input: a file input can't be emptied from code.
      setInput((n) => n + 1);
    },
    onSettled: reload,
  });
  const large = file !== undefined && tooLarge(file.size);
  const ok = validName(name);
  const ready = file !== undefined && !large && ok && !upload.isPending;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      upload.mutate({ name, file });
    }
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end gap-3">
        <div className="flex min-w-56 flex-1 flex-col gap-1.5">
          <label htmlFor={`${id}-file`} className="text-muted-foreground text-xs">
            {t("emoji.file")}
          </label>
          <Input
            key={input}
            id={`${id}-file`}
            type="file"
            accept={imageTypes}
            aria-invalid={large}
            onChange={(e) => {
              const f = e.target.files?.[0];
              setFile(f);
              upload.reset();
              if (f !== undefined && name === "") {
                setName(fileName(f.name));
              }
            }}
          />
        </div>
        <div className="flex w-56 flex-col gap-1.5">
          <label htmlFor={`${id}-name`} className="text-muted-foreground text-xs">
            {t("emoji.name")}
          </label>
          <Input
            id={`${id}-name`}
            className="font-mono"
            aria-invalid={name !== "" && !ok}
            placeholder={t("emoji.nameHint")}
            maxLength={MaxName}
            autoComplete="off"
            spellCheck={false}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
        </div>
        {preview !== undefined && (
          <img
            src={preview}
            alt={t("emoji.preview")}
            width={40}
            height={40}
            className="size-10 rounded border object-contain"
          />
        )}
        <Button type="submit" disabled={!ready}>
          <Plus aria-hidden />
          {t("emoji.add")}
        </Button>
      </div>
      {large && (
        <Alert variant="destructive">
          <CircleAlert aria-hidden />
          <AlertTitle className="whitespace-pre-wrap break-words">
            {t("emoji.tooLarge", { kib: maxImageKiB })}
          </AlertTitle>
        </Alert>
      )}
      {upload.isError && <Problem error={upload.error} />}
      {upload.isSuccess && (
        <p role="status" className="flex items-center gap-1.5 text-sm">
          <Check aria-hidden className="size-4" />
          {t("emoji.addedName", { name: upload.data.emoji.name })}
        </p>
      )}
    </form>
  );
}

/**
 * The chosen file as a data: URL, for the preview (the page's CSP takes data: images, not blob:);
 * undefined while it reads, past the size limit, or without a file.
 */
function usePreview(file: File | undefined): string | undefined {
  const [url, setUrl] = useState<string | undefined>();
  useEffect(() => {
    setUrl(undefined);
    if (file === undefined || tooLarge(file.size)) {
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") {
        setUrl(reader.result);
      }
    };
    reader.readAsDataURL(file);
    return () => reader.abort();
  }, [file]);
  return url;
}
