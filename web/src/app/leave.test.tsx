import { screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { Navigate } from "react-router";
import { expect, it, vi } from "vitest";
import { fakeApi, me, renderApp } from "@/test/app";
import { LeaveForms, useGuard } from "./leave";
import type { Section } from "./sections";

const nothing = () => undefined;

/** A page with something unsaved that can lose its form, the dialog with it, and then be sent away. */
function Page() {
  const [bare, setBare] = useState(false);
  const [away, setAway] = useState(false);
  const guard = useGuard([
    {
      unsaved: true,
      ready: true,
      saving: false,
      refusal: null,
      conflict: null,
      send: nothing,
      discard: nothing,
      giveFocus: nothing,
    },
  ]);
  if (away) {
    return <Navigate to="/audit" replace />;
  }
  return (
    <>
      <button type="button" onClick={() => setBare(true)}>
        Drop form
      </button>
      <button type="button" onClick={() => setAway(true)}>
        Redirect
      </button>
      {!bare && <LeaveForms {...guard} />}
    </>
  );
}

const section: Section = { name: "probe", routes: [{ index: true, element: <Page /> }] };

function open() {
  const logout = vi.fn(() => Promise.resolve());
  const viewer = me({ sections: [{ name: "probe", title: "Probe", cap: "dashboard.use" }] });
  const api = fakeApi({
    me: () => Promise.resolve(viewer),
    get: <T,>() => Promise.resolve({ items: [], next: "", people: {} } as T),
    logout,
  });
  return { ...renderApp(api, { path: "/m/probe", sections: [section] }), logout };
}

const unloadAsks = () => {
  const e = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(e);
  return e.defaultPrevented;
};

it("lets a redirect rendered in place of the form through", async () => {
  const { user, router } = open();
  await user.click(await screen.findByRole("button", { name: "Redirect" }));
  await waitFor(() => expect(router.state.location.pathname).toBe("/audit"));
});

it("holds nothing while its dialog isn't on the page", async () => {
  const { user, logout } = open();
  const drop = await screen.findByRole("button", { name: "Drop form" });
  expect(unloadAsks()).toBe(true);
  await user.click(drop);
  expect(unloadAsks()).toBe(false);
  await user.click(screen.getByRole("button", { name: "Sign out" }));
  await waitFor(() => expect(logout).toHaveBeenCalledOnce());
});
