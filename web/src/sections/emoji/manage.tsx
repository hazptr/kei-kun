import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  CircleAlert,
  Ellipsis,
  ExternalLink,
  ListChecks,
  Pencil,
  Shield,
  Trash2,
} from "lucide-react";
import { type KeyboardEvent, useEffect, useId, useRef, useState } from "react";
import type {
  DeleteEmoji,
  DeleteResults,
  EditEmoji,
  Edited,
  Emoji,
  Role,
  Roles,
} from "@/api/gen/emoji";
import { MaxName } from "@/api/gen/emoji";
import { useApi } from "@/app/api";
import { errorText } from "@/app/states";
import { t } from "@/app/strings";
import { ListPicker, rolesKind } from "@/components/picker";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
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
import { Button, buttonVariants } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { cn } from "@/lib/utils";
import {
  deletePath,
  editPath,
  emojiImage,
  listKey,
  maxDelete,
  openImageUrl,
  rolesFit,
  rolesKey,
  rolesPath,
  validName,
} from "./model";

// The server's emoji for holders of emoji.manage: each tile a menu (Rename in place, Roles in a
// sheet, Open image, Delete after a dialog); Select turns the grid into checkboxes with a bar
// that deletes up to 25 at once. Every write, done or refused, reloads the list.

type Dialog =
  | { readonly kind: "delete"; readonly emoji: Emoji }
  | { readonly kind: "deleteMany" }
  | { readonly kind: "roles"; readonly emoji: Emoji };

