import { Tags } from "lucide-react";
import type { Section } from "@/app/sections";
import { NewTagPage } from "./create";
import { TagsPage } from "./list";
import { TagPage } from "./tag";

/** The Tags section: the list, a new tag and a tag, for all staff. */
export const section: Section = {
  name: "tags",
  icon: Tags,
  routes: [
    { index: true, element: <TagsPage /> },
    { path: "new", element: <NewTagPage /> },
    { path: ":id", element: <TagPage /> },
  ],
};
