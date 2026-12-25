import { useMutation, useQueryClient } from "@tanstack/react-query";
import { CircleAlert, RotateCw, Unplug } from "lucide-react";
import { useId, useState } from "react";
import {
  type Account,
  type Checked,
  type Disconnect,
  RevocationStateFailed,
  RevocationStateLate,
  RevocationStateUnreadable,
  type State,
  StateNone,
  StateOK,
} from "@/api/gen/filing";
import { useApi } from "@/app/api";
import { useInstall } from "@/app/form-base";
import { When } from "@/app/list";
import { PersonName } from "@/app/people";
import { useRefusedFocus } from "@/app/refused-focus";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { useFocusBack } from "@/components/focus-back";
import { Check, Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { ConnectForm, type ConnectMode } from "./connect";
import {
  accountKey,
  capConnect,
  disconnectPath,
  dismissPath,
  formsKey,
  testPath,
  tokensUrl,
} from "./model";
import { Expires, GitHubLink, Row, Rows, Targets, Who } from "./parts";

const variants: Record<State, "default" | "destructive" | "secondary"> = {
  none: "secondary",
  ok: "default",
  rejected: "destructive",
  unreadable: "destructive",
};

/** The account issues are filed as: connecting it, its repositories, testing, disconnecting. */
export function AccountCard({ account }: { readonly account: Account }) {
  const queryClient = useQueryClient();
  const install = useInstall();
  const canConnect = useSession().me.caps.includes(capConnect);
  const [mode, setMode] = useState<ConnectMode>();
  const none = account.state === StateNone;
  const form = mode ?? (none && canConnect ? "connect" : undefined);
  const names = account.targets.map((x) => x.name);
  const changed = async (a: Account) => {
    await install<Account>(accountKey, () => a);
    setMode(undefined);
    await queryClient.invalidateQueries({ queryKey: formsKey });
  };
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-3">
          <h2>{t("github.account")}</h2>
          <Badge variant={variants[account.state]}>{t(`github.state.${account.state}`)}</Badge>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <Revocation account={account} canDismiss={canConnect} />
        {form !== undefined ? (
          <ConnectForm
            key={form}
            mode={form}
            targets={form === "connect" ? [] : names}
            // What was typed stays, whatever becomes of the account meanwhile.
            onEdit={() => setMode(form)}
            onDone={changed}
            {...(!(none && form === "connect") && { onCancel: () => setMode(undefined) })}
          />
        ) : none ? (
          <p className="text-muted-foreground text-sm">{t("github.connectNeeds")}</p>
        ) : (
          <Connected account={account} canConnect={canConnect} onMode={setMode} onDone={changed} />
        )}
      </CardContent>
    </Card>
  );
}

/** What became of the last replaced or disconnected token. One that may still work stays until it is
 * dismissed. */
function Revocation({
  account,
  canDismiss,
}: {
  readonly account: Account;
  readonly canDismiss: boolean;
}) {
  const api = useApi();
  const install = useInstall();
  const dismiss = useMutation({
    mutationFn: () => api.send<Account>("POST", dismissPath, {}),
    onSuccess: (a) => install<Account>(accountKey, () => a),
  });
  const r = account.revocation;
  if (r === null) {
    return null;
  }
  const over = r.state === RevocationStateFailed || r.state === RevocationStateUnreadable;
  const works = over || r.state === RevocationStateLate;
  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap items-center gap-x-3 text-sm">
        <span role="status" className={works ? "text-destructive" : "text-muted-foreground"}>
          {t(`github.revocation.${r.state}`, { login: r.login })}
        </span>
        {works && <GitHubLink href={tokensUrl}>{t("github.tokens")}</GitHubLink>}
        {over && canDismiss && (
          <Button
            variant="outline"
            size="sm"
            disabled={dismiss.isPending}
            onClick={() => dismiss.mutate()}
          >
            {t("github.dismiss")}
          </Button>
        )}
      </div>
      {dismiss.isError && <Problem error={dismiss.error} />}
    </div>
  );
}

