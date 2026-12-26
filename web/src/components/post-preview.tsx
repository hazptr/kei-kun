import { useId } from "react";
import type { Embed } from "@/api/gen/reply";
import { t } from "@/app/strings";
import { Markdown, type MentionNames, useMentionNames } from "@/components/discord-markdown";
import { EmbedPreview } from "@/components/embed";

/** A message as Discord shows it: its text over its embed, both as they will be sent; nothing
 * while there is neither. */
export function PostPreview({
  text,
  embed,
  names,
}: {
  readonly text: string;
  readonly embed: Embed | null;
  /** What the mentions of the text and the embed name. */
  readonly names: MentionNames;
}) {
  const shown = useMentionNames([text], names);
  const labelId = useId();
  if (text === "" && embed === null) {
    return null;
  }
  return (
    <section aria-labelledby={labelId} className="flex min-w-0 flex-col gap-1.5">
      <span id={labelId} className="font-medium text-sm">
        {t("post.preview")}
      </span>
      {text !== "" && (
        <div className="whitespace-pre-wrap break-words rounded-md border p-3 text-sm">
          <Markdown text={text} names={shown} />
        </div>
      )}
      {embed !== null && <EmbedPreview embed={embed} names={names} />}
    </section>
  );
}
