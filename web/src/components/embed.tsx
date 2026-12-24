import { ChevronRight, Plus, Trash2 } from "lucide-react";
import { Collapsible } from "radix-ui";
import { type ReactNode, useEffect, useRef, useState } from "react";
import {
  type Embed,
  type EmbedField,
  MaxEmbedAuthor,
  MaxEmbedDescription,
  MaxEmbedFieldName,
  MaxEmbedFields,
  MaxEmbedFieldValue,
  MaxEmbedFooter,
  MaxEmbedTitle,
  MaxEmbedTotal,
} from "@/api/gen/reply";
import { t } from "@/app/strings";
import { embedFills, linkFills, plainFills, titleFills } from "@/components/fill-ins";
import { Counter } from "@/components/form";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { Markdown, type MentionNames, useMentionNames } from "./discord-markdown";
import { titleRules } from "./discord-markdown-model";
import {
  badColor,
  colorHex,
  type EmbedPartName,
  embedTexts,
  embedTotal,
  filledParts,
  missingTexts,
  parseColor,
  wrongParts,
} from "./embed-model";

// An embed in a form: the editor (every part, the optional ones folded while empty, the fields added
// and removed) and a preview shaped like Discord's.

interface TextProps {
  readonly id: string;
  readonly label: string;
  readonly value: string | undefined;
  readonly max?: number;
  readonly multiline?: boolean;
  readonly missing?: boolean;
  readonly offers: Offers;
  readonly onChange: (v: string) => void;
}

/** What an embed's parts take of what its message's text does: its description and field values all (a
 * mention there pings no one), its title and field names no member or role (Discord shows their code), its
 * author and footer characters only, its links placeholders alone. */
function partOffers(text: Offers) {
  const { fills, ...rest } = text;
  const filled = (by: typeof embedFills): Offers =>
    fills === undefined ? {} : { fills: by(fills) };
  const { roles: _, ...title } = rest;
  const plain: Offers = { emoji: "standard", ...filled(plainFills) };
  return {
    plain,
    text: { ...rest, ...filled(embedFills) },
    title: { ...title, ...filled(titleFills) },
    link: filled(linkFills),
  };
}

/** One of the embed's texts or links: its label, the input and, with a limit, its length, which
 * gives way to Required while the text is `missing`. */
function Text({
  id,
  label,
  value,
  max,
  multiline = false,
  missing = false,
  offers,
  onChange,
}: TextProps) {
  const v = value ?? "";
  const over = max !== undefined && v.length > max;
  const control = {
    id,
    value: v,
    "aria-invalid": over || missing,
    "aria-describedby": max === undefined ? undefined : `${id}-count`,
  };
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="font-medium text-sm">
          {label}
        </label>
        {missing ? (
          <span id={`${id}-count`} className="text-destructive text-xs">
            {t("embed.required")}
          </span>
        ) : (
          max !== undefined && <Counter id={`${id}-count`} count={v.length} max={max} />
        )}
      </div>
      <PostText
        {...control}
        offers={offers}
        multiline={multiline}
        className={multiline ? "min-h-24 font-mono" : ""}
        onChange={onChange}
      />
    </div>
  );
}

/** The embed's color as typed; badColor in the embed while it doesn't read. */
function useTypedColor(value: number | undefined, onChange: (v: number) => void) {
  const [typed, setTyped] = useState(colorHex(value));
  const [shown, setShown] = useState(value);
  // A color that didn't come from here (a form without edits follows its record) replaces the text.
  if (value !== shown) {
    setShown(value);
    if ((parseColor(typed) ?? badColor) !== (value ?? 0)) {
      setTyped(colorHex(value));
    }
  }
  return {
    typed,
    bad: parseColor(typed) === undefined,
    type: (v: string) => {
      setTyped(v);
      onChange(parseColor(v) ?? badColor);
    },
  };
}

function ColorField({
  id,
  value,
  color,
}: {
  readonly id: string;
  readonly value: number | undefined;
  readonly color: ReturnType<typeof useTypedColor>;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5 sm:w-48">
      <label htmlFor={id} className="font-medium text-sm">
        {t("embed.color")}
      </label>
      <div className="flex items-center gap-2">
        <span
          aria-hidden
          className="size-6 shrink-0 rounded border"
          style={{ backgroundColor: colorHex(value) || undefined }}
        />
        <Input
          id={id}
          autoComplete="off"
          aria-invalid={color.bad}
          value={color.typed}
          onChange={(e) => color.type(e.target.value)}
        />
      </div>
    </div>
  );
}

