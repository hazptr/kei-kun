import { render, screen } from "@testing-library/react";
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
