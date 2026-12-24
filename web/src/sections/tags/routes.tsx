import { Tags } from "lucide-react";
import type { Section } from "@/app/sections";
import { NewTagPage } from "./create";
import { ImportPage } from "./import";
import { TagsPage } from "./list";
import { capImport } from "./model";
import { TagPage } from "./tag";

/** Tags: the list, a new tag, the import (tags.import) and a tag, for all staff. */
export const section: Section = {
  name: "tags",
  icon: Tags,
  tabs: [
    { path: "list", label: "tags.title", page: TagsPage },
    { path: "import", label: "tags.import", cap: capImport, page: ImportPage },
  ],
  routes: [
    { path: "new", element: <NewTagPage /> },
    { path: ":id", element: <TagPage /> },
  ],
};
