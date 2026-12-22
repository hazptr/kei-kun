import { CircleAlert, RotateCw, Trash2, TriangleAlert, Users } from "lucide-react";
import { useId, useState } from "react";
import { Link, useSearchParams } from "react-router";
import type { Access, Group } from "@/api/gen/accessapi";
import { ListPicker } from "@/components/picker";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { CheckPanel, HistoryPanel } from "./access-check";
import { CapabilityRow, Chips, roleChips, roleKind, ScopeRow } from "./access-grants";
import {
  type AccessChange,
  concerns,
  fieldMessages,
  GroupModerators,
  GroupStaff,
  groupIdPattern,
  pickableRoles,
  sameSet,
  useAccess,
  useSaveAccess,
} from "./access-model";
import { ErrorState, errorText, Loading } from "./states";
import { list, t } from "./strings";

// The Access page (ADR 0018 §8), /access: generated from the catalog the server sends. Every
// change is one record, saved on its own and decided by the server.

export function AccessPage() {
  const access = useAccess();
  const [params, setParams] = useSearchParams();
  const check = params.get("check") ?? "";
  if (access.data === undefined) {
    return (
      <div className="mx-auto flex max-w-6xl flex-col gap-6">
        <h1 className="font-semibold text-2xl">{t("access.title")}</h1>
        {access.isPending ? (
          <Loading />
        ) : (
          <ErrorState error={access.error} onRetry={() => void access.refetch()} />
        )}
      </div>
    );
  }
  const a = access.data;
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-2xl">{t("access.title")}</h1>
        <Badge variant="outline">{t("access.revision", { revision: a.revision })}</Badge>
      </div>
      <Notices access={a} />
      <CheckPanel
        access={a}
        user={check}
        onPick={(id) => setParams(id === "" ? {} : { check: id }, { replace: true })}
      />
      <GroupsCard access={a} />
      {a.declarers.map((d) => (
        <Card key={d.name}>
          <CardHeader>
            <CardTitle>
              <h2>{d.title}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent>
            {d.caps.map((c) => (
              <CapabilityRow key={c.id} access={a} cap={c} />
            ))}
            {d.scopes.map((s) => (
              <ScopeRow key={s.id} access={a} scope={s} />
            ))}
          </CardContent>
        </Card>
      ))}
      <SkippedCard access={a} />
      <HistoryPanel />
    </div>
  );
}

/** The restart banner, the invalid document's problems, read-only, and empty Moderators. */
function Notices({ access }: { readonly access: Access }) {
  const save = useSaveAccess();
  const keys = [...new Set(access.problems.map((p) => p.field.split(".")[0] ?? ""))].filter(
    (k) => k !== "",
  );
  return (
    <>
      {access.restart && (
        <Alert>
          <RotateCw aria-hidden />
          <AlertTitle>{t("access.restart")}</AlertTitle>
        </Alert>
      )}
      {access.problems.length > 0 && (
        <Alert variant="destructive">
          <CircleAlert aria-hidden />
          <AlertTitle>{t("access.invalid")}</AlertTitle>
          <AlertDescription>
            <ul>
              {access.problems.map((p) => (
                <li key={`${p.field}-${p.code}`}>{p.message}</li>
              ))}
            </ul>
            {access.manage && (
              <span className="mt-2 flex flex-wrap gap-2">
                {keys.map((k) => (
                  <Button
                    key={k}
                    size="sm"
                    variant="outline"
                    disabled={save.isPending}
                    onClick={() => save.mutate({ resetKeys: [k] })}
                  >
                    {t("access.resetKey", { key: k })}
                  </Button>
                ))}
              </span>
            )}
            {save.error !== null && <p role="alert">{errorText(save.error)}</p>}
          </AlertDescription>
        </Alert>
      )}
      <ModeratorsNotice access={access} link={false} />
      {!access.manage && <p className="text-muted-foreground text-sm">{t("access.readOnly")}</p>}
    </>
  );
}