/** What a folded part says it holds. */
function held(...texts: readonly (string | undefined)[]): string {
  return texts.filter((s) => s !== undefined && s !== "").join(" · ");
}

/** An optional part of the editor: its name, opening and folding what is under it. It starts open
 * when filled and stays open while something in it is `wrong`; folded, it says what it holds. */
function Part({
  label,
  summary,
  filled,
  wrong,
  children,
}: {
  readonly label: string;
  readonly summary: string;
  readonly filled: boolean;
  readonly wrong: boolean;
  readonly children: ReactNode;
}) {
  const [open, setOpen] = useState(filled || wrong);
  const [had, setHad] = useState(filled);
  // Filled from elsewhere (a form without edits follows its record), or wrong: open. Emptied, it
  // stays as it is, so nothing folds away from under the cursor.
  if (filled !== had) {
    setHad(filled);
  }
  if (!open && (wrong || (filled && !had))) {
    setOpen(true);
  }
  return (
    <Collapsible.Root open={open} onOpenChange={setOpen} className="flex min-w-0 flex-col">
      <Collapsible.Trigger
        disabled={wrong}
        className="flex min-h-9 pointer-coarse:min-h-11 w-full min-w-0 items-center gap-1.5 rounded-md text-left text-sm outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
      >
        <ChevronRight
          aria-hidden
          className={cn("size-4 shrink-0 transition-transform", open && "rotate-90")}
        />
        <span className="shrink-0 font-medium">{label}</span>
        {!open && <span className="truncate text-muted-foreground">{summary}</span>}
      </Collapsible.Trigger>
      <Collapsible.Content className="flex min-w-0 flex-col gap-4 pt-2 pb-4 sm:pl-5.5">
        {children}
      </Collapsible.Content>
    </Collapsible.Root>
  );
}

/** The embed's fields, each removable, and Add field. */
function FieldsEditor({
  id,
  fields,
  offers,
  onChange,
}: {
  readonly id: string;
  readonly fields: readonly EmbedField[];
  readonly offers: ReturnType<typeof partOffers>;
  readonly onChange: (v: EmbedField[]) => void;
}) {
  const setField = (i: number, patch: Partial<EmbedField>) =>
    onChange(fields.map((f, j) => (j === i ? { ...f, ...patch } : f)));
  const addId = `${id}-add-field`;
  // Where the focus goes once a field was added or removed.
  const focusNext = useRef<string | null>(null);
  useEffect(() => {
    if (focusNext.current !== null) {
      document.getElementById(focusNext.current)?.focus();
      focusNext.current = null;
    }
  });
  return (
    <>
      {fields.map((f, i) => (
        <fieldset
          // Fields have no identity of their own; their order is theirs.
          // biome-ignore lint/suspicious/noArrayIndexKey: see above
          key={i}
          aria-label={t("embed.field", { n: i + 1 })}
          className="flex min-w-0 flex-col gap-3 rounded-md bg-muted/40 p-3"
        >
          <Text
            id={`${id}-field-${i}-name`}
            label={t("embed.fieldName")}
            value={f.name}
            max={MaxEmbedFieldName}
            missing={f.name.trim() === "" && f.value.trim() !== ""}
            offers={offers.title}
            onChange={(name) => setField(i, { name })}
          />
          <Text
            id={`${id}-field-${i}-value`}
            label={t("embed.fieldValue")}
            value={f.value}
            max={MaxEmbedFieldValue}
            missing={f.value.trim() === "" && f.name.trim() !== ""}
            multiline
            offers={offers.text}
            onChange={(v) => setField(i, { value: v })}
          />
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2.5">
              <Checkbox
                id={`${id}-field-${i}-inline`}
                checked={f.inline === true}
                onCheckedChange={(v) => setField(i, { inline: v === true })}
              />
              <label htmlFor={`${id}-field-${i}-inline`} className="text-sm">
                {t("embed.inline")}
              </label>
            </div>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              aria-label={t("embed.removeField", { n: i + 1 })}
              onClick={() => {
                focusNext.current = addId;
                onChange(fields.filter((_, j) => j !== i));
              }}
            >
              <Trash2 aria-hidden />
            </Button>
          </div>
        </fieldset>
      ))}
      <Button
        id={addId}
        type="button"
        variant="outline"
        size="sm"
        className="self-start"
        disabled={fields.length >= MaxEmbedFields}
        onClick={() => {
          focusNext.current = `${id}-field-${fields.length}-name`;
          onChange([...fields, { name: "", value: "" }]);
        }}
      >
        <Plus aria-hidden />
        {t("embed.addField")}
      </Button>
    </>
  );
}

