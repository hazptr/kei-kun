import { Megaphone } from "lucide-react";
import type { Section } from "@/app/sections";
import { DraftsPage, EndedPage, UpPage } from "./list";
import { NewUpdatePage, UpdatePage } from "./update";

/** Status updates: those that are up, the drafts and the ended ones, all of it under updates.manage. */
export const section: Section = {
  name: "updates",
  icon: Megaphone,
  tabs: [
    { path: "up", label: "updates.up", page: UpPage },
    { path: "drafts", label: "updates.drafts", page: DraftsPage },
    { path: "ended", label: "updates.ended", page: EndedPage },
  ],
  routes: [
    { path: "new", element: <NewUpdatePage /> },
    { path: ":id", element: <UpdatePage /> },
  ],
};
