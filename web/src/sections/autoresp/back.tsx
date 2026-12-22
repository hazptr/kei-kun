import { ChevronLeft } from "lucide-react";
import { Link } from "react-router";
import { t } from "@/app/strings";
import { listPath } from "./model";

/** The link back to the rule list. */
export function BackLink() {
  return (
    <Link
      to={listPath}
      className="inline-flex min-h-8 w-fit items-center gap-1 text-muted-foreground text-sm hover:text-foreground"
    >
      <ChevronLeft aria-hidden className="size-4" />
      {t("autoresp.title")}
    </Link>
  );
}
