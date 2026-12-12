import { CircleAlert, Lock } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { BrandMark } from "./brand";
import { Screen } from "./states";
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

/** Sign-in is a full-page navigation to /auth/login, which sends the browser to Discord. */
export function SignInScreen({ next, outcome }: SignInScreenProps) {
  const href = `/auth/login?next=${encodeURIComponent(next)}`;
  const shown = outcome === undefined ? undefined : signInOutcomes[outcome];
  return (
    <Screen>
      <div className="flex flex-col items-center gap-2 text-center">
        <BrandMark className="size-12 rounded-xl" />
        <h1 className="font-semibold text-xl">{t("app.name")}</h1>
        <p className="text-muted-foreground text-sm">{t("app.tagline")}</p>
      </div>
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
