import {
  type QueryKey,
  type UseQueryResult,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { ChevronLeft, Trash2 } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Link, useNavigate } from "react-router";
import { ConfirmDialog } from "@/components/confirm";
import { Button } from "@/components/ui/button";
import { useApi } from "./api";
import { isNotFound, latest, useInstall } from "./form-base";
import { ErrorState, Loading } from "./states";
import { t } from "./strings";

// What the pages of one record share (a tag, an auto response, a sticky message, a case, a filing): the
// frame, loading and Not found, its details, and for the first three the change's way into the cache,
// deletion and the list's switch.

/** The link back to the list a record is in. */
export function BackLink({ to, label }: { readonly to: string; readonly label: string }) {
  return (
    <Link
      to={to}
      className="inline-flex min-h-8 w-fit items-center gap-1 text-muted-foreground text-sm hover:text-foreground"
    >
      <ChevronLeft aria-hidden className="size-4" />
      {label}
    </Link>
  );
}

/** A record's page: the way back, its title with `badges` beside it and `head` under it, then the
 * rest. */
export function RecordPage({
  back,
  title,
  badges,
  head,
  children,
}: {
  readonly back: ReactNode;
  readonly title: string;
  readonly badges?: ReactNode;
  readonly head?: ReactNode;
  readonly children?: ReactNode;
}) {
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex min-w-0 flex-col gap-3">
        {back}
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="break-all font-semibold text-2xl">{title}</h1>
          {badges}
        </div>
        {head}
      </div>
      {children}
    </div>
  );
}

export function RecordNotFound({ back }: { readonly back: ReactNode }) {
  return <RecordPage back={back} title={t("state.notFound")} />;
}

/** A record once read, and whether it has been deleted since; until then that it loads, isn't there,
 * or why it can't be read. */
export function RecordState<T>({
  query,
  back,
  children,
}: {
  readonly query: UseQueryResult<T>;
  readonly back: ReactNode;
  readonly children: (record: T, gone: boolean) => ReactNode;
}) {
  const gone = isNotFound(query.error);
  if (query.data !== undefined) {
    return children(query.data, gone);
  }
  if (query.isPending) {
    return <Loading />;
  }
  return gone ? (
    <RecordNotFound back={back} />
  ) : (
    <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  );
}

/** A record's details: a Detail each. */
export function Details({ children }: { readonly children: ReactNode }) {
  return (
    <dl className="grid grid-cols-1 gap-x-6 gap-y-4 rounded-lg border p-4 sm:grid-cols-[8rem_1fr] md:p-6">
      {children}
    </dl>
  );
}

export function Detail({
  label,
  children,
}: {
  readonly label: string;
  readonly children: ReactNode;
}) {
  return (
    <div className="contents">
      <dt className="font-medium text-muted-foreground text-sm">{label}</dt>
      <dd className="-mt-3 min-w-0 text-sm sm:mt-0">{children}</dd>
    </div>
  );
}

interface Versioned {
  readonly updatedAt: string;
}

/** Where records of a kind are: their list's page and query, and each one's own query and path in the
 * API. */
export interface RecordKind<T extends Versioned> {
  readonly listPath: string;
  readonly listKey: QueryKey;
  readonly key: (record: T) => QueryKey;
  readonly path: (record: T) => string;
}

/** Puts a change's answer in the cache, unless that has a newer one, and reads the lists again. */
export function useStored<T extends Versioned>(kind: RecordKind<T>) {
  const queryClient = useQueryClient();
  const install = useInstall();
  return async (record: T) => {
    await install<T>(
      kind.key(record),
      latest(record, (r) => r.updatedAt),
    );
    await queryClient.invalidateQueries({ queryKey: kind.listKey });
  };
}

/** useStored for a saved form: the list opens after it. */
export function useSaved<T extends Versioned>(kind: RecordKind<T>) {
  const stored = useStored(kind);
  const navigate = useNavigate();
  return async (record: T) => {
    await stored(record);
    await navigate(kind.listPath);
  };
}

/** Deletes a record; the list opens in place of its page. */
export function useDelete<T extends Versioned>(kind: RecordKind<T>, record: T) {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  return useMutation({
    mutationFn: () => api.send<unknown>("DELETE", kind.path(record)),
    onSuccess: async () => {
      queryClient.removeQueries({ queryKey: kind.key(record) });
      await queryClient.invalidateQueries({ queryKey: kind.listKey });
      await navigate(kind.listPath, { replace: true });
    },
  });
}

/** The button of useDelete's `remove`, asking `title` first. */
export function DeleteButton({
  remove,
  label,
  title,
}: {
  readonly remove: { readonly isPending: boolean; readonly mutate: () => void };
  readonly label: string;
  readonly title: string;
}) {
  const [confirming, setConfirming] = useState(false);
  return (
    <>
      <Button
        variant="outline"
        size="sm"
        className="w-fit"
        disabled={remove.isPending}
        onClick={() => setConfirming(true)}
      >
        <Trash2 aria-hidden />
        {label}
      </Button>
      <ConfirmDialog
        open={confirming}
        title={title}
        confirm={label}
        destructive
        onConfirm={() => remove.mutate()}
        onOpenChange={setConfirming}
      />
    </>
  );
}

interface Switched extends Versioned {
  readonly enabled: boolean;
}

/** The switches of a list's rows, `path` where a row's is sent. One settles once the list is read
 * again, after a refusal too: a record someone changed shows as it is now. */
export function useSwitches<R extends Switched, T extends Versioned>(
  kind: RecordKind<T>,
  path: (row: R) => string,
) {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  const { mutate, isPending, variables, error } = useMutation({
    mutationFn: (r: R) =>
      api.send<T>("PATCH", path(r), { enabled: !r.enabled, baseUpdatedAt: r.updatedAt }),
    onSuccess: (record) =>
      install<T>(
        kind.key(record),
        latest(record, (r) => r.updatedAt),
      ),
    onSettled: () => queryClient.invalidateQueries({ queryKey: kind.listKey }),
  });
  return {
    error,
    busy: isPending,
    toggle: mutate,
    /** Whether a row's switch is on: it shows where it is going until the list is read again. */
    isOn: (r: R) => (isPending && path(variables) === path(r) ? !variables.enabled : r.enabled),
  };
}
