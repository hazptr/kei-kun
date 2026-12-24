import { screen } from "@testing-library/react";
import { afterEach, describe, it, vi } from "vitest";
import type { MessageEntry, Messages } from "@/api/gen/modlog";
import { fileSize } from "@/app/message-model";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const sora = "1188000000000000101";
const general = "1200000000000000010";
const at = new Date(2026, 11, 13, 16, 27).toISOString();

function entry(over: Partial<MessageEntry>): MessageEntry {
  return {
    id: 1,
    kind: "deleted",
    messageId: "1300000000000000001",
    channelId: general,
    parentId: null,
    authorId: sora,
    cached: true,
    bulk: true,
    content: "free nitro here",
    after: null,
    attachments: [],
    afterAttachments: null,
    sentAt: at,
    at,
    jump: `https://discord.com/channels/1/${general}`,
    ...over,
  };
}

afterEach(() => {
  vi.useRealTimers();
});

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
      people: { [sora]: { id: sora, name: "sora", avatar: "", left: true } },
    };
    const { user } = renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(
            me({
              sections: [{ name: "modlog", title: "Messages", cap: "dashboard.use" }],
              caps: ["dashboard.use", "modlog.files.remove"],
            }),
          ),
        get: <T,>(path: string) =>
          Promise.resolve(
            (path.endsWith("/channels")
              ? {
                  channels: [
                    { id: general, name: "general", type: 0, position: 0, parentId: null },
                  ],
                }
              : page) as T,
          ),
      }),
      { path: "/m/modlog/messages", sections: [section] },
    );
    await screen.findByRole("heading", { name: pseudo("Messages"), level: 1 });
    await screen.findByText("build.log");
    const time = new Date(at).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
    // Data shown as it comes: the server's section title, names, text, files, times.
    const data = [
      "Messages",
      "Rowan",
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
