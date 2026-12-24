import { cn } from "@/lib/utils";
import { useBrand } from "./brand";
import { t } from "./strings";

/** The bot's public privacy page (ADR 0036), HTML from the server: a page load, not a route. */
export const privacyPath = "/privacy";

/** The link to the privacy page in a new tab; nothing while there is none. */
export function PrivacyLink({ className }: { readonly className: string }) {
  const { privacy } = useBrand();
  if (!privacy) {
    return null;
  }
  return (
    <a
      href={privacyPath}
      target="_blank"
      rel="noopener"
      className={cn("text-muted-foreground text-xs underline-offset-4 hover:underline", className)}
    >
      {t("privacy.link")} <span className="sr-only">{t("link.newTab")}</span>
    </a>
  );
}
