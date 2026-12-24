import { useEffect } from "react";
import { Navigate, useLocation, useNavigate } from "react-router";

/** An address that moved: opens `to` with the query and, unless `to` has its own, the hash the old
 * one was followed with. */
export function Moved({ to }: { readonly to: string }) {
  const { search, hash } = useLocation();
  const [pathname = "", at] = to.split("#");
  return <Navigate to={{ pathname, search, hash: at === undefined ? hash : `#${at}` }} replace />;
}

/** Opens `to`, the page of the setting the address names, when that is another page than this one,
 * which stays until then: a form with unsaved changes asks before it is left. undefined: this one. */
export function useElsewhere(to: string | undefined) {
  const { pathname, hash } = useLocation();
  const navigate = useNavigate();
  const elsewhere = hash === "" || to === `${pathname}${hash}` ? undefined : to;
  useEffect(() => {
    if (elsewhere !== undefined) {
      void navigate(elsewhere, { replace: true });
    }
  }, [elsewhere, navigate]);
}
