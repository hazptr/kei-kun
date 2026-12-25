import { useEffect } from "react";
import { useLocation } from "react-router";

/** The frame around what a link landed on, for the row around its name (data-setting-name). */
export const landingFrame =
  "relative before:pointer-events-none before:absolute before:inset-x-2 before:-inset-y-2 before:rounded-lg has-[[data-setting-name]:focus]:before:border-2 has-[[data-setting-name]:focus]:before:border-ring";

/** Brings the row the address names (/m/levels/settings#announce_channel) into view and gives its name,
 * the element `nameId` answers for the hash, the focus, and with that its frame, once per visit: focus in
 * its field would open a phone's keyboard. Until the reader does something, it stays in view as cards over
 * it come in. */
export function useLanding(nameId: (hash: string) => string, ready = true) {
  const { hash, key: visit } = useLocation();
  // biome-ignore lint/correctness/useExhaustiveDependencies: following the same link again is a new visit, a change of the page isn't
  useEffect(() => {
    const name = ready ? document.getElementById(nameId(hash.slice(1))) : null;
    if (name === null) {
      return;
    }
    const show = () => name.scrollIntoView?.({ block: "center" });
    name.tabIndex = -1;
    name.focus({ preventScroll: true });
    show();
    const page = new ResizeObserver(show);
    page.observe(document.body);
    const done = new AbortController();
    const stop = () => {
      page.disconnect();
      done.abort();
    };
    for (const act of ["wheel", "touchstart", "pointerdown", "keydown"]) {
      window.addEventListener(act, stop, { passive: true, signal: done.signal });
    }
    name.addEventListener(
      "blur",
      () => {
        name.removeAttribute("tabindex");
        stop();
      },
      { once: true },
    );
    return stop;
  }, [hash, visit, ready]);
}
