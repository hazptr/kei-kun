import { describe, expect, it } from "vitest";
import datesJson from "../../../../internal/tags/tagdate/testdata/dates.json?raw";
import { fillEmbed, fillPlaceholders } from "./placeholders";

const who = { id: "1", name: "*Ann*", avatar: "https://cdn.example/a.png", now: 1797156000500 };

describe("the preview's placeholders", () => {
  it.each([
    ["{user} {mention} {avatar}", "\\*Ann\\* <@1> https://cdn.example/a.png"],
    ["{channel} {args} {args_url}", "{channel} {args} {args_url}"],
    ["{date}", "<t:1797156000:D>"],
    ["{args: all of you }", "all of you"],
    ["{args_url:a_b c/ü}", "a%5Fb%20c%2F%C3%BC"],
    ["{random: a |b}", "a"],
    // As written: one choice, a placeholder inside another, another bot's.
    ["{random:a,b} {random:a} {if({args}==x):y}", "{random:a,b} {random:a} {if({args}==x):y}"],
    ["{args:{date}}", "{args:<t:1797156000:D>}"],
    ["{User} {date:x}", "{User} {date:x}"],
  ])("fills %j", (text, want) => {
    expect(fillPlaceholders(text, who, true)).toBe(want);
  });

  // The bot's cases (TestDates in internal/tags).
  const dates: readonly { text: string; at: string; body: string; plain: string }[] =
    JSON.parse(datesJson);
  it.each(dates)("shows the date in $text as the bot does", ({ text, at, body, plain }) => {
    const then = { ...who, now: Date.parse(at) + 999 };
    const embed = {
      title: text,
      description: text,
      url: text,
      fields: [{ name: text, value: text }],
      author: { name: text, icon_url: text },
      footer: { text, icon_url: text },
    };
    expect(fillPlaceholders(text, then, true)).toBe(body);
    expect(fillEmbed(embed, then, true)).toEqual({
      title: body,
      description: body,
      url: body,
      fields: [{ name: body, value: body }],
      author: { name: plain, icon_url: body },
      footer: { text: plain, icon_url: body },
    });
    expect(fillEmbed(embed, then, false)).toEqual(embed);
  });

  it("shows a name as it is only where no Markdown shows", () => {
    const embed = {
      title: "{user}",
      description: "{user}",
      fields: [{ name: "{user}", value: "{user}" }],
      author: { name: "{user}" },
      footer: { text: "{user}" },
    };
    const escaped = "a\\_b\\*";
    expect(fillEmbed(embed, { ...who, name: "a_b*" }, false)).toEqual({
      title: escaped,
      description: escaped,
      fields: [{ name: escaped, value: escaped }],
      author: { name: "a_b*" },
      footer: { text: "a_b*" },
    });
  });

  it("fills only the first ones for a tag that needs review", () => {
    expect(fillPlaceholders("{user} {date} {args:x} {random:a|b}", who, false)).toBe(
      "\\*Ann\\* {date} {args:x} {random:a|b}",
    );
  });

  it("fills every text and link of an embed", () => {
    const text = "{args:x}";
    expect(
      fillEmbed(
        {
          title: text,
          description: text,
          url: text,
          color: 1,
          fields: [{ name: text, value: text, inline: true }],
          author: { name: text, icon_url: text },
          footer: { text, icon_url: text },
          image: { url: text },
          thumbnail: { url: text },
        },
        who,
        true,
      ),
    ).toEqual({
      title: "x",
      description: "x",
      url: "x",
      color: 1,
      fields: [{ name: "x", value: "x", inline: true }],
      author: { name: "x", icon_url: "x" },
      footer: { text: "x", icon_url: "x" },
      image: { url: "x" },
      thumbnail: { url: "x" },
    });
  });
});
