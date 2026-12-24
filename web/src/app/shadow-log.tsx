import { Link } from "react-router";
import { cn } from "@/lib/utils";
import { hasSection, modeOn, modeShadow, shadowLogTab } from "./features";
import { useSession } from "./session";
import { t } from "./strings";

interface ShadowLogLinkProps {
  /** The feature. */
  readonly module: string;
  /** The module's name. */
  readonly label: string;
  /** The mode it runs in. */
  readonly mode: string;
  /** Its silent switches that are on. */
  readonly silent: readonly unknown[];
  readonly className?: string;
}

/** A link to what the module would have done, while it or a part of it is silent; nothing for a
 * viewer without the shadow log. */
export function ShadowLogLink({ module, label, mode, silent, className }: ShadowLogLinkProps) {
  const { me } = useSession();
  const writes = mode === modeShadow || (mode === modeOn && silent.length > 0);
  if (!writes || !hasSection(me, shadowLogTab)) {
    return null;
  }
  return (
    <Link
      to={`/m/${module}/${shadowLogTab}`}
      aria-label={t("shadowlog.of", { module: label })}
      className={cn("text-primary text-xs underline-offset-4 hover:underline", className)}
    >
      {t("shadowlog.title")}
    </Link>
  );
}
