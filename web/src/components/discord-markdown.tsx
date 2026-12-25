import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useNow } from "@/app/clock";
import { nameOf, type People, useNames } from "@/app/people";
import { useSession } from "@/app/session";
import { relativeTime, t } from "@/app/strings";
import {
  fullRules,
  type MdNode,
  type MdRules,
  mentionedIds,
  parseMarkdown,
  plainText,
  type TimeStyle,
} from "./discord-markdown-model";
import { colorHex } from "./embed-model";

// Discord's Markdown as Discord shows it, for the previews. The text becomes elements through its
// tree, so no HTML in it is ever read as such.

/** Something a mention names: a role or a channel. */
interface Named {
  readonly id: string;
  readonly name: string;
}

/** The names mentions show; an ID none has shows as itself. */
export interface MentionNames {
  readonly people?: People;
  readonly roles?: readonly (Named & { readonly color?: number })[] | undefined;
  readonly channels?: readonly Named[] | undefined;
}

/** `known` with the viewer and the members `texts` mention, those looked up through the member search. */
export function useMentionNames(texts: readonly string[], known: MentionNames): MentionNames {
  const { user } = useSession().me;
  const ids = mentionedIds(texts).users;
  const given = known.people;
  const people = useMemo<People>(
    () => ({ [user.id]: { id: user.id, name: user.name, avatar: "", left: false }, ...given }),
    [user.id, user.name, given],
  );
  return { ...known, people: useNames(ids, people, true) };
}

/** `text` as Discord shows it, in the element around it. */
export function Markdown({
  text,
  rules = fullRules,
  names,
}: {
  readonly text: string;
  readonly rules?: MdRules;
  readonly names: MentionNames;
}) {
  const nodes = useMemo(() => parseMarkdown(text, rules), [text, rules]);
  return <Nodes nodes={nodes} names={names} />;
}

function Nodes({
  nodes,
  names,
}: {
  readonly nodes: readonly MdNode[];
  readonly names: MentionNames;
}) {
  return nodes.map((n, i) => (
    // biome-ignore lint/suspicious/noArrayIndexKey: a parsed text's parts have only their place
    <Node key={i} node={n} names={names} />
  ));
}

const headings = { 1: "font-bold text-xl", 2: "font-bold text-lg", 3: "font-bold text-base" };

function Node({ node, names }: { readonly node: MdNode; readonly names: MentionNames }): ReactNode {
  switch (node.type) {
    case "text":
      return node.text;
    case "code":
      return (
        <code className="rounded bg-muted px-1 py-0.5 font-mono text-[0.85em]">{node.text}</code>
      );
    case "block":
      return (
        <pre className="my-1 whitespace-pre-wrap break-words rounded border bg-muted p-2 font-mono text-xs">
          <code>{node.text}</code>
        </pre>
      );
    case "time":
      return <Time seconds={node.seconds} style={node.style} />;
    case "tagged":
      return <Mention>{node.text}</Mention>;
    case "user":
      return <Mention>{`@${nameOf(names.people ?? {}, node.id)}`}</Mention>;
    case "role":
      return (
        <Mention color={names.roles?.find((r) => r.id === node.id)?.color}>
          {`@${named(names.roles, node.id)}`}
        </Mention>
      );
    case "channel":
      return <Mention>{`#${named(names.channels, node.id)}`}</Mention>;
    case "emoji":
      return (
        <img
          src={`https://cdn.discordapp.com/emojis/${node.id}.${node.moves ? "gif" : "png"}?size=48`}
          alt={`:${node.name}:`}
          className="inline size-5 object-contain align-text-bottom"
        />
      );
    case "list":
      return <List list={node} names={names} />;
    default:
      return <Marked node={node} names={names} />;
  }
}

