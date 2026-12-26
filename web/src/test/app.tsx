import type { QueryClient, QueryKey } from "@tanstack/react-query";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { vi } from "vitest";
import type { Brand, Feature, HealthProblem, Me, ModuleStatus, Status } from "@/api/gen/dashboard";
import type { Person } from "@/api/gen/people";
import type { ErrorBody, FieldError } from "@/api/gen/webapi";
import { App } from "@/app/App";
import { type Api, ApiError } from "@/app/api";
import { createQueryClient } from "@/app/query";
import { appRoutes } from "@/app/routes";
import type { Section } from "@/app/sections";

/** Every staff member's capabilities; an Admin also holds dashboard.setup. */
const staffCaps = ["dashboard.audit", "dashboard.health", "dashboard.use"];

/** The features without a settings group. */
const plain: ReadonlySet<string> = new Set(["autoresp", "botmsg", "sticky"]);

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

/** A page of the viewer's. */
export function sectionOf(
  name: string,
  title = name,
  cap = "dashboard.use",
): Me["sections"][number] {
  return { name, title, cap };
}

/** A staff member with these pages, and `caps` besides those of all staff. */
export function staff(sections: Me["sections"], caps: readonly string[] = []): Me {
  return me({ sections, caps: [...staffCaps, ...caps] });
}

/** The people of the fixtures: two members, and one of the staff. */
export const ana = "1188000000000000472";
export const bo = "1188000000000000999";
export const rowan = "1100000000000000001";

export function person(id: string, name: string, over: Partial<Person> = {}): Person {
  return { id, name, avatar: "", left: false, ...over };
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

/** A promise and the functions that settle it: an answer still on its way. */
export function deferred<T>() {
  let resolve: (v: T) => void = () => undefined;
  let reject: (e: unknown) => void = () => undefined;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

/** Lets answers settle and their renders finish: queries tell their pages on a timer. */
export function settled(): Promise<void> {
  return act(async () => {
    await new Promise((r) => setTimeout(r, 0));
    await new Promise((r) => setTimeout(r, 0));
  });
}

/** Lets `ms` pass, answers and renders included: at once on fake timers. */
export function pass(ms: number): Promise<void> {
  return act(async () => {
    if (vi.isFakeTimers()) {
      await vi.advanceTimersByTimeAsync(ms);
    } else {
      await new Promise((r) => setTimeout(r, ms));
    }
  });
}

/** The rows of the page's table, without its head. */
export function rows(): HTMLElement[] {
  return within(screen.getByRole("table")).getAllByRole("row").slice(1);
}

/** The same, once the table is there. */
export async function foundRows(): Promise<HTMLElement[]> {
  await screen.findByRole("table");
  return rows();
}

/** Reads the shown queries again (those under `queryKey`), as a page does on focus, and renders
 * the answers. */
export async function refetched(queryClient: QueryClient, queryKey: QueryKey = []): Promise<void> {
  await act(() => queryClient.refetchQueries({ queryKey, type: "active" }));
  await settled();
}

/** Whether a control is off. */
export const disabled = (e: HTMLElement) => e.matches(":disabled");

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

/** A 422 that names `fields`, each with its message, as the server sends one. */
export function refusal(...fields: [string, string][]): ApiError {
  const list: FieldError[] = fields.map(([field, message]) => ({ field, code: "x", message }));
  return new ApiError(422, { code: "validation", message: fields[0]?.[1] ?? "", fields: list });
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

export interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** `answers` one after the other, the last one again. */
export function inTurn(...answers: readonly unknown[]): () => unknown {
  let n = 0;
  return () => answers[Math.min(n++, answers.length - 1)];
}

const settle = <T,>(v: unknown): Promise<T> =>
  v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);

const copy = (v: unknown) => (v instanceof Error || v instanceof Promise ? v : structuredClone(v));

/**
 * A fake API for `who`: a read is answered from `gets`, by its path or as a function of it, a change
 * by `answer`. An error refuses, a function among `gets` is asked each time, and what has no
 * answer fails. Both are recorded. `gets` is read at the time: a test may change it, and what was
 * answered before stays as it was.
 */
export function answering(
  who: Me | (() => Me),
  gets: Readonly<Record<string, unknown>> | ((path: string) => unknown),
  answer: (s: Sent) => unknown = () => new Error("unexpected send"),
) {
  const calls: string[] = [];
  const sent: Sent[] = [];
  const api = fakeApi({
    me: () => Promise.resolve(typeof who === "function" ? who() : who),
    get: <T,>(path: string) => {
      calls.push(path);
      const known = typeof gets === "function" ? gets(path) : gets[path];
      const v: unknown = typeof known === "function" ? known() : known;
      return settle<T>(v === undefined ? new Error(`unexpected get ${path}`) : copy(v));
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      const v = answer(s);
      return settle<T>(v === undefined ? new Error(`unexpected ${method} ${path}`) : v);
    },
  });
  return { api, calls, sent };
}

/** A path without its query. */
export const bare = (path: string) => path.split("?")[0] ?? "";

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
  const user = userEvent.setup({
    // Else each key waits for fake time to come by.
    advanceTimers: (ms) => {
      if (vi.isFakeTimers()) {
        vi.advanceTimersByTime(ms);
      }
    },
  });
  const view = render(
    <App api={api} queryClient={queryClient} router={router} sections={sections} />,
  );
  return { ...view, user, router, queryClient };
}
