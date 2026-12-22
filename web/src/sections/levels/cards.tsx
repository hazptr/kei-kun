import { useMutation, useQuery } from "@tanstack/react-query";
import { Save, Trash2, Upload } from "lucide-react";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import {
  type CardBackground,
  CardBoard,
  CardCustom,
  CardRank,
  type Cards,
  MaxCardImage,
  type SaveCards,
} from "@/api/gen/levels";
import { useApi } from "@/app/api";
import {
  type Edits,
  isConflict,
  latest,
  newer,
  useFormBase,
  useInstall,
  useReread,
} from "@/app/form-base";
import { ErrorState, Loading } from "@/app/states";
import { type MessageId, t } from "@/app/strings";
import { ConflictNotice, Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  accentOf,
  cardBackgrounds,
  cardImageBody,
  cardImagePath,
  cardPreviewUrl,
  cardsKey,
  cardsPath,
  previewDelayMs,
} from "./model";

// The Level cards page (ADR 0015's amendment of 2026-12-22): the accent colour and the background
// of the rank and leaderboard cards, with both cards drawn by the bot in the look being edited. An
// uploaded background is stored at once and picked in the form; Save puts the look in use.

/** /m/levels/cards (levels.cards). */
export function CardsPage() {
  const api = useApi();
  const query = useQuery({
    queryKey: cardsKey,
    queryFn: ({ signal }) => api.get<Cards>(cardsPath, signal),
  });
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("levels.cards.title")}</h1>
      {query.data !== undefined ? (
        <Editor cards={query.data} />
      ) : query.isPending ? (
        <Loading />
      ) : (
        <ErrorState error={query.error} onRetry={() => void query.refetch()} />
      )}
    </div>
  );
}

const backgroundLabels: Readonly<Record<string, MessageId>> = {
  plain: "levels.cards.bg.plain",
  glow: "levels.cards.bg.glow",
  aurora: "levels.cards.bg.aurora",
  waves: "levels.cards.bg.waves",
  rings: "levels.cards.bg.rings",
  custom: "levels.cards.bg.custom",
};

function backgroundLabel(b: CardBackground): string {
  return t(backgroundLabels[b] ?? "levels.cards.bg.plain");
}

/** The fields edited here, over the look `base`; the others show the stored look. */
interface Draft extends Edits<Cards> {
  readonly accent?: string | undefined;
  readonly background?: CardBackground | undefined;
}

/** d without what is no edit of its base; null when nothing is left. */
function trimmed(d: Draft): Draft | null {
  const accent = d.accent !== d.base.accent ? d.accent : undefined;
  const background = d.background !== d.base.background ? d.background : undefined;
  return accent === undefined && background === undefined
    ? null
    : { base: d.base, accent, background };
}

/** What of d was edited after `sent` went out, now over the saved look. */
function afterSave(d: Draft | null, sent: SaveCards, saved: Cards): Draft | null {
  if (d === null) {
    return null;
  }
  const accent =
    d.accent !== undefined && accentOf(d.accent) !== sent.accent ? d.accent : undefined;
  const background = d.background !== sent.background ? d.background : undefined;
  return trimmed({ base: saved, accent, background });
}

/** The look's version. Uploading or removing the image makes no new one. */
const version = (c: Cards) => c.version;

