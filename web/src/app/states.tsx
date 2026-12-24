import { CircleAlert, LoaderCircle, RotateCw } from "lucide-react";
import type { ReactNode } from "react";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { ApiError, CodeNetwork } from "./api";
import { t } from "./strings";

/** A spinner with an accessible name, for a page or screen still loading. */
export function Loading({ className }: { readonly className?: string }) {
  return (
    <div role="status" className={className ?? "flex justify-center p-8"}>
      <LoaderCircle aria-hidden className="size-5 animate-spin text-muted-foreground" />
      <span className="sr-only">{t("state.loading")}</span>
    </div>
  );
}

/** What a proxy in front of the bot answers with while the bot is down or doesn't answer in time. */
const proxyStatuses: readonly number[] = [502, 503, 504];

/**
 * The text shown for a failure: the server's message as it is (with the request ID of an internal
 * error), the client's wording for a failure that never got the server's envelope, and a generic
 * line for anything else: an exception's own text is never shown. withId false leaves the request ID
 * to the caller.
 */
export function errorText(err: unknown, withId = true): string {
  if (!(err instanceof ApiError)) {
    return t("error.generic");
  }
  if (err.code === CodeNetwork) {
    return t("error.network");
  }
  if (err.message === "") {
    // A proxy answering for a server it can't reach.
    if (proxyStatuses.includes(err.status)) {
      return t("error.network");
    }
    return t("error.badResponse", { status: String(err.status) });
  }
  if (withId && err.requestId !== undefined) {
    return t("error.withId", { message: err.message, requestId: err.requestId });
  }
  return err.message;
}

interface ErrorStateProps {
  readonly title?: string;
  /** The failure; omitted when the title says it all. */
  readonly error?: unknown;
  readonly onRetry?: () => void;
}

/** A failed load: title, the error's text, and a retry button when there is something to retry. */
export function ErrorState({ title, error, onRetry }: ErrorStateProps) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle>{title ?? t("state.error")}</AlertTitle>
      {error !== undefined && <AlertDescription>{errorText(error)}</AlertDescription>}
      {onRetry !== undefined && (
        <AlertAction>
          <Button variant="outline" size="sm" onClick={onRetry}>
            <RotateCw aria-hidden />
            {t("state.retry")}
          </Button>
        </AlertAction>
      )}
    </Alert>
  );
}

/** A centred column for screens shown without the shell (sign-in, a failed session load). */
export function Screen({ children }: { readonly children: ReactNode }) {
  return (
    <main className="flex min-h-svh flex-col items-center justify-center gap-6 p-6">
      <div className="flex w-full max-w-sm flex-col gap-6">{children}</div>
    </main>
  );
}

/** A page this viewer can't open, or that this bot doesn't have now. */
export function SectionUnavailable({
  heading: Heading = "h1",
}: {
  readonly heading?: "h1" | "h2";
}) {
  return <Heading className="font-semibold text-2xl">{t("state.sectionUnavailable")}</Heading>;
}
