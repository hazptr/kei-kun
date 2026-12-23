import { ExternalLink } from "lucide-react";
import { type ReactNode, useId } from "react";
import { Link } from "react-router";
import type { HealthFix, HealthProblem, HealthValue } from "@/api/gen/dashboard";
import { CopyLinkButton } from "@/components/copy-link";
import { Button } from "@/components/ui/button";
import { useNow } from "./clock";
import { formatStarted } from "./format";
import { visibleSections } from "./sections";
import { useSession } from "./session";
import { relativeTime, t } from "./strings";

/** A settings group's page, at `key` when one is given. */
export function groupPage(group: string, key = ""): string {
  if (group === "access") {
    return "/access";
  }
  return `/m/settings/${group}${key === "" ? "" : `#${key}`}`;
}

/** The fixes of problems the viewer can use, each once: they often share one. */
function fixesOf(problems: readonly HealthProblem[], settings: boolean): HealthFix[] {
  const fixes = new Map<string, HealthFix>();
  for (const { fix } of problems) {
    if (fix !== null && (fix.invite !== "" || settings)) {
      const id = fix.invite !== "" ? fix.invite : fix.group;
      fixes.set(id, fixes.get(id) ?? fix);
    }
  }
  return [...fixes.values()];
}

/** Whether the viewer has the settings pages. */
export function useSettings(): boolean {
  const { me } = useSession();
  return visibleSections(me).some((s) => s.name === "settings");
}

interface ProblemsProps {
  readonly problems: readonly HealthProblem[];
  /** The element naming the module, part of the invite buttons' names. */
  readonly titleId: string;
}

/** What is wrong with a module, a line each, then where to fix it. */
export function Problems({ problems, titleId }: ProblemsProps) {
  return problems.length === 0 ? null : (
    <div className="flex min-w-0 flex-col gap-2">
      <ProblemList problems={problems} />
      <Fixes problems={problems} titleId={titleId} />
    </div>
  );
}

/** What is wrong with a module, a line each. */
export function ProblemList({ problems }: { readonly problems: readonly HealthProblem[] }) {
  return (
    <ul className="flex min-w-0 flex-col gap-0.5 text-sm">
      {problems.map((p, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: problems can repeat; the list is the server's order
        <li key={i} className="wrap-anywhere text-muted-foreground">
          <ProblemText problem={p} />
        </li>
      ))}
    </ul>
  );
}

interface FixesProps extends ProblemsProps {
  /** Shown when the viewer has none of the fixes, or there is none. */
  readonly otherwise?: ReactNode;
}

/** Where the viewer fixes the problems: the invite link, the settings. */
export function Fixes({ problems, titleId, otherwise = null }: FixesProps) {
  const fixes = fixesOf(problems, useSettings());
  if (fixes.length === 0) {
    return otherwise;
  }
  return (
    <div className="flex flex-wrap items-center gap-2">
      {fixes.map((f) =>
        f.invite !== "" ? (
          <InviteFix key={f.invite} fix={f} titleId={titleId} />
        ) : (
          <Button key={f.group} asChild size="sm" variant="outline">
            <Link to={groupPage(f.group, f.key)}>{t("health.settings", { title: f.title })}</Link>
          </Button>
        ),
      )}
    </div>
  );
}

function ProblemText({ problem: p }: { readonly problem: HealthProblem }) {
  const now = useNow();
  return (
    <>
      {p.subject !== null && (
        <span className="text-foreground">
          <Value value={p.subject} />
          {": "}
        </span>
      )}
      {p.retry === null ? (
        p.text
      ) : (
        <span title={formatStarted(p.retry)}>
          {t("health.retry", {
            text: p.text,
            // A try that is due hasn't been reported yet.
            when: relativeTime(p.retry, Math.min(now, Date.parse(p.retry) - 1)),
          })}
        </span>
      )}
    </>
  );
}

/** The invite link, opened in a new tab, and its copy button. */
function InviteFix({ fix, titleId }: { readonly fix: HealthFix; readonly titleId: string }) {
  const linkId = useId();
  return (
    <span className="flex items-center gap-2">
      <Button asChild size="sm">
        <a
          id={linkId}
          href={fix.invite}
          target="_blank"
          rel="noopener noreferrer"
          aria-labelledby={`${linkId} ${titleId}`}
        >
          {fix.join ? t("setup.add") : t("overview.grant")}
          <ExternalLink aria-hidden data-icon="inline-end" />{" "}
          <span className="sr-only">{t("link.newTab")}</span>
        </a>
      </Button>
      <CopyLinkButton url={fix.invite} titleId={titleId} />
    </span>
  );
}

/** A health value: a link where it has one, else its text. */
export function Value({ value: v }: { readonly value: HealthValue }) {
  const now = useNow();
  if (v.at !== undefined) {
    return <span title={formatStarted(v.at)}>{relativeTime(v.at, now)}</span>;
  }
  if (v.url === undefined || v.url === "") {
    return v.text;
  }
  return (
    <a href={v.url} target="_blank" rel="noopener noreferrer" className="hover:text-foreground">
      <span className="underline underline-offset-2">{v.text}</span>{" "}
      <ExternalLink aria-hidden className="inline size-3" />
      <span className="sr-only">{t("link.newTab")}</span>
    </a>
  );
}
