import { GitPullRequest } from "lucide-react";
import { Navigate } from "react-router";
import type { Section } from "@/app/sections";
import { SetupPage } from "./setup";

/** The GitHub section: the account issues are filed as, its repositories and their forms. */
export const section: Section = {
  name: "github",
  icon: GitPullRequest,
  routes: [
    { index: true, element: <Navigate to="setup" replace /> },
    { path: "setup", element: <SetupPage /> },
  ],
};
