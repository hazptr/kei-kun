import { ChevronRight, CircleAlert, RotateCw, Trash2, TriangleAlert, Users } from "lucide-react";
import { useId, useLayoutEffect, useState } from "react";
import { useLocation, useSearchParams } from "react-router";
import type { Access, Group } from "@/api/gen/accessapi";
import { ListPicker } from "@/components/picker";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { CheckPanel, HistoryPanel } from "./access-check";
import {
  CapabilityRow,
  Chips,
  landingId,
  RowActions,
  RowConflict,
  roleChips,
  roleKind,
  ScopeLine,
} from "./access-grants";
import {
  type AccessChange,
  concerns,
  fieldMessages,
  GroupModerators,
  GroupStaff,
  inGrant,
  moderatorsEmpty,
  newGroupId,
  pickableRoles,
  sameSet,
  useAccess,
  useAccessRecord,
  useSaveAccess,
} from "./access-model";
import { hasSection, settingsTab, useSettingsPage } from "./features";
import { landingFrame, useLanding } from "./landing";
import { useSession } from "./session";
import { ShowKeysSwitch, useShowKeys } from "./show-keys";
import { ErrorState, errorText, Loading } from "./states";
import { list, t } from "./strings";

// The Access page (ADR 0018 §8), /access: generated from the catalog the server sends. Every
// change is one record, saved on its own and decided by the server. A feature's lists of members change on
// its page (ADR 0032 §5).

export function AccessPage() {
  const access = useAccess();
  const [params, setParams] = useSearchParams();
  const check = params.get("check") ?? "";
  const [showKeys, setShowKeys] = useShowKeys();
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
        <ShowKeysSwitch show={showKeys} onChange={setShowKeys} />
      </div>
      <Notices access={a} />
      <CheckPanel
        access={a}
        user={check}
        onPick={(id) => setParams(id === "" ? {} : { check: id }, { replace: true })}
      />
      <GroupsCard access={a} showKeys={showKeys} />
      <Permissions access={a} showKeys={showKeys} />
      <SkippedCard access={a} />
      <HistoryPanel />
    </div>
  );
}

/** The permissions, a closed row per feature with its lists of members; a link opens the one it is about
 * (#tags, #tags.manage). */
function Permissions({
  access,
  showKeys,
}: {
  readonly access: Access;
  readonly showKeys: boolean;
}) {
  const { hash, key: visit } = useLocation();
  const about = hash.slice(1);
  const target = access.declarers.find(
    (d) => d.name === about || [...d.caps, ...d.scopes].some((x) => x.id === about),
  )?.name;
  const [open, setOpen] = useState<readonly string[]>([]);
  // The visit whose row is open: what is closed can't take the landing's focus.
  const [opened, setOpened] = useState("");
  // Once per visit, so it can be closed again.
  useLayoutEffect(() => {
    if (target !== undefined) {
      setOpen((o) => [...o.filter((name) => name !== target), target]);
    }
    setOpened(visit);
  }, [target, visit]);
  useLanding(landingId, opened === visit);
  const settings = useSettingsPage();
  const { me } = useSession();
  return (
    <Card className="gap-0 py-0">
      <CardHeader className="border-b py-4">
        <CardTitle>
          <h2>{t("settings.permissions")}</h2>
        </CardTitle>
      </CardHeader>
      {access.declarers.map((d) => (
        <details
          key={d.name}
          open={open.includes(d.name)}
          onToggle={(e) => {
            const now = e.currentTarget.open;
            setOpen((o) => [...o.filter((name) => name !== d.name), ...(now ? [d.name] : [])]);
          }}
          className="group border-b last:border-b-0"
        >
          <summary className="flex min-h-12 cursor-pointer list-none items-center gap-2 px-6 outline-none hover:bg-muted/50 focus-visible:bg-muted/50 has-[[data-setting-name]:focus]:ring-2 has-[[data-setting-name]:focus]:ring-ring has-[[data-setting-name]:focus]:ring-inset">
            <h3
              id={landingId(d.name)}
              data-setting-name
              className="min-w-0 flex-1 font-medium text-sm outline-none"
            >
              {d.title}
            </h3>
            <span className="text-muted-foreground text-xs tabular-nums">
              {d.caps.length.toLocaleString()}
            </span>
            <ChevronRight
              aria-hidden
              className="size-4 text-muted-foreground transition-transform group-open:rotate-90"
            />
          </summary>
          <div className="border-t px-6">
            {d.caps.map((c) => (
              <CapabilityRow key={c.id} access={access} cap={c} showKeys={showKeys} />
            ))}
            {d.scopes.length > 0 && (
              <div className="border-t py-4 first:border-t-0">
                <h4 className="font-medium text-sm">{t("access.scopes")}</h4>
                <ul className="flex flex-col">
                  {d.scopes.map((s) => (
                    <ScopeLine
                      key={s.id}
                      access={access}
                      scope={s}
                      to={
                        hasSection(me, settingsTab)
                          ? settings(
                              s.editor.startsWith("settings.")
                                ? s.editor.slice("settings.".length)
                                : d.name,
                              s.id,
                            )
                          : undefined
                      }
                      showKeys={showKeys}
                    />
                  ))}
                </ul>
              </div>
            )}
          </div>
        </details>
      ))}
    </Card>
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
                    onClick={() => save.mutate({ base: access, change: { resetKeys: [k] } })}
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
      <ModeratorsNotice access={access} />
      {!access.manage && <p className="text-muted-foreground text-sm">{t("access.readOnly")}</p>}
    </>
  );
}

