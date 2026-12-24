import { Users } from "lucide-react";
import type { Access, Members } from "@/api/gen/accessapi";
import { type PickerKind, RoleDot, roleGroups } from "@/components/picker";
import { Badge } from "@/components/ui/badge";
import { groupName, pickableRoles, sameSet } from "./access-model";
import { list, t } from "./strings";

// Groups and roles in one list (ADR 0032 §5): who has a permission, and who a feature's member lists
// hold. In a picker a role is "role:<id>", a group its ID, which has no colon.

const rolePrefix = "role:";

const roleOf = (id: string) =>
  id.startsWith(rolePrefix) ? id.slice(rolePrefix.length) : undefined;

/** Groups and roles as one picker's values. */
export function memberIds({ groups, roles }: Members): string[] {
  return [...groups, ...roles.map((r) => rolePrefix + r)];
}

/** The groups and roles of a picker's values. */
export function membersOf(ids: readonly string[]): Members {
  return {
    groups: ids.filter((id) => roleOf(id) === undefined),
    roles: ids.flatMap((id) => roleOf(id) ?? []),
  };
}

export function sameMembers(a: Members, b: Members): boolean {
  return sameSet(a.groups, b.groups) && sameSet(a.roles, b.roles);
}

function GroupMark() {
  return <Users aria-hidden className="size-3 shrink-0 text-muted-foreground" />;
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

const markerOf = (access: Access, id: string) => {
  const role = roleOf(id);
  return role === undefined ? (
    <GroupMark />
  ) : (
    <RoleDot color={access.roles.find((r) => r.id === role)?.color} />
  );
};

const nameOf = (access: Access, id: string) => {
  const role = roleOf(id);
  return role === undefined ? groupName(access, id) : roleText(access, role);
};

/** What a group says besides its name: a role can have the same one. */
const noteOf = (id: string) => (roleOf(id) === undefined ? t("access.groupNote") : undefined);

/** A picker kind over the document's groups and the server's roles; @everyone only when `everyone`. */
export function membersKind(access: Access, everyone = false): PickerKind {
  return {
    groups: [
      {
        id: "groups",
        heading: t("access.groups"),
        options: access.groups.map((g) => ({
          id: g.id,
          name: g.name,
          marker: <GroupMark />,
          note: t("access.groupNote"),
        })),
      },
      ...roleGroups(pickableRoles(access, everyone)).map((g) => ({
        id: "roles",
        heading: t("access.roles"),
        options: g.options.map((o) => ({ ...o, id: rolePrefix + o.id })),
      })),
    ],
    status: "success",
    nameOf: (id) => nameOf(access, id),
    markerOf: (id) => markerOf(access, id),
    noteOf,
    addLabel: t("access.addMember"),
    searchLabel: t("access.searchMembers"),
  };
}

/** Groups and roles in words. */
export function memberNames(access: Access, members: Members): string {
  const ids = memberIds(members);
  return ids.length === 0 ? t("access.noMembers") : list(ids.map((id) => nameOf(access, id)));
}

/** Groups and roles, read-only. */
export function MemberChips({
  access,
  members,
  empty = t("access.noMembers"),
}: {
  readonly access: Access;
  readonly members: Members;
  readonly empty?: string;
}) {
  const ids = memberIds(members);
  if (ids.length === 0) {
    return <span className="text-muted-foreground text-sm">{empty}</span>;
  }
  return (
    <span className="flex flex-wrap gap-1">
      {ids.map((id) => (
        <Badge key={id} variant="secondary">
          {markerOf(access, id)}
          {nameOf(access, id)}
          {noteOf(id) !== undefined && (
            <span className="font-normal text-muted-foreground">{noteOf(id)}</span>
          )}
        </Badge>
      ))}
    </span>
  );
}
