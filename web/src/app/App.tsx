import { type QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { DataRouter } from "react-router";
import { RouterProvider } from "react-router/dom";
import { type Api, ApiContext } from "./api";
import { BrandHead } from "./brand";
import { AppErrorBoundary } from "./routes";
import { type Section, SectionsContext } from "./sections";
import { ThemeProvider } from "./theme";

interface AppProps {
  readonly api: Api;
  readonly queryClient: QueryClient;
  readonly router: DataRouter;
  readonly sections: readonly Section[];
}

/** The app with its providers; main.tsx passes the real client and router, tests fakes. */
export function App({ api, queryClient, router, sections }: AppProps) {
  return (
    <AppErrorBoundary>
      <ApiContext value={api}>
        <QueryClientProvider client={queryClient}>
          <BrandHead />
          <ThemeProvider>
            <SectionsContext value={sections}>
              <RouterProvider router={router} />
            </SectionsContext>
          </ThemeProvider>
        </QueryClientProvider>
      </ApiContext>
    </AppErrorBoundary>
  );
}
