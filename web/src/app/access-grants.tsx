import { Lock, ShieldAlert, TriangleAlert } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { Link } from "react-router";
import type { Access, Capability, Grant, Role, Scope } from "@/api/gen/accessapi";
import { useFocusBack } from "@/components/focus-back";
import { ConflictNotice } from "@/components/form";
import { ListPicker, type PickerKind, RoleDot, roleGroups } from "@/components/picker";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import { MemberChips, memberIds, membersKind, membersOf, roleText } from "./access-members";
import {
  type AccessRecord,
  accessHistory,
  CapUse,
  concerns,
  fieldMessages,
  sameGrant,
  useAccessRecord,
  useSaveAccess,
  widens,
  withoutDashboard,
} from "./access-model";
import { landingFrame } from "./landing";
import { linkClass } from "./link";
import { When } from "./list";
import { useNewest } from "./list-data";
import { PersonName } from "./people";
import { errorText } from "./states";
import { list, t } from "./strings";

// The Access page's rows: a capability's grant, edited and saved on its own (one record per PATCH,
// authorised by the server per record), and a feature's lists of members, which its page edits.

/** The ID of the name a link lands on: a feature's, a permission's, a list's, a group's (group.staff). */
export const landingId = (hash: string) => `access-${hash}-label`;

/** A picker kind over roles: a role the server doesn't have reads as deleted. */
export function roleKind(access: Access, roles: readonly Role[]): PickerKind {
  return {
    groups: roleGroups(roles),
    status: "success",
    nameOf: (id) => roleText(access, id),
    markerOf: (id) => <RoleDot color={access.roles.find((r) => r.id === id)?.color} />,
    addLabel: t("settings.addRole"),
    searchLabel: t("settings.searchRoles"),
  };
}

/** Read-only chips. */
export function Chips({
  items,
  empty,
}: {
  readonly items: readonly {
    readonly key: string;
    readonly text: string;
    readonly mark: ReactNode;
  }[];
  readonly empty: string;
}) {
  if (items.length === 0) {
    return <span className="text-muted-foreground text-sm">{empty}</span>;
  }
  return (
    <span className="flex flex-wrap gap-1">
      {items.map((i) => (
        <Badge key={i.key} variant="secondary">
          {i.mark}
          {i.text}
        </Badge>
      ))}
    </span>
  );
}

export function roleChips(access: Access, ids: readonly string[]) {
  return ids.map((id) => ({
    key: id,
    text: roleText(access, id),
    mark: <RoleDot color={access.roles.find((r) => r.id === id)?.color} />,
  }));
}

/** The marks under a capability's label. */
function CapMarks({ cap }: { readonly cap: Capability }) {
  return (
    <span className="flex flex-wrap gap-1">
      {cap.dangerous && (
        <Badge variant="destructive">
          <ShieldAlert aria-hidden />
          {t("access.dangerous")}
        </Badge>
      )}
      {cap.locked && (
        <Badge variant="outline">
          <Lock aria-hidden />
          {t("access.locked")}
        </Badge>
      )}
      {cap.sensitive && <Badge variant="outline">{t("access.sensitive")}</Badge>}
      {cap.everyoneOk && <Badge variant="outline">{t("access.everyoneOk")}</Badge>}
      <Badge variant={cap.changed ? "default" : "secondary"}>
        {cap.changed ? t("access.changed") : t("access.default")}
      </Badge>
    </span>
  );
}

/** The lines under a capability's help: Required, the picker note, why it's ignored. */
function CapNotes({ cap }: { readonly cap: Capability }) {
  return (
    <>
      {cap.required && cap.permission !== "" && (
        <p className="text-muted-foreground text-xs">
          {t("access.alsoNeeds", { permission: cap.permission })}
        </p>
      )}
      {cap.picker && cap.permission !== "" && (
        <p className="text-muted-foreground text-xs">
          {t("access.picker", { permission: cap.permission })}
        </p>
      )}
      {cap.ignored !== "" && (
        <p className="flex items-center gap-1 text-destructive text-xs">
          <TriangleAlert aria-hidden className="size-3" />
          {t("access.ignored", { reason: cap.ignored })}
        </p>
      )}
    </>
  );
}

