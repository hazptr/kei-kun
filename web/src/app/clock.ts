import { useSyncExternalStore } from "react";

/** How often what the dashboard says relative to now moves on. */
export const clockMs = 30_000;

/** One timer for every component showing a relative time, running while there is one. */
function createClock() {
  const listeners = new Set<() => void>();
  let ticks = 0;
  let timer: number | undefined;
  return {
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      timer ??= window.setInterval(() => {
        ticks++;
        for (const l of listeners) {
          l();
        }
      }, clockMs);
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          window.clearInterval(timer);
          timer = undefined;
        }
      };
    },
    ticks: () => ticks,
  };
}

const clock = createClock();

/**
 * The time now, for what is said relative to it. The component renders again every clockMs, with
 * every other one; the time itself is read at each render, so a row that has just come is never in
 * the future.
 */
export function useNow(): number {
  useSyncExternalStore(clock.subscribe, clock.ticks);
  return Date.now();
}
