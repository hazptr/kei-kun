import { ExternalLink } from "lucide-react";
import { useId } from "react";
import { Link } from "react-router";
import type { HealthFix, HealthProblem, HealthValue } from "@/api/gen/dashboard";
import { CopyLinkButton } from "@/components/copy-link";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useNow } from "./clock";
import { formatStarted, moduleTone } from "./format";
import { toneText } from "./health";
import { visibleSections } from "./sections";
import { useSession } from "./session";
import { relativeTime, t } from "./strings";

/** A settings group's page. */
export function groupPage(group: string): string {
  return group === "access" ? "/access" : `/m/settings/${group}`;
}

/** The fixes of problems, each once: they often share one. */
function fixesOf(problems: readonly HealthProblem[]): HealthFix[] {
  const fixes = new Map<string, HealthFix>();
  for (const { fix } of problems) {
    if (fix !== null) {
      const id = fix.invite !== "" ? fix.invite : fix.group;
      fixes.set(id, fixes.get(id) ?? fix);
    }
  }
  return [...fixes.values()];
}

interface ProblemsProps {
  readonly problems: readonly HealthProblem[];
  /** The element naming the module, part of the invite buttons' names. */
  readonly titleId: string;
}

/** What is wrong with a module, a line each, then where to fix it. */
export function Problems({ problems, titleId }: ProblemsProps) {
  const { me } = useSession();
  const settings = visibleSections(me).some((s) => s.name === "settings");
  if (problems.length === 0) {
    return null;
  }
  const fixes = fixesOf(problems).filter((f) => f.invite !== "" || settings);
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <ul className="flex flex-col gap-1 text-sm">
        {problems.map((p, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: problems can repeat; the list is the server's order
          <li key={i} className={cn("wrap-anywhere", toneText[moduleTone(p.state)])}>
            <ProblemText problem={p} />
          </li>
        ))}
      </ul>
      {fixes.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          {fixes.map((f) =>
            f.invite !== "" ? (
              <InviteFix key={f.invite} fix={f} titleId={titleId} />
            ) : (
              <Button key={f.group} asChild size="sm" variant="outline">
                <Link to={groupPage(f.group)}>{t("health.settings", { title: f.title })}</Link>
              </Button>
            ),
          )}
        </div>
      )}
    </div>
  );
}

function ProblemText({ problem: p }: { readonly problem: HealthProblem }) {
  const now = useNow();
  return (
    <>
      {p.subject !== null && (
        <>
          <Value value={p.subject} />
          {": "}
        </>
      )}
      {p.text}
      {p.retry !== null && (
        <>
          {" · "}
          <time dateTime={p.retry} title={formatStarted(p.retry)}>
            {t("health.retry", { when: relativeTime(p.retry, now) })}
          </time>
        </>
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

/** A health value as text, a time relative to `now` (ms). */
export function valueText(v: HealthValue, now: number): string {
  return v.at !== undefined ? relativeTime(v.at, now) : v.text;
}

/** A health value: a link where it has one, else its text. */
export function Value({ value: v }: { readonly value: HealthValue }) {
  const now = useNow();
  if (v.url === undefined || v.url === "") {
    return valueText(v, now);
  }
  return (
    <a
      href={v.url}
      target="_blank"
      rel="noopener noreferrer"
      className="underline underline-offset-2 hover:text-foreground"
    >
      {v.text} <span className="sr-only">{t("link.newTab")}</span>
    </a>
  );
}
