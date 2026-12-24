import { useQuery } from "@tanstack/react-query";
import { CircleAlert, ExternalLink, Lock } from "lucide-react";
import { type Ref, useEffect, useRef, useState } from "react";
import type { Setup } from "@/api/gen/dashboard";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { useApi } from "./api";
import { BotAvatar, useBrand } from "./brand";
import { PrivacyLink } from "./privacy";
import { setupIdlePollMs, setupKey, setupPollMs } from "./query";
import { Loading, Screen } from "./states";
import { type SignInOutcome, signInOutcomes, t } from "./strings";

/** The `?signin=` values /auth/callback and /auth/login redirect with (ADR 0006 §6). */
const callbackOutcomes: readonly SignInOutcome[] = [
  "denied",
  "cancelled",
  "expired",
  "busy",
  "unavailable",
  "blocked",
];

/** Reads `?signin=` from a search string; unknown values are ignored. */
export function outcomeFromSearch(search: string): SignInOutcome | undefined {
  const v = new URLSearchParams(search).get("signin");
  return callbackOutcomes.find((o) => o === v);
}

/** The path with `signin` taken out of its query, the rest (and the fragment) kept. */
export function withoutSignin(pathname: string, search: string, hash: string): string {
  const params = new URLSearchParams(search);
  params.delete("signin");
  const q = params.toString();
  return `${pathname}${q === "" ? "" : `?${q}`}${hash}`;
}

interface SignInScreenProps {
  /** Where to land after signing in. */
  readonly next: string;
  readonly outcome?: SignInOutcome | undefined;
}

/** What the signed-out card shows: a setup state, or the sign-in. */
type View =
  | {
      readonly kind: "setup";
      readonly title: string;
      readonly detail?: string;
      /** Add to server's link; no button without one. */
      readonly inviteUrl: string | undefined;
    }
  | { readonly kind: "signin" };

/** The view for an /api/setup answer (ADR 0012 §4). */
function viewOf(data: Setup | undefined): View {
  if (data === undefined) {
    // /api/setup hasn't answered (the first poll failed): the sign-in, which polling replaces once
    // it answers. In setup mode /auth/login only redirects back here, so a sign-in started now
    // lands on this screen again.
    return { kind: "signin" };
  }
  if (!data.known) {
    return { kind: "setup", title: t("setup.connecting"), inviteUrl: undefined };
  }
  if (!data.bound && data.publicBot) {
    return {
      kind: "setup",
      title: t("setup.publicBot"),
      detail: t("setup.publicBotOff"),
      inviteUrl: undefined,
    };
  }
  if (!data.bound) {
    return { kind: "setup", title: t("setup.notAdded"), inviteUrl: data.inviteUrl };
  }
  if (!data.inServer) {
    return { kind: "setup", title: t("setup.notInServer"), inviteUrl: data.inviteUrl };
  }
  return { kind: "signin" };
}

/**
 * The signed-out screen, from /api/setup (ADR 0012 §4): "Bot connecting" before the bot is known;
 * unbound, "Public Bot on" or "Bot not added" with the setup link; bound and out, "Bot not in the
 * server" with the invite; the sign-in once bound and in, and when /api/setup never answered. It
 * asks again every 5 s until the bot is bound and in the server (failures included, such as during
 * the setup server's handoff; the last answer stays shown), then every 30 s for a removal.
 *
 * One card shows every state, its title in a polite live region, so a change is announced. On the
 * swap from a setup state to the sign-in, focus moves to the sign-in button when it was in the
 * card (on Add to server), else to the heading.
 */
