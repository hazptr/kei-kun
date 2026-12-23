import { render } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Steady } from "./steady";

const row = 40;

/** Lines of `row` pixels each, `scrolled` pixels up, and what the page scrolls by. */
function layout(scrolled: number) {
  vi.spyOn(window, "scrollY", "get").mockReturnValue(scrolled);
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
    const at = [...document.querySelectorAll("li")].findIndex((li) => li.contains(this));
    return new DOMRect(0, Math.max(at, 0) * row - scrolled, 100, row);
  });
  return vi.spyOn(window, "scrollBy").mockImplementation(() => undefined);
}

function page(names: readonly string[]) {
  const home = createRef<HTMLHeadingElement>();
  return (
    <Steady home={home}>
      <h2 ref={home} tabIndex={-1}>
        Home
      </h2>
      <ul>
        {names.map((n) => (
          <li key={n}>
            <button type="button">{n}</button>
          </li>
        ))}
      </ul>
    </Steady>
  );
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe("Steady", () => {
  it("lets news push the rest down at the top", () => {
    const scrollBy = layout(0);
    const { rerender } = render(page(["a", "b"]));
    rerender(page(["new", "a", "b"]));
    expect(scrollBy).not.toHaveBeenCalled();
  });

  it("keeps the first line in view where it is, once scrolled", () => {
    const scrollBy = layout(row);
    const { rerender } = render(page(["a", "b", "c"]));
    rerender(page(["new", "newer", "a", "b", "c"]));
    expect(scrollBy.mock.calls).toEqual([[0, 2 * row]]);
  });

  it("keeps the next line where it is when the first in view goes", () => {
    const scrollBy = layout(row);
    const { rerender } = render(page(["a", "b", "c", "d"]));
    rerender(page(["c", "d"]));
    expect(scrollBy.mock.calls).toEqual([[0, -2 * row]]);
  });

  it("keeps the focused element where it is, at the top too", () => {
    const scrollBy = layout(0);
    const { rerender, getByRole } = render(page(["a", "b"]));
    getByRole("button", { name: "b" }).focus();
    rerender(page(["new", "b", "a"]));
    expect(document.activeElement).toBe(getByRole("button", { name: "b" }));
    rerender(page(["b", "a"]));
    expect(scrollBy.mock.calls).toEqual([[0, -row]]);
  });

  it("keeps selected text where it is", () => {
    const scrollBy = layout(0);
    const { rerender, getByText } = render(page(["a", "b"]));
    window.getSelection()?.selectAllChildren(getByText("b"));
    rerender(page(["new", "a", "b"]));
    window.getSelection()?.removeAllRanges();
    expect(scrollBy.mock.calls).toEqual([[0, row]]);
  });

  it("moves the focus home when its element goes", () => {
    layout(0);
    const { rerender, getByRole } = render(page(["a", "b"]));
    getByRole("button", { name: "a" }).focus();
    rerender(page(["b"]));
    expect(document.activeElement).toBe(getByRole("heading", { name: "Home" }));
  });
});