/** The notice for a Moderators group without roles (ADR 0018 §13). */
function ModeratorsNotice({ access }: { readonly access: Access }) {
  return moderatorsEmpty(access) ? (
    <Alert>
      <TriangleAlert aria-hidden />
      <AlertTitle>{t("access.moderatorsEmpty")}</AlertTitle>
      <AlertDescription>{t("access.moderatorsEmptyDetail")}</AlertDescription>
    </Alert>
  ) : null;
}

function GroupsCard({ access, showKeys }: { readonly access: Access; readonly showKeys: boolean }) {
  const custom = access.groups.filter((g) => !g.builtin).length;
  // The groups edited here: one deleted elsewhere meanwhile keeps its row, and the edit.
  const [touched, setTouched] = useState<readonly Group[]>([]);
  const lost = touched.filter((g) => !access.groups.some((x) => x.id === g.id));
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
        {[...access.groups, ...lost].map((g) => (
          <GroupRow
            key={g.id}
            access={access}
            group={g}
            showKeys={showKeys}
            onEdit={() => setTouched((ts) => [...ts.filter((x) => x.id !== g.id), g])}
          />
        ))}
        {access.manage && custom < access.limits.customGroups && <NewGroup access={access} />}
      </CardContent>
    </Card>
  );
}

/** What a group's row edits. */
interface GroupFields {
  readonly name: string;
  readonly roles: readonly string[];
}

