import { useQuery } from "@tanstack/react-query";
import { CircleAlert } from "lucide-react";
import type { ComponentProps } from "react";
import { MaxAllowedRoles, MaxContent, MaxName, type Roles } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { errorText } from "@/app/states";
import { t } from "@/app/strings";
import { ListPicker, RoleDot, rolesKind } from "@/components/picker";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { contentLength, nameLength, roleNameOf, rolesKey, rolesPath } from "./model";

// The tag forms' fields and their failure line, and the allowed roles as badges.

/** A change that failed: the server's message as it comes (a refusal), near its form. */
export function Problem({ error }: { readonly error: unknown }) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle className="whitespace-pre-wrap break-words">{errorText(error)}</AlertTitle>
    </Alert>
  );
}

/** A field's length against its limit; red once over. */
function Counter({
  id,
  count,
  max,
}: {
  readonly id: string;
  readonly count: number;
  readonly max: number;
}) {
  return (
    <span
      id={id}
      className={cn(
        "text-xs tabular-nums",
        count > max ? "text-destructive" : "text-muted-foreground",
      )}
    >
      {t("tags.count", { count, max })}
    </span>
  );
}

interface FieldProps {
  readonly id: string;
  readonly label: string;
  readonly value: string;
  readonly onChange: (v: string) => void;
}

/** A name (primary or alias): its label, the input and its length in characters. */
export function NameField({
  id,
  label,
  value,
  onChange,
  ...rest
}: FieldProps & Omit<ComponentProps<typeof Input>, "id" | "value" | "onChange">) {
  const n = nameLength(value.trim());
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="font-medium text-sm">
          {label}
        </label>
        <Counter id={`${id}-count`} count={n} max={MaxName} />
      </div>
      <Input
        id={id}
        autoComplete="off"
        aria-describedby={`${id}-count`}
        aria-invalid={n > MaxName}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        {...rest}
      />
    </div>
  );
}

/** A tag's body: its label, the text area and its length in UTF-16 code units. */
export function BodyField({ id, label, value, onChange }: FieldProps) {
  const n = contentLength(value);
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="font-medium text-sm">
          {label}
        </label>
        <Counter id={`${id}-count`} count={n} max={MaxContent} />
      </div>
      <Textarea
        id={id}
        aria-describedby={`${id}-count`}
        aria-invalid={n > MaxContent}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="min-h-40 font-mono"
      />
    </div>
  );
}

/** The roles a tag's allowed roles may name (GET /roles), highest first; asked only once
 * `enabled`. */
export function useTagRoles(enabled = true) {
  const api = useApi();
  return useQuery({
    queryKey: rolesKey,
    queryFn: ({ signal }) => api.get<Roles>(rolesPath, signal),
    enabled,
  });
}

/** A tag's allowed roles: the settings pages' role picker; none reads Everyone. */
export function RolesField({
  id,
  value,
  onChange,
}: {
  readonly id: string;
  readonly value: readonly string[];
  readonly onChange: (v: readonly string[]) => void;
}) {
  const roles = useTagRoles();
  const labelId = `${id}-label`;
  const over = value.length > MaxAllowedRoles;
  const known = roles.data?.roles ?? [];
  const kind = rolesKind(known, roles.status);
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <span id={labelId} className="font-medium text-sm">
          {t("tags.allowedRoles")}
        </span>
        {value.length === 0 ? (
          <span id={`${id}-state`} className="text-muted-foreground text-xs">
            {t("tags.everyone")}
          </span>
        ) : (
          <Counter id={`${id}-state`} count={value.length} max={MaxAllowedRoles} />
        )}
      </div>
      <ListPicker
        id={id}
        labelId={labelId}
        label={t("tags.allowedRoles")}
        value={value}
        onChange={onChange}
        invalid={over}
        describedBy={`${id}-state`}
        {...kind}
        nameOf={(role) =>
          roleNameOf(known, role) ?? (roles.isSuccess ? t("tags.deletedRole") : role)
        }
      />
    </div>
  );
}

/** Whether a prefix call the tag answers is deleted: a checkbox. */
export function DeleteCallField({
  id,
  value,
  onChange,
}: {
  readonly id: string;
  readonly value: boolean;
  readonly onChange: (v: boolean) => void;
}) {
  return (
    <div className="flex items-center gap-2.5">
      <Checkbox id={id} checked={value} onCheckedChange={(v) => onChange(v === true)} />
      <label htmlFor={id} className="font-medium text-sm">
        {t("tags.deleteCall")}
      </label>
    </div>
  );
}

/** A tag's allowed roles as badges, named from the role list; Everyone for none. */
export function RoleBadges({ ids }: { readonly ids: readonly string[] }) {
  const roles = useTagRoles(ids.length > 0);
  if (ids.length === 0) {
    return <span>{t("tags.everyone")}</span>;
  }
  const list = roles.data?.roles ?? [];
  return (
    <ul aria-label={t("tags.allowedRoles")} className="flex flex-wrap gap-1.5">
      {ids.map((id) => (
        <li key={id}>
          <Badge variant="outline" className="gap-1.5">
            <RoleDot color={list.find((r) => r.id === id)?.color} />
            {roleNameOf(list, id) ?? (roles.isSuccess ? t("tags.deletedRole") : id)}
          </Badge>
        </li>
      ))}
    </ul>
  );
}