/** A node around others. */
function Marked({
  node,
  names,
}: {
  readonly node: Extract<MdNode, { readonly children: readonly MdNode[] }>;
  readonly names: MentionNames;
}) {
  const inner = <Nodes nodes={node.children} names={names} />;
  switch (node.type) {
    case "bold":
      return <strong className="font-bold">{inner}</strong>;
    case "italic":
      return <em>{inner}</em>;
    case "underline":
      return <u>{inner}</u>;
    case "strike":
      return <s>{inner}</s>;
    case "spoiler":
      return <Spoiler text={plainText(node.children)}>{inner}</Spoiler>;
    case "link":
      return (
        <a
          href={node.href}
          title={node.masked ? node.href : undefined}
          target="_blank"
          rel="noopener noreferrer"
          className="break-words rounded-xs text-primary underline underline-offset-2 outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
        >
          {inner}
        </a>
      );
    case "heading":
      return <div className={headings[node.level]}>{inner}</div>;
    case "subtext":
      return <div className="text-muted-foreground text-xs">{inner}</div>;
    case "quote":
      return <blockquote className="border-l-4 pl-3">{inner}</blockquote>;
  }
}

function List({
  list,
  names,
}: {
  readonly list: Extract<MdNode, { readonly type: "list" }>;
  readonly names: MentionNames;
}) {
  const items = list.items.map((nodes, i) => (
    // biome-ignore lint/suspicious/noArrayIndexKey: a parsed list's items have only their place
    <li key={i}>
      <Nodes nodes={nodes} names={names} />
    </li>
  ));
  return list.start === null ? (
    <ul className="list-disc pl-5">{items}</ul>
  ) : (
    <ol start={list.start} className="list-decimal pl-6">
      {items}
    </ol>
  );
}

function named(list: readonly Named[] | undefined, id: string): string {
  return list?.find((x) => x.id === id)?.name ?? id;
}

/** `color` is a role's (RGB); its text leans to the page's so that it can be read on it. */
function Mention({
  color,
  children,
}: {
  readonly color?: number | undefined;
  readonly children: string;
}) {
  const rgb = colorHex(color);
  return (
    <span
      style={
        rgb === ""
          ? undefined
          : {
              color: `color-mix(in oklab, ${rgb} 40%, var(--foreground))`,
              backgroundColor: `color-mix(in oklab, ${rgb} 15%, transparent)`,
            }
      }
      className="break-words rounded bg-indigo-500/15 px-0.5 font-medium text-indigo-700 dark:text-indigo-300"
    >
      {children}
    </span>
  );
}

/** Hidden until pressed; `text` holds its place meanwhile. */
function Spoiler({ text, children }: { readonly text: string; readonly children: ReactNode }) {
  const [shown, setShown] = useState(false);
  const content = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    if (shown) {
      content.current?.focus(); // the button that was here had it
    }
  }, [shown]);
  if (shown) {
    return (
      <span ref={content} tabIndex={-1} className="rounded bg-muted outline-none">
        {children}
      </span>
    );
  }
  return (
    <button
      type="button"
      aria-label={t("markdown.spoiler")}
      onClick={() => setShown(true)}
      className="cursor-pointer select-none whitespace-pre-wrap break-words rounded bg-foreground/80 text-left text-transparent outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
    >
      {text === "" ? "   " : text}
    </button>
  );
}

const day = { year: "numeric", month: "long", day: "numeric" } as const;
const minute = { hour: "numeric", minute: "2-digit" } as const;

const timeFormats: Readonly<Record<Exclude<TimeStyle, "R">, Intl.DateTimeFormatOptions>> = {
  t: minute,
  T: { ...minute, second: "2-digit" },
  d: { year: "numeric", month: "2-digit", day: "2-digit" },
  D: day,
  f: { ...day, ...minute },
  F: { weekday: "long", ...day, ...minute },
};

/** A time in the viewer's zone, as Discord shows it in each reader's. */
function Time({ seconds, style }: { readonly seconds: number; readonly style: TimeStyle }) {
  const now = useNow();
  const at = new Date(seconds * 1000);
  const text =
    style === "R"
      ? relativeTime(at.toISOString(), now)
      : at.toLocaleString(undefined, timeFormats[style]);
  return (
    <time
      dateTime={at.toISOString()}
      title={at.toLocaleString(undefined, timeFormats.F)}
      className="rounded bg-muted px-0.5"
    >
      {text}
    </time>
  );
}
