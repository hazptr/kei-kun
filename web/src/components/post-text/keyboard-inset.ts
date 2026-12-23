import { useEffect, useState } from "react";

/** How much of the window's bottom a phone's keyboard covers while `on`: a browser lays the keyboard
 * over what is fixed there. */
export function useKeyboardInset(on: boolean): number {
  const [inset, setInset] = useState(0);
  useEffect(() => {
    const view = window.visualViewport;
    if (!on || view === null || view === undefined) {
      return;
    }
    const read = () =>
      setInset(Math.max(0, Math.round(window.innerHeight - view.height - view.offsetTop)));
    read();
    view.addEventListener("resize", read);
    view.addEventListener("scroll", read);
    return () => {
      view.removeEventListener("resize", read);
      view.removeEventListener("scroll", read);
      setInset(0);
    };
  }, [on]);
  return inset;
}
