import { MessageSquareText } from "lucide-react";
import type { Section } from "@/app/sections";
import { MessagesIndex, MessagesPage } from "./page";

/** The Messages section: the recorded deletes and edits at /m/modlog/messages. */
export const section: Section = {
  name: "modlog",
  icon: MessageSquareText,
  routes: [
    { index: true, element: <MessagesIndex /> },
    { path: "messages", element: <MessagesPage /> },
  ],
};