/** A save's failure at its record, or the whole failure when it names none. */
function SaveError({ error, field }: { readonly error: unknown; readonly field: string }) {
  if (error === null || error === undefined || !concerns(error, field)) {
    return null;
  }
  const lines = fieldMessages(error, field);
  return (
    <p role="alert" className="whitespace-pre-wrap text-destructive text-xs">
      {lines.length > 0 ? lines.join("\n") : errorText(error)}
    </p>
  );
}

/** A row's record changed elsewhere: the document's revision now, who saved it and when. */
export function RowConflict<V>({ record }: { readonly record: AccessRecord<V> }) {
  return (
    <ConflictNotice
      conflict={record.conflict}
      detail={(a) => <Written access={a} />}
      onReload={record.reload}
    />
  );
}

export function Written({ access }: { readonly access: Access }) {
  const history = useNewest(accessHistory);
  const by = access.updatedBy;
  return (
    <span className="flex flex-wrap items-center gap-x-3">
      {t("access.revision", { revision: access.revision })}
      {by !== "" && <PersonName id={by} person={history.data?.people[by]} />}
      {access.updatedAt !== null && <When at={access.updatedAt} />}
    </span>
  );
}

/** Save, off during a conflict, and Discard, shown while a row has an edit. */
export function RowActions<V>({
  record: { dirty, saving, conflict, discard },
  onSave,
}: {
  readonly record: AccessRecord<V>;
  readonly onSave: () => void;
}) {
  if (!dirty) {
    return null;
  }
  return (
    <span className="flex gap-2">
      <Button size="sm" disabled={saving || conflict !== null} onClick={onSave}>
        {saving ? t("access.saving") : t("access.save")}
      </Button>
      <Button size="sm" variant="outline" disabled={saving} onClick={discard}>
        {t("settings.discard")}
      </Button>
    </span>
  );
}

