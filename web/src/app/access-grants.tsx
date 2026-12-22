import { Lock, ShieldAlert, TriangleAlert, Users } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import type { Access, Capability, Grant, Role, Scope } from "@/api/gen/accessapi";
import { ConflictNotice } from "@/components/form";
import {
  ListPicker,
  type OptionGroup,
  type PickerKind,
  RoleDot,
  roleGroups,
} from "@/components/picker";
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
import {
  type AccessRecord,
  concerns,
  fieldMessages,
  groupName,
  pickableRoles,
  sameGrant,
  sameSet,
  useAccessHistory,
  useAccessRecord,
  widens,
} from "./access-model";
import { When } from "./list";
import { PersonName } from "./people";
import { errorText } from "./states";
import { t } from "./strings";

// The Access page's rows: a capability's grant and a scope's groups, each edited and saved on
// its own (one record per PATCH, authorised by the server per record).

/** A picker kind over the document's groups. */
export function groupsKind(access: Access): PickerKind {
  const groups: OptionGroup[] = [
    {
      id: "",
      options: access.groups.map((g) => ({ id: g.id, name: g.name, marker: <GroupMark /> })),
    },
  ];
  return {
    groups,
    status: "success",
    nameOf: (id) => groupName(access, id),
    markerOf: () => <GroupMark />,
    addLabel: t("access.addGroup"),
    searchLabel: t("access.searchGroups"),
  };
}

function GroupMark() {
  return <Users aria-hidden className="size-3 shrink-0 text-muted-foreground" />;
}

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

/** A role's name; @everyone by its own; deleted while the server's roles are known. */
export function roleText(access: Access, id: string): string {
  if (id === access.everyone) {
    return t("access.everyoneRole");
  }
  const r = access.roles.find((x) => x.id === id);
  if (r !== undefined) {
    return r.name;
  }
  return access.rolesKnown ? t("access.deletedRole", { id }) : id;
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

export function groupChips(access: Access, ids: readonly string[]) {
  return ids.map((id) => ({ key: id, text: groupName(access, id), mark: <GroupMark /> }));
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

function Written({ access }: { readonly access: Access }) {
  const history = useAccessHistory();
  const by = access.updatedBy;
  const people = history.data?.pages.map((p) => p.people) ?? [];
  return (
    <span className="flex flex-wrap items-center gap-x-3">
      {t("access.revision", { revision: access.revision })}
      {by !== "" && <PersonName id={by} person={people.find((p) => p[by] !== undefined)?.[by]} />}
      {access.updatedAt !== null && <When at={access.updatedAt} />}
    </span>
  );
}

/** Save, off during a conflict, and Cancel, shown while a row has an edit. */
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
        {t("access.cancel")}
      </Button>
    </span>
  );
}

