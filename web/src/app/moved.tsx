import { useEffect, useRef } from "react";
import { Navigate, useLocation, useNavigate } from "react-router";
import { useUnsaved } from "./session";

/** An address that moved: opens `to` with the query and, unless `to` has its own, the hash the old
 * one was followed with. */
export function Moved({ to }: { readonly to: string }) {
  const { search, hash } = useLocation();
  const [pathname = "", at] = to.split("#");
  return <Navigate to={{ pathname, search, hash: at === undefined ? hash : `#${at}` }} replace />;
}

/** Opens `to`, the page of the setting the address names, when that is another page than this one,
 * which stays until then: a form with unsaved changes asks before it is left. When the setting went
 * there while this page was open (a restart), it is left only once nothing is unsaved. undefined:
 * this one. */
export function useElsewhere(to: string | undefined) {
  const { key, pathname, hash } = useLocation();
  const navigate = useNavigate();
  const elsewhere = hash === "" || to === `${pathname}${hash}` ? undefined : to;
  const unsaved = useUnsaved(elsewhere !== undefined);
  // The last address this page was right for.
  const right = useRef("");
  useEffect(() => {
    if (elsewhere === undefined) {
      right.current = key;
    } else if (!unsaved || right.current !== key) {
      void navigate(elsewhere, { replace: true });
    }
  }, [elsewhere, unsaved, key, navigate]);
}
