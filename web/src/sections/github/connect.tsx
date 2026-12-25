import { useMutation } from "@tanstack/react-query";
import { Plus, X } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useRef, useState } from "react";
import {
  type Account,
  type Check,
  type Checked,
  MaxTargets,
  type SetTargets,
} from "@/api/gen/filing";
import { useApi } from "@/app/api";
import { useRefusedFocus } from "@/app/refused-focus";
import { t } from "@/app/strings";
import { CopyLinkButton } from "@/components/copy-link";
import { type FieldErrors, fieldErrors, withoutFields } from "@/components/field-errors";
import { useFocusBack } from "@/components/focus-back";
import { Problem } from "@/components/form";
import { ProblemText } from "@/components/problem-text";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  accessUrl,
  accountPath,
  byRow,
  checkPath,
  given,
  invitationUrl,
  isRepository,
  newTokenUrl,
  ownerOf,
  peopleUrl,
  problemsOf,
  requestsUrl,
  targetsPath,
} from "./model";
import { Expires, GitHubLink, Row, Rows, Targets, Who } from "./parts";

/** What the form does: connect an account, replace its token, or change its repositories. */
export type ConnectMode = "connect" | "replace" | "targets";

interface TargetRow {
  readonly key: number;
  readonly name: string;
}

/**
 * The steps of connecting, in the order they are done on GitHub (ADR 0026 §1), or the repositories
 * alone. Check asks the server what GitHub says and shows each refusal where it is to be changed;
 * once everything passes, a dialog shows the account to confirm. The token is held by this form
 * only: never in the query cache, a mutation's variables or storage.
 */
