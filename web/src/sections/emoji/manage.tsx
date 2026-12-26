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
import { type KeyboardEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import type {
  DeleteEmoji,
  DeleteResults,
  EditEmoji,
  Edited,
  Emoji,
  List,
  Role,
  Roles,
} from "@/api/gen/emoji";
import { MaxName } from "@/api/gen/emoji";
import { useApi } from "@/app/api";
import { useInstall, useRecordForm, useReread } from "@/app/form-base";
import { pollEvery, slowPollMs } from "@/app/query";
import { useRefusedFocus } from "@/app/refused-focus";
import { errorText } from "@/app/states";
import { t } from "@/app/strings";
import { ConfirmDialog } from "@/components/confirm";
import { ConflictNotice, Problem } from "@/components/form";
import { ListPicker, listStatus, rolesKind } from "@/components/picker";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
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
  inOrder,
  listKey,
  maxDelete,
  openImageUrl,
  rolesFit,
  rolesKey,
  rolesPath,
  type Sort,
  type UsedEmoji,
  validName,
} from "./model";
import { Uses, usesId } from "./uses";

// The server's emoji for holders of emoji.manage: each tile a menu (Rename in place, Roles in a
// sheet, Open image, Delete after a dialog); Select turns the grid into checkboxes with a bar
// that deletes up to 25 at once. Every write, done or refused, reloads the list.

type Dialog =
  | { readonly kind: "delete"; readonly emoji: Emoji }
  | { readonly kind: "deleteMany" }
  | { readonly kind: "roles"; readonly emoji: Emoji };

