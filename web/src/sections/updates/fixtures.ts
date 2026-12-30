import type { Channels, Extension, Row, Update, Updates } from "@/api/gen/updates";
import { answering, feature, person, rowan, type Sent, sectionOf, staff } from "@/test/app";
import { extensionsPath, statePath } from "./model";

// The status updates tests' data and fake API.

export const base = "/api/m/updates";
export const list = `${base}/updates`;

export const sora = "1188000000000000101";
export const help = "1188000000000000201";
export const uuid = "4c1d7e02-91ab-4f3e-8a55-0b6d2c9e7f10";
export const one = `${list}/${uuid}`;
export const page = `/m/updates/${uuid}`;
export const postUrl = "https://discord.com/channels/1/1188000000000000202/7";
export const createdAt = "2026-12-12T09:00:00Z";
export const postedAt = "2026-12-13T17:30:00Z";
export const editedAt = "2026-12-13T17:40:00Z";
export const endedAt = "2026-12-13T17:50:00Z";
export const updated = "2026-12-13T17:40:00.123456Z";

export function extension(over: Partial<Extension> = {}): Extension {
  return {
    pkg: "all.alpha",
    name: "Alpha",
    lang: "all",
    version: "1.4.10",
    listed: true,
    shown: "Alpha 1.4.10",
    room: 29,
    ...over,
  };
}

export const beta = extension({
  pkg: "en.beta",
  name: "Beta",
  lang: "en",
  version: "1.4.3",
  shown: "Beta 1.4.3",
});

export function row(over: Partial<Row> = {}): Row {
  return {
    id: uuid,
    title: "Alpha is down",
    names: ["Alpha", "Gamma"],
    status: "up",
    unpublished: false,
    outdated: false,
    updatedAt: updated,
    ...over,
  };
}

export function rowsOf(...items: Row[]): Updates {
  return { items, next: "" };
}

export function update(over: Partial<Update> = {}): Update {
  return {
    id: uuid,
    input: {
      title: "Alpha is down",
      text: "The site is moving.",
      extensions: ["all.alpha"],
      names: ["Gamma"],
      short: "Wait for the site.",
      publish: true,
    },
    extensions: [extension()],
    listedNames: [],
    status: "up",
    unpublished: false,
    outdated: false,
    news: true,
    published: true,
    problem: "",
    url: postUrl,
    linked: [],
    createdAt,
    createdBy: sora,
    editedAt,
    editedBy: rowan,
    postedAt,
    endedAt: null,
    endedBy: null,
    updatedAt: updated,
    people: { [sora]: person(sora, "sora"), [rowan]: person(rowan, "Rowan") },
    ...over,
  };
}

/** A draft that was never posted. */
export function draft(over: Partial<Update> = {}): Update {
  return update({
    status: "draft",
    news: false,
    published: false,
    url: "",
    editedAt: null,
    editedBy: null,
    postedAt: null,
    ...over,
  });
}

export function channels(over: Partial<Channels> = {}): Channels {
  return {
    channels: [{ id: help, name: "help", type: 0, position: 0, parentId: null }],
    target: { name: "news", news: true, missing: [] },
    room: 50,
    updated: "Updated",
    ...over,
  };
}

/** The API of a viewer who may manage updates; */
export function updatesApi(
  gets: Record<string, unknown>,
  answer?: (s: Sent) => unknown,
  mode = "on",
) {
  const title = "Status updates";
  const viewer = {
    ...staff([sectionOf("updates", title)], ["updates.manage"]),
    features: [feature({ name: "updates", title, mode })],
  };
  const all: Record<string, unknown> = {
    [`${base}/channels`]: channels(),
    [statePath("up")]: rowsOf(),
    [statePath("draft")]: rowsOf(),
    [statePath("ended")]: rowsOf(),
    [extensionsPath("")]: { items: [extension(), beta] },
  };
  return answering(viewer, (path) => gets[path] ?? all[path], answer);
}
