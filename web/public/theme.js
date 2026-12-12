// Sets the theme before the first paint: the choice the app stored (src/app/theme.tsx, same key),
// dark when there is none; "system" follows the OS. A file loaded by a blocking classic script,
// since the CSP allows script only from 'self', never inline.
(() => {
  let theme = "dark";
  try {
    const stored = window.localStorage.getItem("kei-kun-theme");
    if (stored === "light" || stored === "system") {
      theme = stored;
    }
  } catch {
    // Storage refused: the default.
  }
  const light =
    theme === "light" ||
    (theme === "system" && window.matchMedia("(prefers-color-scheme: light)").matches);
  const root = document.documentElement;
  root.classList.toggle("dark", !light);
  root.style.colorScheme = light ? "light" : "dark";
})();
