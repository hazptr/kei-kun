import { Send } from "lucide-react";
import type { Section } from "@/app/sections";
import { MessagesPage } from "./list";
import { MessagePage, NewMessagePage } from "./message";

/** Bot messages: what staff sent through the bot, all of it under botmsg.send. */
export const section: Section = {
  name: "botmsg",
  icon: Send,
  tabs: [{ path: "sent", label: "botmsg.sent", page: MessagesPage }],
  routes: [
    { path: "new", element: <NewMessagePage /> },
    { path: ":id", element: <MessagePage /> },
  ],
};
