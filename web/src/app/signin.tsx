import { useQuery } from "@tanstack/react-query";
import { CircleAlert, ExternalLink, Lock } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { useApi } from "./api";
import { BotAvatar, useBrand } from "./brand";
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

/**
 * The signed-out screen, from /api/setup: "Bot connecting" before the gateway's first READY,
 * the setup state (Add to server) while the bot isn't in the server, the sign-in otherwise and
 * when /api/setup never answered. It asks again every 5 s until the bot is known to be in the
 * server (failures included; the last answer stays shown), then every 30 s for a removal.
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
      const settled = q.state.status === "success" && d !== undefined && d.known && d.inServer;
      return settled ? setupIdlePollMs : setupPollMs;
    },
    // Add to server opens another tab; keep polling while this one is hidden.
    refetchIntervalInBackground: true,
  });
  const data = setup.data;
  if (setup.isPending) {
    return <Loading className="flex min-h-svh items-center justify-center" />;
  }
  if (data !== undefined && !data.known) {
    return <SetupState title={t("setup.connecting")} inviteUrl={undefined} />;
  }
  if (data !== undefined && !data.inServer) {
    return <SetupState title={t("setup.title")} inviteUrl={data.inviteUrl} />;
  }
  return <SignIn {...props} />;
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

interface SetupStateProps {
  readonly title: string;
  readonly inviteUrl: string | undefined;
}

/**
 * Sign-in can't check staff yet: the bot isn't in the server (the screen offers the invite) or
 * isn't connected.
 */
function SetupState({ title, inviteUrl }: SetupStateProps) {
  return (
    <Screen>
      <Brand />
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{title}</h2>
          </CardTitle>
        </CardHeader>
        {inviteUrl !== undefined && inviteUrl !== "" && (
          <CardContent>
            <Button asChild size="lg" className="w-full">
              <a href={inviteUrl} target="_blank" rel="noopener noreferrer">
                {t("setup.add")}
                <ExternalLink aria-hidden data-icon="inline-end" />{" "}
                <span className="sr-only">{t("link.newTab")}</span>
              </a>
            </Button>
          </CardContent>
        )}
      </Card>
    </Screen>
  );
}

/** Sign-in is a full-page navigation to /auth/login, which sends the browser to Discord. */
function SignIn({ next, outcome }: SignInScreenProps) {
  const href = `/auth/login?next=${encodeURIComponent(next)}`;
  const shown = outcome === undefined ? undefined : signInOutcomes[outcome];
  return (
    <Screen>
      <Brand />
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("signIn.title")}</h2>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <Button asChild size="lg" className="w-full bg-[#5865f2] text-white hover:bg-[#4752c4]">
            <a href={href}>{t("signIn.button")}</a>
          </Button>
          <p className="flex items-center gap-2 border-t pt-4 text-muted-foreground text-xs">
            <Lock aria-hidden className="size-3.5" />
            {t("signIn.scope")}
          </p>
        </CardContent>
      </Card>
      {shown !== undefined && (
        <Alert variant="destructive">
          <CircleAlert aria-hidden />
          <AlertTitle>{t(shown.title)}</AlertTitle>
          {shown.detail !== undefined && <AlertDescription>{t(shown.detail)}</AlertDescription>}
        </Alert>
      )}
    </Screen>
  );
}
