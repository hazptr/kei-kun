import type { KeyboardEvent } from "react";

/** Whether an input method takes the key: Safari ends the composition before the Enter that ended it,
 * which is told by its code alone. */
export function inComposition(e: KeyboardEvent): boolean {
  return e.nativeEvent.isComposing || e.keyCode === 229;
}
