// What counts as a person using the page. Not scroll events, which a page growing or shrinking under
// a poll sends too: scrolling starts with a wheel, a touch, a key or a press on the scrollbar.
const inputEvents = ["pointerdown", "keydown", "wheel", "touchstart"] as const;

/** Counts the person's input anywhere on the page, for as long as it is open. Loading it counts. */
export function countInput(target: EventTarget = window): () => number {
  let inputs = 1;
  for (const type of inputEvents) {
    target.addEventListener(
      type,
      () => {
        inputs++;
      },
      { capture: true, passive: true },
    );
  }
  return () => inputs;
}
