import { createContext, useContext } from "react";
import {
  ActiveHeader,
  type Brand,
  CSRFHeader,
  type Me,
  PathBrand,
  PathLogout,
  PathMe,
  PathSetup,
  PathStatus,
  type Setup,
  type Status,
} from "@/api/gen/dashboard";
import {
  CodeCSRF,
  CodeDiscordUnavailable,
  CodeInternal,
  CodeRevoked,
  CodeUnauthenticated,
  type ErrorBody,
  type FieldError,
} from "@/api/gen/webapi";
import { countInput } from "./activity";

/** The client's own codes, for failures that never reached the server's envelope. */
export const CodeNetwork = "network";
export const CodeBadResponse = "bad_response";

/**
 * A failed API call. From the server's envelope it carries the code and the server's message;
 * a failure without one (network, a response that isn't the envelope) carries only a code and the
 * status, and errorText words it.
 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly fields: readonly FieldError[];
  readonly requestId: string | undefined;
  /** What the section sent with the refusal (a settings conflict: the group as it is now). */
  readonly data: unknown;
  /** Seconds to wait from a rate-limited response's Retry-After; undefined without one. */
  readonly retryAfter: number | undefined;

  constructor(status: number, body: ErrorBody, retryAfter?: number) {
    super(body.message);
    this.name = "ApiError";
    this.status = status;
    this.code = body.code;
    this.fields = body.fields;
    this.requestId = body.requestId;
    this.data = body.data;
    this.retryAfter = retryAfter;
  }

  /** The session is gone (signed out, expired or revoked): the sign-in screen takes over. */
  get signedOut(): boolean {
    return this.status === 401;
  }

  /** The access check couldn't reach Discord; the session is kept. */
  get discordUnavailable(): boolean {
    return this.code === CodeDiscordUnavailable;
  }

  get revoked(): boolean {
    return this.code === CodeRevoked;
  }
}

type Method = "POST" | "PUT" | "PATCH" | "DELETE";

/** The API as components see it; tests pass a fake through ApiContext. */
export interface Api {
  me(signal?: AbortSignal): Promise<Me>;
  status(signal?: AbortSignal): Promise<Status>;
  /** The public setup state: whether the bot is in the server, and the link that adds it. */
  setup(signal?: AbortSignal): Promise<Setup>;
  /** The public brand: the bot's name and avatar. */
  brand(signal?: AbortSignal): Promise<Brand>;
  logout(): Promise<void>;
  /** A section's GET under /api/m/<section>/. */
  get<T>(path: string, signal?: AbortSignal): Promise<T>;
  /**
   * Any other method; the CSRF header is always sent. A FormData body goes as multipart, as the
   * browser encodes it; any other body as JSON.
   */
  send<T>(method: Method, path: string, body?: unknown, signal?: AbortSignal): Promise<T>;
}

type FetchFn = (input: string, init: RequestInit) => Promise<Response>;

function clientError(code: string, status = 0): ApiError {
  return new ApiError(status, { code, message: "", fields: [] });
}

/**
 * The only place the dashboard calls fetch. It keeps the CSRF token from the last /api/me, sends it
 * on every unsafe call, and turns failures into ApiError. An unsafe call refused with `csrf` (the
 * session's token changed under it) fetches /api/me once and is sent again; any 401 drops the
 * token.
 *
 * A signed-in call says when the person used the page (`inputs` counts that) since the last one that
 * got through saying so: polling alone lets the session end idle.
 */