export function ConnectForm({
  mode,
  targets,
  onEdit,
  onDone,
  onCancel,
}: {
  readonly mode: ConnectMode;
  readonly targets: readonly string[];
  /** Something was typed. */
  readonly onEdit: () => void;
  readonly onDone: (a: Account) => Promise<void>;
  readonly onCancel?: () => void;
}) {
  const api = useApi();
  const id = useId();
  const nextKey = useRef(targets.length + 1);
  const [rows, setRows] = useState<readonly TargetRow[]>(() =>
    (targets.length === 0 ? [""] : targets).map((name, key) => ({ key, name })),
  );
  const [token, setToken] = useState("");
  const [errors, setErrors] = useState<FieldErrors>({});
  const [confirming, setConfirming] = useState(false);
  const checkButton = useRef<HTMLButtonElement>(null);
  const focusBack = useFocusBack(checkButton);
  const withToken = mode !== "targets";
  const { names, at } = given(rows.map((r) => r.name));

  const refused = (err: unknown) => {
    const fields = byRow(fieldErrors(err), at);
    setErrors(fields);
    if (Object.keys(fields).length > 0) {
      setConfirming(false);
    }
  };
  const check = useMutation({
    mutationFn: () => {
      const body: Check = { targets: names, ...(withToken && { token: token.trim() }) };
      return api.send<Checked>("POST", checkPath, body);
    },
    onSuccess: (c) => {
      setErrors(problemsOf(c, at));
      save.reset();
      setConfirming(c.ok);
    },
    onError: refused,
  });
  const save = useMutation({
    mutationFn: (accountId: number) => {
      const body: SetTargets = { targets: names, accountId };
      return withToken
        ? api.send<Account>("POST", accountPath, { ...body, token: token.trim() })
        : api.send<Account>("POST", targetsPath, body);
    },
    onSuccess: onDone,
    onError: refused,
  });

  const edited = (...fields: string[]) => {
    onEdit();
    check.reset();
    setErrors((e) => withoutFields(e, fields));
  };
  const setNames = (next: readonly TargetRow[]) => {
    setRows(next);
    // A row that moved up would show another one's refusal.
    edited("targets", ...rows.map((_, i) => `targets.${i}`));
  };
  const ready = names.length > 0 && (!withToken || token.trim() !== "") && !check.isPending;
  const focus = useRefusedFocus<HTMLFormElement>(check.isPending, errors);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      focus.saves();
      check.mutate();
    }
  };
  const general = check.isError && Object.keys(fieldErrors(check.error)).length === 0;

  const targetInputs = (
    <div className="flex flex-col gap-2">
      {rows.map((r, i) => {
        const problem = errors[`targets.${i}`];
        return (
          <div key={r.key} className="flex flex-col gap-1">
            <div className="flex items-center gap-2">
              <Input
                aria-label={t("github.repository", { n: i + 1 })}
                aria-invalid={problem !== undefined}
                aria-describedby={problem && `${id}-${r.key}-problem`}
                placeholder="owner/name"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                value={r.name}
                onChange={(e) =>
                  setNames(rows.map((x) => (x.key === r.key ? { ...x, name: e.target.value } : x)))
                }
              />
              {rows.length > 1 && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={t("github.removeRepository", { n: i + 1 })}
                  onClick={() => setNames(rows.filter((x) => x.key !== r.key))}
                >
                  <X aria-hidden />
                </Button>
              )}
            </div>
            <ProblemText id={`${id}-${r.key}-problem`} messages={problem} />
          </div>
        );
      })}
      <ProblemText id={`${id}-targets-problem`} messages={errors.targets} />
      {rows.length < MaxTargets && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="w-fit"
          onClick={() => setRows([...rows, { key: nextKey.current++, name: "" }])}
        >
          <Plus aria-hidden />
          {t("github.addRepository")}
        </Button>
      )}
    </div>
  );

  return (
    <form ref={focus.root} onSubmit={submit} className="flex flex-col gap-4" autoComplete="off">
      {withToken ? (
        <Steps names={names.filter(isRepository)} targetInputs={targetInputs}>
          <div className="flex flex-col gap-1.5">
            <label htmlFor={`${id}-token`} className="font-medium text-sm">
              {t("github.step.token")}
            </label>
            <Input
              id={`${id}-token`}
              type="password"
              autoComplete="off"
              data-1p-ignore
              data-lpignore="true"
              placeholder="github_pat_…"
              aria-invalid={errors.token !== undefined}
              aria-describedby={errors.token && `${id}-token-problem`}
              value={token}
              onChange={(e) => {
                setToken(e.target.value);
                edited("token");
              }}
            />
            <ProblemText id={`${id}-token-problem`} messages={errors.token} />
          </div>
        </Steps>
      ) : (
        <>
          <h3 className="font-medium text-sm">{t("github.step.repositories")}</h3>
          {targetInputs}
          <ProblemText id={`${id}-token-problem`} messages={errors.token} />
        </>
      )}
      {general && <Problem error={check.error} />}
      <div className="flex justify-end gap-2">
        {onCancel !== undefined && (
          <Button type="button" variant="outline" size="sm" onClick={onCancel}>
            {t("github.cancel")}
          </Button>
        )}
        <Button ref={checkButton} type="submit" size="sm" disabled={!ready}>
          {t(check.isPending ? "github.checking" : "github.check")}
        </Button>
      </div>
      {check.data !== undefined && (
        <AlertDialog open={confirming} onOpenChange={setConfirming}>
          <Confirm
            checked={check.data}
            focusBack={focusBack}
            label={t(withToken ? "github.connect" : "github.save")}
            pending={save.isPending}
            error={save.isError ? save.error : undefined}
            onConfirm={save.mutate}
          />
        </AlertDialog>
      )}
    </form>
  );
}

