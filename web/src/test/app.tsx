import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { act, render } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import type { Brand, Feature, HealthProblem, Me, ModuleStatus, Status } from "@/api/gen/dashboard";
import type { ErrorBody } from "@/api/gen/webapi";
import { App } from "@/app/App";
import { type Api, ApiError } from "@/app/api";
import { createQueryClient } from "@/app/query";
import { appRoutes } from "@/app/routes";
import type { Section } from "@/app/sections";

/** Every staff member's capabilities; an Admin also holds dashboard.setup. */
const staffCaps = ["dashboard.audit", "dashboard.health", "dashboard.use"];

/** The features without a settings group. */
const plain: ReadonlySet<string> = new Set(["autoresp", "sticky"]);

/** A feature that is On, with a settings group of its name unless it has none. */
export function feature(over: Partial<Feature> & { readonly name: string }): Feature {
  return {
    title: over.name,
    mode: "on",
    group: plain.has(over.name) ? "" : over.name,
    search: "",
    ...over,
  };
}

/** Who is signed in; a feature for each section given, On. */
export function me(over: Partial<Me> = {}, user: Partial<Me["user"]> = {}): Me {
  return {
    user: { id: "100", name: "Rowan", avatar: "", admin: false, ...user },
    caps: user.admin === true ? [...staffCaps, "dashboard.setup"] : staffCaps,
    csrfToken: "tok",
    sections: [],
    features: (over.sections ?? []).map(({ name, title }) => feature({ name, title })),
    app: "build-1",
    ...over,
  };
}

export function status(over: Partial<Status> = {}): Status {
  return {
    version: "v1.2.3",
    startedAt: "2026-12-09T12:31:00Z",
    gateway: { state: "Ready", latencyMs: 42 },
    modules: [],
    ...over,
  };
}

export function brand(over: Partial<Brand> = {}): Brand {
  return {
    known: true,
    id: "1215000000012582914",
    name: "Helper",
    avatar: "abc123",
    discriminator: "0",
    privacy: false,
    ...over,
  };
}

export const host = {
  handled: 0,
  errors: 0,
  panics: 0,
  queued: 0,
  queuedBytes: 0,
  dropped: 0,
  droppedProtected: 0,
  discarded: 0,
  jobRestarts: 0,
};

/** A row of the health report: a core service that is OK. */
export function moduleRow(over: Partial<ModuleStatus> & { readonly module: string }): ModuleStatus {
  return {
    label: over.module,
    mode: "",
    group: "",
    state: "ok",
    problems: [],
    silent: [],
    groups: [],
    queues: [],
    host,
    ...over,
  };
}

/** A problem without a subject, a retry or a fix. */
export function problem(over: Partial<HealthProblem> = {}): HealthProblem {
  return {
    state: "degraded",
    subject: null,
    text: "Slow",
    retry: null,
    fix: null,
    part: "",
    ...over,
  };
}

/** A promise and the function that settles it: an answer still on its way. */
export function deferred<T>() {
  let resolve: (v: T) => void = () => undefined;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

/** Lets answers settle and their renders finish: queries tell their pages on a timer. */
export function settled(): Promise<void> {
  return act(async () => {
    await new Promise((r) => setTimeout(r, 0));
    await new Promise((r) => setTimeout(r, 0));
  });
}

/** Reads the shown queries again (those under `queryKey`), as a page does on focus, and renders
 * the answers. */
export async function refetched(queryClient: QueryClient, queryKey: QueryKey = []): Promise<void> {
  await act(() => queryClient.refetchQueries({ queryKey, type: "active" }));
  await settled();
}

/** What a browser does with the focus of a control that is disabled, and jsdom doesn't. */
export function dropFocus(): void {
  act(() => {
    if (document.activeElement?.matches(":disabled")) {
      (document.activeElement as HTMLElement).blur();
    }
  });
}

export function apiError(status: number, code: string, message = code): ApiError {
  const body: ErrorBody = { code, message, fields: [] };
  return new ApiError(status, body);
}

/**
 * A fake API: every call answers what `over` gives, else a signed-in member, an empty status, the
 * bot in the server and its brand.
 */
export function fakeApi(over: Partial<Api> = {}): Api {
  return {
    me: () => Promise.resolve(me()),
    status: () => Promise.resolve(status()),
    setup: () => Promise.resolve({ known: true, bound: true, publicBot: false, inServer: true }),
    brand: () => Promise.resolve(brand()),
    logout: () => Promise.resolve(),
    get: () => Promise.reject(new Error("unexpected get")),
    send: () => Promise.reject(new Error("unexpected send")),
    ...over,
  };
}

interface RenderOpts {
  readonly path?: string;
  readonly sections?: readonly Section[];
  /** The app's retry policy; default off. */
  readonly retry?: boolean;
}

/** Renders the whole app at `path` with a fake API, a memory router and (by default) no retries. */
export function renderApp(api: Api, { path = "/", sections = [], retry = false }: RenderOpts = {}) {
  const router = createMemoryRouter(appRoutes(sections), { initialEntries: [path] });
  const queryClient = createQueryClient({ retry });
  const user = userEvent.setup();
  const view = render(
    <App api={api} queryClient={queryClient} router={router} sections={sections} />,
  );
  return { ...view, user, router, queryClient };
}