/** The notice for a Moderators group without roles (ADR 0018 §13); on the Overview, a link. */
export function ModeratorsNotice({
  access,
  link,
}: {
  readonly access: Access;
  readonly link: boolean;
}) {
  const mods = access.groups.find((g) => g.id === GroupModerators);
  if (mods === undefined || mods.roles.length > 0) {
    return null;
  }
  return (
    <Alert>
      <TriangleAlert aria-hidden />
      <AlertTitle>{t("access.moderatorsEmpty")}</AlertTitle>
      <AlertDescription>{t("access.moderatorsEmptyDetail")}</AlertDescription>
      {link && (
        <AlertAction>
          <Button asChild variant="outline" size="sm">
            <Link to="/access">{t("access.openAccess")}</Link>
          </Button>
        </AlertAction>
      )}
    </Alert>
  );
}

function GroupsCard({ access }: { readonly access: Access }) {
  const custom = access.groups.filter((g) => !g.builtin).length;
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("access.groups")}</h2>
        </CardTitle>
        <CardDescription>
          {t("access.group.limit", { count: custom, max: access.limits.customGroups })}
        </CardDescription>
      </CardHeader>
      <CardContent>
        {access.groups.map((g) => (
          <GroupRow key={g.id} access={access} group={g} />
        ))}
        {access.manage && custom < access.limits.customGroups && <NewGroup access={access} />}
      </CardContent>
    </Card>
  );
}

/** The change saving a group's name and roles. */
function groupChange(group: Group, name: string, roles: readonly string[]): AccessChange {
  if (group.id === GroupStaff) {
    return { staffRoles: [...roles] };
  }
  if (group.id === GroupModerators) {
    return { moderatorRoles: [...roles] };
  }
  return { groups: [{ id: group.id, name, roles: [...roles] }] };
}

function groupField(group: Group): string {
  if (group.id === GroupStaff) {
    return "staffRoles";
  }
  return group.id === GroupModerators ? "moderatorRoles" : `groups.${group.id}`;
}

