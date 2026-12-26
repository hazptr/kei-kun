import { useQuery } from "@tanstack/react-query";
import type { Channels } from "@/api/gen/pickers";
import { PathLeftOut } from "@/api/gen/starboard";
import { useApi } from "@/app/api";
import { ErrorState } from "@/app/states";
import { list, t } from "@/app/strings";
import type { PreviewProps } from "./form";

/** The channels whose messages the starboard `channel` doesn't show, whatever the setting says. */
export function leftOutPath(channel: string): string {
  return `/api/m/starboard${PathLeftOut}?channel=${encodeURIComponent(channel)}`;
}

/** The channels left out on their own for the starboard picked, saved or not. */
export function ChannelsLeftOut({ setting }: PreviewProps) {
  const api = useApi();
  const picked = setting("channel");
  const channel = typeof picked === "string" ? picked : "";
  const leftOut = useQuery({
    queryKey: ["starboard", "leftOut", channel],
    queryFn: ({ signal }) => api.get<Channels>(leftOutPath(channel), signal),
    enabled: channel !== "",
  });
  if (channel === "") {
    return null;
  }
  if (leftOut.isError) {
    return <ErrorState error={leftOut.error} onRetry={() => void leftOut.refetch()} />;
  }
  const names = (leftOut.data?.channels ?? []).map((c) => `#${c.name}`);
  if (names.length === 0) {
    return null;
  }
  return (
    <p className="break-words text-muted-foreground text-sm">
      {t("settings.channelsLeftOut", { channels: list(names) })}
    </p>
  );
}
