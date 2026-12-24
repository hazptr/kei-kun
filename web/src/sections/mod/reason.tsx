import { useChannelNames } from "@/components/post-text/mentions";
import { channelsKey, channelsPath } from "./channels-model";

const channels = { key: channelsKey, path: channelsPath };
const mention = /<#(\d+)>/g;

/** A case's reason as text, its channel mentions as #name; one the viewer can't see stays as it is. */
export function ReasonText({ text }: { readonly text: string }) {
  const names = useChannelNames(channels, text.search(mention) >= 0);
  return text.replace(mention, (written, id: string) => {
    const channel = names?.find((c) => c.id === id);
    return channel === undefined ? written : `#${channel.name}`;
  });
}
