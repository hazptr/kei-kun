import { Tags } from "lucide-react";
import type { Section } from "@/app/sections";
import { NewTagPage } from "./create";
import { ImportPage } from "./import";
import { TagsPage } from "./list";
import { TagPage } from "./tag";

/** The Tags section: the list, a new tag, the import (tags.import) and a tag, for all staff. */
export const section: Section = {
  name: "tags",
  icon: Tags,
  routes: [
    { index: true, element: <TagsPage /> },
    { path: "new", element: <NewTagPage /> },
    { path: "import", element: <ImportPage /> },
    { path: ":id", element: <TagPage /> },
  ],
};
