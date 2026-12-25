import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { ConflictNotice } from "@/components/form";
import { apiError, deferred, refetched } from "@/test/app";
import { latest, newer, useInstall, useRecordForm, useReread } from "./form-base";
import { createQueryClient } from "./query";

describe("newer", () => {
  it("orders revisions and times, past the millisecond", () => {
    expect(newer(4, 3)).toBe(true);
    expect(newer(3, 3)).toBe(false);
    expect(newer(10, 9)).toBe(true);
    const at = "2026-12-22T10:00:00";
    expect(newer(`${at}.123457Z`, `${at}.123456Z`)).toBe(true);
    expect(newer(`${at}.123456Z`, `${at}.123457Z`)).toBe(false);
    expect(newer(`${at}.51Z`, `${at}.5Z`)).toBe(true);
    expect(newer(`${at}Z`, `${at}.000001Z`)).toBe(false);
    expect(newer("2026-12-22T10:00:01Z", `${at}.999999Z`)).toBe(true);
  });
});

describe("latest", () => {
  it("keeps a newer record already in the cache", () => {
    const next = latest({ v: 2 }, (r: { v: number }) => r.v);
    expect(next(undefined)).toEqual({ v: 2 });
    expect(next({ v: 1 })).toEqual({ v: 2 });
    expect(next({ v: 3 })).toEqual({ v: 3 });
  });
});

interface Note {
  readonly v: number;
  readonly text: string;
}

const key = ["note"] as const;
const noteFields = ({ text }: Note) => ({ text });

/** The smallest form on the shared base: one text field of a versioned record. */
function NoteForm({
  note,
  save,
}: {
  readonly note: Note;
  readonly save: (text: string, base: Note) => Promise<Note>;
}) {
  const install = useInstall();
  const form = useRecordForm<Note, { text: string }>({
    current: note,
    version: (n) => n.v,
    reread: useReread<Note>(key),
    fields: noteFields,
    save: ({ text }, base) => save(text, base),
    onSaved: (saved) =>
      install<Note>(
        key,
        latest(saved, (n) => n.v),
      ),
  });
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        form.submit();
      }}
    >
      <input
        aria-label="Text"
        value={form.value.text}
        onChange={(e) => form.change({ text: e.target.value })}
      />
      <output>{`base ${form.base.v}`}</output>
      <ConflictNotice conflict={form.conflict} onReload={form.reload} />
      <button type="submit" disabled={!form.ready}>
        Save
      </button>
    </form>
  );
}

function NotePage({
  get,
  save,
}: {
  readonly get: () => Promise<Note>;
  readonly save: (text: string, base: Note) => Promise<Note>;
}) {
  const { data } = useQuery({ queryKey: key, queryFn: get });
  return data === undefined ? null : <NoteForm note={data} save={save} />;
}

function renderNote(save: (text: string, base: Note) => Promise<Note>) {
  const server = { get: (): Promise<Note> => Promise.resolve({ v: 1, text: "a" }) };
  const queryClient = createQueryClient({ retry: false });
  render(
    <QueryClientProvider client={queryClient}>
      <NotePage get={() => server.get()} save={save} />
    </QueryClientProvider>,
  );
  const refetch = () => refetched(queryClient);
  const text = () => screen.getByRole<HTMLInputElement>("textbox", { name: "Text" }).value;
  return { server, queryClient, refetch, text, user: userEvent.setup() };
}

/** Whether a form of a list of roles is unsaved. */
function RolesForm({ roles }: { readonly roles: readonly string[] }) {
  const form = useRecordForm<{ roles: readonly string[] }, { roles: readonly string[] }>({
    current: stored,
    fields: sameRoles,
    save: () => Promise.reject(new Error("unexpected save")),
    onSaved: () => undefined,
  });
  return (
    <button type="button" onClick={() => form.change({ roles })}>
      {form.unsaved ? "Unsaved" : "Same"}
    </button>
  );
}
const stored = { roles: ["1", "2"] };
const sameRoles = (r: { roles: readonly string[] }) => r;

const noSave = () => Promise.reject(new Error("unexpected save"));

describe("record form", () => {
  it.each([
    [["2", "1"], "Same"],
    [["2", "3"], "Unsaved"],
  ])("calls roles %j over 1 and 2 %s", async (roles, says) => {
    render(
      <QueryClientProvider client={createQueryClient({ retry: false })}>
        <RolesForm roles={roles} />
      </QueryClientProvider>,
    );
    await userEvent.setup().click(screen.getByRole("button"));
    expect(screen.getByRole("button").textContent).toBe(says);
  });

  it("follows the query without edits; undoing them lets go of the base", async () => {
    const { server, refetch, text, user } = renderNote(noSave);
    await screen.findByText("base 1");
    server.get = () => Promise.resolve({ v: 2, text: "b" });
    await refetch();
    expect(text()).toBe("b");
    await user.type(screen.getByRole("textbox"), "x{Backspace}");
    server.get = () => Promise.resolve({ v: 3, text: "c" });
    await refetch();
    expect(text()).toBe("c");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("calls no older or equal version a conflict", async () => {
    const { server, refetch, text, user } = renderNote(noSave);
    await screen.findByText("base 1");
    server.get = () => Promise.resolve({ v: 5, text: "e" });
    await refetch();
    await user.type(screen.getByRole("textbox"), "x");
    for (const v of [5, 4]) {
      server.get = () => Promise.resolve({ v, text: "old" });
      await refetch();
      expect(screen.queryByRole("alert")).toBeNull();
      expect(text()).toBe("ex");
    }
    expect(screen.getByText("base 5")).toBeDefined();
  });

  it("raises nothing for its own save seen in a refetch before the answer", async () => {
    const answer = deferred<Note>();
    const { server, refetch, text, user } = renderNote(() => answer.promise);
    await screen.findByText("base 1");
    await user.type(screen.getByRole("textbox"), "x");
    await user.click(screen.getByRole("button", { name: "Save" }));
    server.get = () => Promise.resolve({ v: 2, text: "ax" });
    await refetch();
    expect(screen.queryByRole("alert")).toBeNull();
    await act(async () => answer.resolve({ v: 2, text: "ax" }));
    await screen.findByText("base 2");
    expect(text()).toBe("ax");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("moves what was typed during a save onto what it saved", async () => {
    const answer = deferred<Note>();
    const bases: number[] = [];
    const { text, user } = renderNote((_, base) => {
      bases.push(base.v);
      return bases.length === 1 ? answer.promise : Promise.resolve({ v: 3, text: "axy" });
    });
    await screen.findByText("base 1");
    await user.type(screen.getByRole("textbox"), "x");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await user.type(screen.getByRole("textbox"), "y");
    await act(async () => answer.resolve({ v: 2, text: "ax" }));
    await screen.findByText("base 2");
    expect(text()).toBe("axy");
    expect(screen.queryByRole("alert")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("base 3");
    expect(bases).toEqual([1, 2]);
  });

  it("keeps Save off after a refused save until a reload brings the newer record", async () => {
    const { server, text, user } = renderNote(() => Promise.reject(apiError(409, "conflict")));
    await screen.findByText("base 1");
    await user.type(screen.getByRole("textbox"), "x");
    server.get = () => Promise.reject(new Error("offline"));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await user.click(await screen.findByRole("button", { name: "Discard and reload" }));
    await screen.findByText("Reload failed");
    expect(text()).toBe("ax");
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
    server.get = () => Promise.resolve({ v: 2, text: "b" });
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(text()).toBe("b"));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", false);
  });
});
