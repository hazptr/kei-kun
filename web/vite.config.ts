import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import type { Plugin } from "vite";
import { defineConfig } from "vitest/config";

// The bot's dashboard listener in development (DASHBOARD_LISTEN's default).
const bot = "http://127.0.0.1:8080";

const pseudoTests = "src/**/*.pseudo.test.tsx";

// The CSP's script-src 'self' has no nonce or hash: a built page with an inline script would not run
// in the dashboard, so the build fails instead. Dev is exempt (the React refresh preamble is inline).
function noInlineScript(): Plugin {
  return {
    name: "no-inline-script",
    apply: "build",
    transformIndexHtml: {
      order: "post",
      handler(html, ctx) {
        for (const tag of html.match(/<script\b[^>]*>/gi) ?? []) {
          if (!/\ssrc=/i.test(tag)) {
            throw new Error(
              `${ctx.filename}: inline script ${tag}; the CSP allows only src scripts`,
            );
          }
        }
        return html;
      },
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), noInlineScript()],
  resolve: {
    // "@/…" imports (shadcn's layout) from tsconfig.json's paths.
    tsconfigPaths: true,
  },
  server: {
    host: "127.0.0.1",
    port: 5173,
    strictPort: true,
    // Tests read files of the repository. Vitest's module cache skips the step that allows one of
    // them when only that file changed.
    fs: { allow: [".."] },
    // changeOrigin stays off: the bot's host check and cookies expect the Vite origin
    // (DASHBOARD_BASE_URL=http://localhost:5173), so the Host header passes through.
    proxy: {
      "/api": { target: bot, changeOrigin: false },
      "/auth": { target: bot, changeOrigin: false },
      "/favicon.png": { target: bot, changeOrigin: false },
      "/privacy": { target: bot, changeOrigin: false },
    },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    rolldownOptions: {
      output: {
        // The notices of what is copied into the source (emoji-data.ts) go along with it.
        comments: { legal: true },
        // Dependencies apart from the app, cached across app-only releases: React and the router
        // (which move together) in one chunk, the rest in another.
        codeSplitting: {
          groups: [
            {
              name: "react",
              test: /node_modules[\\/](react|react-dom|react-router|scheduler)[\\/]/,
              priority: 2,
            },
            { name: "vendor", test: /node_modules/, priority: 1 },
          ],
        },
      },
    },
  },
  test: {
    environment: "jsdom",
    // The files of a worker share its window and modules, which take longer to load than most
    // files to run. What a test changes there is undone after it, here and in src/test/setup.ts.
    isolate: false,
    // More than these and they only wait for each other: slower, and each test up to three times.
    maxWorkers: Math.max(1, Math.min(8, navigator.hardwareConcurrency - 1)),
    restoreMocks: true,
    projects: [
      {
        extends: true,
        test: {
          name: "app",
          include: ["src/**/*.test.{ts,tsx}"],
          exclude: [pseudoTests],
          setupFiles: ["src/test/setup.ts"],
        },
      },
      // With every message in en-XA: what is left in English didn't come from strings.ts.
      {
        extends: true,
        test: {
          name: "pseudo",
          include: [pseudoTests],
          setupFiles: ["src/test/setup.ts", "src/test/pseudo-setup.ts"],
        },
      },
    ],
    // A test is done in under a second; on a busy machine the default 5 s run out.
    testTimeout: 30_000,
  },
});
