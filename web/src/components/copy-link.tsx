import { Check, Copy } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";

type CopyState = "idle" | "copied" | "failed";

const copiedShownMs = 2_000;

interface CopyLinkButtonProps {
  readonly url: string;
  /** The element that says what the link is, part of the button's name. */
  readonly titleId: string;
}

/**
 * Copies url; "Copied" (or "Copy failed") shows next to it for two seconds, in a live region
 * that is the only place the result is said. Absent where the browser has no clipboard (plain
 * http off localhost).
 */
export function CopyLinkButton({ url, titleId }: CopyLinkButtonProps) {
  const labelId = useId();
  const [copy, setCopy] = useState<CopyState>("idle");
  useEffect(() => {
    if (copy === "idle") {
      return;
    }
    const id = window.setTimeout(() => setCopy("idle"), copiedShownMs);
    return () => window.clearTimeout(id);
  }, [copy]);
  const clip = navigator.clipboard as Clipboard | undefined;
  if (clip === undefined) {
    return null;
  }
  const onClick = () => {
    clip.writeText(url).then(
      () => setCopy("copied"),
      () => setCopy("failed"),
    );
  };
  return (
    <>
      <Button
        variant="outline"
        size="icon-sm"
        aria-labelledby={`${labelId} ${titleId}`}
        onClick={onClick}
      >
        {copy === "copied" ? <Check aria-hidden /> : <Copy aria-hidden />}
        <span id={labelId} className="sr-only">
          {t("overview.copyLink")}
        </span>
      </Button>
      <span aria-live="polite" className="text-muted-foreground text-xs empty:-ml-2">
        {copy === "copied"
          ? t("overview.copied")
          : copy === "failed"
            ? t("overview.copyFailed")
            : ""}
      </span>
    </>
  );
}