/** One capability: its grant in force, editable with access.manage unless locked. */
export function CapabilityRow({
  access,
  cap,
}: {
  readonly access: Access;
  readonly cap: Capability;
}) {
  const record = useAccessRecord<Grant>(
    access,
    (a) => a.declarers.flatMap((d) => d.caps).find((c) => c.id === cap.id)?.grant,
    cap.grant,
    sameGrant,
  );
  const [confirm, setConfirm] = useState(false);
  const labelId = useId();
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
    <div className="grid gap-3 border-t py-4 first:border-t-0 md:grid-cols-2 md:gap-8">
      <div className="flex min-w-0 flex-col gap-1">
        <span id={labelId} className="font-medium text-sm">
          {cap.label}
        </span>
        <CapMarks cap={cap} />
        <p className="text-muted-foreground text-sm">{cap.help}</p>
        <code className="text-muted-foreground text-xs">{cap.id}</code>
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
      </div>
      <AlertDialog open={confirm} onOpenChange={setConfirm}>
        <AlertDialogContent>
          <AlertDialogTitle>{t("access.confirmTitle", { label: cap.label })}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("access.confirmBody", { help: cap.help })}
          </AlertDialogDescription>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("access.cancel")}</AlertDialogCancel>
            <AlertDialogAction disabled={record.conflict !== null} onClick={send}>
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
  if (!editable) {
    return (
      <div className="flex flex-col gap-1.5">
        <Chips items={groupChips(access, grant.groups)} empty={t("access.noGroups")} />
        {grant.roles.length > 0 && <Chips items={roleChips(access, grant.roles)} empty="" />}
        {hand}
      </div>
    );
  }
  const roles = pickableRoles(access, cap.everyoneOk);
  return (
    <div className="flex flex-col gap-1.5">
      <ListPicker
        {...groupsKind(access)}
        id={`${base}-groups`}
        labelId={labelId}
        label={t("access.groupsOf", { label: cap.label })}
        invalid={false}
        describedBy={undefined}
        value={grant.groups}
        onChange={(groups) => onChange({ ...grant, groups: [...groups] })}
      />
      <ListPicker
        {...roleKind(access, roles)}
        id={`${base}-roles`}
        labelId={labelId}
        label={t("access.rolesOf", { label: cap.label })}
        invalid={false}
        describedBy={undefined}
        value={grant.roles}
        onChange={(r) => onChange({ ...grant, roles: [...r] })}
      />
      {hand}
    </div>
  );
}

/** One scope: its groups, editable by its editor. */
export function ScopeRow({ access, scope }: { readonly access: Access; readonly scope: Scope }) {
  const record = useAccessRecord<readonly string[]>(
    access,
    (a) => a.declarers.flatMap((d) => d.scopes).find((s) => s.id === scope.id)?.groups,
    scope.groups,
    sameSet,
  );
  const labelId = useId();
  const base = useId();
  const { value: shown, dirty, saving } = record;
  return (
    <div className="grid gap-3 border-t py-4 first:border-t-0 md:grid-cols-2 md:gap-8">
      <div className="flex min-w-0 flex-col gap-1">
        <span id={labelId} className="font-medium text-sm">
          {scope.label}
        </span>
        <span className="flex flex-wrap gap-1">
          <Badge variant="outline">
            <Users aria-hidden />
            {t("settings.scope")}
          </Badge>
          <Badge variant={scope.changed ? "default" : "secondary"}>
            {scope.changed ? t("access.changed") : t("access.default")}
          </Badge>
        </span>
        <p className="text-muted-foreground text-sm">{scope.help}</p>
        <code className="text-muted-foreground text-xs">{scope.id}</code>
        <p className="text-muted-foreground text-xs">
          {t("access.editor", { label: scope.editorLabel })}
        </p>
        {scope.ignored !== "" && (
          <p className="flex items-center gap-1 text-destructive text-xs">
            <TriangleAlert aria-hidden className="size-3" />
            {t("access.ignored", { reason: scope.ignored })}
          </p>
        )}
      </div>
      <div className="flex min-w-0 flex-col gap-2">
        {scope.editable ? (
          <ListPicker
            {...groupsKind(access)}
            id={`${base}-groups`}
            labelId={labelId}
            label={t("access.groupsOf", { label: scope.label })}
            invalid={false}
            describedBy={undefined}
            value={shown}
            onChange={(g) => record.change([...g])}
          />
        ) : (
          <Chips items={groupChips(access, shown)} empty={t("settings.scopeNone")} />
        )}
        <RowConflict record={record} />
        <span className="flex flex-wrap items-center gap-2">
          <RowActions
            record={record}
            onSave={() => record.save({ scopes: [{ scope: scope.id, groups: [...shown] }] })}
          />
          {scope.editable && scope.changed && !dirty && (
            <Button
              size="sm"
              variant="outline"
              disabled={saving}
              aria-label={t("access.resetLabel", { label: scope.label })}
              onClick={() => record.save({ resetScopes: [scope.id] })}
            >
              {t("access.reset")}
            </Button>
          )}
        </span>
        <SaveError error={record.error} field={`scopes.${scope.id}`} />
      </div>
    </div>
  );
}