export function createApi(
  fetchFn: FetchFn = (input, init) => fetch(input, init),
  inputs: () => number = countInput(),
): Api {
  let csrfToken = "";
  let reported = 0;

  async function call<T>(method: string, path: string, body: unknown, signal?: AbortSignal) {
    const headers: Record<string, string> = { Accept: "application/json" };
    const form = body instanceof FormData;
    if (method !== "GET" && method !== "HEAD") {
      if (!form) {
        headers["Content-Type"] = "application/json";
      }
      headers[CSRFHeader] = csrfToken;
    }
    // The public routes have no session to keep.
    const input = path === PathBrand || path === PathSetup ? 0 : inputs();
    if (input > reported) {
      headers[ActiveHeader] = "1";
    }
    const init: RequestInit = { method, headers, credentials: "same-origin" };
    if (form) {
      init.body = body;
    } else if (body !== undefined) {
      init.body = JSON.stringify(body);
    }
    if (signal !== undefined) {
      init.signal = signal;
    }
    let res: Response;
    try {
      res = await fetchFn(path, init);
    } catch (err) {
      if (signal?.aborted === true) {
        throw err;
      }
      throw clientError(CodeNetwork);
    }
    const data = await readJson(res);
    if (res.ok) {
      reported = Math.max(reported, input);
      return data as T;
    }
    const err = new ApiError(
      res.status,
      envelopeBody(data) ?? fallbackBody(res.status),
      retryAfterSeconds(res.headers.get("Retry-After")),
    );
    if (err.signedOut) {
      csrfToken = "";
    }
    throw err;
  }

  async function me(signal?: AbortSignal): Promise<Me> {
    const m = await call<Me>("GET", PathMe, undefined, signal);
    csrfToken = m.csrfToken;
    // Vite's dev server serves the app itself: the bot's build is another one.
    return import.meta.env.MODE === "development" ? { ...m, app: "" } : m;
  }

  async function send<T>(method: Method, path: string, body?: unknown, signal?: AbortSignal) {
    try {
      return await call<T>(method, path, body, signal);
    } catch (err) {
      if (!(err instanceof ApiError && err.status === 403 && err.code === CodeCSRF)) {
        throw err;
      }
    }
    await me(signal);
    return call<T>(method, path, body, signal);
  }

  return {
    me,
    status: (signal) => call<Status>("GET", PathStatus, undefined, signal),
    setup: (signal) => call<Setup>("GET", PathSetup, undefined, signal),
    brand: (signal) => call<Brand>("GET", PathBrand, undefined, signal),
    async logout() {
      await send<unknown>("POST", PathLogout);
      csrfToken = "";
    },
    get: (path, signal) => call("GET", path, undefined, signal),
    send,
  };
}

async function readJson(res: Response): Promise<unknown> {
  const text = await res.text();
  if (text === "") {
    return undefined;
  }
  try {
    return JSON.parse(text);
  } catch {
    if (res.ok) {
      throw clientError(CodeBadResponse, res.status);
    }
    return undefined;
  }
}

function envelopeBody(data: unknown): ErrorBody | undefined {
  if (typeof data !== "object" || data === null || !("error" in data)) {
    return undefined;
  }
  const e = data.error;
  if (typeof e !== "object" || e === null) {
    return undefined;
  }
  const code = "code" in e && typeof e.code === "string" ? e.code : undefined;
  const message = "message" in e && typeof e.message === "string" ? e.message : undefined;
  if (code === undefined || message === undefined) {
    return undefined;
  }
  const fields = "fields" in e && Array.isArray(e.fields) ? (e.fields as FieldError[]) : [];
  const body: ErrorBody = { code, message, fields };
  if ("requestId" in e && typeof e.requestId === "string") {
    body.requestId = e.requestId;
  }
  if ("data" in e && e.data !== undefined) {
    body.data = e.data;
  }
  return body;
}

// Retry-After in seconds (the dashboard never sends a date); undefined when absent or not digits.
function retryAfterSeconds(v: string | null): number | undefined {
  return v !== null && /^\d{1,6}$/.test(v) ? Number(v) : undefined;
}

// A failure without the envelope (a proxy's error page, a 502): the status decides the code.
function fallbackBody(status: number): ErrorBody {
  const code =
    status === 401 ? CodeUnauthenticated : status >= 500 ? CodeInternal : CodeBadResponse;
  return { code, message: "", fields: [] };
}

export const ApiContext = createContext<Api | null>(null);

/** The API client from ApiContext. */
export function useApi(): Api {
  const api = useContext(ApiContext);
  if (api === null) {
    throw new Error("useApi outside ApiContext");
  }
  return api;
}
