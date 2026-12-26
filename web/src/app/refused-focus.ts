import { type FormEvent, useEffect, useLayoutEffect, useRef } from "react";
import type { RecordForm } from "./form-base";

/** What a save was refused for: the notice of a newer record, or the refused controls. An embed is
 * refused as a whole: its first input stands for it. */
const refused = '[data-conflict], [aria-invalid="true"]:not(:disabled), [data-refused] input';

/**
 * Keeps the keyboard focus when a save is refused: what sends it is disabled meanwhile, so the browser
 * drops it. It goes to what was refused, else back to where it was, else to the last button that works.
 * A focus the viewer moved elsewhere meanwhile stays there. `refusal` is a new value for each refusal.
 * Gives the form's ref and `send`, which runs what sends the save, unless one is under way: a second
 * click may come before the first one's render turns the button off.
 */
export function useRefusedFocus<E extends HTMLElement>(saving: boolean, refusal: unknown) {
  const root = useRef<E>(null);
  /** What had the focus as the save went; `answered` once its refusal was seen. */
  const had = useRef<{ readonly el: Element | null; answered: boolean }>(null);
  const given = useRef<HTMLElement | null>(null);
  const sending = useRef(false);
  // Any render after it was sent has `saving` set, until the answer. In the commit: a later effect of a
  // render before the click would let a second one through.
  useLayoutEffect(() => {
    if (!saving) {
      sending.current = false;
    }
  });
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
    /** Gives the focus once more: a dialog over the form had it. */
    give,
    send: (save: () => void) => {
      if (sending.current) {
        return;
      }
      sending.current = true;
      given.current = null;
      had.current = { el: document.activeElement, answered: false };
      save();
    },
  };
}

/** Sends a record form: `send`, and the form's own part of its <form>, whose Save does the same. It goes
 * once the form is `ready` and `ask` runs what it is given, once until the answer, and a refusal keeps the
 * focus. */
export function useSubmit<T, D>(
  form: RecordForm<T, D>,
  ready: boolean,
  ask: (go: () => void) => void = (go) => go(),
) {
  const { root, give, send: once } = useRefusedFocus<HTMLFormElement>(form.saving, form.errors);
  const send = () => {
    if (ready) {
      ask(() => once(form.submit));
    }
  };
  return {
    send,
    giveFocus: give,
    element: {
      ref: root,
      onSubmit: (e: FormEvent) => {
        e.preventDefault();
        send();
      },
    },
  };
}
