import { describe, expect, it } from "vitest";
import { type FileInfo, fileView, onCdn } from "./message-model";

describe("attachments", () => {
  const file = (over: Partial<FileInfo> = {}): FileInfo => ({
    id: "1",
    filename: "shot.png",
    url: "https://cdn.discordapp.com/attachments/1/2/shot.png?ex=6760c2a0&is=1&hm=abc",
    size: 245_000,
    contentType: "image/png",
    expiresAt: "2026-12-14T00:00:00Z",
    ...over,
  });
  const now = Date.parse("2026-12-13T00:00:00Z");

  it("previews an image on the CDN until its link expires or it fails to load", () => {
    expect(fileView(file(), now, false)).toBe("image");
    expect(fileView(file({ expiresAt: null }), now, false)).toBe("image");
    expect(fileView(file(), now, true)).toBe("expired");
    expect(fileView(file({ expiresAt: "2026-12-12T23:59:59Z" }), now, false)).toBe("expired");
  });

  it("links files, and images off the CDN", () => {
    expect(fileView(file({ contentType: "text/plain", filename: "log.txt" }), now, false)).toBe(
      "file",
    );
    expect(
      fileView(file({ url: "https://media.discordapp.net/attachments/1/2/shot.png" }), now, false),
    ).toBe("file");
  });

  it("takes only https on cdn.discordapp.com as an image host", () => {
    expect(onCdn("https://cdn.discordapp.com/a.png")).toBe(true);
    expect(onCdn("http://cdn.discordapp.com/a.png")).toBe(false);
    expect(onCdn("https://cdn.discordapp.com:8443/a.png")).toBe(false);
    expect(onCdn("https://cdn.discordapp.com.evil.example/a.png")).toBe(false);
    expect(onCdn("not a url")).toBe(false);
  });
});
