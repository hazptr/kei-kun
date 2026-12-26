import {
  type QueryKey,
  type UseQueryResult,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { ChevronLeft, Lock, Trash2 } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Link, type NavigateOptions, useNavigate } from "react-router";
import { ConfirmDialog } from "@/components/confirm";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { useApi } from "./api";
import {
  isNotFound,
  latest,
  type RecordForm,
  type RecordOptions,
  useInstall,
  useRecordForm,
} from "./form-base";
import { type Guard, LeaveForms, type Unsaved, useGuard } from "./leave";
import { useSubmit } from "./refused-focus";
import { ErrorState, Loading } from "./states";
import { t } from "./strings";

// What the pages of one record share (a tag, an auto response, a sticky message, a bot message, a case, a filing): the
// frame, loading and Not found, its details, and for the first three the form, which asks before it is left
// unsaved, the change's way into the cache, deletion and the list's switch.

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
 * rest. With a `form`, leaving asks what becomes of its unsaved changes, and the page says when the viewer
 * may no longer save them. */
export function RecordPage({
  back,
  title,
  badges,
  head,
  form,
  children,
}: {
  readonly back: ReactNode;
  readonly title: string;
  readonly badges?: ReactNode;
  readonly head?: ReactNode;
  readonly form?: Guarded;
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
      {form?.guard.readOnly === true && form.unsaved && (
        <Alert>
          <Lock aria-hidden />
          <AlertTitle>{t("settings.readOnly")}</AlertTitle>
        </Alert>
      )}
      {children}
      {form !== undefined && <LeaveForms {...form.guard} />}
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

/** A record form as its page uses it: `ready` counts the form's own checks too. */
export type SentForm<T, D> = RecordForm<T, D> & ReturnType<typeof useSubmit>;

/** useRecordForm with what its <form> takes (`element`); `ok` says whether the fields may be sent. `ask`,
 * when given, gets every sending first, whichever button or dialog it comes from, and runs `go` for it, at once
 * or once the viewer agreed. */
export function useSentForm<T, D extends object, A extends T = T>({
  ok,
  ask = (_, go) => go(),
  ...options
}: RecordOptions<T, D, A> & {
  readonly ok: (value: D) => boolean;
  readonly ask?: (value: D, go: () => void) => void;
}): SentForm<T, D> {
  const form = useRecordForm<T, D, A>(options);
  const ready = form.ready && ok(form.value);
  return { ...form, ...useSubmit(form, ready, (go) => ask(form.value, go)), ready };
}

/** A form its page asks about before it is left. */
interface Guarded {
  readonly unsaved: boolean;
  readonly guard: Guard;
}

export type PageForm<T, D> = SentForm<T, D> & Guarded;

/**
 * The form of a record's page, given to its RecordPage: a save goes into the cache, then to `onSaved`, whose
 * `open` opens another page unless the viewer is leaving for one already. `beside` is a second form of the
 * page, left and saved with it. With `readOnly`, the viewer lacking the right to save, nothing is sent; a
 * page that has no place for such a viewer stays while its guard is `held`.
 */
export function usePageForm<T, D extends object, A extends T & Versioned>({
  kind,
  beside,
  readOnly = false,
  ok,
  onSaved,
  ...options
}: Omit<Parameters<typeof useSentForm<T, D, A>>[0], "onSaved"> & {
  readonly kind: RecordKind<A>;
  readonly beside?: Unsaved;
  readonly readOnly?: boolean;
  readonly onSaved: (
    saved: A,
    open: (to: string, options?: NavigateOptions) => Promise<void>,
  ) => unknown;
}): PageForm<T, D> {
  const stored = useStored(kind);
  const navigate = useNavigate();
  const form = useSentForm<T, D, A>({
    ...options,
    ok: (value) => !readOnly && ok(value),
    onSaved: async (saved) => {
      await stored(saved);
      await onSaved(saved, (to, opts) => guard.leaving.done(() => navigate(to, opts)));
    },
  });
  const guard = useGuard(beside === undefined ? [form] : [form, beside], readOnly);
  return { ...form, guard };
}

/** Deletes a record; the list opens in place of its page, whatever is unsaved in its `form`. */
export function useDelete<T extends Versioned>(
  kind: RecordKind<T>,
  record: T,
  { guard: { leaving, forms } }: Pick<Guarded, "guard">,
) {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  return useMutation({
    mutationFn: () => api.send<unknown>("DELETE", kind.path(record)),
    onSuccess: async () => {
      queryClient.removeQueries({ queryKey: kind.key(record) });
      await queryClient.invalidateQueries({ queryKey: kind.listKey });
      for (const f of forms) {
        f.discard();
      }
      await leaving.done(() => navigate(kind.listPath, { replace: true }));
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