/** The grid of a viewer who may manage: tiles with their menu, Select and its bar. */
export function ManagedGrid({
  emoji,
  sort,
  sortPicker,
}: {
  readonly emoji: readonly UsedEmoji[];
  readonly sort: Sort;
  /** The control of the order, beside Select. */
  readonly sortPicker: ReactNode;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const reload = () => queryClient.invalidateQueries({ queryKey: listKey });
  const [selecting, setSelecting] = useState(false);
  const [selected, setSelected] = useState<readonly string[]>([]);
  const [renaming, setRenaming] = useState<UsedEmoji | undefined>();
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
  // An emoji deleted while it is renamed keeps its tile until Cancel.
  const lost = renaming !== undefined && !names.has(renaming.id);
  // While emoji are picked or one is renamed, new uses don't move the tiles; another sort does.
  const [held, setHeld] = useState<{ readonly sort: Sort; readonly ids: readonly string[] }>();
  const hold = selecting || renaming !== undefined;
  if (hold ? held?.sort !== sort : held !== undefined) {
    setHeld(hold ? { sort, ids: emoji.map((e) => e.id) } : undefined);
  }
  const shown = inOrder(lost ? [...emoji, renaming] : emoji, held?.ids ?? []);
  const toggle = (id: string, on: boolean) =>
    setSelected((s) => (on ? [...s, id] : s.filter((v) => v !== id)));
  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center justify-between gap-3">
        {sortPicker}
        {manageable && !selecting && (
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
        )}
      </div>
      {remove.isError && <Problem error={remove.error} />}
      {remove.isSuccess && <Results results={remove.data} names={names} />}
      <ul className="grid grid-cols-[repeat(auto-fill,minmax(5.5rem,1fr))] gap-2">
        {shown.map((e) =>
          selecting ? (
            <SelectTile
              key={e.id}
              emoji={e}
              checked={selected.includes(e.id)}
              full={selected.length >= maxDelete}
              onChange={(on) => toggle(e.id, on)}
            />
          ) : renaming?.id === e.id ? (
            <RenameTile key={e.id} emoji={e} gone={lost} onDone={() => setRenaming(undefined)} />
          ) : (
            <MenuTile
              key={e.id}
              emoji={e}
              onRename={() => setRenaming(e)}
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
      <ConfirmDialog
        open={dialog?.kind === "delete" || dialog?.kind === "deleteMany"}
        title={
          dialog?.kind === "delete"
            ? t("emoji.deleteOne", { name: dialog.emoji.name })
            : t("emoji.deleteMany", { count: selected.length.toLocaleString() })
        }
        text={t("emoji.cantUndo")}
        confirm={t("emoji.delete")}
        destructive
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
        <RolesSheet
          key={dialog.emoji.id}
          emoji={emoji.find((e) => e.id === dialog.emoji.id) ?? dialog.emoji}
          gone={!names.has(dialog.emoji.id)}
          onClose={() => setDialog(undefined)}
        />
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
  readonly emoji: UsedEmoji;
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
          aria-describedby={usesId(emoji)}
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

/** A tile's image, name, uses and badges: unavailable, an integration's, restricted to roles. */
function TileBody({ emoji }: { readonly emoji: UsedEmoji }) {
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
      <Uses emoji={emoji} />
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
  readonly emoji: UsedEmoji;
  readonly checked: boolean;
  readonly full: boolean;
  readonly onChange: (on: boolean) => void;
}) {
  const id = useId();
  return (
    <li className={cn(tileClass(emoji), "relative", checked && "border-primary bg-accent")}>
      <Checkbox
        id={id}
        className="absolute top-1.5 left-1.5 pointer-coarse:my-0"
        aria-label={t("emoji.selectOf", { emoji: emoji.name })}
        aria-describedby={usesId(emoji)}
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

/** Sends a change of an emoji: done or refused, the list is read again. */
function useEditEmoji(id: string) {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  return async (body: EditEmoji): Promise<Emoji> => {
    try {
      const { emoji } = await api.send<Edited>("PATCH", editPath(id), body);
      await install<List>(
        listKey,
        (l) => l && { ...l, emoji: l.emoji.map((e) => (e.id === id ? emoji : e)) },
      );
      return emoji;
    } finally {
      void queryClient.invalidateQueries({ queryKey: listKey });
    }
  };
}

/** Reads the list again for the emoji `id` as it is now. */
function useRereadEmoji(id: string) {
  return useReread<List, Emoji>(listKey, (l) => l.emoji.find((e) => e.id === id));
}

interface EditProps {
  readonly emoji: Emoji;
  /** Deleted meanwhile. */
  readonly gone: boolean;
}

const nameOf = (e: Emoji) => ({ name: e.name });
const sameName = (a: Emoji, b: Emoji) => a.name === b.name;

/** Rename in place: the name to edit; Enter saves, Escape cancels. */
function RenameTile({ emoji, gone, onDone }: EditProps & { readonly onDone: () => void }) {
  const input = useRef<HTMLInputElement>(null);
  const send = useEditEmoji(emoji.id);
  const form = useRecordForm<Emoji, { readonly name: string }>({
    current: emoji,
    same: sameName,
    gone,
    reread: useRereadEmoji(emoji.id),
    fields: nameOf,
    save: ({ name }, base) => send({ name, baseName: base.name }),
    onSaved: onDone,
  });
  const { name } = form.value;
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, []);
  const ok = validName(name);
  const ready = ok && form.ready;
  const focus = useRefusedFocus<HTMLLIElement>(form.saving, form.errors);
  const key = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Escape") {
      e.preventDefault();
      onDone();
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (ready) {
        focus.send(form.submit);
      }
    }
  };
  return (
    <li
      ref={focus.root}
      className={cn(
        "flex min-w-0 flex-col gap-1.5 rounded-lg border border-primary p-2",
        form.conflict === null ? "col-span-2" : "col-span-3",
      )}
    >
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
          disabled={form.saving}
          onChange={(e) => form.change({ name: e.target.value })}
          onKeyDown={key}
        />
      </div>
      <div className="flex justify-end gap-1">
        <Button type="button" variant="ghost" size="sm" onClick={onDone}>
          {t("emoji.cancel")}
        </Button>
        <Button type="button" size="sm" disabled={!ready} onClick={() => focus.send(form.submit)}>
          <Check aria-hidden />
          {t("emoji.save")}
        </Button>
      </div>
      <ConflictNotice
        conflict={form.conflict}
        detail={(now) => <span className="break-all font-mono">{now.name}</span>}
        onReload={form.reload}
      />
      {form.problem !== null && (
        <p className="text-destructive text-xs">{errorText(form.problem)}</p>
      )}
    </li>
  );
}

/** The roles an emoji's roles may add, and the fixed ones it may hold (GET /emoji/roles). */
function useEmojiRoles() {
  const api = useApi();
  return useQuery({
    queryKey: rolesKey,
    queryFn: ({ signal }) => api.get<Roles>(rolesPath, signal),
    refetchInterval: pollEvery(slowPollMs),
  });
}

const rolesOf = (e: Emoji) => ({ roles: e.roles });
/** Whether two versions of an emoji have the same roles, order aside. */
const sameRoles = (a: Emoji, b: Emoji) =>
  a.roles.length === b.roles.length && a.roles.every((r) => b.roles.includes(r));

/**
 * Roles: the role picker over the roles an emoji may add, the roles it holds kept and shown
 * checked even when they can't be added (a role the bot can't see by its ID); none is everyone.
 */
function RolesSheet({ emoji, gone, onClose }: EditProps & { readonly onClose: () => void }) {
  const id = useId();
  const roles = useEmojiRoles();
  const send = useEditEmoji(emoji.id);
  const form = useRecordForm<Emoji, { readonly roles: readonly string[] }>({
    current: emoji,
    same: sameRoles,
    gone,
    reread: useRereadEmoji(emoji.id),
    fields: rolesOf,
    save: (v, base) => send({ roles: [...v.roles], baseRoles: base.roles }),
    onSaved: onClose,
  });
  const value = form.value.roles;
  const offered: readonly Role[] = roles.data?.roles ?? [];
  const fixed: readonly Role[] = roles.data?.fixed ?? [];
  // Held roles outside what may be added stay offered, so they show checked and can come back.
  const held = form.base.roles
    .filter((r) => !offered.some((o) => o.id === r))
    .map((r) => fixed.find((f) => f.id === r) ?? { id: r, name: r, color: 0, position: 0 });
  const all = [...offered, ...held];
  const kind = rolesKind(all, listStatus(roles));
  const fits = rolesFit(value, form.base.roles);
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
            onChange={(v) => form.change({ roles: v })}
            invalid={!fits}
            describedBy={value.length === 0 ? `${id}-state` : undefined}
            {...kind}
          />
          <ConflictNotice conflict={form.conflict} onReload={form.reload} />
          {form.problem !== null && <Problem error={form.problem} />}
        </div>
        <SheetFooter className="flex-row justify-end">
          <Button type="button" variant="ghost" onClick={onClose}>
            {t("emoji.cancel")}
          </Button>
          <Button
            type="button"
            disabled={!fits || !form.ready || roles.isPending}
            onClick={form.submit}
          >
            {t("emoji.save")}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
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
