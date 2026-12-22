import { Plus, Trash2 } from "lucide-react";
import { useState } from "react";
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
import { Counter } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { colorHex, embedTotal, parseColor } from "./embed-model";

// An embed in a form: the editor (every part, the fields added and removed) and a preview shaped
// like Discord's, placeholders as written.

interface TextProps {
  readonly id: string;
  readonly label: string;
  readonly value: string | undefined;
  readonly max?: number;
  readonly multiline?: boolean;
  readonly onChange: (v: string) => void;
}

/** One of the embed's texts or links: its label, the input and, with a limit, its length. */
function Text({ id, label, value, max, multiline = false, onChange }: TextProps) {
  const v = value ?? "";
  const over = max !== undefined && v.length > max;
  const control = {
    id,
    value: v,
    "aria-invalid": over,
    "aria-describedby": max === undefined ? undefined : `${id}-count`,
  };
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="font-medium text-sm">
          {label}
        </label>
        {max !== undefined && <Counter id={`${id}-count`} count={v.length} max={max} />}
      </div>
      {multiline ? (
        <Textarea
          {...control}
          className="min-h-24 font-mono"
          onChange={(e) => onChange(e.target.value)}
        />
      ) : (
        <Input {...control} autoComplete="off" onChange={(e) => onChange(e.target.value)} />
      )}
    </div>
  );
}

/** The embed's color: a typed hex value, kept as typed until it reads. */
function ColorField({
  id,
  value,
  onChange,
}: {
  readonly id: string;
  readonly value: number | undefined;
  readonly onChange: (v: number) => void;
}) {
  const [typed, setTyped] = useState(colorHex(value));
  const [shown, setShown] = useState(value);
  // A color that didn't come from here (a form without edits follows its record) replaces the text,
  // unless it is half typed.
  if (value !== shown) {
    setShown(value);
    const c = parseColor(typed);
    if (c !== undefined && c !== (value ?? 0)) {
      setTyped(colorHex(value));
    }
  }
  const bad = parseColor(typed) === undefined;
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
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
          aria-invalid={bad}
          value={typed}
          onChange={(e) => {
            setTyped(e.target.value);
            const c = parseColor(e.target.value);
            if (c !== undefined) {
              onChange(c);
            }
          }}
        />
      </div>
    </div>
  );
}

/** The embed's editor: every part, the fields with Add field and their removal, and Remove embed
 * where the message can do without it (`onRemove`). */
export function EmbedEditor({
  id,
  value,
  onChange,
  onRemove,
}: {
  readonly id: string;
  readonly value: Embed;
  readonly onChange: (v: Embed) => void;
  readonly onRemove?: () => void;
}) {
  const set = (patch: Partial<Embed>) => onChange({ ...value, ...patch });
  const fields = value.fields ?? [];
  const setField = (i: number, patch: Partial<EmbedField>) =>
    set({ fields: fields.map((f, j) => (j === i ? { ...f, ...patch } : f)) });
  const total = embedTotal(value);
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
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Text
          id={`${id}-author`}
          label={t("embed.author")}
          value={value.author?.name}
          max={MaxEmbedAuthor}
          onChange={(name) => set({ author: { ...value.author, name } })}
        />
        <Text
          id={`${id}-author-icon`}
          label={t("embed.authorIcon")}
          value={value.author?.icon_url}
          onChange={(icon_url) => set({ author: { name: value.author?.name ?? "", icon_url } })}
        />
      </div>
      <Text
        id={`${id}-title`}
        label={t("embed.title")}
        value={value.title}
        max={MaxEmbedTitle}
        onChange={(title) => set({ title })}
      />
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-[1fr_12rem]">
        <Text
          id={`${id}-url`}
          label={t("embed.url")}
          value={value.url}
          onChange={(url) => set({ url })}
        />
        <ColorField id={`${id}-color`} value={value.color} onChange={(color) => set({ color })} />
      </div>
      <Text
        id={`${id}-description`}
        label={t("embed.description")}
        value={value.description}
        max={MaxEmbedDescription}
        multiline
        onChange={(description) => set({ description })}
      />
      <div className="flex flex-col gap-3">
        {fields.map((f, i) => (
          <fieldset
            // Fields have no identity of their own; their order is theirs.
            // biome-ignore lint/suspicious/noArrayIndexKey: see above
            key={i}
            aria-label={t("embed.field", { n: i + 1 })}
            className="flex flex-col gap-3 rounded-md bg-muted/40 p-3"
          >
            <Text
              id={`${id}-field-${i}-name`}
              label={t("embed.fieldName")}
              value={f.name}
              max={MaxEmbedFieldName}
              onChange={(name) => setField(i, { name })}
            />
            <Text
              id={`${id}-field-${i}-value`}
              label={t("embed.fieldValue")}
              value={f.value}
              max={MaxEmbedFieldValue}
              multiline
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
                onClick={() => set({ fields: fields.filter((_, j) => j !== i) })}
              >
                <Trash2 aria-hidden />
              </Button>
            </div>
          </fieldset>
        ))}
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="self-start"
          disabled={fields.length >= MaxEmbedFields}
          onClick={() => set({ fields: [...fields, { name: "", value: "" }] })}
        >
          <Plus aria-hidden />
          {t("embed.addField")}
        </Button>
      </div>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Text
          id={`${id}-image`}
          label={t("embed.image")}
          value={value.image?.url}
          onChange={(url) => set({ image: { url } })}
        />
        <Text
          id={`${id}-thumbnail`}
          label={t("embed.thumbnail")}
          value={value.thumbnail?.url}
          onChange={(url) => set({ thumbnail: { url } })}
        />
      </div>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Text
          id={`${id}-footer`}
          label={t("embed.footer")}
          value={value.footer?.text}
          max={MaxEmbedFooter}
          onChange={(text) => set({ footer: { ...value.footer, text } })}
        />
        <Text
          id={`${id}-footer-icon`}
          label={t("embed.footerIcon")}
          value={value.footer?.icon_url}
          onChange={(icon_url) => set({ footer: { text: value.footer?.text ?? "", icon_url } })}
        />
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

/** A preview of `embed` shaped like Discord's: the color bar, author, title, description,
 * fields (inline ones side by side), image, thumbnail and footer, the placeholders as written. */
export function EmbedPreview({ embed }: { readonly embed: Embed }) {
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
            {embed.title}
          </div>
        )}
        {embed.description !== undefined && embed.description !== "" && (
          <div className="whitespace-pre-wrap break-words">{embed.description}</div>
        )}
        {fields.length > 0 && (
          <dl className="grid grid-cols-3 gap-2">
            {fields.map((f, i) => (
              <div
                // biome-ignore lint/suspicious/noArrayIndexKey: fields are ordered, not keyed
                key={i}
                className={f.inline === true ? "col-span-1 min-w-0" : "col-span-3 min-w-0"}
              >
                <dt className="break-words font-semibold">{f.name}</dt>
                <dd className="whitespace-pre-wrap break-words">{f.value}</dd>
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