/** The embed's editor: every part, the fields with Add field and their removal, and Remove embed
 * where the message can do without it (`onRemove`). `refused`: the server refused the embed, so
 * nothing filled stays folded. `offers` is what the message's text may hold. */
export function EmbedEditor({
  id,
  value,
  offers: text,
  onChange,
  onRemove,
  refused = false,
}: {
  readonly id: string;
  readonly value: Embed;
  readonly offers: Offers;
  readonly onChange: (v: Embed) => void;
  readonly onRemove?: () => void;
  readonly refused?: boolean;
}) {
  const set = (patch: Partial<Embed>) => onChange({ ...value, ...patch });
  const fields = value.fields ?? [];
  const total = embedTotal(value);
  const color = useTypedColor(value.color, (c) => set({ color: c }));
  const filled = filledParts(value);
  const wrong = wrongParts(value);
  const missing = missingTexts(value);
  const offers = partOffers(text);
  const part = (name: EmbedPartName, summary: string) => ({
    label: t(`embed.part.${name}`),
    summary,
    filled: filled.has(name),
    wrong: wrong.has(name) || (refused && filled.has(name)),
  });
  return (
    <fieldset className="flex min-w-0 flex-col gap-4 rounded-md border p-3 md:p-4">
      <legend className="px-1 font-medium text-sm">{t("embed")}</legend>
      <div className="flex items-center justify-between gap-2">
        <Counter id={`${id}-total`} count={total} max={MaxEmbedTotal} />
        {onRemove !== undefined && (
          <Button type="button" variant="ghost" size="sm" onClick={onRemove}>
            <Trash2 aria-hidden />
            {t("embed.remove")}
          </Button>
        )}
      </div>
      <Text
        id={`${id}-title`}
        label={t("embed.title")}
        value={value.title}
        max={MaxEmbedTitle}
        missing={missing.has("title")}
        offers={offers.title}
        onChange={(title) => set({ title })}
      />
      <Text
        id={`${id}-url`}
        label={t("embed.url")}
        value={value.url}
        offers={offers.link}
        onChange={(url) => set({ url })}
      />
      <Text
        id={`${id}-description`}
        label={t("embed.description")}
        value={value.description}
        max={MaxEmbedDescription}
        multiline
        offers={offers.text}
        onChange={(description) => set({ description })}
      />
      <div className="flex flex-col gap-1">
        <Part {...part("color", colorHex(value.color))}>
          <ColorField id={`${id}-color`} value={value.color} color={color} />
        </Part>
        <Part {...part("author", held(value.author?.name, value.author?.icon_url))}>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Text
              id={`${id}-author`}
              label={t("embed.author")}
              value={value.author?.name}
              max={MaxEmbedAuthor}
              missing={missing.has("author")}
              offers={offers.plain}
              onChange={(name) => set({ author: { ...value.author, name } })}
            />
            <Text
              id={`${id}-author-icon`}
              label={t("embed.authorIcon")}
              value={value.author?.icon_url}
              offers={offers.link}
              onChange={(icon_url) => set({ author: { name: "", ...value.author, icon_url } })}
            />
          </div>
        </Part>
        <Part {...part("fields", fields.length === 0 ? "" : fields.length.toLocaleString())}>
          <FieldsEditor
            id={id}
            fields={fields}
            offers={offers}
            onChange={(f) => set({ fields: f })}
          />
        </Part>
        <Part {...part("images", held(value.image?.url, value.thumbnail?.url))}>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Text
              id={`${id}-image`}
              label={t("embed.image")}
              value={value.image?.url}
              offers={offers.link}
              onChange={(url) => set({ image: { url } })}
            />
            <Text
              id={`${id}-thumbnail`}
              label={t("embed.thumbnail")}
              value={value.thumbnail?.url}
              offers={offers.link}
              onChange={(url) => set({ thumbnail: { url } })}
            />
          </div>
        </Part>
        <Part {...part("footer", held(value.footer?.text, value.footer?.icon_url))}>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <Text
              id={`${id}-footer`}
              label={t("embed.footer")}
              value={value.footer?.text}
              max={MaxEmbedFooter}
              missing={missing.has("footer")}
              offers={offers.plain}
              onChange={(text) => set({ footer: { ...value.footer, text } })}
            />
            <Text
              id={`${id}-footer-icon`}
              label={t("embed.footerIcon")}
              value={value.footer?.icon_url}
              offers={offers.link}
              onChange={(icon_url) => set({ footer: { text: "", ...value.footer, icon_url } })}
            />
          </div>
        </Part>
      </div>
    </fieldset>
  );
}