export function SignInScreen(props: SignInScreenProps) {
  const api = useApi();
  const setup = useQuery({
    queryKey: setupKey,
    queryFn: ({ signal }) => api.setup(signal),
    retry: false,
    staleTime: 0,
    refetchInterval: (q) => {
      const d = q.state.data;
      const settled =
        q.state.status === "success" && d !== undefined && d.known && d.bound && d.inServer;
      return settled ? setupIdlePollMs : setupPollMs;
    },
    // Add to server opens another tab; keep polling while this one is hidden.
    refetchIntervalInBackground: true,
  });
  const view = viewOf(setup.data);
  const kind = setup.isPending ? "pending" : view.kind;

  const cardRef = useRef<HTMLDivElement>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);
  const signInRef = useRef<HTMLAnchorElement>(null);
  const focusTo = useRef<"button" | "heading" | undefined>(undefined);
  const [shownKind, setShownKind] = useState(kind);
  if (shownKind !== kind) {
    // The DOM still shows the previous view here: where focus is now decides where it goes.
    if (shownKind === "setup" && kind === "signin") {
      focusTo.current = cardRef.current?.contains(document.activeElement) ? "button" : "heading";
    }
    setShownKind(kind);
  }
  useEffect(() => {
    const to = focusTo.current;
    focusTo.current = undefined;
    if (shownKind !== "signin" || to === undefined) {
      return;
    }
    (to === "button" ? signInRef.current : headingRef.current)?.focus();
  }, [shownKind]);

  if (setup.isPending) {
    return <Loading className="flex min-h-svh items-center justify-center" />;
  }
  const title = view.kind === "signin" ? t("signIn.title") : view.title;
  const shown =
    view.kind === "signin" && props.outcome !== undefined
      ? signInOutcomes[props.outcome]
      : undefined;
  return (
    <Screen>
      <Brand />
      <Card ref={cardRef}>
        <CardHeader>
          <div role="status" aria-live="polite" className="flex flex-col gap-1.5">
            <CardTitle>
              <h2 ref={headingRef} tabIndex={-1} className="outline-none">
                {title}
              </h2>
            </CardTitle>
            {view.kind === "setup" && view.detail !== undefined && (
              <CardDescription>{view.detail}</CardDescription>
            )}
          </div>
        </CardHeader>
        {view.kind === "signin" ? (
          <SignIn next={props.next} buttonRef={signInRef} />
        ) : (
          view.inviteUrl !== undefined &&
          view.inviteUrl !== "" && <AddToServer inviteUrl={view.inviteUrl} />
        )}
      </Card>
      {shown !== undefined && (
        <Alert variant="destructive">
          <CircleAlert aria-hidden />
          <AlertTitle>{t(shown.title)}</AlertTitle>
          {shown.detail !== undefined && <AlertDescription>{t(shown.detail)}</AlertDescription>}
        </Alert>
      )}
      <PrivacyLink className="self-center" />
    </Screen>
  );
}

function Brand() {
  const { name } = useBrand();
  return (
    <div className="flex flex-col items-center gap-2 text-center">
      <BotAvatar className="size-12 text-lg" />
      <h1 className="font-semibold text-xl">{name}</h1>
      <p className="text-muted-foreground text-sm">{t("app.tagline")}</p>
    </div>
  );
}

/** Add to server: the invite or setup link, in a new tab, never shown as text. */
function AddToServer({ inviteUrl }: { readonly inviteUrl: string }) {
  return (
    <CardContent>
      <Button asChild size="lg" className="w-full">
        <a href={inviteUrl} target="_blank" rel="noopener noreferrer">
          {t("setup.add")}
          <ExternalLink aria-hidden data-icon="inline-end" />{" "}
          <span className="sr-only">{t("link.newTab")}</span>
        </a>
      </Button>
    </CardContent>
  );
}

interface SignInProps {
  readonly next: string;
  readonly buttonRef: Ref<HTMLAnchorElement>;
}

/** Sign-in is a full-page navigation to /auth/login, which sends the browser to Discord. */
function SignIn({ next, buttonRef }: SignInProps) {
  const href = `/auth/login?next=${encodeURIComponent(next)}`;
  return (
    <CardContent className="flex flex-col gap-4">
      <Button asChild size="lg" className="w-full bg-[#5865f2] text-white hover:bg-[#4752c4]">
        <a ref={buttonRef} href={href}>
          {t("signIn.button")}
        </a>
      </Button>
      <p className="flex items-center gap-2 border-t pt-4 text-muted-foreground text-xs">
        <Lock aria-hidden className="size-3.5" />
        {t("signIn.scope")}
      </p>
    </CardContent>
  );
}
