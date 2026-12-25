import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { useBlocker } from "react-router";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { useSession } from "./session";
import { t } from "./strings";

// Leaving a page with unsaved changes: the settings forms and the pages of one record ask first.
// The router takes one guard at a time, so a page has one for all its forms.

/** What was asked for while there are unsaved changes: another page, or signing out. It is done once
 * there are none, saved or discarded. */
export interface Leaving {
  readonly asked: boolean;
  /** Something is unsaved, or what was asked for is on its way: the page has to stay as it is. */
  readonly held: boolean;
  readonly stay: () => void;
  /** Runs `next`, which may open another page unasked, after a save or a deletion; not when the viewer
   * is leaving for somewhere else. */
  readonly done: (next: () => unknown) => Promise<void>;
  /** Called by the dialog while it is on the page; gives what takes that back. */
  readonly shown: () => () => void;
}

/** Confirms leaving with unsaved changes: in-app navigation and signing out by dialog (LeaveDialog),
 * closing the tab by the browser's own prompt. Without its dialog on the page nothing is held: a redirect
 * rendered in the form's place goes through. */
export function useLeaveGuard(unsaved: boolean): Leaving {
  const { holdSignOut } = useSession();
  const [signOut, setSignOut] = useState<(() => void) | null>(null);
  // Where the blocker last let go: a render from before that still has it blocked, and letting go
  // twice throws.
  const gone = useRef<unknown>(null);
  const open = useRef(false);
  const dialog = useRef(false);
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      unsaved &&
      dialog.current &&
      !open.current &&
      currentLocation.pathname !== nextLocation.pathname,
  );
  // Also while a page asked for is on its way: until then nothing else may lead away.
  const held = unsaved || blocker.state !== "unblocked";
  useEffect(() => {
    if (!held) {
      return;
    }
    const release = holdSignOut((go) => (dialog.current ? setSignOut(() => go) : go()));
    const onUnload = (e: BeforeUnloadEvent) => {
      if (dialog.current) {
        e.preventDefault();
      }
    };
    window.addEventListener("beforeunload", onUnload);
    return () => {
      release();
      window.removeEventListener("beforeunload", onUnload);
    };
  }, [held, holdSignOut]);
  const asked = blocker.state === "blocked" || signOut !== null;
  // As last rendered, for the answer of a save that began before.
  const askedRef = useRef(asked);
  askedRef.current = asked;
  useEffect(() => {
    if (!asked || unsaved) {
      return;
    }
    setSignOut(null);
    signOut?.();
    if (blocker.state === "blocked" && gone.current !== blocker.location) {
      gone.current = blocker.location;
      blocker.proceed();
    }
  }, [asked, unsaved, signOut, blocker]);
  const done = useCallback(async (next: () => unknown) => {
    if (askedRef.current) {
      return;
    }
    open.current = true;
    try {
      await next();
    } finally {
      open.current = false;
    }
  }, []);
  // In the commit: a redirect's effect comes after it.
  const shown = useCallback(() => {
    dialog.current = true;
    return () => {
      dialog.current = false;
    };
  }, []);
  return {
    asked,
    held,
    shown,
    stay: () => {
      setSignOut(null);
      blocker.reset?.();
    },
    done,
  };
}

/** Asks what becomes of the unsaved changes before the page is left. */
export function LeaveDialog({
  leaving,
  saving,
  ready,
  why,
  onSave,
  onDiscard,
  onStayed,
}: {
  readonly leaving: Leaving;
  readonly saving: boolean;
  /** Whether the changes can be saved as they are. */
  readonly ready: boolean;
  /** Why they can't, unless their fields say it. */
  readonly why: string | undefined;
  readonly onSave: () => void;
  readonly onDiscard: () => void;
  /** The dialog is gone; `was` had the focus before it. */
  readonly onStayed: (was: HTMLElement | null) => void;
}) {
  const { shown } = leaving;
  useLayoutEffect(() => shown(), [shown]);
  const was = useRef<HTMLElement | null>(null);
  return (
    <AlertDialog
      open={leaving.asked}
      onOpenChange={(open) => {
        if (!open) {
          leaving.stay();
        }
      }}
    >
      <AlertDialogContent
        {...(why === undefined && { "aria-describedby": undefined })}
        onOpenAutoFocus={() => {
          const at = document.activeElement;
          was.current = at instanceof HTMLElement && at !== document.body ? at : null;
        }}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          onStayed(was.current);
        }}
      >
        <AlertDialogTitle>{t("settings.leaveTitle")}</AlertDialogTitle>
        {why !== undefined && <AlertDialogDescription>{why}</AlertDialogDescription>}
        <AlertDialogFooter>
          <AlertDialogCancel>{t("settings.stay")}</AlertDialogCancel>
          <Button type="button" variant="outline" disabled={saving} onClick={onDiscard}>
            {t("settings.discard")}
          </Button>
          <Button type="button" disabled={saving || !ready} onClick={onSave}>
            {t(saving ? "settings.saving" : "settings.save")}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** A form the guard asks about. */
export interface Unsaved {
  readonly unsaved: boolean;
  /** Whether a save may go. */
  readonly ready: boolean;
  readonly saving: boolean;
  /** The failure of the last save; null without one. */
  readonly refusal: unknown;
  readonly conflict: { readonly gone: boolean } | null;
  readonly send: () => void;
  readonly discard: () => void;
  /** Puts the focus on what was refused, else on a button of the form. */
  readonly giveFocus: () => void;
}

/** What LeaveForms takes. */
export interface Guard {
  readonly leaving: Leaving;
  readonly forms: readonly Unsaved[];
  /** The viewer may not save them (any more). */
  readonly readOnly: boolean;
}

/** The guard of a page's `forms`, shown by its LeaveForms. */
export function useGuard(forms: readonly Unsaved[], readOnly = false): Guard {
  return { leaving: useLeaveGuard(forms.some((f) => f.unsaved)), forms, readOnly };
}

/** LeaveDialog for the forms of useGuard. A refused save keeps the page, with the focus on what was
 * refused. */
export function LeaveForms({ leaving, forms, readOnly }: Guard) {
  const unsaved = forms.filter((f) => f.unsaved);
  const refusal = unsaved.find((f) => f.refusal !== null)?.refusal ?? null;
  const conflict = unsaved.find((f) => f.conflict !== null)?.conflict;
  const changed = conflict
    ? t(conflict.gone ? "form.deleted" : "form.changedElsewhere")
    : undefined;
  // A save asked for while leaving was refused.
  const refused = useRef(false);
  // biome-ignore lint/correctness/useExhaustiveDependencies: once per refusal
  useEffect(() => {
    if (refusal !== null && leaving.asked) {
      refused.current = true;
      leaving.stay();
    }
  }, [refusal]);
  return (
    <LeaveDialog
      leaving={leaving}
      saving={forms.some((f) => f.saving)}
      ready={unsaved.every((f) => f.ready)}
      why={readOnly ? t("settings.readOnly") : changed}
      onSave={() => {
        for (const f of unsaved) {
          f.send();
        }
      }}
      onDiscard={() => {
        for (const f of forms) {
          f.discard();
        }
      }}
      onStayed={(was) => {
        if (refused.current || was?.isConnected !== true) {
          refused.current = false;
          (unsaved.find((f) => f.refusal !== null) ?? unsaved[0])?.giveFocus();
        } else {
          was.focus();
        }
      }}
    />
  );
}