function Editor({ cards }: { readonly cards: Cards }) {
  const api = useApi();
  const install = useInstall();
  const id = useId();
  const store = (next: Cards) => install<Cards>(cardsKey, latest(next, version));
  const save = useMutation({
    mutationFn: async (body: SaveCards) => {
      try {
        return await api.send<Cards>("POST", cardsPath, body);
      } catch (err) {
        // Refused: the look as it is now came with it, for the notice.
        if (isConflict(err)) {
          await store(err.data as Cards);
        }
        throw err;
      }
    },
    onSuccess: async (next, sent) => {
      await store(next);
      form.edit((d) => afterSave(d, sent, next));
    },
  });
  const form = useFormBase<Cards, Draft>({
    current: cards,
    version,
    save,
    reread: useReread<Cards>(cardsKey),
    // Their look under the edits made here, which the next Save puts over it.
    onto: (d, theirs) => trimmed({ ...d, base: theirs }),
  });
  const { edits, conflict } = form;
  // The stored look the edits are over. The image may have gone since, and with it as background.
  const base = newer(version(cards), version(form.base)) ? form.base : cards;
  const accent = edits?.accent ?? base.accent;
  const picked =
    edits?.background === CardCustom && !cards.hasImage ? undefined : edits?.background;
  const background = picked ?? base.background;
  const edit = (change: Omit<Draft, "base">) =>
    form.edit((d, now) => trimmed({ base: now, ...d, ...change }));
  const color = accentOf(accent);
  // An invalid colour keeps the last valid one in the previews.
  const [shown, setShown] = useState(cards.accent);
  if (color !== undefined && color !== shown) {
    setShown(color);
  }
  const dirty = color !== base.accent || background !== base.background;
  const ready = color !== undefined && dirty && !save.isPending && conflict === null;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      save.mutate({ baseVersion: base.version, accent: color, background });
    }
  };
  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,26rem)]">
      <form
        onSubmit={submit}
        aria-label={t("levels.cards.look")}
        className="flex h-fit min-w-0 flex-col gap-5 rounded-lg border p-4"
      >
        <div className="flex flex-col gap-1.5">
          <label htmlFor={`${id}-accent`} className="font-medium text-sm">
            {t("levels.cards.accent")}
          </label>
          <div className="flex gap-2">
            <Input
              type="color"
              aria-label={t("levels.cards.picker")}
              className="w-12 cursor-pointer p-1"
              value={shown}
              onChange={(e) => edit({ accent: e.target.value })}
            />
            <Input
              id={`${id}-accent`}
              className="w-28 font-mono"
              autoComplete="off"
              spellCheck={false}
              maxLength={7}
              aria-invalid={color === undefined}
              value={accent}
              onChange={(e) => edit({ accent: e.target.value })}
            />
          </div>
        </div>
        <div className="flex flex-col gap-1.5">
          <span id={`${id}-bg`} className="font-medium text-sm">
            {t("levels.cards.background")}
          </span>
          <ToggleGroup
            type="single"
            variant="outline"
            size="sm"
            aria-labelledby={`${id}-bg`}
            value={background}
            onValueChange={(v) => v !== "" && edit({ background: v as CardBackground })}
            className="flex-wrap justify-start"
          >
            {cardBackgrounds.map((b) => (
              <ToggleGroupItem key={b} value={b} disabled={b === CardCustom && !cards.hasImage}>
                {backgroundLabel(b)}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
        </div>
        <CardImage
          cards={cards}
          onUploaded={async (next) => {
            await store(next);
            edit({ background: CardCustom });
          }}
          onRemoved={async (next) => {
            await store(next);
            form.edit(
              (d) =>
                d && (d.background === CardCustom ? trimmed({ ...d, background: undefined }) : d),
            );
          }}
        />
        <div>
          <Button type="submit" disabled={!ready}>
            <Save aria-hidden />
            {t("levels.cards.save")}
          </Button>
        </div>
        <ConflictNotice
          conflict={conflict}
          detail={(theirs) => (
            <span className="flex flex-wrap gap-x-3">
              <span className="font-mono">{theirs.accent}</span>
              {backgroundLabel(theirs.background)}
            </span>
          )}
          action={t("state.reload")}
          onReload={form.reload}
        />
        {conflict === null && save.isError && <Problem error={save.error} />}
      </form>
      <Previews accent={shown} background={background} rev={cards.imageRev} />
    </div>
  );
}

/** The uploaded background: Upload (or Replace), and Remove, asked first. */
function CardImage({
  cards,
  onUploaded,
  onRemoved,
}: {
  readonly cards: Cards;
  readonly onUploaded: (next: Cards) => Promise<void>;
  readonly onRemoved: (next: Cards) => Promise<void>;
}) {
  const api = useApi();
  const input = useRef<HTMLInputElement>(null);
  const [large, setLarge] = useState(false);
  const [removing, setRemoving] = useState(false);
  const upload = useMutation({
    mutationFn: (file: File) => api.send<Cards>("POST", cardImagePath, cardImageBody(file)),
    onSuccess: onUploaded,
  });
  const remove = useMutation({
    mutationFn: () => api.send<Cards>("DELETE", cardImagePath),
    onSuccess: onRemoved,
  });
  const busy = upload.isPending || remove.isPending;
  const choose = (file: File | undefined) => {
    upload.reset();
    remove.reset();
    setLarge(file !== undefined && file.size > MaxCardImage);
    if (file !== undefined && file.size <= MaxCardImage) {
      upload.mutate(file);
    }
  };
  return (
    <div className="flex flex-col gap-2">
      <span className="font-medium text-sm">{t("levels.cards.image")}</span>
      <div className="flex flex-wrap gap-2">
        <input
          ref={input}
          type="file"
          accept="image/png,image/jpeg"
          aria-label={t("levels.cards.file")}
          className="hidden"
          onChange={(e) => {
            choose(e.target.files?.[0]);
            e.target.value = ""; // the same file may be chosen again
          }}
        />
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={busy}
          onClick={() => input.current?.click()}
        >
          <Upload aria-hidden />
          {cards.hasImage ? t("levels.cards.replace") : t("levels.cards.upload")}
        </Button>
        {cards.hasImage && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={() => setRemoving(true)}
          >
            <Trash2 aria-hidden />
            {t("levels.cards.remove")}
          </Button>
        )}
      </div>
      {large && (
        <p role="alert" className="text-destructive text-xs">
          {t("levels.import.tooLarge", { max: MaxCardImage / (1 << 20) })}
        </p>
      )}
      {upload.isError && <Problem error={upload.error} />}
      {remove.isError && <Problem error={remove.error} />}
      <AlertDialog open={removing} onOpenChange={setRemoving}>
        <AlertDialogContent aria-describedby={undefined}>
          <AlertDialogTitle>{t("levels.cards.removeTitle")}</AlertDialogTitle>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("levels.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              className={buttonVariants({ variant: "destructive" })}
              onClick={() => remove.mutate()}
            >
              {t("levels.removeConfirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

/** v once it has stayed the same for ms. */
function useSettled<T>(v: T, ms: number): T {
  const [settled, setSettled] = useState(v);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(v), ms);
    return () => clearTimeout(timer);
  }, [v, ms]);
  return settled;
}

/** Both cards as the bot draws them in the look given, once it has settled. On a narrow screen the
 * rank card is above the form, in sight while it is edited, and the leaderboard below. */
function Previews({
  accent,
  background,
  rev,
}: {
  readonly accent: string;
  readonly background: CardBackground;
  readonly rev: number;
}) {
  const rank = useSettled(cardPreviewUrl(CardRank, accent, background, rev), previewDelayMs);
  const board = useSettled(cardPreviewUrl(CardBoard, accent, background, rev), previewDelayMs);
  return (
    <section
      aria-label={t("levels.cards.preview")}
      className="contents lg:flex lg:min-w-0 lg:flex-col lg:gap-4"
    >
      <Preview url={rank} alt={t("levels.cards.rank")} className="order-first aspect-[420/144]" />
      <Preview url={board} alt={t("levels.cards.board")} className="aspect-[420/410]" />
    </section>
  );
}

/** One card; the last one stays until the next has come. */
function Preview({
  url,
  alt,
  className,
}: {
  readonly url: string;
  readonly alt: string;
  readonly className: string;
}) {
  const [failed, setFailed] = useState("");
  if (failed === url) {
    return (
      <p role="alert" className="rounded-lg border p-6 text-center text-muted-foreground text-sm">
        {t("levels.cards.previewFailed")}
      </p>
    );
  }
  return (
    <img
      src={url}
      alt={alt}
      className={`w-full max-w-[26rem] rounded-lg bg-muted ${className}`}
      onError={() => setFailed(url)}
    />
  );
}
