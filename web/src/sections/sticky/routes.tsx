import { Pin } from "lucide-react";
import type { Section } from "@/app/sections";
import { StickiesPage } from "./list";
import { NewStickyPage, StickyPage } from "./sticky";

/** Sticky messages: the stickies and one channel's, for all staff; changes need
 * sticky.manage. */
export const section: Section = {
  name: "sticky",
  icon: Pin,
  tabs: [{ path: "list", label: "sticky.stickies", page: StickiesPage }],
  routes: [
    { path: "new", element: <NewStickyPage /> },
    { path: ":channel", element: <StickyPage /> },
  ],
};