function GroupRow({ access, group }: { readonly access: Access; readonly group: Group }) {
  const save = useSaveAccess();
  const [roles, setRoles] = useState<readonly string[] | null>(null);
  const [name, setName] = useState<string | null>(null);
  const labelId = useId();
  const nameId = useId();
  const shownRoles = roles ?? group.roles;
  const shownName = name ?? group.name;
  const dirty =
    (roles !== null && !sameSet(roles, group.roles)) || (name !== null && name !== group.name);
  const field = groupField(group);
  const done = () => {
    setRoles(null);
    setName(null);
  };
  const errors =
    save.error !== null && concerns(save.error, field) ? fieldMessages(save.error, field) : [];
  return (
    <div className="grid gap-3 border-t py-4 first:border-t-0 md:grid-cols-2 md:gap-8">
      <div className="flex min-w-0 flex-col gap-1">
        <span className="flex flex-wrap items-center gap-2">
          <Users aria-hidden className="size-4 text-muted-foreground" />
          <span id={labelId} className="font-medium text-sm">
            {group.name}
          </span>
          {group.builtin && <Badge variant="secondary">{t("access.group.builtin")}</Badge>}
        </span>
        <code className="text-muted-foreground text-xs">{group.id}</code>
        <p className="text-muted-foreground text-xs">
          {group.usedBy.length === 0
            ? t("access.group.unused")
            : t("access.group.usedBy", { list: list(group.usedBy) })}
        </p>
      </div>
      <div className="flex min-w-0 flex-col gap-2">
        {access.manage && !group.builtin && (
          <label htmlFor={nameId} className="flex flex-col gap-1 text-sm">
            {t("access.group.name")}
            <Input
              id={nameId}
              value={shownName}
              maxLength={access.limits.groupName}
              onChange={(e) => setName(e.target.value)}
            />
          </label>
        )}
        {access.manage ? (
          <ListPicker
            {...roleKind(access, pickableRoles(access, false))}
            id={`${labelId}-roles`}
            labelId={labelId}
            label={t("access.group.roles", { group: group.name })}
            invalid={errors.length > 0}
            describedBy={undefined}
            value={shownRoles}
            onChange={(r) => setRoles([...r])}
          />
        ) : (
          <Chips items={roleChips(access, shownRoles)} empty={t("access.noRoles")} />
        )}
        <span className="flex flex-wrap items-center gap-2">
          {dirty && (
            <>
              <Button
                size="sm"
                disabled={save.isPending}
                onClick={() =>
                  save.mutate(groupChange(group, shownName, shownRoles), { onSuccess: done })
                }
              >
                {save.isPending ? t("access.saving") : t("access.save")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={save.isPending}
                onClick={() => {
                  done();
                  save.reset();
                }}
              >
                {t("access.cancel")}
              </Button>
            </>
          )}
          {access.manage && !group.builtin && !dirty && (
            <Button
              size="sm"
              variant="outline"
              disabled={save.isPending || group.usedBy.length > 0}
              title={group.usedBy.length > 0 ? t("access.group.deleteUsed") : undefined}
              aria-label={t("access.group.delete", { group: group.name })}
              onClick={() => save.mutate({ removeGroups: [group.id] })}
            >
              <Trash2 aria-hidden />
            </Button>
          )}
        </span>
        {save.error !== null && concerns(save.error, field) && (
          <p role="alert" className="whitespace-pre-wrap text-destructive text-xs">
            {errors.length > 0 ? errors.join("\n") : errorText(save.error)}
          </p>
        )}
      </div>
    </div>
  );
}

function NewGroup({ access }: { readonly access: Access }) {
  const save = useSaveAccess();
  const [id, setId] = useState("");
  const [name, setName] = useState("");
  const idId = useId();
  const nameId = useId();
  const valid =
    groupIdPattern.test(id) &&
    id.length <= access.limits.groupId &&
    name.trim() !== "" &&
    !access.groups.some((g) => g.id === id);
  return (
    <form
      className="flex flex-col gap-2 border-t pt-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (valid) {
          save.mutate(
            { groups: [{ id, name: name.trim(), roles: [] }] },
            {
              onSuccess: () => {
                setId("");
                setName("");
              },
            },
          );
        }
      }}
    >
      <span className="font-medium text-sm">{t("access.group.new")}</span>
      <div className="flex flex-wrap items-end gap-2">
        <label htmlFor={idId} className="flex flex-col gap-1 text-sm">
          {t("access.group.id")}
          <Input
            id={idId}
            value={id}
            maxLength={access.limits.groupId}
            placeholder={t("access.group.idHint")}
            onChange={(e) => setId(e.target.value)}
          />
        </label>
        <label htmlFor={nameId} className="flex flex-col gap-1 text-sm">
          {t("access.group.name")}
          <Input
            id={nameId}
            value={name}
            maxLength={access.limits.groupName}
            onChange={(e) => setName(e.target.value)}
          />
        </label>
        <Button type="submit" size="sm" disabled={!valid || save.isPending}>
          {t("access.group.create")}
        </Button>
      </div>
      {save.error !== null && (
        <p role="alert" className="text-destructive text-xs">
          {errorText(save.error)}
        </p>
      )}
    </form>
  );
}

const kindLabels = { grant: "access.kind.grant", scope: "access.kind.scope" } as const;

/** The stored records the running code doesn't apply, each with Remove for access.manage. */
function SkippedCard({ access }: { readonly access: Access }) {
  const save = useSaveAccess();
  if (access.skipped.length === 0) {
    return null;
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("access.skipped")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-2">
        {access.skipped.map((s) => {
          const kind =
            s.kind in kindLabels ? t(kindLabels[s.kind as keyof typeof kindLabels]) : s.kind;
          return (
            <div key={`${s.kind}-${s.id}`} className="flex flex-wrap items-center gap-3 text-sm">
              <TriangleAlert aria-hidden className="size-4 text-destructive" />
              <span className="min-w-0 flex-1">
                {s.stale
                  ? t("access.stale", { kind, id: s.id })
                  : t("access.ignoredRecord", { kind, id: s.id })}
                <span className="block text-muted-foreground text-xs">{s.reason}</span>
              </span>
              {access.manage && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={save.isPending}
                  aria-label={t("access.removeRecord", { kind, id: s.id })}
                  onClick={() =>
                    save.mutate(
                      s.kind === "grant" ? { resetGrants: [s.id] } : { resetScopes: [s.id] },
                    )
                  }
                >
                  {t("access.remove")}
                </Button>
              )}
            </div>
          );
        })}
        {save.error !== null && (
          <p role="alert" className="text-destructive text-xs">
            {errorText(save.error)}
          </p>
        )}
      </CardContent>
    </Card>
  );
}