/** The grid of a viewer who may manage: tiles with their menu, Select and its bar. */
export function ManagedGrid({ emoji }: { readonly emoji: readonly Emoji[] }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const reload = () => queryClient.invalidateQueries({ queryKey: listKey });
  const [selecting, setSelecting] = useState(false);
  const [selected, setSelected] = useState<readonly string[]>([]);
  const [renaming, setRenaming] = useState<string | undefined>();
  const [dialog, setDialog] = useState<Dialog | undefined>();
  const remove = useMutation({
    mutationFn: (ids: readonly string[]) =>
      api.send<DeleteResults>("POST", deletePath, { ids: [...ids] } satisfies DeleteEmoji),
    // A batch with failures stays in Select with the failed emoji still picked, to try again.
    onSuccess: ({ results }) => {
      const failed = results.filter((r) => !r.done).map((r) => r.id);
      if (selecting && failed.length > 0) {
        setSelected(failed);
        return;
      }
      setSelecting(false);
      setSelected([]);
    },
    onSettled: reload,
  });
  const names = new Map(emoji.map((e) => [e.id, e.name]));
  const manageable = emoji.some((e) => !e.managed);
  const toggle = (id: string, on: boolean) =>
    setSelected((s) => (on ? [...s, id] : s.filter((v) => v !== id)));
  return (
    <div className="flex flex-col gap-3">
      {manageable && !selecting && (
        <div className="flex justify-end">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => {
              remove.reset();
              setRenaming(undefined);
              setSelecting(true);
            }}
          >
            <ListChecks aria-hidden />
            {t("emoji.select")}
          </Button>
        </div>
      )}
      {remove.isError && <Problem error={remove.error} />}
      {remove.isSuccess && <Results results={remove.data} names={names} />}
      <ul className="grid grid-cols-[repeat(auto-fill,minmax(5.5rem,1fr))] gap-2">
        {emoji.map((e) =>
          selecting ? (
            <SelectTile
              key={e.id}
              emoji={e}
              checked={selected.includes(e.id)}
              full={selected.length >= maxDelete}
              onChange={(on) => toggle(e.id, on)}
            />
          ) : renaming === e.id ? (
            <RenameTile key={e.id} emoji={e} onDone={() => setRenaming(undefined)} />
          ) : (
            <MenuTile
              key={e.id}
              emoji={e}
              onRename={() => setRenaming(e.id)}
              onRoles={() => setDialog({ kind: "roles", emoji: e })}
              onDelete={() => setDialog({ kind: "delete", emoji: e })}
            />
          ),
        )}
      </ul>
      {selecting && (
        <div className="sticky bottom-0 z-10 -mx-1 flex flex-wrap items-center justify-between gap-2 border-t bg-background px-1 py-3">
          <span role="status" className="text-sm tabular-nums">
            {t("emoji.selected", { count: selected.length.toLocaleString() })}
          </span>
          <div className="flex gap-2">
            <Button
              type="button"
              variant="ghost"
              onClick={() => {
                setSelecting(false);
                setSelected([]);
              }}
            >
              {t("emoji.cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={selected.length === 0 || remove.isPending}
              onClick={() => setDialog({ kind: "deleteMany" })}
            >
              <Trash2 aria-hidden />
              {t("emoji.delete")}
            </Button>
          </div>
        </div>
      )}
      <DeleteDialog
        open={dialog?.kind === "delete" || dialog?.kind === "deleteMany"}
        title={
          dialog?.kind === "delete"
            ? t("emoji.deleteOne", { name: dialog.emoji.name })
            : t("emoji.deleteMany", { count: selected.length.toLocaleString() })
        }
        onOpenChange={(open) => {
          if (!open) {
            setDialog(undefined);
          }
        }}
        onConfirm={() => {
          if (dialog?.kind === "delete") {
            remove.mutate([dialog.emoji.id]);
          } else {
            remove.mutate(selected);
          }
          setDialog(undefined);
        }}
      />
      {dialog?.kind === "roles" && (
        <RolesSheet emoji={dialog.emoji} onClose={() => setDialog(undefined)} />
      )}
    </div>
  );
}

/** A tile whose tap opens its menu: Rename, Roles, Open image, Delete. An integration's emoji
 * has none. */
function MenuTile({
  emoji,
  onRename,
  onRoles,
  onDelete,
}: {
  readonly emoji: Emoji;
  readonly onRename: () => void;
  readonly onRoles: () => void;
  readonly onDelete: () => void;
}) {
  const body = <TileBody emoji={emoji} />;
  // An item that opens something else (the rename field, the sheet, the dialog) keeps the focus
  // it moves there; closing the menu without one returns it to the tile.
  const acted = useRef(false);
  const act = (fn: () => void) => () => {
    acted.current = true;
    fn();
  };
  if (emoji.managed) {
    return <li className={tileClass(emoji)}>{body}</li>;
  }
  return (
    <li className="min-w-0">
      <DropdownMenu>
        <DropdownMenuTrigger
          aria-label={t("emoji.actions", { emoji: emoji.name })}
          className={cn(
            tileClass(emoji),
            "relative w-full hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring data-[state=open]:bg-accent",
          )}
        >
          <Ellipsis
            aria-hidden
            className="absolute top-1 right-1 hidden size-3.5 text-muted-foreground sm:block"
          />
          {body}
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="start"
          onCloseAutoFocus={(e) => {
            if (acted.current) {
              e.preventDefault();
              acted.current = false;
            }
          }}
        >
          <DropdownMenuItem onSelect={act(onRename)}>
            <Pencil aria-hidden />
            {t("emoji.rename")}
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={act(onRoles)}>
            <Shield aria-hidden />
            {t("emoji.roles")}
          </DropdownMenuItem>
          <DropdownMenuItem asChild>
            <a
              href={openImageUrl(emoji.id, emoji.animated)}
              target="_blank"
              rel="noopener noreferrer"
            >
              <ExternalLink aria-hidden />
              {t("emoji.openImage")}
              <span className="sr-only">{t("link.newTab")}</span>
            </a>
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem variant="destructive" onSelect={act(onDelete)}>
            <Trash2 aria-hidden />
            {t("emoji.delete")}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </li>
  );
}

function tileClass(emoji: Emoji): string {
  return cn(
    "flex min-w-0 flex-col items-center gap-1.5 rounded-lg border p-2",
    !emoji.available && "opacity-50",
  );
}

/** A tile's image, name and badges: unavailable, an integration's, restricted to roles. */
function TileBody({ emoji }: { readonly emoji: Emoji }) {
  return (
    <>
      <img
        src={emojiImage(emoji.id, emoji.animated)}
        alt={emoji.name}
        loading="lazy"
        width={40}
        height={40}
        className="size-10 object-contain"
      />
      <span className="w-full truncate text-center text-xs">{emoji.name}</span>
      {(!emoji.available || emoji.managed) && (
        <Badge variant="secondary" className="max-w-full truncate">
          {emoji.available ? t("emoji.managed") : t("emoji.unavailable")}
        </Badge>
      )}
      {emoji.roles.length > 0 && (
        <Badge variant="outline" className="max-w-full truncate">
          {t("emoji.rolesCount", { count: emoji.roles.length.toLocaleString() })}
        </Badge>
      )}
    </>
  );
}

/** A tile in Select mode: a checkbox; an integration's emoji, or any past 25, can't be picked. */
function SelectTile({
  emoji,
  checked,
  full,
  onChange,
}: {
  readonly emoji: Emoji;
  readonly checked: boolean;
  readonly full: boolean;
  readonly onChange: (on: boolean) => void;
}) {
  const id = useId();
  return (
    <li className={cn(tileClass(emoji), "relative", checked && "border-primary bg-accent")}>
      <Checkbox
        id={id}
        className="absolute top-1.5 left-1.5"
        aria-label={t("emoji.selectOf", { emoji: emoji.name })}
        checked={checked}
        disabled={emoji.managed || (full && !checked)}
        onCheckedChange={(v) => onChange(v === true)}
      />
      <label htmlFor={id} className="flex w-full min-w-0 flex-col items-center gap-1.5">
        <TileBody emoji={emoji} />
      </label>
    </li>
  );
}

/** Rename in place: the name to edit; Enter saves, Escape cancels. */
function RenameTile({ emoji, onDone }: { readonly emoji: Emoji; readonly onDone: () => void }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const [name, setName] = useState(emoji.name);
  const input = useRef<HTMLInputElement>(null);
  const save = useMutation({
    mutationFn: (n: string) =>
      api.send<Edited>("PATCH", editPath(emoji.id), { name: n } satisfies EditEmoji),
    onSuccess: onDone,
    onSettled: () => queryClient.invalidateQueries({ queryKey: listKey }),
  });
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, []);
  const ok = validName(name);
  const key = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Escape") {
      e.preventDefault();
      onDone();
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (ok && !save.isPending) {
        save.mutate(name);
      }
    }
  };
  return (
    <li className="col-span-2 flex min-w-0 flex-col gap-1.5 rounded-lg border border-primary p-2">
      <div className="flex items-center gap-2">
        <img
          src={emojiImage(emoji.id, emoji.animated)}
          alt=""
          width={32}
          height={32}
          className="size-8 shrink-0 object-contain"
        />
        <Input
          ref={input}
          className="h-8 min-w-0 flex-1 font-mono text-xs"
          aria-label={t("emoji.renameOf", { emoji: emoji.name })}
          aria-invalid={!ok}
          maxLength={MaxName}
          autoComplete="off"
          spellCheck={false}
          value={name}
          disabled={save.isPending}
          onChange={(e) => setName(e.target.value)}
          onKeyDown={key}
        />
      </div>
      <div className="flex justify-end gap-1">
        <Button type="button" variant="ghost" size="sm" onClick={onDone}>
          {t("emoji.cancel")}
        </Button>
        <Button
          type="button"
          size="sm"
          disabled={!ok || save.isPending}
          onClick={() => save.mutate(name)}
        >
          <Check aria-hidden />
          {t("emoji.save")}
        </Button>
      </div>
      {save.isError && <p className="text-destructive text-xs">{errorText(save.error)}</p>}
    </li>
  );
}

