import { describe, expect, it } from "vitest";
import { mergePages, type Pages, waiting } from "./pages";

interface Row {
  readonly id: number;
  readonly text: string;
}

interface P {
  readonly items: Row[];
  readonly next: string;
  readonly people: Record<string, string>;
}

const order = { id: (r: Row) => r.id };

/** Rows from `from` down to `to`. */
function down(from: number, to: number, text = "a"): Row[] {
  return Array.from({ length: from - to + 1 }, (_, i) => ({ id: from - i, text }));
}

function page(items: Row[], more = true, people: Record<string, string> = {}): P {
  return { items, next: more ? `<${items.at(-1)?.id}` : "", people };
}

function pages(...list: P[]): Pages<P> {
  return { pages: list, pageParams: ["", ...list.slice(1).map((_, i) => list[i]?.next ?? "")] };
}

const ids = (d: Pages<P>) => d.pages.map((p) => p.items.map((r) => r.id));

describe("mergePages, nobody reading", () => {
  const merge = (shown: Pages<P> | undefined, fresh: Pages<P>) =>
    mergePages<Row, P>(shown, fresh, order, false);

  it("takes the first read as it is, and one without changes as nothing", () => {
    const first = pages(page(down(9, 7)));
    expect(merge(undefined, first)).toBe(first);
    expect(merge(first, structuredClone(first))).toBe(first);
  });

  it("is the newest page while that is all there is, keeping unchanged rows", () => {
    const shown = pages(page(down(9, 7)));
    const next = merge(shown, pages(page([...down(10, 10), ...down(9, 9, "b"), ...down(8, 8)])));
    expect(ids(next)).toEqual([[10, 9, 8]]);
    expect(next.pages[0]?.items[1]?.text).toBe("b");
    expect(next.pages[0]?.items[2]).toBe(shown.pages[0]?.items[1]);
    expect(next.pages[0]?.next).toBe("<8");
  });

  it("keeps the pages after it and the people they name", () => {
    const shown = pages(page(down(9, 7), true, { a: "Ana" }), page(down(6, 4)));
    const next = merge(shown, pages(page(down(10, 8), true, { b: "Bo" })));
    expect(ids(next)).toEqual([
      [10, 9, 8, 7],
      [6, 5, 4],
    ]);
    expect(next.pages[0]).toMatchObject({ next: "<7", people: { a: "Ana", b: "Bo" } });
    expect(next.pages[1]?.next).toBe("<4");
  });

  it("drops what is gone, and pages past the length it had", () => {
    const shown = pages(page(down(9, 7)), page(down(6, 4)));
    expect(ids(merge(shown, pages(page([...down(9, 9), ...down(7, 5)]))))).toEqual([
      [9, 7, 6, 5],
      [4],
    ]);
    const grown = merge(shown, pages(page(down(12, 10))));
    expect(ids(grown)).toEqual([[12, 11, 10]]); // rows may be missing between 10 and 9
    let list = shown;
    for (let top = 10; top <= 12; top++) {
      list = merge(list, pages(page(down(top, top - 2))));
    }
    expect(ids(list)).toEqual([down(12, 7).map((r) => r.id)]);
    expect(list.pages[0]?.next).toBe("<7");
    expect(list.pageParams).toEqual([""]);
  });

  it("is the newest page when that is the whole list", () => {
    const shown = pages(page(down(9, 7)), page(down(6, 4)));
    expect(ids(merge(shown, pages(page(down(9, 8), false))))).toEqual([[9, 8]]);
    expect(ids(merge(shown, pages(page([], false))))).toEqual([[]]);
  });

  it("takes in one more page, and all pages read again", () => {
    const shown = pages(page(down(9, 7)));
    expect(ids(merge(shown, pages(page(down(9, 7)), page(down(6, 4)))))).toEqual([
      [9, 8, 7],
      [6, 5, 4],
    ]);
    const two = pages(page(down(9, 7)), page(down(6, 4)));
    expect(ids(merge(two, pages(page(down(10, 8)), page(down(7, 5)))))).toEqual([
      [10, 9, 8],
      [7, 6, 5],
    ]);
  });
});

describe("mergePages, someone reading", () => {
  const merge = (shown: Pages<P>, fresh: Pages<P>) => mergePages<Row, P>(shown, fresh, order, true);

  it("changes rows in place and neither adds nor drops any", () => {
    const shown = pages(page(down(9, 7), true, { a: "Ana" }), page(down(6, 4)));
    const next = merge(
      shown,
      pages(page([...down(10, 10), ...down(8, 8, "b")], true, { b: "Bo" })),
    );
    expect(ids(next)).toEqual(ids(shown));
    expect(next.pages[0]?.items[1]?.text).toBe("b");
    expect(next.pages[0]?.items[0]).toBe(shown.pages[0]?.items[0]);
    expect(next.pages[0]).toMatchObject({ next: "<7", people: { a: "Ana", b: "Bo" } });
    expect(merge(shown, pages(page(down(12, 10))))).toBe(shown);
  });

  it("takes in one more page at the end", () => {
    const shown = pages(page(down(9, 7)));
    const next = merge(shown, pages(page(down(9, 7)), page(down(6, 4), false)));
    expect(ids(next)).toEqual([
      [9, 8, 7],
      [6, 5, 4],
    ]);
    expect(next.pages[1]?.next).toBe("");
    expect(next.pageParams).toEqual(["", "<7"]);
  });

  it("keeps the rows and their end when all pages are read again", () => {
    const shown = pages(page(down(9, 7)), page(down(6, 4)));
    const next = merge(shown, pages(page(down(11, 9)), page(down(8, 6, "b"))));
    expect(ids(next)).toEqual(ids(shown));
    expect(next.pages[1]?.items[0]?.text).toBe("b");
    expect(next.pages[1]?.next).toBe("<4");
  });
});

describe("waiting", () => {
  const count = (shown: P[], newest: P) => waiting<Row>(shown, newest, order);

  it("counts the newest page's rows that aren't shown, not those past the end", () => {
    const shown = [page(down(9, 7))];
    expect(count(shown, page(down(9, 7)))).toEqual({ count: 0, more: false });
    expect(count(shown, page(down(11, 9)))).toEqual({ count: 2, more: false });
    expect(count(shown, page([...down(9, 9), ...down(7, 6)]))).toEqual({ count: 0, more: false });
  });

  it("knows when there may be more", () => {
    const shown = [page(down(9, 7))];
    expect(count(shown, page(down(12, 10)))).toEqual({ count: 3, more: true });
    expect(count(shown, page(down(12, 10), false))).toEqual({ count: 3, more: false });
    expect(count([page([], false)], page(down(3, 1)))).toEqual({ count: 3, more: false });
  });

  it("goes by the list's own order", () => {
    const newer = (a: Row, b: Row) => a.text > b.text;
    const shown = [page([{ id: 1, text: "m" }])];
    const late = page([{ id: 2, text: "c" }]);
    expect(waiting<Row>(shown, late, { ...order, newer }).count).toBe(0);
    expect(waiting<Row>(shown, late, order).count).toBe(1);
  });
});