/** Whether the dashboard may load `url` as an image: the page's policy allows Discord's CDN only. */
function loadable(url: string): boolean {
  return url.startsWith("https://cdn.discordapp.com/");
}

/** An embed's image: the picture when the page may load it, else its link in a box. */
function Picture({ url, small = false }: { readonly url: string; readonly small?: boolean }) {
  if (loadable(url)) {
    return (
      <img
        src={url}
        alt=""
        className={small ? "size-16 rounded object-cover" : "max-h-72 max-w-full rounded"}
      />
    );
  }
  return (
    <span
      className={`flex items-center justify-center break-all rounded bg-muted p-2 text-center text-muted-foreground text-xs ${small ? "size-16" : "min-h-24 w-full"}`}
    >
      {url}
    </span>
  );
}

const noNames: MentionNames = {};
const linkedTitle = { ...titleRules, links: false };

/** A preview of `embed` as Discord shows it: the color bar, author, title, description, fields
 * (inline ones side by side), image, thumbnail and footer. The author and the footer hold no
 * Markdown. `names` are those the section knows for its mentions. */
export function EmbedPreview({
  embed,
  names: known = noNames,
}: {
  readonly embed: Embed;
  readonly names?: MentionNames;
}) {
  const names = useMentionNames(embedTexts(embed), known);
  const color = colorHex(embed.color) || "var(--border)";
  const fields = embed.fields ?? [];
  return (
    <figure
      aria-label={t("embed.preview")}
      className="flex max-w-lg gap-3 rounded-md border-l-4 bg-muted/50 p-3 text-sm"
      style={{ borderLeftColor: color }}
    >
      <div className="flex min-w-0 flex-1 flex-col gap-2">
        {embed.author !== undefined && embed.author.name !== "" && (
          <div className="flex items-center gap-2 font-medium text-xs">
            {embed.author.icon_url !== undefined && loadable(embed.author.icon_url) && (
              <img src={embed.author.icon_url} alt="" className="size-5 rounded-full" />
            )}
            <span className="break-words">{embed.author.name}</span>
          </div>
        )}
        {embed.title !== undefined && embed.title !== "" && (
          <div
            className={`whitespace-pre-wrap break-words font-semibold ${embed.url ? "text-primary underline-offset-4 hover:underline" : ""}`}
          >
            <Markdown
              text={embed.title}
              rules={embed.url ? linkedTitle : titleRules}
              names={names}
            />
          </div>
        )}
        {embed.description !== undefined && embed.description !== "" && (
          <div className="whitespace-pre-wrap break-words">
            <Markdown text={embed.description} names={names} />
          </div>
        )}
        {fields.length > 0 && (
          <dl className="grid gap-2 sm:grid-cols-3">
            {fields.map((f, i) => (
              <div
                // biome-ignore lint/suspicious/noArrayIndexKey: fields are ordered, not keyed
                key={i}
                className={f.inline === true ? "min-w-0" : "col-span-full min-w-0"}
              >
                <dt className="break-words font-semibold">
                  <Markdown text={f.name} rules={titleRules} names={names} />
                </dt>
                <dd className="whitespace-pre-wrap break-words">
                  <Markdown text={f.value} names={names} />
                </dd>
              </div>
            ))}
          </dl>
        )}
        {embed.image !== undefined && embed.image.url !== "" && <Picture url={embed.image.url} />}
        {embed.footer !== undefined && embed.footer.text !== "" && (
          <div className="flex items-center gap-2 text-muted-foreground text-xs">
            {embed.footer.icon_url !== undefined && loadable(embed.footer.icon_url) && (
              <img src={embed.footer.icon_url} alt="" className="size-5 rounded-full" />
            )}
            <span className="break-words">{embed.footer.text}</span>
          </div>
        )}
      </div>
      {embed.thumbnail !== undefined && embed.thumbnail.url !== "" && (
        <Picture url={embed.thumbnail.url} small />
      )}
    </figure>
  );
}
