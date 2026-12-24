import { useId } from "react";
import { useBrand } from "@/app/brand";
import { privacyPath } from "@/app/privacy";
import { t } from "@/app/strings";
import { CopyLinkButton } from "@/components/copy-link";

/** The privacy page's address, for the Developer Portal, once the saved contact publishes it. */
export function PrivacyAddress() {
  const titleId = useId();
  const { privacy } = useBrand();
  if (!privacy) {
    return null;
  }
  const url = new URL(privacyPath, window.location.origin).href;
  return (
    <figure className="flex flex-col gap-1 rounded-lg border bg-muted/50 p-4 text-sm">
      <figcaption id={titleId} className="text-muted-foreground text-xs">
        {t("settings.privacyAddress")}
      </figcaption>
      <div className="flex flex-wrap items-center gap-2">
        <a
          href={url}
          target="_blank"
          rel="noopener"
          className="min-w-0 break-all underline underline-offset-4"
        >
          {url} <span className="sr-only">{t("link.newTab")}</span>
        </a>
        <CopyLinkButton url={url} titleId={titleId} />
      </div>
    </figure>
  );
}