/** The steps, each with its links: they name the owner once a repository is entered. */
function Steps({
  names,
  targetInputs,
  children,
}: {
  readonly names: readonly string[];
  readonly targetInputs: ReactNode;
  /** The token's field. */
  readonly children: ReactNode;
}) {
  const id = useId();
  const owner = ownerOf(names);
  const create = newTokenUrl(owner);
  return (
    <ol className="flex list-decimal flex-col gap-5 pl-5 text-sm marker:font-medium marker:text-muted-foreground">
      <li>
        {t("github.step.invite")}
        <ul className="flex list-disc flex-col gap-1 pt-1 pl-4">
          <li>
            <span className="mr-3">{t("github.step.member")}</span>
            {owner !== "" && (
              <GitHubLink href={peopleUrl(owner)}>{t("github.step.people")}</GitHubLink>
            )}
          </li>
          <li>
            <span className="mr-3">{t("github.step.accept")}</span>
            {owner !== "" && (
              <GitHubLink href={invitationUrl(owner)}>{t("github.step.invitation")}</GitHubLink>
            )}
          </li>
          <li>
            <span className="mr-3">{t("github.step.triage")}</span>
            <span className="inline-flex flex-wrap gap-x-3">
              {names.map((n) => (
                <GitHubLink key={n} href={accessUrl(n)}>
                  {t("github.step.access", { name: n })}
                </GitHubLink>
              ))}
            </span>
          </li>
        </ul>
      </li>
      <li>
        <div className="flex flex-col gap-2">
          {t("github.step.repositories")}
          {targetInputs}
        </div>
      </li>
      <li>
        {t("github.step.create")}
        <ul className="flex list-disc flex-col gap-1 pt-1 pl-4">
          <li>
            <span className="inline-flex items-center gap-2">
              <GitHubLink href={create} id={`${id}-create`}>
                {t("github.step.createLink")}
              </GitHubLink>
              <CopyLinkButton url={create} titleId={`${id}-create`} />
            </span>
          </li>
          <li>{t("github.step.only")}</li>
        </ul>
      </li>
      <li>
        <span className="mr-3">{t("github.step.approve")}</span>
        {owner !== "" && (
          <GitHubLink href={requestsUrl(owner)}>{t("github.step.requests")}</GitHubLink>
        )}
      </li>
      <li>{children}</li>
    </ol>
  );
}

/** Who issues will be filed as and where, as GitHub answered; the account connected before too when
 * it is another one. */
function Confirm({
  checked,
  focusBack,
  label,
  pending,
  error,
  onConfirm,
}: {
  readonly checked: Checked;
  readonly focusBack: ReturnType<typeof useFocusBack>;
  readonly label: string;
  readonly pending: boolean;
  readonly error: unknown;
  readonly onConfirm: (accountId: number) => void;
}) {
  const { identity, previous } = checked;
  const focus = useRefusedFocus<HTMLDivElement>(pending, error);
  return (
    <AlertDialogContent
      {...focusBack}
      ref={focus.root}
      aria-describedby={undefined}
      className="sm:max-w-lg"
    >
      <AlertDialogTitle className="break-all">
        {t("github.confirmTitle", { login: identity.login })}
      </AlertDialogTitle>
      <Who identity={identity} />
      <Rows>
        <Row label={t("github.id")}>{String(identity.id)}</Row>
        {previous !== null && (
          <Row label={t("github.previous")}>
            {t("github.accountLine", { login: previous.login, id: String(previous.id) })}
          </Row>
        )}
        <Row label={t("github.expires")}>
          <Expires at={checked.expiresAt} />
        </Row>
        <Row label={t("github.permissions")}>{t("github.notReadable")}</Row>
      </Rows>
      <Targets
        targets={checked.targets}
        opens={new Map(checked.targets.map((x) => [x.id, x.opens]))}
      />
      {error !== undefined && <Problem error={error} />}
      <AlertDialogFooter>
        <AlertDialogCancel>{t("github.cancel")}</AlertDialogCancel>
        <Button
          disabled={pending}
          onClick={() => {
            focus.saves();
            onConfirm(identity.id);
          }}
        >
          {label}
        </Button>
      </AlertDialogFooter>
    </AlertDialogContent>
  );
}
