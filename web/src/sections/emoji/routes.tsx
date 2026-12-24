import { Smile } from "lucide-react";
import type { Section } from "@/app/sections";
import { EmojiPage } from "./page";

/** Emoji (ADR 0022): the server's emoji and slots for all staff; Add (Paste, Upload) for
 * emoji.add. */
export const section: Section = {
  name: "emoji",
  icon: Smile,
  tabs: [{ path: "list", label: "emoji.title", page: EmojiPage }],
};
