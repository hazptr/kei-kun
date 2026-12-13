import { MessageSquareText } from "lucide-react";
import type { Section } from "@/app/sections";
import { MemberHeader, MemberMessages, MemberTimeline } from "./member";
import { MessagesIndex, MessagesPage } from "./page";

/**
 * The Messages section: the recorded deletes and edits at /m/modlog/messages; the member page's
 * header, timeline and messages.
 */
export const section: Section = {
  name: "modlog",
  icon: MessageSquareText,
  memberPanels: [
    { id: "person", title: "member.title", place: "header", component: MemberHeader },
    {
      id: "timeline",
      title: "member.timeline",
      place: "side",
      order: 10,
      component: MemberTimeline,
    },
    {
      id: "messages",
      title: "member.messages",
      place: "main",
      order: 20,
      component: MemberMessages,
    },
  ],
  routes: [
    { index: true, element: <MessagesIndex /> },
    { path: "messages", element: <MessagesPage /> },
  ],
};
