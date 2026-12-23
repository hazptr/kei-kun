import { ExternalLink } from "lucide-react";
import type { ReactNode } from "react";
import type { Identity, Opens, Target } from "@/api/gen/filing";
import { formatStarted } from "@/app/format";
import { When } from "@/app/list";
import { t } from "@/app/strings";
import { ProblemText } from "@/components/problem-text";
import { Badge } from "@/components/ui/badge";
import { repoUrl } from "./model";

// What the account card and its dialog share.

/** A link to GitHub, in a new tab. */
export function GitHubLink({
  href,
  id,
  children,
}: {
  readonly href: string;
  readonly id?: string;
  readonly children: ReactNode;
}) {
  return (
    <a
      id={id}
      href={href}
      target="_blank"
      rel="noreferrer"
      className="inline-flex min-h-8 items-center gap-1 break-all underline underline-offset-4"
    >
      {children}
      <ExternalLink aria-hidden className="size-3.5 shrink-0" />
      <span className="sr-only">{t("link.newTab")}</span>
    </a>
  );
}

/** An account's picture and @login. */
export function Who({ identity }: { readonly identity: Identity }) {
  return (
    <span className="inline-flex min-w-0 items-center gap-2 font-medium">
      {identity.avatar !== "" && (
        <img src={identity.avatar} alt="" className="size-8 shrink-0 rounded-full" />
      )}
      <span className="break-all">{`@${identity.login}`}</span>
    </span>
  );
}

/** A token's end. */
export function Expires({ at }: { readonly at: string | null }) {
  return at === null ? (
    t("github.expiresNever")
  ) : (
    <span className="flex flex-wrap items-center gap-x-2">
      {formatStarted(at)}
      <When at={at} />
    </span>
  );
}

/** The rows of a description list. */
export function Rows({ children }: { readonly children: ReactNode }) {
  return (
    <dl className="grid grid-cols-[auto_1fr] items-center gap-x-6 gap-y-2 text-sm">{children}</dl>
  );
}

export function Row({ label, children }: { readonly label: string; readonly children: ReactNode }) {
  return (
    <>
      <dt className="font-medium text-muted-foreground">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  );
}

/** The repositories: the account's role in each, what that means, and why one is unavailable. */
export function Targets({
  targets,
  opens,
}: {
  readonly targets: readonly Target[];
  /** Each one's answer to whether issues can be opened, once asked. */
  readonly opens?: ReadonlyMap<number, Opens> | undefined;
}) {
  return (
    <ul className="divide-y rounded-lg border">
      {targets.map((x) => {
        const o = opens?.get(x.id);
        return (
          <li key={x.id} className="flex flex-col gap-1 px-3 py-2 text-sm">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <GitHubLink href={repoUrl(x.name)}>{x.name}</GitHubLink>
              <Badge variant="secondary">
                {t("github.role", { role: t(`github.role.${x.role}`) })}
              </Badge>
              {x.writes && <Badge variant="outline">{t("github.writeAccess")}</Badge>}
              {!x.labels && x.problem === "" && (
                <Badge variant="outline">{t("github.noLabels")}</Badge>
              )}
              {x.unsearched !== "" && x.problem === "" && (
                <Badge variant="outline">{t("github.unsearched", { reason: x.unsearched })}</Badge>
              )}
              {o !== undefined && (
                <Badge variant={o === "no" ? "destructive" : "outline"}>
                  {t(`github.opens.${o}`)}
                </Badge>
              )}
            </div>
            <ProblemText
              id={`target-${x.id}`}
              messages={x.problem === "" ? undefined : [x.problem]}
            />
          </li>
        );
      })}
    </ul>
  );
}
