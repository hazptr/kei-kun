import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useLocation, useNavigate } from "react-router";
import type { Me } from "@/api/gen/dashboard";
import { ApiError, useApi } from "./api";
import { meKey, pollEvery, sessionPollMs, stopPolling } from "./query";
import { Shell } from "./shell";
import { outcomeFromSearch, SignInScreen, withoutSignin } from "./signin";
import { ErrorState, Loading, Screen } from "./states";
import { type SignInOutcome, t } from "./strings";

interface Session {
  readonly me: Me;
  /** The server has another build of the app than this tab. */
  readonly outdated: boolean;
  /** Signs out, or asks what holds it first: then true. */
  readonly signOut: () => boolean;
  /** Has `ask` called instead of signing out, with what does it; gives what takes that back. */
  readonly holdSignOut: (ask: (signOut: () => void) => void) => () => void;
  /** Whether something does, a form with unsaved changes; calls back when that changes. No state: the
   * page isn't rendered again for the first change in a form. */
  readonly isHeld: () => boolean;
  readonly onHeld: (changed: () => void) => () => void;
  readonly signingOut: boolean;
  readonly signOutError: unknown;
}

const SessionContext = createContext<Session | null>(null);

/** The signed-in member, their sections and sign-out; only inside AuthGate. */
export function useSession(): Session {
  const s = useContext(SessionContext);
  if (s === null) {
    throw new Error("useSession outside AuthGate");
  }
  return s;
}

const never = () => () => undefined;

/** Whether a form on the page has unsaved changes, or is being left; only looked at when `asked`. */
export function useUnsaved(asked: boolean): boolean {
  const { isHeld, onHeld } = useSession();
  return useSyncExternalStore(asked ? onHeld : never, () => asked && isHeld());
}

/** The session ended; `outcome` says why when there is more to say than "signed out". */
interface Ended {
  readonly outcome?: SignInOutcome;
}

/**
 * Whether the server's app (`served`, "" while not known) is another one than the first this tab was
 * told of. From then on the tab stays outdated and nothing in it polls.
 */
function useOutdated(served: string): boolean {
  const queryClient = useQueryClient();
  const [own, setOwn] = useState("");
  const [outdated, setOutdated] = useState(false);
  if (own === "" && served !== "") {
    setOwn(served);
  }
  if (!outdated && own !== "" && served !== "" && served !== own) {
    setOutdated(true);
  }
  useEffect(() => {
    if (outdated) {
      stopPolling(queryClient);
    }
  }, [outdated, queryClient]);
  return outdated;
}

/**
 * The root of every page: loads /api/me and shows the shell, or the sign-in screen when there is
 * no session or it ends (a 401 from any call, /api/me included, or sign-out), or the failure that
 * kept /api/me from loading. Ending clears every cached response.
 */
export function AuthGate() {
  const api = useApi();
  const queryClient = useQueryClient();
  const location = useLocation();
  const navigate = useNavigate();
  const [ended, setEnded] = useState<Ended | null>(null);
  // The callback's ?signin= outcome, read once; the URL then loses it (below).
  const [callbackOutcome, setCallbackOutcome] = useState(() => outcomeFromSearch(location.search));

  const hasSignin = new URLSearchParams(location.search).has("signin");
  useEffect(() => {
    if (hasSignin) {
      void navigate(withoutSignin(location.pathname, location.search, location.hash), {
        replace: true,
      });
    }
  }, [hasSignin, navigate, location.pathname, location.search, location.hash]);

  const end = useCallback(
    (next: Ended) => {
      // A later, vaguer 401 (the refetch after a revocation) never hides the first reason.
      setEnded((prev) => (prev?.outcome !== undefined ? prev : next));
      queryClient.clear();
    },
    [queryClient],
  );

  useEffect(() => {
    const onError = (err: unknown) => {
      if (err instanceof ApiError && err.signedOut) {
        end(err.revoked ? { outcome: "revoked" } : {});
      }
    };
    const unsubQueries = queryClient.getQueryCache().subscribe((e) => {
      if (e.type === "updated" && e.action.type === "error") {
        onError(e.action.error);
      }
    });
    const unsubMutations = queryClient.getMutationCache().subscribe((e) => {
      if (e.type === "updated" && e.action.type === "error") {
        onError(e.action.error);
      }
    });
    return () => {
      unsubQueries();
      unsubMutations();
    };
  }, [queryClient, end]);

  const me = useQuery({
    queryKey: meKey,
    queryFn: ({ signal }) => api.me(signal),
    enabled: ended === null,
    refetchInterval: pollEvery(sessionPollMs),
  });

  const logout = useMutation({
    mutationFn: () => api.logout(),
    onSuccess: () => {
      setCallbackOutcome(undefined);
      end({});
    },
  });

  const held = useRef<((signOut: () => void) => void) | null>(null);
  const heldChanged = useRef(new Set<() => void>());
  const isHeld = useCallback(() => held.current !== null, []);
  const onHeld = useCallback((changed: () => void) => {
    heldChanged.current.add(changed);
    return () => {
      heldChanged.current.delete(changed);
    };
  }, []);
  const holdSignOut = useCallback((ask: (signOut: () => void) => void) => {
    const hold = (next: typeof ask | null) => {
      held.current = next;
      for (const changed of heldChanged.current) {
        changed();
      }
    };
    hold(ask);
    return () => hold(null);
  }, []);

  const data = me.data;
  const outdated = useOutdated(data?.app ?? "");
  const session = useMemo<Session | null>(
    () =>
      data === undefined
        ? null
        : {
            me: data,
            outdated,
            signOut: () => {
              const ask = held.current;
              if (ask === null) {
                logout.mutate();
              } else {
                ask(() => logout.mutate());
              }
              return ask !== null;
            },
            holdSignOut,
            isHeld,
            onHeld,
            signingOut: logout.isPending,
            signOutError: logout.error,
          },
    [data, outdated, holdSignOut, isHeld, onHeld, logout.mutate, logout.isPending, logout.error],
  );

  const next = withoutSignin(location.pathname, location.search, location.hash);
  const err = me.error;
  if (ended !== null || (err instanceof ApiError && err.signedOut)) {
    const outcome =
      ended?.outcome ??
      (err instanceof ApiError && err.revoked ? "revoked" : undefined) ??
      callbackOutcome;
    return <SignInScreen next={next} outcome={outcome} />;
  }
  if (session !== null) {
    return (
      <SessionContext value={session}>
        <Shell />
      </SessionContext>
    );
  }
  if (me.isPending) {
    return <Loading className="flex min-h-svh items-center justify-center" />;
  }
  const retry = () => void me.refetch();
  return (
    <Screen>
      {err instanceof ApiError && err.discordUnavailable ? (
        <ErrorState title={t("state.discordUnavailable")} onRetry={retry} />
      ) : (
        <ErrorState error={err} onRetry={retry} />
      )}
    </Screen>
  );
}