/** One capability: its grant in force, editable with access.manage unless locked. */
export function CapabilityRow({
  access,
  cap,
  showKeys,
}: {
  readonly access: Access;
  readonly cap: Capability;
  readonly showKeys: boolean;
}) {
  const record = useAccessRecord<Grant>(
    access,
    (a) => a.declarers.flatMap((d) => d.caps).find((c) => c.id === cap.id)?.grant,
    cap.grant,
    sameGrant,
  );
  const [confirm, setConfirm] = useState(false);
  const focusBack = useFocusBack();
  const labelId = landingId(cap.id);
  const editable = access.manage && !cap.locked;
  const { value: grant, dirty, saving } = record;
  const field = `grants.${cap.id}`;
  const send = () => record.save({ grants: [{ capability: cap.id, ...grant }] });
  const commit = () => {
    if (cap.dangerous && widens(cap.grant, grant)) {
      setConfirm(true);
      return;
    }
    send();
  };
  return (
    <div
      className={cn(
        landingFrame,
        "grid gap-3 border-t py-4 before:inset-y-0 before:-inset-x-2 first:border-t-0 md:grid-cols-2 md:gap-8",
      )}
    >
      <div className="flex min-w-0 flex-col gap-1">
        <span id={labelId} data-setting-name className="font-medium text-sm outline-none">
          {cap.label}
        </span>
        <CapMarks cap={cap} />
        <p className="text-muted-foreground text-sm">{cap.help}</p>
        {showKeys && <code className="text-muted-foreground text-xs">{cap.id}</code>}
        <CapNotes cap={cap} />
      </div>
      <div className="flex min-w-0 flex-col gap-2">
        {cap.locked ? (
          <span className="text-muted-foreground text-sm">{t("access.nobody")}</span>
        ) : (
          <GrantEditor
            access={access}
            cap={cap}
            labelId={labelId}
            grant={grant}
            editable={editable}
            onChange={record.change}
          />
        )}
        <RowConflict record={record} />
        <span className="flex flex-wrap items-center gap-2">
          <RowActions record={record} onSave={commit} />
          {editable && cap.changed && !dirty && (
            <Button
              size="sm"
              variant="outline"
              disabled={saving}
              aria-label={t("access.resetLabel", { label: cap.label })}
              onClick={() => record.save({ resetGrants: [cap.id] })}
            >
              {t("access.reset")}
            </Button>
          )}
        </span>
        <SaveError error={record.error} field={field} />
        {!dirty && !cap.locked && <NoDashboard access={access} cap={cap} />}
      </div>
      <AlertDialog open={confirm} onOpenChange={setConfirm}>
        <AlertDialogContent {...focusBack}>
          <AlertDialogTitle>{t("access.confirmTitle", { label: cap.label })}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("access.confirmBody", { help: cap.help })}
          </AlertDialogDescription>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("access.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={record.conflict !== null}
              onClick={() => confirm && send()} // not again while it closes
            >
              {t("access.confirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

interface GrantEditorProps {
  readonly access: Access;
  readonly cap: Capability;
  readonly labelId: string;
  readonly grant: Grant;
  readonly editable: boolean;
  readonly onChange: (g: Grant) => void;
}

/** A grant's groups, roles and hand: pickers when editable, chips otherwise. */
function GrantEditor({ access, cap, labelId, grant, editable, onChange }: GrantEditorProps) {
  const base = useId();
  const hand = cap.permission !== "" && (
    <span className="flex items-center gap-2 text-sm">
      <Switch
        id={`${base}-hand`}
        checked={grant.hand}
        disabled={!editable}
        aria-label={t("access.handOf", { permission: cap.permission, label: cap.label })}
        onCheckedChange={(on) => onChange({ ...grant, hand: on })}
      />
      <label htmlFor={`${base}-hand`}>{t("access.hand", { permission: cap.permission })}</label>
    </span>
  );
  return (
    <div className="flex flex-col gap-1.5">
      {editable ? (
        <ListPicker
          {...membersKind(access, cap.everyoneOk)}
          id={`${base}-members`}
          labelId={labelId}
          label={cap.label}
          invalid={false}
          describedBy={undefined}
          value={memberIds(grant)}
          onChange={(v) => onChange({ ...grant, ...membersOf(v) })}
        />
      ) : (
        <MemberChips
          access={access}
          members={grant}
          empty={t(grant.hand ? "access.noMembers" : "access.nobody")}
        />
      )}
      {hand}
    </div>
  );
}

/** Who has the permission but can't open the dashboard, where most are used, and the way to let them. */
function NoDashboard({ access, cap }: { readonly access: Access; readonly cap: Capability }) {
  const save = useSaveAccess();
  const out = withoutDashboard(access, cap.id);
  if (out === undefined) {
    return null;
  }
  return (
    <div className="flex flex-col gap-1">
      <p className="flex flex-wrap items-center gap-2 text-sm">
        <span className="min-w-0 flex-1 text-amber-700 dark:text-amber-400">
          {t("access.noDashboard", { roles: list(out.roles.map((r) => roleText(access, r))) })}
        </span>
        {access.manage && (
          <Button
            size="sm"
            variant="outline"
            disabled={save.isPending}
            aria-label={t("access.allowDashboardOf", { label: cap.label })}
            onClick={() =>
              save.mutate({
                base: access,
                change: { grants: [{ capability: CapUse, ...out.grant }] },
              })
            }
          >
            {t("access.allowDashboard")}
          </Button>
        )}
      </p>
      {save.error !== null && (
        <p role="alert" className="text-destructive text-xs">
          {errorText(save.error)}
        </p>
      )}
    </div>
  );
}

/** One list of members of a feature, whose page edits it. */
export function ScopeLine({
  access,
  scope,
  to,
  showKeys,
}: {
  readonly access: Access;
  readonly scope: Scope;
  /** The list on its page; undefined without one the viewer can open. */
  readonly to: string | undefined;
  readonly showKeys: boolean;
}) {
  return (
    <li className={cn(landingFrame, "grid gap-1.5 py-2 md:grid-cols-2 md:gap-8")}>
      <div className="flex min-w-0 flex-col gap-1">
        <span id={landingId(scope.id)} data-setting-name className="text-sm outline-none">
          {to === undefined ? (
            scope.label
          ) : (
            <Link
              to={to}
              className={cn(
                linkClass,
                "max-md:inline-flex max-md:min-h-11 max-md:items-center pointer-coarse:inline-flex pointer-coarse:min-h-11 pointer-coarse:items-center",
              )}
            >
              {scope.label}
            </Link>
          )}
        </span>
        {showKeys && <code className="text-muted-foreground text-xs">{scope.id}</code>}
        {scope.ignored !== "" && (
          <p className="flex items-center gap-1 text-destructive text-xs">
            <TriangleAlert aria-hidden className="size-3" />
            {t("access.ignored", { reason: scope.ignored })}
          </p>
        )}
      </div>
      <MemberChips access={access} members={scope.members} />
    </li>
  );
}
