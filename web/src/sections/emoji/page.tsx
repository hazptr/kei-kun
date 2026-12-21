import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, CircleAlert, Clock, Plus } from "lucide-react";
import { type FormEvent, useEffect, useId, useState } from "react";
import {
  type Added,
  type Emoji,
  type List,
  MaxName,
  MaxText,
  type Resolved,
  type ResolvedEmoji,
} from "@/api/gen/emoji";
import { useApi } from "@/app/api";
import { ErrorState, errorText, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import {
  addBody,
  emojiImage,
  emojiPath,
  fileName,
  imageTypes,
  listKey,
  maxImageKiB,
  pauseTime,
  resolvePath,
  tooLarge,
  uploadBody,
  uploadPath,
  validName,
} from "./model";

// The Emoji page: the slots, the rate-limit pause, the server's emoji, and for emoji.add the Add
// panel (Paste: emoji or links read into rows to name and add one by one; Upload: a file, a name
// and its preview). Every add, done or refused, reloads the list: the slots and the pause move
// with it.

/** /m/emoji. */
export function EmojiPage() {
  const api = useApi();
  const query = useQuery({
    queryKey: listKey,
    queryFn: ({ signal }) => api.get<List>(emojiPath, signal),
  });
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("emoji.title")}</h1>
      {query.isPending ? (
        <Loading />
      ) : query.isError ? (
        <ErrorState error={query.error} onRetry={() => void query.refetch()} />
      ) : (
        <ListView list={query.data} />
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
      {list.canAdd && <AddPanel />}
      <section aria-label={t("emoji.list")}>
        {list.emoji.length === 0 ? (
          <p className="rounded-lg border p-6 text-center text-muted-foreground text-sm">
            {t("emoji.none")}
          </p>
        ) : (
          <ul className="grid grid-cols-[repeat(auto-fill,minmax(5.5rem,1fr))] gap-2">
            {list.emoji.map((e) => (
              <EmojiTile key={e.id} emoji={e} />
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}

/** One server emoji: its image, its name, who added it when Discord says. */
function EmojiTile({ emoji }: { readonly emoji: Emoji }) {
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
      {(!emoji.available || emoji.managed) && (
        <Badge variant="secondary" className="max-w-full truncate">
          {emoji.available ? t("emoji.managed") : t("emoji.unavailable")}
        </Badge>
      )}
    </li>
  );
}

type Tab = "paste" | "upload";

/** Add: the Paste and Upload tabs. */
function AddPanel() {
  const id = useId();
  const [tab, setTab] = useState<Tab>("paste");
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
            if (v === "paste" || v === "upload") {
              setTab(v);
            }
          }}
        >
          <ToggleGroupItem value="paste">{t("emoji.paste")}</ToggleGroupItem>
          <ToggleGroupItem value="upload">{t("emoji.upload")}</ToggleGroupItem>
        </ToggleGroup>
      </div>
      {tab === "paste" ? <PastePanel /> : <UploadPanel />}
    </section>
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
    mutationFn: (n: string) => api.send<Added>("POST", emojiPath, addBody(candidate.ref, n)),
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
      {large && <Problem message={t("emoji.tooLarge", { kib: maxImageKiB })} />}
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

/** A refusal or a failure, near its form: the server's message as it comes. */
function Problem({ error, message }: { readonly error?: unknown; readonly message?: string }) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle className="whitespace-pre-wrap break-words">
        {message ?? errorText(error)}
      </AlertTitle>
    </Alert>
  );
}
