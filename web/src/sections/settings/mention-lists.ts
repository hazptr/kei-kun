import { useSession } from "@/app/session";
import type { MentionLists } from "@/components/post-text/mentions";
import { channelsKey, channelsPath, rolesKey, rolesPath } from "./model";

const settings: MentionLists = {
  roles: { key: rolesKey, path: rolesPath },
  channels: { key: channelsKey, path: channelsPath },
};

/** The lists a section's texts mention from: its `own`, and for one it has not the settings pages',
 * where the viewer may see those. */
export function useMentionLists(own: MentionLists): MentionLists {
  const sees = useSession().me.caps.includes("settings.view");
  return sees ? { ...settings, ...own } : own;
}
