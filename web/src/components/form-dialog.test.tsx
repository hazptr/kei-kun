import { QueryClientProvider, useMutation } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useRef, useState } from "react";
import { describe, expect, it } from "vitest";
import { createQueryClient } from "@/app/query";
import { apiError, deferred, dropFocus, settled } from "@/test/app";
import { Labelled } from "./form";
import { DialogButtons, FormDialog } from "./form-dialog";

interface Options {
  readonly send: () => Promise<unknown>;
  /** Whether the text is refused rather than the whole. */
  readonly field?: boolean;
  /** The first focus on the text. */
  readonly first?: boolean;
  /** The button that opened it goes once it is sent. */
  readonly goes?: boolean;
  /** The click that opens it focuses its button. */
  readonly focused?: boolean;
}

function Page({ send, field = false, first = false, goes = false }: Options) {
  const trigger = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const save = useMutation({ mutationFn: send, onSuccess: () => setOpen(false) });
  const wrong = field && save.isError ? ["Too long."] : undefined;
  return (
    <main>
      <h1>Notes</h1>
      {!(goes && save.isSuccess) && (
        <button ref={trigger} type="button" onClick={() => setOpen(true)}>
          Open
        </button>
      )}
      {open && (
        <FormDialog
          title="Add note"
          {...(first && { focus: "text" })}
          pending={save.isPending}
          error={field ? null : save.error}
          trigger={trigger}
          onSubmit={() => save.mutate()}
          onClose={() => setOpen(false)}
          footer={<DialogButtons submit="Add" ready={text !== "bad"} pending={save.isPending} />}
        >
          <Labelled id="text" label="Text" errors={wrong}>
            <input
              id="text"
              aria-invalid={wrong !== undefined}
              value={text}
              onChange={(e) => setText(e.target.value)}
            />
          </Labelled>
        </FormDialog>
      )}
    </main>
  );
}

async function show(over: Partial<Options> = {}) {
  const answer = deferred<Error | null>();
  let sent = 0;
  const send = () => {
    sent++;
    return answer.promise.then((v) => (v === null ? null : Promise.reject(v)));
  };
  render(
    <QueryClientProvider client={createQueryClient({ retry: false })}>
      <Page send={send} {...over} />
    </QueryClientProvider>,
  );
  const user = userEvent.setup();
  const opener = screen.getByRole("button", { name: "Open" });
  await (over.focused === false ? fireEvent.click(opener) : user.click(opener));
  return { user, answer, sent: () => sent };
}

const dialog = () => screen.queryByRole("alertdialog", { name: "Add note" });
const button = (name: string) => screen.getByRole<HTMLButtonElement>("button", { name });
const text = () => screen.getByRole<HTMLInputElement>("textbox", { name: "Text" });
const focused = (el: () => Element) => waitFor(() => expect(document.activeElement).toBe(el()));
const refusal = apiError(503, "unavailable", "Try again shortly.");

/** Presses Add and waits until it is off. */
async function add(user: ReturnType<typeof userEvent.setup>) {
  await user.click(button("Add"));
  await waitFor(() => expect(button("Add").disabled).toBe(true));
  dropFocus();
}

describe("the form dialog", () => {
  it("starts on Cancel, and gives the focus back", async () => {
    const { user } = await show();
    expect(document.activeElement).toBe(button("Cancel"));
    await user.keyboard("{Escape}");
    expect(dialog()).toBeNull();
    await focused(() => button("Open"));
  });

  it("starts on the field it is told", async () => {
    await show({ first: true });
    expect(document.activeElement).toBe(text());
  });

  it("sends once and can't be closed meanwhile; what was typed stays when it is refused", async () => {
    const { user, answer, sent } = await show();
    await user.type(text(), "hello");
    await add(user);
    expect(button("Cancel").disabled).toBe(true);
    await user.type(text(), "{Enter}");
    await user.keyboard("{Escape}");
    expect(dialog()).not.toBeNull();
    answer.resolve(refusal);
    expect((await screen.findByRole("alert")).textContent).toBe("Try again shortly.");
    expect(text().value).toBe("hello");
    expect(sent()).toBe(1);
    // The viewer went on there.
    expect(document.activeElement).toBe(text());
  });

  it("sends once for two clicks before it is off, and again after a refusal", async () => {
    const { answer, sent } = await show();
    const twice = () =>
      act(() => {
        button("Add").click();
        button("Add").click();
      });
    twice();
    await settled();
    expect(sent()).toBe(1);
    answer.resolve(refusal);
    await screen.findByRole("alert");
    twice();
    await settled();
    expect(sent()).toBe(2);
  });

  it("gives the focus back to its button in a browser that doesn't focus a clicked one", async () => {
    const { user } = await show({ focused: false });
    expect(dialog()).not.toBeNull();
    await user.keyboard("{Escape}");
    expect(dialog()).toBeNull();
    await focused(() => button("Open"));
  });

  it("gives the focus back to its button when it is refused", async () => {
    const { user, answer } = await show();
    await add(user);
    answer.resolve(refusal);
    await screen.findByRole("alert");
    await focused(() => button("Add"));
  });

  it("gives the focus to the refused field", async () => {
    const { user, answer } = await show({ field: true });
    await add(user);
    answer.resolve(refusal);
    await screen.findByText("Too long.");
    await focused(text);
  });

  it("gives the focus to Cancel when it can't be sent again as it is", async () => {
    const { user, answer } = await show();
    await add(user);
    await user.type(text(), "bad");
    act(() => text().blur());
    answer.resolve(refusal);
    await screen.findByRole("alert");
    await focused(() => button("Cancel"));
  });

  it("gives the focus to the page's title once what opened it is gone", async () => {
    const { user, answer } = await show({ goes: true });
    await add(user);
    await act(async () => answer.resolve(null));
    await waitFor(() => expect(dialog()).toBeNull());
    await focused(() => screen.getByRole("heading", { name: "Notes" }));
  });
});
