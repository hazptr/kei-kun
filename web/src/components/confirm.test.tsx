import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ComponentProps, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { ConfirmDialog } from "./confirm";

function Page(over: Partial<ComponentProps<typeof ConfirmDialog>>) {
  const [open, setOpen] = useState(true);
  return (
    <ConfirmDialog
      open={open}
      title="Delete faq?"
      confirm="Delete"
      onConfirm={() => undefined}
      onOpenChange={setOpen}
      {...over}
    />
  );
}

function show() {
  const onConfirm = vi.fn();
  render(<Page onConfirm={onConfirm} />);
  return { onConfirm, user: userEvent.setup() };
}

const dialog = () => screen.queryByRole("alertdialog", { name: "Delete faq?" });

describe("the confirm dialog", () => {
  it("starts on Cancel, and does nothing when left", async () => {
    for (const keys of ["{Enter}", "{Escape}"]) {
      const { onConfirm, user } = show();
      expect(document.activeElement).toBe(screen.getByRole("button", { name: "Cancel" }));
      await user.keyboard(keys);
      expect([keys, dialog()]).toEqual([keys, null]);
      expect(onConfirm).not.toHaveBeenCalled();
    }
  });

  it("does it once and closes", async () => {
    const { onConfirm, user } = show();
    await user.click(screen.getByRole("button", { name: "Delete" }));
    expect(onConfirm).toHaveBeenCalledTimes(1);
    expect(dialog()).toBeNull();
  });

  it("does it once for a double click, while it is still closing", async () => {
    // jsdom runs no animations; Radix keeps the content for one that runs.
    const style = window.getComputedStyle;
    vi.spyOn(window, "getComputedStyle").mockImplementation((el, pseudo) => {
      const real = style(el, pseudo);
      return el.getAttribute("role") !== "alertdialog"
        ? real
        : new Proxy(real, {
            get: (from, key) => {
              const v =
                key === "animationName"
                  ? el.getAttribute("data-state")
                  : Reflect.get(from, key, from);
              return typeof v === "function" ? v.bind(from) : v;
            },
          });
    });
    const { onConfirm, user } = show();
    const button = screen.getByRole("button", { name: "Delete" });
    await user.click(button);
    expect([dialog()?.dataset.state, button.isConnected]).toEqual(["closed", true]);
    fireEvent.click(button);
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it("is described by its text, and by nothing without one", () => {
    render(<Page />);
    expect(dialog()?.hasAttribute("aria-describedby")).toBe(false);
    render(<Page title="Delete two?" text="This can't be undone." />);
    const described = screen.getByRole("alertdialog", { name: "Delete two?" });
    expect(
      document.getElementById(described.getAttribute("aria-describedby") ?? "")?.textContent,
    ).toBe("This can't be undone.");
  });
});

type After = "gone" | "waits" | "stays";

/** A list whose row goes, or whose button waits, once the dialog's action ran. */
function List({ after }: { readonly after: After }) {
  const [open, setOpen] = useState(false);
  const [state, setState] = useState<After>("stays");
  return (
    <main>
      <h1>Tags</h1>
      {state !== "gone" && (
        <button type="button" disabled={state === "waits"} onClick={() => setOpen(true)}>
          Remove
        </button>
      )}
      <button type="button">Other</button>
      <ConfirmDialog
        open={open}
        title="Delete faq?"
        confirm="Delete"
        onConfirm={() => {
          setState(after);
          // Refused: the button is back.
          if (after === "waits") {
            setTimeout(() => setState("stays"), 50);
          }
        }}
        onOpenChange={setOpen}
      />
    </main>
  );
}

describe("the focus after the confirm dialog", () => {
  const opened = async (after: After) => {
    const user = userEvent.setup();
    render(<List after={after} />);
    await user.click(screen.getByRole("button", { name: "Remove" }));
    return user;
  };
  const remove = () => screen.getByRole("button", { name: "Remove" });
  const title = () => screen.getByRole("heading", { name: "Tags" });

  it("is on its opener after Escape and Cancel", async () => {
    const user = await opened("gone");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement).toBe(remove()));
    await user.keyboard("{Enter}");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(document.activeElement).toBe(remove()));
  });

  it("is on the page's title once the opener is gone, until the next Tab", async () => {
    const user = await opened("gone");
    await user.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(document.activeElement).toBe(title()));
    await user.tab();
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Other" }));
    expect(title().hasAttribute("tabindex")).toBe(false);
  });

  it("waits on the title while the opener is disabled, then goes back", async () => {
    const user = await opened("waits");
    await user.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(document.activeElement).toBe(title()));
    await waitFor(() => expect(document.activeElement).toBe(remove()));
  });
});
