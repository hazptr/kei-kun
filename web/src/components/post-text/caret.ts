// The caret of a text field: where a character stands on the screen, and the one way text is put in.

type Field = HTMLTextAreaElement | HTMLInputElement;

/** What makes a copy of the field break its lines where the field does. */
const copied = [
  "borderTopWidth",
  "borderRightWidth",
  "borderBottomWidth",
  "borderLeftWidth",
  "paddingTop",
  "paddingRight",
  "paddingBottom",
  "paddingLeft",
  "fontFamily",
  "fontSize",
  "fontStyle",
  "fontVariant",
  "fontWeight",
  "fontStretch",
  "fontFeatureSettings",
  "letterSpacing",
  "wordSpacing",
  "lineHeight",
  "tabSize",
  "textIndent",
  "textTransform",
  "direction",
] as const;

/** Where the character at `index` of `field` stands in the window, within the field's own box. */
export function charRect(field: Field, index: number): DOMRect {
  const style = window.getComputedStyle(field);
  const copy = document.createElement("div");
  for (const p of copied) {
    copy.style[p] = style[p];
  }
  const multiline = field instanceof HTMLTextAreaElement;
  // The scroll bar takes its width from the text.
  const borders =
    Number.parseFloat(style.borderLeftWidth) + Number.parseFloat(style.borderRightWidth);
  Object.assign(copy.style, {
    position: "absolute",
    top: "0",
    left: "0",
    visibility: "hidden",
    boxSizing: "border-box",
    borderStyle: "solid",
    width: multiline ? `${field.clientWidth + (borders || 0)}px` : "max-content",
    whiteSpace: multiline ? "pre-wrap" : "pre",
    overflowWrap: "break-word",
  });
  const mark = document.createElement("span");
  // The rest of its word, so that the word wraps as it does in the field.
  mark.textContent = /^\S*/.exec(field.value.slice(index))?.[0] || "\u200b";
  copy.append(field.value.slice(0, index), mark);
  document.body.append(copy);
  const first = mark.getClientRects()[0];
  const origin = copy.getBoundingClientRect();
  copy.remove();

  const box = field.getBoundingClientRect();
  const within = (v: number, min: number, max: number) => Math.min(Math.max(v, min), max);
  const x = box.left + (first?.left ?? 0) - origin.left - field.scrollLeft;
  const y = box.top + (first?.top ?? 0) - origin.top - field.scrollTop;
  const height = first?.height ?? 0;
  return new DOMRect(
    within(x, box.left, box.right),
    within(y, box.top, Math.max(box.top, box.bottom - height)),
    0,
    height,
  );
}

/**
 * Puts `text` in place of what stands from `from` to `to`, as if typed: the browser's own undo takes
 * it back, and the field's input event tells its form. The caret ends behind it. A field has no maxlength,
 * which would cut it: a form counts and refuses instead.
 */
export function replaceText(field: Field, from: number, to: number, text: string): boolean {
  field.focus();
  field.setSelectionRange(from, to);
  // Nothing else goes into a field's undo history.
  return document.execCommand("insertText", false, text);
}

let pasting = false;

/** Whether the input event at hand is pasteText's: the browser calls it typing. */
export const isPasting = () => pasting;

/** replaceText for a text of somebody else's, which like a paste opens no list and is never changed. */
export function pasteText(field: Field, from: number, to: number, text: string): boolean {
  pasting = true;
  try {
    return replaceText(field, from, to, text); // its input event comes before it returns
  } finally {
    pasting = false;
  }
}
