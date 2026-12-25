import { type RefObject, useCallback, useEffect, useRef } from "react";

/** What opened a dialog: what has the focus, or the button of the menu it was chosen in. */
function openerOf(at: Element | null): HTMLElement | null {
  const menu = at?.closest("[role=menu]")?.getAttribute("aria-labelledby");
  const el = menu != null ? document.getElementById(menu) : at;
  return el instanceof HTMLElement && el !== document.body ? el : null;
}

/** Gives the page's title the focus, without a place in the Tab order. */
function focusTitle(title: HTMLElement) {
  title.tabIndex = -1;
  title.style.outline = "none";
  title.focus({ preventScroll: true });
  title.addEventListener(
    "blur",
    () => {
      title.removeAttribute("tabindex");
      title.style.removeProperty("outline");
    },
    { once: true },
  );
}

/**
 * Where the focus goes when a dialog without a Radix trigger closes: to what opened it. While that is
 * disabled, or once it is gone with what the dialog did, to the page's title. The dialog's caller may
 * change the page after it closed, so it is looked at again until the next key or press.
 * `from` is the button it opens for when that lost the focus before: one disabled while the request
 * ran that opened it. Gives the handlers of the dialog's content.
 */
export function useFocusBack(from?: RefObject<HTMLElement | null>) {
  const opener = useRef<HTMLElement | null>(null);
  const closed = useRef<AbortController | null>(null);
  const settle = useCallback(() => {
    const el = opener.current;
    if (el === null || closed.current === null || closed.current.signal.aborted) {
      return;
    }
    const at = document.activeElement;
    const title = document.querySelector<HTMLElement>("main h1");
    if (at !== null && at !== document.body && at !== el && at !== title) {
      return;
    }
    if (el.isConnected && !el.matches(":disabled")) {
      el.focus({ preventScroll: true });
    } else if (title !== null && at !== title) {
      focusTitle(title);
    }
  }, []);
  useEffect(settle);
  // The page may go with the dialog: then the next one's title.
  useEffect(() => settle, [settle]);
  return {
    onOpenAutoFocus: () => {
      closed.current?.abort();
      closed.current = null;
      opener.current = openerOf(document.activeElement) ?? from?.current ?? null;
    },
    onCloseAutoFocus: (e: Event) => {
      e.preventDefault();
      const done = new AbortController();
      closed.current = done;
      for (const act of ["keydown", "pointerdown"]) {
        document.addEventListener(act, () => done.abort(), { capture: true, signal: done.signal });
      }
      settle();
    },
  };
}
