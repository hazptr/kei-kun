import { type FormEvent, useEffect, useRef } from "react";
import type { RecordForm } from "./form-base";

/** What a save was refused for: the notice of a newer record, or the refused controls. An embed is
 * refused as a whole: its first input stands for it. */
const refused = '[data-conflict], [aria-invalid="true"]:not(:disabled), [data-refused] input';

/**
 * Keeps the keyboard focus when a save is refused: what sends it is disabled meanwhile, so the browser
 * drops it. It goes to what was refused, else back to where it was, else to the last button that works.
 * A focus the viewer moved elsewhere meanwhile stays there. `refusal` is a new value for each refusal.
 * Gives the form's ref and what to call as a save goes.
 */
export function useRefusedFocus<E extends HTMLElement>(saving: boolean, refusal: unknown) {
  const root = useRef<E>(null);
  /** What had the focus as the save went; `answered` once its refusal was seen. */
  const had = useRef<{ readonly el: Element | null; answered: boolean }>(null);
  const given = useRef<HTMLElement | null>(null);
  const give = () => {
    const now = document.activeElement;
    const el = had.current?.el;
    const lost = now === null || now === document.body || now.matches(":disabled");
    if (root.current === null || !(lost || now === el || now === given.current)) {
      given.current = null;
      return;
    }
    const buttons = root.current.querySelectorAll<HTMLElement>("button:not(:disabled)");
    given.current =
      root.current.querySelector<HTMLElement>(refused) ??
      (el instanceof HTMLElement && root.current.contains(el) && !el.matches(":disabled")
        ? el
        : (buttons[buttons.length - 1] ?? null));
    given.current?.focus();
  };
  // biome-ignore lint/correctness/useExhaustiveDependencies: each refusal is a new value, a fast one before saving shows
  useEffect(() => {
    if (!saving && had.current?.answered === false) {
      had.current.answered = true;
      give();
    }
  }, [saving, refusal]);
  // Until the viewer goes on elsewhere, the record read again may take away what was given the focus:
  // Save, of one that is gone, or the notice, once reloaded.
  useEffect(() => {
    const el = given.current;
    if (saving || el === null) {
      return;
    }
    if (!el.isConnected || el.matches(":disabled")) {
      give();
    } else if (!el.contains(document.activeElement)) {
      given.current = null;
    }
  });
  return {
    root,
    saves: () => {
      given.current = null;
      had.current = { el: document.activeElement, answered: false };
    },
  };
}

/** A record form's own part of its <form>: Save sends it once it is `ready`, and a refusal keeps the
 * focus. */
export function useSubmit<T, D>(form: RecordForm<T, D>, ready: boolean) {
  const focus = useRefusedFocus<HTMLFormElement>(form.saving, form.errors);
  return {
    ref: focus.root,
    onSubmit: (e: FormEvent) => {
      e.preventDefault();
      if (ready) {
        focus.saves();
        form.submit();
      }
    },
  };
}