function sameGroup(a: GroupFields, b: GroupFields): boolean {
  return a.name === b.name && sameSet(a.roles, b.roles);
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

/** What a permission or list of members is called; its ID when nothing declares it. */
function labelOf(access: Access, id: string): string {
  const all = access.declarers.flatMap((d) => [...d.caps, ...d.scopes]);
  return all.find((x) => x.id === id)?.label ?? id;
}

/** What uses a group. The records that name one (usedBy) leave out the defaults, which use the built-in
 * groups for most permissions: of those, how many its members have. */
function groupUse(access: Access, { id, builtin, usedBy }: Group): string {
  if (!builtin) {
    return usedBy.length === 0
      ? t("access.group.unused")
      : t("access.group.usedBy", { list: list(usedBy.map((x) => labelOf(access, x))) });
  }
  const all = access.declarers;
  const caps = all.flatMap((d) => d.caps).filter((c) => inGrant(c.grant, id)).length;
  const scopes = all.flatMap((d) => d.scopes).filter((x) => inGrant(x.members, id)).length;
  return caps + scopes === 0 ? t("access.group.unused") : t("access.group.uses", { caps, scopes });
}

function GroupRow({
  access,
  group,
  showKeys,
  onEdit,
}: {
  readonly access: Access;
  readonly group: Group;
  readonly showKeys: boolean;
  readonly onEdit: () => void;
}) {
  const record = useAccessRecord<GroupFields>(
    access,
    (a) => a.groups.find((g) => g.id === group.id),
    group,
    sameGroup,
  );
  const { dirty, saving, error } = record;
  const { name, roles } = record.value;
  const labelId = landingId(`group.${group.id}`);
  const nameId = useId();
  const field = groupField(group);
  const errors = error !== null && concerns(error, field) ? fieldMessages(error, field) : [];
  if (record.conflict?.gone === true && !dirty) {
    return null;
  }
  const change = (v: Partial<GroupFields>) => {
    onEdit();
    record.change({ name, roles, ...v });
  };
  return (
    <div
      className={cn(
        landingFrame,
        "grid gap-3 border-t py-4 before:inset-y-0 before:-inset-x-2 first:border-t-0 md:grid-cols-2 md:gap-8",
      )}
    >
      <div className="flex min-w-0 flex-col gap-1">
        <span className="flex flex-wrap items-center gap-2">
          <Users aria-hidden className="size-4 text-muted-foreground" />
          <span id={labelId} data-setting-name className="font-medium text-sm outline-none">
            {group.name}
          </span>
          {group.builtin && <Badge variant="secondary">{t("access.group.builtin")}</Badge>}
        </span>
        {showKeys && <code className="text-muted-foreground text-xs">{group.id}</code>}
        <p className="text-muted-foreground text-xs">{groupUse(access, group)}</p>
      </div>
      <div className="flex min-w-0 flex-col gap-2">
        {access.manage && !group.builtin && (
          <label htmlFor={nameId} className="flex flex-col gap-1 text-sm">
            {t("access.group.name")}
            <Input
              id={nameId}
              value={name}
              maxLength={access.limits.groupName}
              onChange={(e) => change({ name: e.target.value })}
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
            value={roles}
            onChange={(r) => change({ roles: [...r] })}
          />
        ) : (
          <Chips items={roleChips(access, roles)} empty={t("access.noRoles")} />
        )}
        <RowConflict record={record} />
        <span className="flex flex-wrap items-center gap-2">
          <RowActions record={record} onSave={() => record.save(groupChange(group, name, roles))} />
          {access.manage && !group.builtin && !dirty && (
            <Button
              size="sm"
              variant="outline"
              disabled={saving || group.usedBy.length > 0}
              title={group.usedBy.length > 0 ? t("access.group.deleteUsed") : undefined}
              aria-label={t("access.group.delete", { group: group.name })}
              onClick={() => record.save({ removeGroups: [group.id] })}
            >
              <Trash2 aria-hidden />
            </Button>
          )}
        </span>
        {error !== null && concerns(error, field) && (
          <p role="alert" className="whitespace-pre-wrap text-destructive text-xs">
            {errors.length > 0 ? errors.join("\n") : errorText(error)}
          </p>
        )}
      </div>
    </div>
  );
}

function NewGroup({ access }: { readonly access: Access }) {
  const save = useSaveAccess();
  const [name, setName] = useState("");
  const nameId = useId();
  const valid = name.trim() !== "";
  return (
    <form
      className="flex flex-col gap-2 border-t pt-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (valid) {
          save.mutate(
            {
              base: access,
              change: {
                groups: [{ id: newGroupId(access, name), name: name.trim(), roles: [] }],
              },
            },
            { onSuccess: () => setName("") },
          );
        }
      }}
    >
      <span className="font-medium text-sm">{t("access.group.new")}</span>
      <div className="flex flex-wrap items-end gap-2">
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
                    save.mutate({
                      base: access,
                      change:
                        s.kind === "grant" ? { resetGrants: [s.id] } : { resetScopes: [s.id] },
                    })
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
