import { expect, it } from "vitest";
import { step } from "./grid";

// Two groups in three columns:
//   0 1 2
//   3 4
//   5 6 7
//   8
const sizes = [5, 4];
const go = (key: string, at: number) => step(key, at, sizes, 3);

it("moves by one and stops at both ends", () => {
  expect([go("ArrowRight", 4), go("ArrowRight", 8)]).toEqual([5, 8]);
  expect([go("ArrowLeft", 5), go("ArrowLeft", 0)]).toEqual([4, 0]);
});

it("moves by rows, over shorter ones and from group to group", () => {
  expect([0, 1, 2, 3, 4, 5, 7, 8].map((i) => go("ArrowDown", i))).toEqual([3, 4, 4, 5, 6, 8, 8, 8]);
  expect([0, 3, 4, 5, 6, 7, 8].map((i) => go("ArrowUp", i))).toEqual([0, 0, 1, 3, 4, 4, 5]);
});

it("leaves every other key alone", () => {
  expect(go("a", 1)).toBeNull();
});
