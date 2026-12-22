import { describe, expect, it, vi } from "vitest";
import { countInput } from "./activity";
import { ApiError, CodeBadResponse, CodeNetwork, createApi } from "./api";

interface Call {
  readonly url: string;
  readonly init: RequestInit;
}

/** A fetch that records each call and answers with the next response. */
function fakeFetch(...responses: Response[]) {
  const calls: Call[] = [];
  const fn = (url: string, init: RequestInit) => {
    calls.push({ url, init });
    const res = responses.shift();
    return res === undefined ? Promise.reject(new TypeError("offline")) : Promise.resolve(res);
  };
  return { calls, fn };
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const meBody = {
  user: { id: "1", name: "a", avatar: "", admin: false },
  csrfToken: "tok-1",
  sections: [],
};

function headers(call: Call | undefined): Record<string, string> {
  return (call?.init.headers ?? {}) as Record<string, string>;
}

async function failure(p: Promise<unknown>): Promise<ApiError> {
  try {
    await p;
  } catch (err) {
    if (err instanceof ApiError) {
      return err;
    }
    throw err;
  }
  throw new Error("no error");
}

describe("createApi", () => {
  it("reads /api/setup with a plain GET", async () => {
    const f = fakeFetch(json({ inServer: false, inviteUrl: "https://example.invalid/i" }));
    const api = createApi(f.fn);
    expect(await api.setup()).toEqual({ inServer: false, inviteUrl: "https://example.invalid/i" });
    expect(f.calls[0]?.url).toBe("/api/setup");
    expect(f.calls[0]?.init.method).toBe("GET");
    expect(headers(f.calls[0])["X-CSRF-Token"]).toBeUndefined();
  });

  it("sends the CSRF token from /api/me on unsafe calls, not on GET", async () => {
    const f = fakeFetch(json(meBody), json({ ok: true }), json({}), new Response(null));
    const api = createApi(f.fn);
    await api.me();
    await api.send("POST", "/api/m/x/y", { a: 1 });
    await api.get("/api/m/x/y");
    await api.send("DELETE", "/api/m/x/y");

    const [meCall, post, get, del] = f.calls;
    expect(headers(meCall)["X-CSRF-Token"]).toBeUndefined();
    expect(headers(post)).toMatchObject({
      "X-CSRF-Token": "tok-1",
      "Content-Type": "application/json",
    });
    expect(post?.init.method).toBe("POST");
    expect(post?.init.body).toBe('{"a":1}');
    expect(headers(get)["X-CSRF-Token"]).toBeUndefined();
    expect(headers(del)).toMatchObject({
      "X-CSRF-Token": "tok-1",
      "Content-Type": "application/json",
    });
    expect(del?.init.body).toBeUndefined();
  });

  it("sends a FormData body as it is, with the token and no JSON content type", async () => {
    const f = fakeFetch(json(meBody), json({ ok: true }, 201));
    const api = createApi(f.fn);
    await api.me();
    const form = new FormData();
    form.set("name", "cat");
    await api.send("POST", "/api/m/x/upload", form);
    const post = f.calls[1];
    expect(headers(post)["X-CSRF-Token"]).toBe("tok-1");
    expect(headers(post)["Content-Type"]).toBeUndefined();
    expect(post?.init.body).toBe(form);
  });

  it("posts /api/logout with the token", async () => {
    const f = fakeFetch(json(meBody), new Response(null));
    const api = createApi(f.fn);
    await api.me();
    await api.logout();
    expect(f.calls[1]?.url).toBe("/api/logout");
    expect(f.calls[1]?.init.method).toBe("POST");
    expect(headers(f.calls[1])["X-CSRF-Token"]).toBe("tok-1");
  });

  it("replaces the token with each /api/me and drops it at logout", async () => {
    const f = fakeFetch(
      json(meBody),
      json({ ...meBody, csrfToken: "tok-2" }),
      new Response(null),
      new Response(null),
    );
    const api = createApi(f.fn);
    await api.me();
    await api.me();
    await api.logout();
    await api.send("POST", "/api/m/x");
    expect(headers(f.calls[2])["X-CSRF-Token"]).toBe("tok-2");
    expect(headers(f.calls[3])["X-CSRF-Token"]).toBe("");
  });

  it("drops the token on any 401", async () => {
    const out = json({ error: { code: "unauthenticated", message: "x", fields: [] } }, 401);
    const f = fakeFetch(json(meBody), out, new Response(null));
    const api = createApi(f.fn);
    await api.me();
    await failure(api.get("/api/m/x"));
    await api.send("POST", "/api/m/x");
    expect(headers(f.calls[2])["X-CSRF-Token"]).toBe("");
  });

  it("refreshes the token once and sends again after a csrf refusal", async () => {
    const csrf = () => json({ error: { code: "csrf", message: "Refused.", fields: [] } }, 403);
    const f = fakeFetch(
      json(meBody),
      csrf(),
      json({ ...meBody, csrfToken: "tok-2" }),
      json({ ok: true }),
    );
    const api = createApi(f.fn);
    await api.me();
    expect(await api.send("PATCH", "/api/m/x", { a: 1 })).toEqual({ ok: true });
    expect(f.calls.map((c) => `${c.init.method} ${c.url}`)).toEqual([
      "GET /api/me",
      "PATCH /api/m/x",
      "GET /api/me",
      "PATCH /api/m/x",
    ]);
    expect(headers(f.calls[3])["X-CSRF-Token"]).toBe("tok-2");
    expect(f.calls[3]?.init.body).toBe('{"a":1}');
  });

  it("gives up after one csrf refresh", async () => {
    const csrf = () => json({ error: { code: "csrf", message: "Refused.", fields: [] } }, 403);
    const f = fakeFetch(json(meBody), csrf(), json(meBody), csrf());
    const api = createApi(f.fn);
    await api.me();
    const err = await failure(api.send("POST", "/api/m/x"));
    expect(err.code).toBe("csrf");
    expect(f.calls).toHaveLength(4);
  });

  it("passes the abort signal to fetch", async () => {
    const f = fakeFetch(json({}));
    const ctl = new AbortController();
    await createApi(f.fn).get("/api/m/x", ctl.signal);
    expect(f.calls[0]?.init.signal).toBe(ctl.signal);
  });

  it("turns the error envelope into an ApiError", async () => {
    const body = {
      error: {
        code: "validation",
        message: "Invalid",
        fields: [{ field: "limit", code: "invalid_value", message: "Too high" }],
        requestId: "r-1",
      },
    };
    const err = await failure(createApi(fakeFetch(json(body, 422)).fn).get("/api/m/x"));
    expect(err.status).toBe(422);
    expect(err.code).toBe("validation");
    expect(err.message).toBe("Invalid");
    expect(err.fields).toEqual(body.error.fields);
    expect(err.requestId).toBe("r-1");
    expect(err.signedOut).toBe(false);
  });

  it("keeps the envelope's data (a conflict's current state)", async () => {
    const body = { error: { code: "conflict", message: "Conflict.", fields: [], data: { v: 7 } } };
    const err = await failure(createApi(fakeFetch(json(body, 409)).fn).get("/api/m/x"));
    expect(err.data).toEqual({ v: 7 });
    const none = await failure(
      createApi(fakeFetch(json({ error: { code: "x", message: "x" } }, 400)).fn).get("/api/m/x"),
    );
    expect(none.data).toBeUndefined();
  });

  it.each([
    ["unauthenticated", 401, { signedOut: true, revoked: false, discordUnavailable: false }],
    ["revoked", 401, { signedOut: true, revoked: true, discordUnavailable: false }],
    ["discord_unavailable", 503, { signedOut: false, revoked: false, discordUnavailable: true }],
  ])("classifies %s", async (code, status, want) => {
    const res = json({ error: { code, message: code, fields: [] } }, status);
    const err = await failure(createApi(fakeFetch(res).fn).me());
    expect({
      signedOut: err.signedOut,
      revoked: err.revoked,
      discordUnavailable: err.discordUnavailable,
    }).toEqual(want);
  });

  it("names the status of a failure without the envelope", async () => {
    const res = new Response("<html>Bad Gateway</html>", { status: 502 });
    const err = await failure(createApi(fakeFetch(res).fn).status());
    expect(err.status).toBe(502);
    expect(err.code).toBe("internal");
    expect(err.message).toBe("");
  });

  it("treats a bare 401 as signed out", async () => {
    const err = await failure(createApi(fakeFetch(new Response("", { status: 401 })).fn).me());
    expect(err.signedOut).toBe(true);
  });

  it("reports an unreachable server by code only", async () => {
    const err = await failure(createApi(fakeFetch().fn).status());
    expect(err.status).toBe(0);
    expect(err.code).toBe(CodeNetwork);
    expect(err.message).toBe("");
  });

  it("refuses a success that isn't JSON", async () => {
    const err = await failure(createApi(fakeFetch(new Response("<html>")).fn).status());
    expect(err.code).toBe(CodeBadResponse);
  });

  it("keeps a rate limit's Retry-After in seconds", async () => {
    const limited = (retry: string | undefined) =>
      new Response(
        JSON.stringify({ error: { code: "rate_limited", message: "Rate limited.", fields: [] } }),
        {
          status: 429,
          headers: retry === undefined ? {} : { "Retry-After": retry },
        },
      );
    const f = fakeFetch(
      limited("17"),
      limited(undefined),
      limited("Wed, 21 Oct 2026 07:28:00 GMT"),
    );
    const api = createApi(f.fn);
    expect((await failure(api.get("/api/audit"))).retryAfter).toBe(17);
    expect((await failure(api.get("/api/audit"))).retryAfter).toBeUndefined();
    expect((await failure(api.get("/api/audit"))).retryAfter).toBeUndefined();
  });

  it("says when a person used the page since the last call that got through saying so", async () => {
    const f = fakeFetch(
      json({ known: false }), // brand: public, never says
      json({ error: { code: "timeout", message: "", fields: [] } }, 503),
      json(meBody), // the page load, told again after the failure
      json({}),
      json({}), // a click
      json({}),
      json({}), // a key
    );
    const window = new EventTarget();
    const api = createApi(f.fn, countInput(window));
    await api.brand();
    await failure(api.status());
    await api.me();
    await api.get("/api/a");
    window.dispatchEvent(new Event("scroll")); // a page that shrank under a poll
    window.dispatchEvent(new Event("pointerdown"));
    await api.get("/api/b");
    await api.get("/api/c");
    window.dispatchEvent(new Event("keydown"));
    await api.send("POST", "/api/d", {});
    expect(f.calls.map((c) => [c.url, headers(c)["X-Active"]])).toEqual([
      ["/api/brand", undefined],
      ["/api/status", "1"],
      ["/api/me", "1"],
      ["/api/a", undefined],
      ["/api/b", "1"],
      ["/api/c", undefined],
      ["/api/d", "1"],
    ]);
  });

  it("keeps input made while a call is under way for the next one", async () => {
    let answer: (r: Response) => void = () => undefined;
    const seen: (string | undefined)[] = [];
    const window = new EventTarget();
    const api = createApi((url, init) => {
      seen.push(headers({ url, init })["X-Active"]);
      return new Promise((resolve) => {
        answer = resolve;
      });
    }, countInput(window));
    const first = api.get("/api/a");
    window.dispatchEvent(new Event("wheel"));
    answer(json({}));
    await first;
    void api.get("/api/b");
    expect(seen).toEqual(["1", "1"]);
  });

  it("names no app version under the dev server", async () => {
    const built = { ...meBody, app: "build-1" };
    expect((await createApi(fakeFetch(json(built)).fn).me()).app).toBe("build-1");
    vi.stubEnv("MODE", "development");
    expect((await createApi(fakeFetch(json(built)).fn).me()).app).toBe("");
    vi.unstubAllEnvs();
  });
});
