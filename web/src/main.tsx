import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createBrowserRouter } from "react-router";
import { App } from "./app/App";
import { createApi } from "./app/api";
import { createQueryClient } from "./app/query";
import { appRoutes } from "./app/routes";
import { sections } from "./app/sections";
import "./index.css";

const root = document.getElementById("root");
if (root === null) {
  throw new Error("index.html has no #root element");
}
createRoot(root).render(
  <StrictMode>
    <App
      api={createApi()}
      queryClient={createQueryClient()}
      router={createBrowserRouter(appRoutes(sections))}
      sections={sections}
    />
  </StrictMode>,
);
