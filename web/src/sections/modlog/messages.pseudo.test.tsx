import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import type { MessageEntry, Messages } from "@/api/gen/modlog";
import { fileSize } from "@/app/message-model";
import { answering, me, person, renderApp, sectionOf } from "@/test/app";
import { expectNoEnglish, renderedTexts } from "@/test/pseudo";
import { entry as fixture, general } from "./fixtures";
import { section } from "./routes";

const sora = "1188000000000000101";
const at = new Date(2026, 11, 13, 16, 27).toISOString();

const entry = (over: Partial<MessageEntry>) =>
  fixture({ authorId: sora, bulk: true, content: "free nitro here", sentAt: at, at, ...over });

describe("messages page in en-XA", () => {
  it("leaves no English", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: new Date(2026, 11, 13, 18, 0) });
    const page: Messages = {
      items: [
        entry({
          id: 2,
          kind: "edited",
          content: "meet at eight",
          after: "meet at nine",
          attachments: [
            {
              id: "9",
              filename: "off.txt",
              url: "https://cdn.discordapp.com/attachments/1/2/off.txt?ex=1&is=1&hm=a",
              size: 18_000,
              contentType: "text/plain",
              expiresAt: null,
              copy: null,
            },
          ],
          afterAttachments: [],
        }),
        entry({
          id: 1,
          attachments: [
            {
              id: "1",
              filename: "build.log",
              url: "https://cdn.discordapp.com/attachments/1/2/build.log?ex=1&is=1&hm=a",
              size: 18_000,
              contentType: "text/plain",
              expiresAt: new Date(2026, 11, 12).toISOString(),
              copy: null,
            },
            ...(["too_large", "removed", "stored"] as const).map((state, i) => ({
              id: `${i + 2}`,
              filename: `f${i}.png`,
              url: "https://cdn.discordapp.com/attachments/1/2/f.png?ex=1&is=1&hm=a",
              size: 18_000,
              contentType: "image/png",
              expiresAt: new Date(2026, 11, 12).toISOString(),
              copy: { state, url: "/f", size: 3_000_000, kind: "image" },
            })),
          ],
        }),
      ],
      next: "",
      from: new Date(2026, 11, 6, 18, 0).toISOString(),
      threads: {},
      people: { [sora]: person(sora, "sora", { left: true }) },
    };
    const channel = { id: general, name: "general", type: 0, position: 0, parentId: null };
    const { api } = answering(
      me({
        sections: [sectionOf("modlog", "Logging")],
        caps: ["dashboard.use", "modlog.files.remove"],
      }),
      (path) => (path.endsWith("/channels") ? { channels: [channel] } : page),
    );
    const { user } = renderApp(api, { path: "/m/modlog/messages", sections: [section] });
    await screen.findByRole("heading", { name: "Logging", level: 1 });
    await screen.findByText("build.log");
    const time = new Date(at).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
    // Data shown as it comes: the server's section title, names, text, files, times.
    const data = [
      "Messages",
      "Rowan",
      "Logging",
      "Helper",
      "sora",
      "#general",
      "free nitro here",
      "meet at",
      "eight",
      "nine",
      "build.log",
      "off.txt",
      "f0.png",
      "f1.png",
      "f2.png",
      fileSize(18_000),
      time,
    ];
    expectNoEnglish(renderedTexts(), data);
    await user.click(screen.getByRole("button", { name: /f2\.png/ }));
    expectNoEnglish(renderedTexts(), data);
  });
});
