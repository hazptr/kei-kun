import { createContext, type ReactNode, useContext, useEffect, useMemo, useState } from "react";

export type Theme = "dark" | "light" | "system";

export const themes: readonly Theme[] = ["dark", "light", "system"];

const storageKey = "kei-kun-theme";
const prefersLight = "(prefers-color-scheme: light)";

/** The stored choice; dark when nothing (or something unknown) is stored. */
export function readTheme(): Theme {
  try {
    const v = window.localStorage.getItem(storageKey);
    return v === "light" || v === "system" ? v : "dark";
  } catch {
    return "dark";
  }
}

function storeTheme(theme: Theme): void {
  try {
    window.localStorage.setItem(storageKey, theme);
  } catch {
    // Storage refused (private mode, quota): the choice lasts for this page only.
  }
}

/**
 * Sets the dark class and color-scheme on <html>. index.html starts with the dark class, so the
 * default needs no script before the bundle (the CSP allows none inline); main.tsx calls this
 * before the first render.
 */
export function applyTheme(theme: Theme): void {
  const light =
    theme === "light" || (theme === "system" && window.matchMedia(prefersLight).matches);
  const root = document.documentElement;
  root.classList.toggle("dark", !light);
  root.style.colorScheme = light ? "light" : "dark";
}

interface ThemeState {
  readonly theme: Theme;
  readonly setTheme: (theme: Theme) => void;
}

const ThemeContext = createContext<ThemeState | null>(null);

export function ThemeProvider({ children }: { readonly children: ReactNode }) {
  const [theme, setThemeState] = useState<Theme>(readTheme);

  useEffect(() => {
    applyTheme(theme);
    if (theme !== "system") {
      return;
    }
    const mql = window.matchMedia(prefersLight);
    const onChange = () => applyTheme("system");
    mql.addEventListener("change", onChange);
    return () => mql.removeEventListener("change", onChange);
  }, [theme]);

  const value = useMemo<ThemeState>(
    () => ({
      theme,
      setTheme: (t) => {
        storeTheme(t);
        setThemeState(t);
      },
    }),
    [theme],
  );
  return <ThemeContext value={value}>{children}</ThemeContext>;
}

export function useTheme(): ThemeState {
  const state = useContext(ThemeContext);
  if (state === null) {
    throw new Error("useTheme outside ThemeProvider");
  }
  return state;
}
