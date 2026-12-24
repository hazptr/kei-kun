import { useQuery } from "@tanstack/react-query";
import { ChevronDown } from "lucide-react";
import { type RefObject, useRef } from "react";
import { PathReasons, type SavedReasons } from "@/api/gen/mod";
import { useApi } from "@/app/api";
import { t } from "@/app/strings";
import { pasteText } from "@/components/post-text/caret";
import { useChannelNames } from "@/components/post-text/mentions";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { channelsKey, channelsPath } from "./channels-model";
import { apiBase } from "./model";

const channels = { key: channelsKey, path: channelsPath };
const mention = /<#(\d+)>/g;

/** A case's reason as text, its channel mentions as #name; one the viewer can't see stays as it is. */
export function ReasonText({ text }: { readonly text: string }) {
  const names = useChannelNames(channels, text.search(mention) >= 0);
  return text.replace(mention, (written, id: string) => {
    const channel = names?.find((c) => c.id === id);
    return channel === undefined ? written : `#${channel.name}`;
  });
}

/** Puts `text` in place of all of `field`'s. An undo brings the old text back selected: typing on goes
 * behind it, not over it, as everywhere (PostText). */
function replaceAll(field: HTMLTextAreaElement, text: string) {
  const old = field.value;
  field.addEventListener("input", (e) => {
    if ((e as InputEvent).inputType === "historyUndo" && field.value === old) {
      window.setTimeout(() => field.setSelectionRange(old.length, old.length));
    }
  });
  pasteText(field, 0, old.length, text);
}

/** The saved reasons (ADR 0035 §7) in a menu; none without any. A pick takes the place of the text in
 * `field`, as if typed, so one undo brings it back. */
export function SavedReasonsButton({ field }: { readonly field: RefObject<HTMLElement | null> }) {
  const api = useApi();
  const { data } = useQuery({
    queryKey: ["mod", "reasons"],
    queryFn: ({ signal }) => api.get<SavedReasons>(`${apiBase}${PathReasons}`, signal),
    refetchInterval: false,
  });
  const picked = useRef<string | null>(null);
  if (data === undefined || data.items.length === 0) {
    return null;
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button type="button" variant="ghost" size="xs">
          {t("mod.savedReasons")}
          <ChevronDown aria-hidden />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        collisionPadding={16}
        className="max-w-[min(24rem,calc(100vw-2rem))]"
        onCloseAutoFocus={(e) => {
          const el = field.current;
          if (picked.current !== null && el instanceof HTMLTextAreaElement) {
            e.preventDefault(); // the focus goes to the text
            replaceAll(el, picked.current);
          }
          picked.current = null;
        }}
      >
        {data.items.map((r) => (
          <DropdownMenuItem
            key={r.name}
            className="flex-col items-start gap-0"
            onSelect={() => {
              picked.current = r.reason;
            }}
          >
            <span className="max-w-full break-words font-medium">{r.name}</span>
            <span className="line-clamp-2 max-w-full break-words text-muted-foreground text-xs">
              <ReasonText text={r.reason} />
            </span>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
