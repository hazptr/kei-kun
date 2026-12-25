import { useEffect, useRef } from "react";
import type { FieldErrors } from "@/components/field-errors";

/** The refused controls. An embed is refused as a whole: its first input stands for it. */
const wrong = '[aria-invalid="true"]:not(:disabled), [data-refused] input';

/**
 * Keeps the keyboard focus when a save is refused: the form is disabled while it saves, so the browser
 * drops it. It goes to the first refused field, else back to where it was. Gives the form's ref and what
 * to call as a save goes.
 */
export function useRefusedFocus(saving: boolean, errors: FieldErrors) {
  const form = useRef<HTMLFormElement>(null);
  const was = useRef<Element | null>(null);
  // biome-ignore lint/correctness/useExhaustiveDependencies: each refusal sets errors, a fast one before saving shows
  useEffect(() => {
    if (saving || was.current === null) {
      return;
    }
    const at = form.current?.querySelector<HTMLElement>(wrong) ?? was.current;
    was.current = null;
    // Elsewhere on the page, the viewer moved it there meanwhile.
    const now = document.activeElement;
    if (at instanceof HTMLElement && (now === document.body || form.current?.contains(now))) {
      at.focus();
    }
  }, [saving, errors]);
  return {
    form,
    saves: () => {
      was.current = document.activeElement;
    },
  };
}