/** The roles an emoji's roles may add, and the fixed ones it may hold (GET /emoji/roles). */
function useEmojiRoles() {
  const api = useApi();
  return useQuery({
    queryKey: rolesKey,
    queryFn: ({ signal }) => api.get<Roles>(rolesPath, signal),
  });
}

/**
 * Roles: the role picker over the roles an emoji may add, the roles it holds kept and shown
 * checked even when they can't be added (a role the bot can't see by its ID); none is everyone.
 */
function RolesSheet({ emoji, onClose }: { readonly emoji: Emoji; readonly onClose: () => void }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const id = useId();
  const roles = useEmojiRoles();
  const [value, setValue] = useState<readonly string[]>(emoji.roles);
  const save = useMutation({
    mutationFn: (v: readonly string[]) =>
      api.send<Edited>("PATCH", editPath(emoji.id), { roles: [...v] } satisfies EditEmoji),
    onSuccess: onClose,
    onSettled: () => queryClient.invalidateQueries({ queryKey: listKey }),
  });
  const offered: readonly Role[] = roles.data?.roles ?? [];
  const fixed: readonly Role[] = roles.data?.fixed ?? [];
  // Held roles outside what may be added stay offered, so they show checked and can come back.
  const held = emoji.roles
    .filter((r) => !offered.some((o) => o.id === r))
    .map((r) => fixed.find((f) => f.id === r) ?? { id: r, name: r, color: 0, position: 0 });
  const all = [...offered, ...held];
  const kind = rolesKind(all, roles.status);
  const fits = rolesFit(value, emoji.roles);
  const labelId = `${id}-label`;
  return (
    <Sheet
      open
      onOpenChange={(open) => {
        if (!open) {
          onClose();
        }
      }}
    >
      <SheetContent side="right" className="w-full gap-0 sm:max-w-md">
        <SheetHeader>
          <SheetTitle className="break-all">{t("emoji.rolesOf", { emoji: emoji.name })}</SheetTitle>
          <SheetDescription className="sr-only">{t("emoji.roles")}</SheetDescription>
        </SheetHeader>
        <div className="flex flex-col gap-2 px-4">
          <div className="flex items-baseline justify-between gap-2">
            <span id={labelId} className="font-medium text-sm">
              {t("emoji.roles")}
            </span>
            {value.length === 0 && (
              <span id={`${id}-state`} className="text-muted-foreground text-xs">
                {t("emoji.everyone")}
              </span>
            )}
          </div>
          <ListPicker
            id={id}
            labelId={labelId}
            label={t("emoji.roles")}
            value={value}
            onChange={setValue}
            invalid={!fits}
            describedBy={value.length === 0 ? `${id}-state` : undefined}
            {...kind}
          />
          {save.isError && <Problem error={save.error} />}
        </div>
        <SheetFooter className="flex-row justify-end">
          <Button type="button" variant="ghost" onClick={onClose}>
            {t("emoji.cancel")}
          </Button>
          <Button
            type="button"
            disabled={!fits || save.isPending || roles.isPending}
            onClick={() => save.mutate(value)}
          >
            {t("emoji.save")}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}

/** Delete's dialog, one emoji or the selection. */
function DeleteDialog({
  open,
  title,
  onOpenChange,
  onConfirm,
}: {
  readonly open: boolean;
  readonly title: string;
  readonly onOpenChange: (open: boolean) => void;
  readonly onConfirm: () => void;
}) {
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogTitle className="break-all">{title}</AlertDialogTitle>
        <AlertDialogDescription>{t("emoji.cantUndo")}</AlertDialogDescription>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("emoji.cancel")}</AlertDialogCancel>
          <AlertDialogAction
            className={buttonVariants({ variant: "destructive" })}
            onClick={onConfirm}
          >
            {t("emoji.delete")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** A delete's results: how many went, and each failure with its reason. */
function Results({
  results,
  names,
}: {
  readonly results: DeleteResults;
  readonly names: ReadonlyMap<string, string>;
}) {
  const done = results.results.filter((r) => r.done).length;
  const failed = results.results.filter((r) => !r.done);
  if (failed.length === 0) {
    return (
      <p role="status" className="flex items-center gap-1.5 text-sm">
        <Check aria-hidden className="size-4" />
        {t("emoji.deleted", { count: done.toLocaleString() })}
      </p>
    );
  }
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle>{t("emoji.deleted", { count: done.toLocaleString() })}</AlertTitle>
      <AlertDescription>
        <ul>
          {failed.map((r) => (
            <li key={r.id} className="break-words">
              {t("emoji.failure", { name: names.get(r.id) ?? r.id, message: r.msg })}
            </li>
          ))}
        </ul>
      </AlertDescription>
    </Alert>
  );
}

function Problem({ error }: { readonly error: unknown }) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle className="whitespace-pre-wrap break-words">{errorText(error)}</AlertTitle>
    </Alert>
  );
}