function Connected({
  account,
  canConnect,
  onMode,
  onDone,
}: {
  readonly account: Account;
  readonly canConnect: boolean;
  readonly onMode: (m: ConnectMode) => void;
  readonly onDone: (a: Account) => Promise<void>;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const test = useMutation({
    mutationFn: () => api.send<Checked>("POST", testPath, {}),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["github"] }),
  });
  const { identity } = account;
  if (identity === null) {
    return null;
  }
  const by = account.connectedBy;
  return (
    <>
      {account.state !== StateOK && (
        <p className="flex items-center gap-2 text-destructive text-sm">
          <CircleAlert aria-hidden className="size-4 shrink-0" />
          {t("github.reconnect")}
        </p>
      )}
      <Who identity={identity} />
      <Rows>
        <Row label={t("github.id")}>{String(identity.id)}</Row>
        <Row label={t("github.expires")}>
          <Expires at={account.expiresAt} />
        </Row>
        {account.connectedAt !== null && (
          <Row label={t("github.connected")}>
            <span className="flex flex-wrap items-center gap-x-3">
              <When at={account.connectedAt} />
              {by !== null && <PersonName id={by} person={account.people[by]} />}
            </span>
          </Row>
        )}
        {account.checkedAt !== null && (
          <Row label={t("github.checked")}>
            <When at={account.checkedAt} />
          </Row>
        )}
      </Rows>
      <Targets
        targets={account.targets}
        opens={test.data && new Map(test.data.targets.map((x) => [x.id, x.opens]))}
      />
      {test.isError && <Problem error={test.error} />}
      {canConnect && (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={test.isPending} onClick={() => test.mutate()}>
            {t(test.isPending ? "github.testing" : "github.test")}
          </Button>
          <Button variant="outline" size="sm" onClick={() => onMode("targets")}>
            {t("github.change")}
          </Button>
          <Button variant="outline" size="sm" onClick={() => onMode("replace")}>
            <RotateCw aria-hidden />
            {t("github.replace")}
          </Button>
          <DisconnectButton login={identity.login} onDone={onDone} />
          <span role="status" className="text-muted-foreground text-sm">
            {test.isSuccess && t(test.data.ok ? "github.testPassed" : "github.testFailed")}
          </span>
        </div>
      )}
    </>
  );
}

/** Disconnect, confirmed in a dialog; the token is revoked unless the box is cleared. */
function DisconnectButton({
  login,
  onDone,
}: {
  readonly login: string;
  readonly onDone: (a: Account) => Promise<void>;
}) {
  const api = useApi();
  const id = useId();
  const [open, setOpen] = useState(false);
  const [revoke, setRevoke] = useState(true);
  const focusBack = useFocusBack();
  const disconnect = useMutation({
    mutationFn: () => {
      const body: Disconnect = { revoke };
      return api.send<Account>("POST", disconnectPath, body);
    },
    onSuccess: onDone,
  });
  const focus = useRefusedFocus<HTMLDivElement>(disconnect.isPending, disconnect.error);
  return (
    <>
      <Button
        variant="outline"
        size="sm"
        onClick={() => {
          disconnect.reset();
          setRevoke(true);
          setOpen(true);
        }}
      >
        <Unplug aria-hidden />
        {t("github.disconnect")}
      </Button>
      <AlertDialog open={open} onOpenChange={setOpen}>
        <AlertDialogContent {...focusBack} ref={focus.root} aria-describedby={undefined}>
          <AlertDialogTitle className="break-all">
            {t("github.disconnectTitle", { login })}
          </AlertDialogTitle>
          <Check
            id={`${id}-revoke`}
            label={t("github.revoke")}
            value={revoke}
            onChange={setRevoke}
          />
          {disconnect.isError && <Problem error={disconnect.error} />}
          <AlertDialogFooter>
            <AlertDialogCancel>{t("github.cancel")}</AlertDialogCancel>
            <Button
              variant="destructive"
              disabled={disconnect.isPending}
              onClick={() => {
                focus.saves();
                disconnect.mutate();
              }}
            >
              {t("github.disconnect")}
            </Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
