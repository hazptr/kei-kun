// The word-level diff of an edit's before and after text (ADR 0013 §14): Myers over word tokens,
// our own small module rather than a dependency.

export type DiffOp = "same" | "del" | "add";

/** A run of tokens: unchanged, removed from the before text, or added in the after text. */
export interface DiffPart {
  readonly op: DiffOp;
  readonly text: string;
}

/** The longest text, in characters, either side may have for a diff. */
export const maxDiffChars = 4000;

/**
 * The most token edits the search looks for; past it the changed middle is shown as removed and
 * added whole. Bounds the work and the trace kept for the backtrack (about maxEdits² entries).
 */
export const maxEdits = 500;

const words = new Intl.Segmenter(undefined, { granularity: "word" });
const graphemes = new Intl.Segmenter(undefined, { granularity: "grapheme" });

/**
 * The diff's tokens: words as Intl.Segmenter finds them (so CJK and Thai split by word),
 * whitespace runs, and everything else one grapheme at a time, so an emoji with a ZWJ sequence,
 * a skin tone or a flag stays whole.
 */
export function tokenize(text: string): string[] {
  const out: string[] = [];
  for (const s of words.segment(text)) {
    if (s.isWordLike === true || s.segment.trim() === "") {
      out.push(s.segment);
      continue;
    }
    for (const g of graphemes.segment(s.segment)) {
      out.push(g.segment);
    }
  }
  return out;
}

/**
 * The parts turning `before` into `after`, word by word, adjacent parts of one kind merged; null
 * when either side is longer than maxDiffChars.
 */
export function diffWords(before: string, after: string): DiffPart[] | null {
  if (before.length > maxDiffChars || after.length > maxDiffChars) {
    return null;
  }
  const a = tokenize(before);
  const b = tokenize(after);
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) {
    start++;
  }
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }
  const parts: DiffPart[] = [];
  const push = (op: DiffOp, text: string) => {
    const last = parts.at(-1);
    if (text === "") {
      return;
    }
    if (last !== undefined && last.op === op) {
      parts[parts.length - 1] = { op, text: last.text + text };
    } else {
      parts.push({ op, text });
    }
  };
  push("same", a.slice(0, start).join(""));
  const midA = a.slice(start, endA);
  const midB = b.slice(start, endB);
  const edits = myers(midA, midB);
  if (edits === null) {
    push("del", midA.join(""));
    push("add", midB.join(""));
  } else {
    for (const e of edits) {
      push(e.op, e.text);
    }
  }
  push("same", a.slice(endA).join(""));
  return parts;
}

interface Edit {
  readonly op: DiffOp;
  readonly text: string;
}

/** Myers' O(ND) shortest edit script from `a` to `b`; null past maxEdits edits. */
function myers(a: readonly string[], b: readonly string[]): Edit[] | null {
  const n = a.length;
  const m = b.length;
  const limit = Math.min(n + m, maxEdits);
  const off = limit + 1;
  const v = new Int32Array(2 * limit + 3);
  const trace: Int32Array[] = [];
  for (let d = 0; d <= limit; d++) {
    trace.push(v.slice());
    for (let k = -d; k <= d; k += 2) {
      const down = k === -d || (k !== d && (v[k - 1 + off] ?? 0) < (v[k + 1 + off] ?? 0));
      let x = down ? (v[k + 1 + off] ?? 0) : (v[k - 1 + off] ?? 0) + 1;
      let y = x - k;
      while (x < n && y < m && a[x] === b[y]) {
        x++;
        y++;
      }
      v[k + off] = x;
      if (x >= n && y >= m) {
        return backtrack(trace, a, b, off);
      }
    }
  }
  return null;
}

/** The edits along the path the trace recorded, first to last. */
function backtrack(
  trace: readonly Int32Array[],
  a: readonly string[],
  b: readonly string[],
  off: number,
): Edit[] {
  const out: Edit[] = [];
  let x = a.length;
  let y = b.length;
  for (let d = trace.length - 1; d >= 0; d--) {
    const v = trace[d];
    if (v === undefined) {
      break;
    }
    const k = x - y;
    const down = k === -d || (k !== d && (v[k - 1 + off] ?? 0) < (v[k + 1 + off] ?? 0));
    const prevK = down ? k + 1 : k - 1;
    const prevX = v[prevK + off] ?? 0;
    const prevY = prevX - prevK;
    while (x > prevX && y > prevY) {
      out.push({ op: "same", text: a[x - 1] ?? "" });
      x--;
      y--;
    }
    if (d > 0) {
      if (x === prevX) {
        out.push({ op: "add", text: b[y - 1] ?? "" });
      } else {
        out.push({ op: "del", text: a[x - 1] ?? "" });
      }
    }
    x = prevX;
    y = prevY;
  }
  return out.reverse();
}
